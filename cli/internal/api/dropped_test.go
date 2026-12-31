package api

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"
)

// dropServer closes the connection without an answer on the first drops
// requests, then answers a pause with 204 and anything else with a sandbox.
// bodies returns the body of every request it got.
func dropServer(t *testing.T, drops int) (srv *httptest.Server, bodies func() []string) {
	t.Helper()
	var mu sync.Mutex
	var got []string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		n := len(got)
		mu.Unlock()
		if n <= drops {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		if r.URL.Path == "/sandboxes/sbx/pause" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"sandboxID":"sbx"}`)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

var droppedCalls = map[string]func(context.Context, *Client) error{
	"pause": func(ctx context.Context, c *Client) error {
		_, err := c.PauseSandbox(ctx, "sbx", true)
		return err
	},
	"connect": func(ctx context.Context, c *Client) error {
		_, _, err := c.ConnectSandbox(ctx, "sbx", 300)
		return err
	},
}

func TestPauseAndConnectRetryADroppedConnectionOnce(t *testing.T) {
	for name, call := range droppedCalls {
		for _, drops := range []int{1, 2} {
			srv, bodies := dropServer(t, drops)
			c := &Client{BaseURL: srv.URL, APIKey: "k", HTTP: srv.Client(), sleep: noSleep}
			err := call(context.Background(), c)
			if drops == 1 && err != nil {
				t.Errorf("%s, one drop: %v", name, err)
			}
			if drops == 2 && !droppedConnection(err) {
				t.Errorf("%s, two drops: err %v, want the dropped connection", name, err)
			}
			if b := bodies(); len(b) != 2 || b[0] == "" || b[0] != b[1] {
				t.Errorf("%s, %d drops: request bodies %q, want the same one twice", name, drops, b)
			}
		}
	}
}

// A create is not safe to send again, and neither is any call that did not ask
// for it.
func TestOtherRequestsDoNotRetryADroppedConnection(t *testing.T) {
	calls := map[string]func(*Client) error{
		"create": func(c *Client) error {
			_, err := c.CreateSandbox(context.Background(), NewSandboxV2{})
			return err
		},
		"fork": func(c *Client) error {
			_, err := c.ForkSandbox(context.Background(), "sbx", 1, nil)
			return err
		},
		"set timeout": func(c *Client) error { return c.SetTimeout(context.Background(), "sbx", 60) },
	}
	for name, call := range calls {
		srv, bodies := dropServer(t, 1)
		c := &Client{BaseURL: srv.URL, APIKey: "k", HTTP: srv.Client(), sleep: noSleep}
		if err := call(c); !droppedConnection(err) {
			t.Errorf("%s: err %v, want the dropped connection", name, err)
		}
		if n := len(bodies()); n != 1 {
			t.Errorf("%s: %d requests, want 1", name, n)
		}
	}
}

func TestDroppedRetryNotAfterTimeoutOrCancel(t *testing.T) {
	for name, call := range droppedCalls {
		var mu sync.Mutex
		requests := 0
		srv := slowServer(t, -1, nil)
		counting := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			requests++
			mu.Unlock()
			return http.DefaultTransport.RoundTrip(r)
		})}
		c := &Client{BaseURL: srv.URL, APIKey: "k", HTTP: counting, LifecycleTimeout: 50 * time.Millisecond, sleep: noSleep}
		if err := call(context.Background(), c); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: err %v, want the attempt's deadline", name, err)
		}
		if requests != 1 {
			t.Errorf("%s: %d requests after a timeout, want 1", name, requests)
		}

		// A drop seen after the caller gave up is not retried either.
		ctx, cancel := context.WithCancel(context.Background())
		requests = 0
		c.HTTP = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			requests++
			cancel()
			return nil, io.ErrUnexpectedEOF
		})}
		if err := call(ctx, c); err == nil {
			t.Errorf("%s: no error after cancel", name)
		}
		if requests != 1 {
			t.Errorf("%s: %d requests after cancel, want 1", name, requests)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDroppedConnection(t *testing.T) {
	op := func(err error) error { return &net.OpError{Op: "read", Net: "tcp", Err: err} }
	for _, err := range []error{io.EOF, io.ErrUnexpectedEOF, op(syscall.ECONNRESET), op(syscall.EPIPE)} {
		if !droppedConnection(err) {
			t.Errorf("%v: not taken for a dropped connection", err)
		}
	}
	for _, err := range []error{context.DeadlineExceeded, context.Canceled, op(syscall.ECONNREFUSED),
		&net.DNSError{Err: "no such host"}, errors.New("tls: bad certificate")} {
		if droppedConnection(err) {
			t.Errorf("%v: taken for a dropped connection", err)
		}
	}
}
