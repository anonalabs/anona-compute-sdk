package cli_test

import (
	"bufio"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// DNS rebinding: a browser page on another origin must not reach the server,
// even with the right token; clients that send no Origin still work.
func TestMCPHTTPRejectsForeignOrigin(t *testing.T) {
	e := newEnv(t)
	cmd := exec.Command(binPath, "mcp", "--http", "127.0.0.1:0")
	cmd.Env = e.environ()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	sc := bufio.NewScanner(stderr)
	var endpoint, token string
	for (endpoint == "" || token == "") && sc.Scan() {
		if m := regexp.MustCompile(`on (http://\S+/mcp)`).FindStringSubmatch(sc.Text()); m != nil {
			endpoint = m[1]
		}
		if m := regexp.MustCompile(`Bearer (\S+)`).FindStringSubmatch(sc.Text()); m != nil {
			token = m[1]
		}
	}
	if endpoint == "" || token == "" {
		t.Fatal("no address or token printed")
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	status := func(origin string) int {
		req, _ := http.NewRequest("POST", endpoint, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, o := range []string{"https://evil.example", "http://localhost.evil.example", "null", "http://127.0.0.1.evil.example:8765"} {
		if got := status(o); got != http.StatusForbidden {
			t.Errorf("Origin %q: %d, want 403", o, got)
		}
	}
	for _, o := range []string{"", "http://localhost:3000", "https://127.0.0.1", "http://[::1]:8765"} {
		if got := status(o); got != http.StatusOK {
			t.Errorf("Origin %q: %d, want 200", o, got)
		}
	}
}
