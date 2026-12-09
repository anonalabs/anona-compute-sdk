package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestPipeRefreshesBeforeExpiry: the relay closes a /v1/tcp pipe shortly
// after its token expires unless a REFRESH extends it, so Pipe must mint a
// new token and send it before the old one runs out.
func TestPipeRefreshesBeforeExpiry(t *testing.T) {
	lead, retry := refreshLead, refreshRetry
	refreshLead, refreshRetry = 200*time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { refreshLead, refreshRetry = lead, retry })

	got := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		if _, _, err := c.Read(ctx); err != nil { // HELLO
			return
		}
		exp := time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano)
		p, _ := json.Marshal(map[string]any{"session": "vs_1", "scope": "control", "expiresAt": exp})
		_ = c.Write(ctx, websocket.MessageBinary, frame(typeWelcome, p))
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				return
			}
			f, err := decode(b)
			if err != nil {
				return
			}
			if f.typ == typeRefresh {
				var m struct {
					Token string `json:"token"`
				}
				_ = json.Unmarshal(f.payload, &m)
				got <- m.Token
				_ = c.Close(websocket.StatusNormalClosure, "")
				return
			}
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), Hello{Token: "t0", Channel: "ssh"}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	conn.Refresh = func(context.Context) (string, time.Time, error) {
		calls++
		if calls == 1 {
			return "", time.Time{}, io.ErrUnexpectedEOF // a failed mint is retried
		}
		return "t1", time.Now().Add(time.Minute), nil
	}
	in, inW := io.Pipe()
	defer inW.Close()
	done := make(chan error, 1)
	go func() { done <- conn.Pipe(ctx, in, &bytes.Buffer{}, false) }()
	select {
	case tok := <-got:
		if tok != "t1" {
			t.Fatalf("REFRESH carried %q, want t1", tok)
		}
	case <-ctx.Done():
		t.Fatal("no REFRESH before the token expired")
	}
	if err := <-done; err != nil {
		t.Fatalf("pipe: %v", err)
	}
}
