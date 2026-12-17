package cli_test

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

// streamText joins the data of one stream's --json events.
func streamText(t *testing.T, stdout, stream string) string {
	t.Helper()
	var b strings.Builder
	for _, l := range jsonLines(t, stdout) {
		if l["type"] == stream {
			b.WriteString(l["data"].(string))
		}
	}
	return b.String()
}

// A character whose bytes arrive in separate events comes out whole, on each
// stream by itself; bytes that are not UTF-8 are replaced one by one, as
// encoding/json does, including an unfinished character at the very end.
func TestJSONOutputKeepsSplitCharactersWhole(t *testing.T) {
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_TEST_BG_DIR"] = t.TempDir()
	e.srv.Configure(func(s *fakee2b.Server) { s.OutputChunk = 1 })
	id := e.srv.AddSandbox("base")
	const script = `printf 'é✓😀'; printf 'ü€' >&2; printf 'a\377b\342(\342\202c\303'`
	const wantOut, wantErr = "é✓😀a�b�(��c�", "ü€"
	check := func(what string, r result) {
		t.Helper()
		if out, errOut := streamText(t, r.stdout, "stdout"), streamText(t, r.stdout, "stderr"); out != wantOut || errOut != wantErr {
			t.Errorf("%s: stdout %q stderr %q, want %q %q", what, out, errOut, wantOut, wantErr)
		}
		lines := jsonLines(t, r.stdout)
		for i, l := range lines {
			if l["type"] == "exit" && i != len(lines)-1 && lines[i+1]["type"] != "summary" {
				t.Errorf("%s: output after the exit event: %q", what, r.stdout)
			}
		}
	}
	check("exec", e.must("exec", id, "--json", "--", script))
	check("run", e.must("run", "--json", "--", script))
	pid := strings.TrimSpace(e.must("exec", id, "-b", "--", script).stdout)
	if _, err := strconv.Atoi(pid); err != nil {
		t.Fatal(err)
	}
	check("output -f", e.must("output", id, pid, "-f", "--json"))
	if r := e.must("exec", id, "--", script); r.stdout != "é✓😀a\xffb\xe2(\xe2\x82c\xc3" || r.stderr != wantErr {
		t.Errorf("text mode must stay byte for byte: %q %q", r.stdout, r.stderr)
	}
}

// A byte that only looks like the start of a character is not kept back
// until the command ends.
func TestJSONOutputDoesNotHoldAnUnfinishedCharacter(t *testing.T) {
	e := newEnv(t)
	id := e.srv.AddSandbox("base")
	cmd, stdout, _ := e.startBG("exec", id, "--json", "--", `printf '\303'; exec sleep 20`)
	line := readLineTimeout(t, stdout, 10*time.Second)
	if l := jsonLines(t, line); len(l) != 1 || l[0]["type"] != "stdout" || l[0]["data"] != "�" {
		t.Errorf("line %q", line)
	}
	_ = cmd.Process.Signal(os.Interrupt)
	waitExit(t, cmd, 10*time.Second)
}
