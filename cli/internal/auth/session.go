package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"sync"
	"syscall"
	"time"
)

// Identity is what the dashboard says about a session.
type Identity struct {
	User struct {
		ID    string `json:"id"`
		Email string `json:"email"`
		Name  string `json:"name"`
	} `json:"user"`
	Org struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
		Name string `json:"name"`
	} `json:"org"`
	Role string `json:"role"`
}

// Exchange is the POST /api/cli/token response.
type Exchange struct {
	Identity
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// OrgChoice is one organization the user belongs to.
type OrgChoice struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	Role string `json:"role"`
}

// OrgRequiredError: the user belongs to several organizations and the
// session has none selected (409 org_required).
type OrgRequiredError struct {
	Orgs []OrgChoice
}

func (e *OrgRequiredError) Error() string {
	return "you belong to several organizations; pick one with --org"
}

// ErrSessionRevoked means the dashboard no longer knows the session: it was
// signed out, revoked or has expired.
var ErrSessionRevoked = errors.New("the CLI session was revoked or has expired; run `anona-compute login`")

// The mint is a plain upsert-and-sign, so it is safe to repeat. Each attempt
// gets its own short deadline (a stalled TLS handshake otherwise burns the
// client's whole 30 s timeout), and a few attempts share one overall budget.
const (
	defaultAttemptTimeout = 8 * time.Second
	exchangeAttempts      = 4
	exchangeBudget        = 25 * time.Second
)

// exchangeBackoff is the wait before retry n (1-based): 250 ms, 500 ms, 1 s
// with up to half of it added as jitter. A variable so tests can shorten it.
var exchangeBackoff = func(n int) time.Duration {
	d := 250 * time.Millisecond << (n - 1)
	return d + rand.N(d/2+1)
}

// transient reports whether err is worth another attempt: the network
// dropped, stalled or timed out, or the dashboard answered 502/503/504. A 4xx
// (a revoked session, terms, org choice) never is.
func transient(err error) bool {
	var oe *OAuthError
	if errors.As(err, &oe) {
		return oe.Status == http.StatusBadGateway || oe.Status == http.StatusServiceUnavailable || oe.Status == http.StatusGatewayTimeout
	}
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// ExchangeToken trades the session for a gateway JWT acting in org (a slug
// or id; empty keeps the session's organization). Transient failures are
// retried within a bounded budget.
func (c *Client) ExchangeToken(ctx context.Context, session, org string) (*Exchange, error) {
	ctx, cancel := context.WithTimeout(ctx, exchangeBudget)
	defer cancel()
	per := c.AttemptTimeout
	if per == 0 {
		per = defaultAttemptTimeout
	}
	for n := 1; ; n++ {
		actx, acancel := context.WithTimeout(ctx, per)
		ex, err := c.exchangeOnce(actx, session, org)
		acancel()
		if err == nil || n == exchangeAttempts || ctx.Err() != nil || !transient(err) {
			return ex, err
		}
		select {
		case <-time.After(exchangeBackoff(n)):
		case <-ctx.Done():
			return nil, err
		}
	}
}

func (c *Client) exchangeOnce(ctx context.Context, session, org string) (*Exchange, error) {
	var out Exchange
	body := map[string]string{}
	if org != "" {
		body["org"] = org
	}
	status, data, err := c.postRaw(ctx, "/api/cli/token", session, body, &out)
	if status == http.StatusUnauthorized {
		return nil, ErrSessionRevoked
	}
	if status == http.StatusConflict {
		var oe struct {
			Error string      `json:"error"`
			Orgs  []OrgChoice `json:"orgs"`
		}
		if json.Unmarshal(data, &oe) == nil && oe.Error == "org_required" {
			return nil, &OrgRequiredError{Orgs: oe.Orgs}
		}
	}
	if err != nil {
		return nil, err
	}
	if out.Token == "" {
		return nil, errors.New("the dashboard returned no access token")
	}
	return &out, nil
}

// Logout deletes the session on the dashboard. It reports whether a session
// was deleted (false: it was already gone).
func (c *Client) Logout(ctx context.Context, session string) (bool, error) {
	var out struct {
		Revoked bool `json:"revoked"`
	}
	if _, err := c.post(ctx, "/api/cli/logout", session, map[string]string{}, &out); err != nil {
		return false, err
	}
	return out.Revoked, nil
}

// TokenSource hands out a gateway JWT, exchanging the session again shortly
// before the current token expires. It is safe for concurrent use.
type TokenSource struct {
	Client  *Client
	Session string
	Org     string
	// Skew: refresh this long before expiry (default 60 s).
	Skew time.Duration
	Now  func() time.Time

	// CacheFile, when set, keeps the minted token on disk (mode 0600) so the
	// next command skips the mint. Org is part of the cache match.
	CacheFile string

	mu  sync.Mutex
	cur *Exchange
}

func (s *TokenSource) cache() tokenCache { return tokenCache{s.CacheFile} }

func (s *TokenSource) key() string { return cacheKey(s.Client.WebURL, s.Session) }

func (s *TokenSource) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Current returns a valid exchange (token plus identity).
func (s *TokenSource) Current(ctx context.Context) (*Exchange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	skew := s.Skew
	if skew == 0 {
		skew = 60 * time.Second
	}
	if s.cur != nil && s.now().Add(skew).Before(s.cur.ExpiresAt) {
		return s.cur, nil
	}
	if s.CacheFile != "" {
		if ex := s.cache().get(s.key(), s.Org, s.now()); ex != nil {
			s.cur = ex
			return ex, nil
		}
	}
	ex, err := s.Client.ExchangeToken(ctx, s.Session, s.Org)
	if err != nil {
		return nil, err
	}
	s.cur = ex
	if s.CacheFile != "" {
		// Only a successful mint is cached, and a write failure is not fatal.
		_ = s.cache().put(s.key(), s.Org, ex, s.now())
	}
	return ex, nil
}

// Invalidate drops the cached token, so the next call exchanges the session again (after the gateway
// refused the token: a role change or a revocation).
func (s *TokenSource) Invalidate() {
	s.mu.Lock()
	s.cur = nil
	if s.CacheFile != "" {
		s.cache().drop(s.key())
	}
	s.mu.Unlock()
}

// Token returns the current gateway JWT.
func (s *TokenSource) Token(ctx context.Context) (string, error) {
	ex, err := s.Current(ctx)
	if err != nil {
		return "", err
	}
	return ex.Token, nil
}
