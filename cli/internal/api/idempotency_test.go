package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// scripted answers attempt n with answers[n] (the last one repeats) and
// records each request's Idempotency-Key and body.
type scripted struct {
	mu      sync.Mutex
	answers []answer
	keys    []string
	bodies  []string
	paths   []string
}

type answer struct {
	status int
	header map[string]string
	body   string
}

func (s *scripted) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.keys = append(s.keys, r.Header.Get(IdempotencyHeader))
		s.bodies = append(s.bodies, string(b))
		s.paths = append(s.paths, r.Method+" "+r.URL.Path)
		a := s.answers[min(len(s.keys)-1, len(s.answers)-1)]
		s.mu.Unlock()
		for k, v := range a.header {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(a.status)
		_, _ = io.WriteString(w, a.body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var (
	ans201     = answer{status: 201, body: `{"sandboxID":"sbx-1","templateID":"base","clientID":"c","envdVersion":"0.1"}`}
	ansFork201 = answer{status: 201, body: `[{"sandbox":{"sandboxID":"sbx-2","templateID":"base","clientID":"c","envdVersion":"0.1"}}]`}
	ans503     = answer{status: 503, header: map[string]string{"Should-Retry": "true", "Retry-After": "0"},
		body: `{"code":503,"error_code":"sandbox_create_failed","message":"try again"}`}
	ansUnknown = answer{status: 504, header: map[string]string{"Should-Retry": "true", "Retry-After": "10"},
		body: `{"code":504,"error_code":"sandbox_create_failed","message":"the outcome is unknown"}`}
	ansInProgress = answer{status: 409, header: map[string]string{"Should-Retry": "true", "Retry-After": "1"},
		body: `{"code":409,"error_code":"idempotency_in_progress","message":"not finished yet"}`}
	ansMismatch = answer{status: 409, header: map[string]string{"Should-Retry": "false"},
		body: `{"code":409,"error_code":"idempotency_request_mismatch","message":"different request"}`}
	ansGone = answer{status: 422, header: map[string]string{"Should-Retry": "false"},
		body: `{"code":422,"error_code":"idempotency_outcome_unknown","message":"never recorded"}`}
)

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestNewIdempotencyKey(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		k := NewIdempotencyKey()
		if !uuidV4.MatchString(k) || !ValidIdempotencyKey(k) {
			t.Fatalf("key %q", k)
		}
		if seen[k] {
			t.Fatalf("key %q repeated", k)
		}
		seen[k] = true
	}
	for _, k := range []string{"", "A", "a_b", "a b", strings.Repeat("a", 256)} {
		if ValidIdempotencyKey(k) {
			t.Errorf("%q accepted", k)
		}
	}
	if !ValidIdempotencyKey(strings.Repeat("a", 255)) || !ValidIdempotencyKey("0-z") {
		t.Error("valid key refused")
	}
}

// Each create and fork carries a key, a new one per call, and every retry of
// a call resends that key with the same body bytes. Requests that do not
// start a sandbox carry none.
func TestCreateAndForkKeyedAcrossRetries(t *testing.T) {
	ctx := context.Background()
	timeout := int32(60)
	for name, run := range map[string]func(*Client) error{
		"create": func(c *Client) error {
			_, err := c.CreateSandbox(ctx, NewSandboxV2{TemplateID: "base", Timeout: &timeout, Metadata: map[string]string{"b": "2", "a": "1"}})
			return err
		},
		"fork": func(c *Client) error {
			_, err := c.ForkSandbox(ctx, "sbx", 3, &timeout)
			return err
		},
	} {
		ok := ans201
		if name == "fork" {
			ok = ansFork201
		}
		s := &scripted{answers: []answer{ans503, ansUnknown, ansInProgress, ok}}
		c := &Client{BaseURL: s.serve(t).URL, sleep: noSleep}
		if err := run(c); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(s.keys) != 4 {
			t.Fatalf("%s: %d attempts, want 4", name, len(s.keys))
		}
		for i := range s.keys {
			if s.keys[i] != s.keys[0] || s.bodies[i] != s.bodies[0] {
				t.Fatalf("%s: attempt %d sent key %q body %q, first %q %q", name, i, s.keys[i], s.bodies[i], s.keys[0], s.bodies[0])
			}
		}
		if !uuidV4.MatchString(s.keys[0]) {
			t.Errorf("%s: key %q", name, s.keys[0])
		}
		first := s.keys[0]
		s.answers, s.keys = []answer{ok}, nil
		if err := run(c); err != nil || s.keys[0] == first {
			t.Errorf("%s: second call reused key %q (err %v)", name, first, err)
		}
	}
	s := &scripted{answers: []answer{{status: 200, body: `{}`}}}
	c := &Client{BaseURL: s.serve(t).URL, sleep: noSleep}
	_, _ = c.GetSandbox(ctx, "sbx")
	_, _, _ = c.ConnectSandbox(ctx, "sbx", 30)
	_ = c.SetTimeout(ctx, "sbx", 30)
	for i, k := range s.keys {
		if k != "" {
			t.Errorf("%s sent Idempotency-Key %q", s.paths[i], k)
		}
	}
}

// WithIdempotencyKey's key is the one sent.
func TestWithIdempotencyKey(t *testing.T) {
	s := &scripted{answers: []answer{ans201}}
	c := &Client{BaseURL: s.serve(t).URL, sleep: noSleep}
	if _, err := c.CreateSandbox(WithIdempotencyKey(context.Background(), "my-key"), NewSandboxV2{TemplateID: "base"}); err != nil {
		t.Fatal(err)
	}
	if s.keys[0] != "my-key" {
		t.Fatalf("sent %q", s.keys[0])
	}
}

// Retries that run out on an answer that leaves the outcome open (the keyed
// 504, an in-progress 409, a 422 the server will not settle) are flagged
// OutcomeUnknown with the key; a mismatch is neither retried nor flagged.
func TestKeyedFailuresAfterRetries(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name     string
		a        answer
		attempts int
		unknown  bool
	}{
		{"unknown 504", ansUnknown, 4, true},
		{"in progress", ansInProgress, 4, true},
		{"outcome gone", ansGone, 1, true},
		{"mismatch", ansMismatch, 1, false},
	} {
		for _, op := range []string{"create", "fork"} {
			s := &scripted{answers: []answer{c.a}}
			cl := &Client{BaseURL: s.serve(t).URL, sleep: noSleep}
			var err error
			if op == "create" {
				_, err = cl.CreateSandbox(ctx, NewSandboxV2{TemplateID: "base"})
			} else {
				_, err = cl.ForkSandbox(ctx, "sbx", 2, nil)
			}
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("%s %s: %v", c.name, op, err)
			}
			if len(s.keys) != c.attempts || e.OutcomeUnknown != c.unknown || e.IdempotencyKey != s.keys[0] {
				t.Errorf("%s %s: %d attempts, OutcomeUnknown %v, key %q (sent %q); want %d, %v",
					c.name, op, len(s.keys), e.OutcomeUnknown, e.IdempotencyKey, s.keys[0], c.attempts, c.unknown)
			}
			if c.name == "unknown 504" && !strings.Contains(e.Error(), s.keys[0]) {
				t.Errorf("%s %s: message %q does not name the key", c.name, op, e.Error())
			}
		}
	}
}

// The keyed unknown outcome is retried within the short budget, honouring its
// Retry-After, and a replayed 201 ends it.
func TestKeyedUnknownOutcomeRecovered(t *testing.T) {
	s := &scripted{answers: []answer{ansUnknown, ans201}}
	var delays []time.Duration
	c := &Client{BaseURL: s.serve(t).URL, sleep: func(_ context.Context, d time.Duration) error { delays = append(delays, d); return nil }}
	sb, err := c.CreateSandbox(context.Background(), NewSandboxV2{TemplateID: "base"})
	if err != nil || sb.SandboxID != "sbx-1" {
		t.Fatalf("%v %v", sb, err)
	}
	if len(delays) != 1 || delays[0] != 10*time.Second {
		t.Errorf("waits %v, want [10s] from Retry-After", delays)
	}
}
