package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// pausingServer refuses the first POST with the server's sandbox_pausing
// answer (Should-Retry: true included) and accepts later ones. Reads of the
// sandbox answer states in turn, the last one for ever.
func pausingServer(t *testing.T, states ...string) (c *Client, posts, gets *int) {
	t.Helper()
	posts, gets = new(int), new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			state := states[min(*gets, len(states)-1)]
			*gets++
			body := `"state":"` + state + `"`
			if state == "pausing" {
				body = `"state":"paused","pausing":true`
			}
			_, _ = io.WriteString(w, `{"sandboxID":"sbx",`+body+`}`)
			return
		}
		*posts++
		if *posts == 1 {
			w.Header().Set("Should-Retry", "true")
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"code":409,"error_code":"sandbox_pausing","message":"being paused"}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"sandboxID":"sbx"}`)
	}))
	t.Cleanup(srv.Close)
	// A clock that only the waits move.
	clock := time.Unix(0, 0)
	c = &Client{BaseURL: srv.URL, APIKey: "k", HTTP: srv.Client(), LifecycleTimeout: time.Minute,
		now:   func() time.Time { return clock },
		sleep: func(_ context.Context, d time.Duration) error { clock = clock.Add(d); return nil }}
	return c, posts, gets
}

func TestPauseWaitsForARunningPause(t *testing.T) {
	c, posts, gets := pausingServer(t, "pausing", "paused")
	already, err := c.PauseSandbox(context.Background(), "sbx", true)
	if err != nil || already || *posts != 1 || *gets != 2 {
		t.Fatalf("already=%v err=%v posts=%d gets=%d", already, err, *posts, *gets)
	}
}

func TestPauseThatFailedReturnsTheRefusal(t *testing.T) {
	c, posts, _ := pausingServer(t, "pausing", "running")
	_, err := c.PauseSandbox(context.Background(), "sbx", true)
	if CodeOf(err) != codeSandboxPausing || *posts != 1 {
		t.Fatalf("err=%v posts=%d", err, *posts)
	}
}

func TestPauseStillRunningAfterTheLimit(t *testing.T) {
	c, posts, gets := pausingServer(t, "pausing")
	_, err := c.PauseSandbox(context.Background(), "sbx", true)
	if StatusOf(err) != http.StatusConflict || CodeOf(err) != codeSandboxPausing ||
		!strings.Contains(err.Error(), "still running") {
		t.Fatalf("err %v", err)
	}
	// One minute of two-second reads.
	if *posts != 1 || *gets != 30 {
		t.Errorf("posts=%d gets=%d, want 1 and 30", *posts, *gets)
	}
}

func TestPauseWaitStopsOnCancel(t *testing.T) {
	c, _, gets := pausingServer(t, "pausing")
	ctx, cancel := context.WithCancel(context.Background())
	c.sleep = func(context.Context, time.Duration) error { cancel(); return ctx.Err() }
	if _, err := c.PauseSandbox(ctx, "sbx", true); !errors.Is(err, context.Canceled) || *gets != 0 {
		t.Fatalf("err=%v gets=%d", err, *gets)
	}
}

// The wait is silent for 3 s, then says so once.
func TestPauseWaitNotice(t *testing.T) {
	for _, tc := range []struct {
		states []string
		want   []time.Duration // waited when OnPauseWait was called
	}{
		{[]string{"paused"}, nil},
		{[]string{"pausing", "paused"}, nil},
		{[]string{"pausing", "pausing", "pausing", "pausing", "paused"}, []time.Duration{4 * time.Second}},
	} {
		c, _, _ := pausingServer(t, tc.states...)
		began := c.now()
		var told []time.Duration
		c.OnPauseWait = func() { told = append(told, c.now().Sub(began)) }
		if _, err := c.PauseSandbox(context.Background(), "sbx", true); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(told, tc.want) {
			t.Errorf("%v: told at %v, want %v", tc.states, told, tc.want)
		}
	}
}

func TestConnectWaitsForARunningPause(t *testing.T) {
	c, posts, gets := pausingServer(t, "pausing", "paused")
	sb, resumed, err := c.ConnectSandbox(context.Background(), "sbx", 300)
	if err != nil || !resumed || sb.SandboxID != "sbx" || *posts != 2 || *gets != 2 {
		t.Fatalf("sb=%+v resumed=%v err=%v posts=%d gets=%d", sb, resumed, err, *posts, *gets)
	}
}
