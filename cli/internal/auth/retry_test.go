package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fastBackoff(t *testing.T) {
	old := exchangeBackoff
	exchangeBackoff = func(int) time.Duration { return time.Millisecond }
	t.Cleanup(func() { exchangeBackoff = old })
}

func okBody(w http.ResponseWriter, tok string, exp time.Time) {
	_ = json.NewEncoder(w).Encode(map[string]any{"token": tok, "expiresAt": exp, "role": "member"})
}

func TestExchangeRetriesTransientStatus(t *testing.T) {
	fastBackoff(t)
	var n atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) <= 2 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		okBody(w, "jwt", time.Now().Add(15*time.Minute))
	}))
	defer hs.Close()
	ex, err := (&Client{WebURL: hs.URL}).ExchangeToken(context.Background(), "s1", "")
	if err != nil || ex.Token != "jwt" || n.Load() != 3 {
		t.Fatalf("ex=%v err=%v calls=%d", ex, err, n.Load())
	}
}

func TestExchangeRetriesStalledAttempt(t *testing.T) {
	fastBackoff(t)
	var n atomic.Int32
	release := make(chan struct{})
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			<-release // hang until the test ends; the client must give up first
			return
		}
		okBody(w, "jwt", time.Now().Add(15*time.Minute))
	}))
	defer hs.Close()
	defer close(release)
	c := &Client{WebURL: hs.URL, AttemptTimeout: 100 * time.Millisecond}
	if _, err := c.ExchangeToken(context.Background(), "s1", ""); err != nil || n.Load() != 2 {
		t.Fatalf("err=%v calls=%d", err, n.Load())
	}
}

func TestExchangeRetriesDroppedConnection(t *testing.T) {
	fastBackoff(t)
	var n atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			conn.Close()
			return
		}
		okBody(w, "jwt", time.Now().Add(15*time.Minute))
	}))
	defer hs.Close()
	if _, err := (&Client{WebURL: hs.URL}).ExchangeToken(context.Background(), "s1", ""); err != nil || n.Load() != 2 {
		t.Fatalf("err=%v calls=%d", err, n.Load())
	}
}

func TestExchangeGivesUpAfterAttempts(t *testing.T) {
	fastBackoff(t)
	var n atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer hs.Close()
	_, err := (&Client{WebURL: hs.URL}).ExchangeToken(context.Background(), "s1", "")
	var oe *OAuthError
	if !errors.As(err, &oe) || oe.Status != 503 || n.Load() != exchangeAttempts {
		t.Fatalf("err=%v calls=%d", err, n.Load())
	}
}

func TestExchangeDoesNotRetryClientErrors(t *testing.T) {
	fastBackoff(t)
	for _, st := range []int{401, 403, 400, 409, 500} {
		var n atomic.Int32
		hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			w.WriteHeader(st)
		}))
		_, err := (&Client{WebURL: hs.URL}).ExchangeToken(context.Background(), "s1", "")
		hs.Close()
		if err == nil || n.Load() != 1 {
			t.Fatalf("status %d: err=%v calls=%d, want one call", st, err, n.Load())
		}
	}
}

func TestExchangeStopsWhenContextCancelled(t *testing.T) {
	fastBackoff(t)
	ctx, cancel := context.WithCancel(context.Background())
	var n atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		cancel()
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer hs.Close()
	if _, err := (&Client{WebURL: hs.URL}).ExchangeToken(ctx, "s1", ""); err == nil || n.Load() != 1 {
		t.Fatalf("err=%v calls=%d", err, n.Load())
	}
}

func cachedSource(t *testing.T, hs *httptest.Server, path string, now time.Time) *TokenSource {
	return &TokenSource{Client: &Client{WebURL: hs.URL}, Session: "s1", CacheFile: path, Now: func() time.Time { return now }}
}

func TestTokenCacheHitSkipsMint(t *testing.T) {
	var n atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		okBody(w, "jwt", time.Now().Add(15*time.Minute))
	}))
	defer hs.Close()
	path := filepath.Join(t.TempDir(), "sub", "token-cache.json")
	ctx := context.Background()
	if tok, err := cachedSource(t, hs, path, time.Now()).Token(ctx); err != nil || tok != "jwt" {
		t.Fatal(tok, err)
	}
	// A fresh process (new TokenSource) reuses it.
	if tok, err := cachedSource(t, hs, path, time.Now()).Token(ctx); err != nil || tok != "jwt" || n.Load() != 1 {
		t.Fatalf("tok=%q err=%v mints=%d", tok, err, n.Load())
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("cache file: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), `"s1"`) {
		t.Fatal("cache holds the session secret")
	}
}

func TestTokenCacheNotUsedNearExpiry(t *testing.T) {
	var n atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		okBody(w, "jwt-"+string(rune('0'+n.Add(1))), time.Now().Add(15*time.Minute))
	}))
	defer hs.Close()
	path := filepath.Join(t.TempDir(), "token-cache.json")
	now := time.Now()
	ctx := context.Background()
	_, _ = cachedSource(t, hs, path, now).Token(ctx)
	// Inside the safety margin (and past expiry) the cache must not be used.
	for _, later := range []time.Duration{13 * time.Minute, 20 * time.Minute} {
		before := n.Load()
		if _, err := cachedSource(t, hs, path, now.Add(later)).Token(ctx); err != nil || n.Load() != before+1 {
			t.Fatalf("at +%v: err=%v mints %d -> %d", later, err, before, n.Load())
		}
	}
}

func TestTokenCacheMissOnOtherOrgOrSession(t *testing.T) {
	var n atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		okBody(w, "jwt", time.Now().Add(15*time.Minute))
	}))
	defer hs.Close()
	path := filepath.Join(t.TempDir(), "token-cache.json")
	ctx := context.Background()
	a := cachedSource(t, hs, path, time.Now())
	_, _ = a.Token(ctx)
	b := cachedSource(t, hs, path, time.Now())
	b.Org = "other"
	_, _ = b.Token(ctx)
	c := cachedSource(t, hs, path, time.Now())
	c.Session = "s2"
	_, _ = c.Token(ctx)
	if n.Load() != 3 {
		t.Fatalf("mints=%d, want 3", n.Load())
	}
}

func TestTokenCacheCorruptFileIsIgnored(t *testing.T) {
	var n atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		okBody(w, "jwt", time.Now().Add(15*time.Minute))
	}))
	defer hs.Close()
	path := filepath.Join(t.TempDir(), "token-cache.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if tok, err := cachedSource(t, hs, path, time.Now()).Token(context.Background()); err != nil || tok != "jwt" || n.Load() != 1 {
		t.Fatalf("tok=%q err=%v mints=%d", tok, err, n.Load())
	}
	// The mint repaired the file.
	if tok, _ := cachedSource(t, hs, path, time.Now()).Token(context.Background()); tok != "jwt" || n.Load() != 1 {
		t.Fatalf("not repaired: mints=%d", n.Load())
	}
}

func TestTokenCacheNotWrittenOnFailureAndClearedOnInvalidate(t *testing.T) {
	fastBackoff(t)
	var fail atomic.Bool
	fail.Store(true)
	var n atomic.Int32
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		okBody(w, "jwt", time.Now().Add(15*time.Minute))
	}))
	defer hs.Close()
	path := filepath.Join(t.TempDir(), "token-cache.json")
	ctx := context.Background()
	ts := cachedSource(t, hs, path, time.Now())
	if _, err := ts.Token(ctx); !errors.Is(err, ErrSessionRevoked) {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("cache written after a failed mint")
	}
	fail.Store(false)
	if _, err := ts.Token(ctx); err != nil {
		t.Fatal(err)
	}
	ts.Invalidate()
	if _, err := os.Stat(path); err == nil {
		t.Fatal("cache survived Invalidate")
	}
	_, _ = ts.Token(ctx)
	ClearTokenCache(path, hs.URL, "s1")
	if _, err := os.Stat(path); err == nil {
		t.Fatal("cache survived ClearTokenCache")
	}
}
