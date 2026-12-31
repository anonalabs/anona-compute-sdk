package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

// A pause that has to wait for a running one says so on stderr, never on
// stdout, and not with --json. It runs Main in this process, not the built
// binary, so that the waits can be shortened.
func TestPauseWaitLine(t *testing.T) {
	const line = "waiting for the sandbox's pause to finish..."
	poll, notice := api.PausePollInterval, api.PauseNoticeAfter
	api.PausePollInterval, api.PauseNoticeAfter = 10*time.Millisecond, 15*time.Millisecond
	t.Cleanup(func() { api.PausePollInterval, api.PauseNoticeAfter = poll, notice })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ANONA_COMPUTE_PROFILE", "")
	t.Setenv("ANONA_COMPUTE_API_KEY", "ac_0123456789abcdef")
	for _, args := range [][]string{{"pause", "sbx"}, {"pause", "sbx", "--json"}} {
		var gets atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"code":409,"error_code":"sandbox_pausing","message":"being paused"}`)
				return
			}
			pausing := "true"
			if gets.Add(1) > 2 {
				pausing = "false"
			}
			_, _ = io.WriteString(w, `{"sandboxID":"sbx","state":"paused","pausing":`+pausing+`}`)
		}))
		t.Cleanup(srv.Close)
		t.Setenv("ANONA_COMPUTE_API_URL", srv.URL)
		var stdout, stderr bytes.Buffer
		if code := Main("test", args, strings.NewReader(""), &stdout, &stderr); code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, stderr.String())
		}
		want := 1
		if len(args) > 2 {
			want = 0
		}
		if n := strings.Count(stderr.String(), line); n != want {
			t.Errorf("%v: %d wait lines on stderr, want %d: %q", args, n, want, stderr.String())
		}
		if strings.Contains(stdout.String(), line) {
			t.Errorf("%v: the wait line is on stdout: %q", args, stdout.String())
		}
	}
}
