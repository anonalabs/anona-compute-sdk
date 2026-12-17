package mcpserver

import (
	"context"
	"testing"
	"time"
)

// readServer is a server tracking one process of sandbox "sb", PID 1.
func readServer(running bool, stdout string) (*server, *proc) {
	p := &proc{sandbox: "sb", pid: 1, running: running, changed: make(chan struct{})}
	if !running {
		p.exitedAt = time.Now()
	}
	p.stdout.write([]byte(stdout))
	s := &server{}
	s.procs.m = map[string]*proc{procKey("sb", 1): p}
	return s, p
}

func (s *server) mustRead(t *testing.T, in readProcIn) readProcOut {
	t.Helper()
	in.SandboxID, in.PID = "sb", 1
	_, out, err := s.readProcess(context.Background(), nil, in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// max_bytes never cuts a character in two, but a limit smaller than one
// character still moves on.
func TestReadProcessMaxBytesKeepsCharactersWhole(t *testing.T) {
	s, _ := readServer(false, "é✓x")
	var got string
	var off int64
	for _, want := range []string{"é", "✓x"} {
		out := s.mustRead(t, readProcIn{StdoutOffset: off, MaxBytes: 4})
		if out.Stdout != want {
			t.Fatalf("read %q at %d, want %q", out.Stdout, off, want)
		}
		got, off = got+out.Stdout, out.StdoutOffset
	}
	if got != "é✓x" || off != int64(len(got)) {
		t.Fatalf("%q, offset %d", got, off)
	}
	if out := s.mustRead(t, readProcIn{MaxBytes: 1}); out.StdoutOffset != 1 || !out.MoreOutput {
		t.Fatalf("max_bytes 1: %+v", out)
	}
}

// Half a character at the end of what has arrived waits for the rest, without
// claiming there is more to read.
func TestReadProcessWaitsForTheRestOfACharacter(t *testing.T) {
	s, p := readServer(true, "a\xc3")
	out := s.mustRead(t, readProcIn{})
	if out.Stdout != "a" || out.StdoutOffset != 1 || out.MoreOutput {
		t.Fatalf("%+v", out)
	}
	p.stdout.write([]byte("\xa9"))
	if out = s.mustRead(t, readProcIn{StdoutOffset: 1}); out.Stdout != "é" || out.StdoutOffset != 3 {
		t.Fatalf("%+v", out)
	}
}

// A byte that is never completed comes out soon, also to a waiting call, and
// at once when the process has ended.
func TestReadProcessDoesNotHoldAnUnfinishedCharacter(t *testing.T) {
	s, p := readServer(true, "\xc3")
	start := time.Now()
	if out := s.mustRead(t, readProcIn{WaitSeconds: 60}); out.Stdout != "\xc3" || out.StdoutOffset != 1 {
		t.Fatalf("%+v", out)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Fatalf("held for %s", d)
	}
	p.stdout.write([]byte("\xe2\x82"))
	p.running, p.exitedAt = false, time.Now()
	if out := s.mustRead(t, readProcIn{StdoutOffset: 1}); out.Stdout != "\xe2\x82" || out.MoreOutput {
		t.Fatalf("%+v", out)
	}
}
