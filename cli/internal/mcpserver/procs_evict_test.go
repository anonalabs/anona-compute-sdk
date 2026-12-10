package mcpserver

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestProcs(c *fakeClock) *procs {
	return &procs{m: map[string]*proc{}, now: c.now}
}

func add(ps *procs, c *fakeClock, sandbox string, pid uint32, exited bool) *proc {
	p := &proc{sandbox: sandbox, pid: pid, started: c.t, running: !exited, changed: make(chan struct{})}
	if exited {
		p.exitedAt = c.t
	}
	ps.mu.Lock()
	ps.m[procKey(sandbox, pid)] = p
	ps.mu.Unlock()
	return p
}

func TestExitedProcessEvictedAfterTTL(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	ps := newTestProcs(c)
	add(ps, c, "sb", 1, true)
	add(ps, c, "sb", 2, false)
	c.t = c.t.Add(procTTL - time.Second)
	if ps.get("sb", 1) == nil {
		t.Fatal("evicted before the TTL")
	}
	c.t = c.t.Add(2 * time.Second)
	if ps.get("sb", 1) != nil {
		t.Fatal("exited process kept past the TTL")
	}
	if ps.get("sb", 2) == nil {
		t.Fatal("running process evicted")
	}
}

func TestReadToEndEvictsAfterGrace(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	ps := newTestProcs(c)
	p := add(ps, c, "sb", 1, true)
	ps.noteRead(p, false)
	c.t = c.t.Add(procDrainGrace + time.Second)
	if ps.get("sb", 1) == nil {
		t.Fatal("evicted although output was not fully read")
	}
	ps.noteRead(p, true)
	c.t = c.t.Add(procDrainGrace - time.Second)
	if ps.get("sb", 1) == nil {
		t.Fatal("evicted inside the grace after the final read")
	}
	c.t = c.t.Add(2 * time.Second)
	if ps.get("sb", 1) != nil {
		t.Fatal("fully read exited process kept past the grace")
	}
}

func TestReadWhileRunningNeverDrains(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	ps := newTestProcs(c)
	p := add(ps, c, "sb", 1, false)
	ps.noteRead(p, true)
	c.t = c.t.Add(procTTL * 3)
	if ps.get("sb", 1) == nil {
		t.Fatal("running process evicted")
	}
}

func TestCapEvictsOldestExitedFirst(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	ps := newTestProcs(c)
	add(ps, c, "sb", 1, false) // running and oldest
	for i := uint32(2); i <= procCap; i++ {
		c.t = c.t.Add(time.Millisecond)
		add(ps, c, "sb", i, true)
	}
	c.t = c.t.Add(time.Millisecond)
	add(ps, c, "sb", procCap+1, false)
	ps.mu.Lock()
	ps.enforceCapLocked()
	n := len(ps.m)
	ps.mu.Unlock()
	if n != procCap {
		t.Fatalf("%d tracked, want %d", n, procCap)
	}
	if ps.get("sb", 2) != nil {
		t.Fatal("oldest exited process survived")
	}
	if ps.get("sb", 1) == nil || ps.get("sb", procCap+1) == nil || ps.get("sb", 3) == nil {
		t.Fatal("running or newer process evicted")
	}
}

func TestCapNeverEvictsRunning(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	ps := newTestProcs(c)
	for i := uint32(1); i <= procCap+5; i++ {
		add(ps, c, "sb", i, false)
	}
	ps.mu.Lock()
	ps.enforceCapLocked()
	n := len(ps.m)
	ps.mu.Unlock()
	if n != procCap+5 {
		t.Fatalf("%d tracked, running processes were evicted", n)
	}
}

func TestForgetIfGone(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	s := &server{procs: *newTestProcs(c)}
	add(&s.procs, c, "gone", 1, false)
	add(&s.procs, c, "other", 1, false)
	s.forgetIfGone("gone", errors.New("boom"))
	if s.procs.get("gone", 1) == nil {
		t.Fatal("dropped on a non-404 error")
	}
	s.forgetIfGone("gone", fmt.Errorf("wrapped: %w", &api.Error{Status: 404}))
	if s.procs.get("gone", 1) != nil {
		t.Fatal("kept after a 404")
	}
	if s.procs.get("other", 1) == nil {
		t.Fatal("another sandbox's process dropped")
	}
}
