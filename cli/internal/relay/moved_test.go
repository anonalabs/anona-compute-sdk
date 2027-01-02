package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeRelay records each HELLO it gets and answers with reply.
type fakeRelay struct {
	*httptest.Server
	mu     sync.Mutex
	hellos []map[string]any
}

func newFakeRelay(t *testing.T, tls bool, reply func(context.Context, *websocket.Conn)) *fakeRelay {
	t.Helper()
	r := &fakeRelay{}
	h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		c, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_, b, err := c.Read(req.Context())
		if err != nil {
			return
		}
		f, err := decode(b)
		if err != nil || f.typ != typeHello {
			return
		}
		var m map[string]any
		_ = json.Unmarshal(f.payload, &m)
		r.mu.Lock()
		r.hellos = append(r.hellos, m)
		r.mu.Unlock()
		reply(req.Context(), c)
	})
	if tls {
		r.Server = httptest.NewTLSServer(h)
	} else {
		r.Server = httptest.NewServer(h)
	}
	t.Cleanup(r.Close)
	return r
}

func (r *fakeRelay) ws() string { return "ws" + strings.TrimPrefix(r.URL, "http") }

func (r *fakeRelay) got() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hellos
}

// closeWith sends a CLOSE frame and closes, as the server does.
func closeWith(code int, reason, url string) func(context.Context, *websocket.Conn) {
	return func(ctx context.Context, c *websocket.Conn) {
		p, _ := json.Marshal(map[string]any{"code": code, "reason": reason, "url": url})
		_ = c.Write(ctx, websocket.MessageBinary, frame(typeClose, p))
		_ = c.Close(websocket.StatusCode(code), reason)
	}
}

func fastRetries(t *testing.T) (waited *int) {
	t.Helper()
	delays, j := retryDelays, jitter
	t.Cleanup(func() { retryDelays, jitter = delays, j })
	retryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond}
	waited = new(int)
	jitter = func() float64 { *waited++; return 1 }
	return waited
}

func dialTest(t *testing.T, url string, hc *http.Client) (*Conn, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return Dial(ctx, url, Hello{Token: "t0", Channel: "desktop", Sandbox: "sbx_1"}, hc)
}

// assertHellos checks every HELLO carried the token and never asked to be
// served by the server it was sent to.
func assertHellos(t *testing.T, r *fakeRelay, n int) {
	t.Helper()
	got := r.got()
	if len(got) != n {
		t.Fatalf("%d connections, want %d", len(got), n)
	}
	for _, h := range got {
		if h["token"] != "t0" || h["channel"] != "desktop" || h["sandbox"] != "sbx_1" {
			t.Fatalf("HELLO %v", h)
		}
		if v, ok := h["noHandoff"]; ok && v != false {
			t.Fatalf("HELLO set noHandoff: %v", h)
		}
	}
}

func TestDialFollowsMoved(t *testing.T) {
	b := newFakeRelay(t, false, func(ctx context.Context, c *websocket.Conn) {
		_ = c.Write(ctx, websocket.MessageBinary, frame(typeWelcome, []byte(`{"session":"vs_b"}`)))
		_ = c.Write(ctx, websocket.MessageBinary, frame(typeData, []byte("RFB")))
		_, _, _ = c.Read(ctx)
	})
	a := newFakeRelay(t, false, closeWith(closeMoved, "moved", b.ws()))
	conn, err := dialTest(t, a.ws(), &http.Client{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.c.CloseNow()
	f, err := conn.read(context.Background())
	if err != nil || conn.Welcome.Session != "vs_b" || string(f.payload) != "RFB" {
		t.Fatalf("session %q, frame %q, err %v", conn.Welcome.Session, f.payload, err)
	}
	assertHellos(t, a, 1)
	assertHellos(t, b, 1)
}

func TestDialRetriesThroughOriginWhenTargetDown(t *testing.T) {
	waited := fastRetries(t)
	b := httptest.NewServer(nil)
	down := "ws" + strings.TrimPrefix(b.URL, "http")
	b.Close()
	a := newFakeRelay(t, false, closeWith(closeMoved, "moved", down))
	_, err := dialTest(t, a.ws(), &http.Client{})
	if err != ErrUnreachable {
		t.Fatalf("err %v, want ErrUnreachable", err)
	}
	assertHellos(t, a, 1+len(retryDelays))
	if *waited != len(retryDelays) {
		t.Fatalf("jittered %d delays, want %d", *waited, len(retryDelays))
	}
}

func TestDialRetriesRelayUnavailable(t *testing.T) {
	for _, reason := range []string{reasonUnavailable, reasonNoTokenCheck} {
		fastRetries(t)
		a := newFakeRelay(t, false, closeWith(closeUnavailable, reason, ""))
		if _, err := dialTest(t, a.ws(), &http.Client{}); err != ErrUnreachable {
			t.Fatalf("%s: err %v, want ErrUnreachable", reason, err)
		}
		assertHellos(t, a, 1+len(retryDelays))
	}
}

func TestDialRefusalIsFinal(t *testing.T) {
	fastRetries(t)
	for _, code := range []int{closeUnauthorized, closeForbidden} {
		b := newFakeRelay(t, false, closeWith(code, "refused", ""))
		a := newFakeRelay(t, false, closeWith(closeMoved, "moved", b.ws()))
		_, err := dialTest(t, a.ws(), &http.Client{})
		var ce *CloseError
		if !errors.As(err, &ce) || ce.Code != code {
			t.Fatalf("err %v, want close %d", err, code)
		}
		assertHellos(t, a, 1)
		assertHellos(t, b, 1)
	}
}

func TestDialRefusesUnusableTarget(t *testing.T) {
	for _, c := range []struct {
		tls    bool
		target string
	}{
		{false, "ftp://example.invalid/v1/ws"},
		{false, ""},
		{true, "ws://example.invalid/v1/ws"}, // wss must not drop to ws
	} {
		a := newFakeRelay(t, c.tls, closeWith(closeMoved, "moved", c.target))
		if _, err := dialTest(t, a.ws(), a.Client()); err != ErrUnreachable {
			t.Fatalf("%q: err %v, want ErrUnreachable", c.target, err)
		}
		assertHellos(t, a, 1)
	}
}
