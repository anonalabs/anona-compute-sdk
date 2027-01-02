package relay

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/url"
	"time"
)

// Close codes Dial acts on before WELCOME.
const (
	closeMoved        = 4302
	closeUnauthorized = 4401
	closeForbidden    = 4403
	closeUnavailable  = 4503

	// 4503 reasons worth asking again about: the control box will not serve
	// this stream itself, or a relay cannot check tokens while its control
	// link is down. Other 4503s (the sandbox side is unreachable) are
	// reported as they are.
	reasonUnavailable  = "relay-unavailable"
	reasonNoTokenCheck = "token check unavailable"

	maxHops = 2
)

// ErrUnreachable is what the customer sees when the stream could not be opened
// where it is served. It deliberately carries no cause: the cause names
// internal addresses.
var ErrUnreachable = errors.New("temporarily unreachable; try again in a minute")

// Variables so tests can shrink them. jitter spreads the retries of many
// clients that lost the same server at the same moment.
var (
	retryDelays  = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second}
	jitter       = func() float64 { return 0.5 + rand.Float64() }
	dialTimeout  = 30 * time.Second
	movedTimeout = 10 * time.Second // shorter: a dead target is retried
)

// Dial opens url (ws://…/v1/tcp or /v1/ws), sends HELLO and waits for WELCOME,
// following a 4302 to the URL it names with the same HELLO.
//
// If the target fails, the whole flow starts again at url, which names a target
// afresh. The HELLO never asks url to serve the stream itself (noHandoff):
// for some sandboxes it never carries frames.
func Dial(ctx context.Context, url string, hello Hello, hc *http.Client) (*Conn, error) {
	for try := 0; ; try++ {
		c, retry, err := dialFollow(ctx, url, hello, hc)
		if err == nil || ctx.Err() != nil {
			return c, err
		}
		// Once retrying, failing to connect to url is also worth another try.
		var ce *CloseError
		if try > 0 && !errors.As(err, &ce) && !errors.Is(err, ErrUnreachable) {
			retry = true
		}
		if !retry {
			return nil, err
		}
		if try == len(retryDelays) {
			return nil, ErrUnreachable
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(float64(retryDelays[try]) * jitter())):
		}
	}
}

// dialFollow is one pass of Dial: url and at most maxHops moves. retry says
// whether another pass may succeed.
func dialFollow(ctx context.Context, origin string, hello Hello, hc *http.Client) (c *Conn, retry bool, err error) {
	target, timeout := origin, dialTimeout
	for hop := 0; ; hop++ {
		c, err = dialOnce(ctx, target, hello, hc, timeout)
		if err == nil {
			return c, false, nil
		}
		var ce *CloseError
		if errors.As(err, &ce) {
			switch {
			// A refused token or access is the same answer however often asked.
			case ce.Code == closeUnauthorized || ce.Code == closeForbidden:
				return nil, false, err
			case ce.Code == closeMoved && hop < maxHops:
				if !usableTarget(origin, ce.URL) {
					return nil, false, ErrUnreachable
				}
				target, timeout = ce.URL, movedTimeout
				continue
			case ce.Code == closeUnavailable && (ce.Reason == reasonUnavailable || ce.Reason == reasonNoTokenCheck):
				return nil, true, err
			}
		}
		// Any other failure of a moved-to target is retried; origin's own
		// answers are final.
		return nil, hop > 0, err
	}
}

// usableTarget reports whether a 4302 URL may be followed: ws(s), and wss
// whenever origin is wss, so the token never moves to a plaintext socket.
// The viewer applies the same rule.
func usableTarget(origin, target string) bool {
	o, err := url.Parse(origin)
	if err != nil {
		return false
	}
	t, err := url.Parse(target)
	if err != nil || t.Host == "" {
		return false
	}
	return t.Scheme == "wss" || t.Scheme == "ws" && o.Scheme != "wss"
}
