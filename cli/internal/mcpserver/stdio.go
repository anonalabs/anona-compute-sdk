package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// parseError is the JSON-RPC reply to a line that is not JSON.
const parseError = `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"Parse error"}}` + "\n"

// lockedWriter serialises whole writes, so a parse error never lands in the
// middle of a message the server is writing.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// RunStdio serves MCP over newline-delimited JSON on in and out. Unlike the
// SDK's stdio transport, which ends the session on the first line that is not
// valid JSON, a bad line is answered with a JSON-RPC parse error (-32700, id
// null) and the server keeps reading.
func RunStdio(ctx context.Context, srv *mcp.Server, in io.Reader, out io.Writer) error {
	lw := &lockedWriter{w: out}
	pr, pw := io.Pipe()
	go func() {
		br := bufio.NewReaderSize(in, 64*1024)
		for {
			line, err := br.ReadBytes('\n')
			if t := bytes.TrimSpace(line); len(t) > 0 {
				if json.Valid(t) {
					if _, werr := pw.Write(append(t, '\n')); werr != nil {
						return
					}
				} else if _, werr := lw.Write([]byte(parseError)); werr != nil {
					_ = pw.CloseWithError(werr)
					return
				}
			}
			if err != nil {
				_ = pw.Close()
				return
			}
		}
	}()
	return srv.Run(ctx, &mcp.IOTransport{Reader: pr, Writer: nopCloser{lw}})
}
