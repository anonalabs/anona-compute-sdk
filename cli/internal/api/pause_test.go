package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestPauseSandboxConflict: a 409 is "already paused" only when the sandbox
// really is paused. A refusal with an error_code (a Tide sandbox's
// spot_not_pausable, sandbox_pausing) is an error, and a 409 without one is
// confirmed by reading the sandbox's state.
func TestPauseSandboxConflict(t *testing.T) {
	cases := []struct {
		name        string
		body        string // the pause 409's body
		state       string // GET /sandboxes/{id} state
		wantAlready bool
		wantErr     bool
		wantCode    string // error_code of the returned error
		wantGets    int
	}{
		{"already paused", `{"code":409,"message":"sandbox \"sbx\" is already paused"}`, "paused", true, false, "", 1},
		{"tide refusal", `{"code":409,"error_code":"spot_not_pausable","message":"sandbox \"sbx\" is a Tide sandbox and cannot be paused"}`, "running", false, true, "spot_not_pausable", 0},
		{"pausing", `{"code":409,"error_code":"sandbox_pausing","message":"sandbox \"sbx\" is being paused"}`, "running", false, true, "sandbox_pausing", 0},
		{"no code, not paused", `{"code":409,"message":"sandbox \"sbx\" cannot be paused"}`, "running", false, true, "", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gets := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/sandboxes/sbx/pause":
					w.WriteHeader(http.StatusConflict)
					_, _ = io.WriteString(w, tc.body)
				case r.Method == http.MethodGet && r.URL.Path == "/sandboxes/sbx":
					gets++
					_, _ = io.WriteString(w, `{"sandboxID":"sbx","state":"`+tc.state+`"}`)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			c := &Client{BaseURL: srv.URL, HTTP: srv.Client(), sleep: noSleep}
			already, err := c.PauseSandbox(context.Background(), "sbx", true)
			if already != tc.wantAlready || (err != nil) != tc.wantErr {
				t.Fatalf("already=%v err=%v, want already=%v err=%v", already, err, tc.wantAlready, tc.wantErr)
			}
			if err != nil && (StatusOf(err) != http.StatusConflict || CodeOf(err) != tc.wantCode) {
				t.Errorf("error %v: status %d code %q, want 409 %q", err, StatusOf(err), CodeOf(err), tc.wantCode)
			}
			if gets != tc.wantGets {
				t.Errorf("state reads = %d, want %d", gets, tc.wantGets)
			}
		})
	}
}
