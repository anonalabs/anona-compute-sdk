package mcpserver_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The tool counts written in the docs match what `anona-compute mcp` offers:
// with get_ssh_config, which the CLI always sets up, and without the Runners
// tools, which are hidden until launch.
func TestDocumentedToolCounts(t *testing.T) {
	// The public copy of this module has no docs-site.
	if _, err := os.Stat("../../../docs-site"); errors.Is(err, fs.ErrNotExist) {
		t.Skip("no docs-site beside this module")
	}
	srv := mcpserver.New(mcpserver.Config{
		SSH:     func(context.Context, string) (*mcpserver.SSHConfig, error) { return nil, nil },
		Version: "test",
	})
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	all := len(toolNames(t, cs))
	ro, _ := connect(t, true)
	readOnly := len(toolNames(t, ro))

	for file, want := range map[string][]string{
		"docs-site/guides/mcp.mdx": {
			fmt.Sprintf("The server offers %d tools.", all),
			fmt.Sprintf("gets the %d that change nothing", readOnly),
		},
		"docs-site/recipes/agent-computer-mcp.mdx": {
			fmt.Sprintf("is an MCP server with %d tools", all),
			fmt.Sprintf("%d tools that change nothing", readOnly),
		},
		"cli/README.md": {fmt.Sprintf("only these %d read-only tools", readOnly)},
	} {
		b, err := os.ReadFile("../../../" + file)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !strings.Contains(string(b), w) {
				t.Errorf("%s: does not say %q", file, w)
			}
		}
	}
}
