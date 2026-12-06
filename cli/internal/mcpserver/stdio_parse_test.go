package mcpserver_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/mcpserver"
)

// A line that is not JSON gets a -32700 reply with a null id, and the server
// keeps answering requests afterwards.
func TestRunStdioSurvivesMalformedLine(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- mcpserver.RunStdio(ctx, mcp.NewServer(&mcp.Implementation{Name: "t", Version: "0"}, nil), inR, outW)
	}()
	rd := bufio.NewReader(outR)
	read := func() map[string]any {
		line, err := rd.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read reply: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("reply %q: %v", line, err)
		}
		return m
	}

	_, _ = io.WriteString(inW, "this is not json\n")
	m := read()
	e, _ := m["error"].(map[string]any)
	if v, present := m["id"]; !present || v != nil || e == nil || e["code"] != float64(-32700) {
		t.Fatalf("want parse error with null id, got %v", m)
	}

	_, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":7,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`+"\n")
	m = read()
	if m["id"] != float64(7) || m["result"] == nil {
		t.Fatalf("server did not answer initialize after a bad line: %v", m)
	}

	inW.Close()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("server did not stop at end of input")
	}
}
