package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/envd"
	"github.com/anonalabs/anona-compute-sdk/cli/internal/logtext"
)

// maxBuffered is how much output of each stream of a background process the
// server keeps; older bytes are dropped (and reported as dropped).
const maxBuffered = 4 << 20

// outBuf is a byte log that keeps only its newest bytes: a ring buffer of
// at most limit bytes (maxBuffered when zero), addressed by absolute stream
// offset. Offsets count every byte ever written, so a reader's cursor stays
// valid as old bytes are dropped.
//
// A write costs O(len(p)). The previous version appended and then copied
// the whole kept window into a new slice on every write once it was full,
// which is 4 MiB of allocation and copying per write: a chatty process kept
// a core busy just buffering its output.
type outBuf struct {
	limit int   // capacity; 0 means maxBuffered
	base  int64 // stream offset of the oldest byte kept
	head  int   // index in data of the oldest byte kept
	n     int   // bytes kept
	// data grows by append until it reaches the capacity, and from then on
	// is a ring of exactly that size. While it grows, head is 0 and
	// len(data) == n.
	data []byte
	// wrote is when the newest byte was written.
	wrote time.Time
}

func (b *outBuf) capacity() int {
	if b.limit > 0 {
		return b.limit
	}
	return maxBuffered
}

func (b *outBuf) write(p []byte) {
	if len(p) > 0 {
		b.wrote = time.Now()
	}
	size := b.capacity()
	if len(p) >= size {
		// Only the last size bytes of p survive; everything before goes.
		if len(b.data) != size {
			b.data = make([]byte, size)
		}
		copy(b.data, p[len(p)-size:])
		b.base += int64(b.n + len(p) - size)
		b.head, b.n = 0, size
		return
	}
	if len(b.data) < size {
		if b.n+len(p) <= size {
			b.data = append(b.data, p...)
			b.n += len(p)
			return
		}
		// The window is about to fill: become a ring of exactly size bytes.
		ring := make([]byte, size)
		copy(ring, b.data[:b.n])
		b.data = ring
	}
	tail := (b.head + b.n) % size
	k := copy(b.data[tail:], p)
	copy(b.data, p[k:])
	b.n += len(p)
	if over := b.n - size; over > 0 {
		b.head = (b.head + over) % size
		b.n = size
		b.base += int64(over)
	}
}

func (b *outBuf) end() int64 { return b.base + int64(b.n) }

// from returns up to max bytes from offset off, the offset after them, and
// how many bytes before off had been dropped already.
func (b *outBuf) from(off int64, max int) (chunk []byte, next int64, dropped int64) {
	if off < b.base {
		dropped = b.base - off
		off = b.base
	}
	if off > b.end() {
		off = b.end()
	}
	start := int(off - b.base)
	stop := b.n
	if stop-start > max {
		stop = start + max
	}
	chunk = make([]byte, stop-start)
	if len(chunk) > 0 {
		i := (b.head + start) % len(b.data)
		k := copy(chunk, b.data[i:])
		copy(chunk[k:], b.data)
	}
	return chunk, b.base + int64(stop), dropped
}

// text is from without a character cut in two at the end of the chunk, which
// would reach the caller as replacement characters; next points at its start.
// When the rest of it has not been written yet, wait is how much longer to
// expect it, if open says that the stream may still grow.
func (b *outBuf) text(off int64, max int, open bool) (chunk []byte, next, dropped int64, wait time.Duration) {
	chunk, next, dropped = b.from(off, max)
	n := logtext.Whole(chunk)
	cut := int64(len(chunk) - n)
	switch {
	case cut == 0:
	case next < b.end():
		if n > 0 { // else max is smaller than one character: move on regardless
			return chunk[:n], next - cut, dropped, 0
		}
	case open:
		if wait = logtext.SplitHold - time.Since(b.wrote); wait > 0 {
			return chunk[:n], next - cut, dropped, wait
		}
	}
	return chunk, next, dropped, 0
}

// proc is a background process started through this server.
type proc struct {
	sandbox string
	pid     uint32
	command string
	started time.Time
	client  *envd.Client

	mu       sync.Mutex
	stdout   outBuf
	stderr   outBuf
	running  bool
	exitCode *int
	status   string
	err      string
	// exitedAt is when the process stopped (zero while running); drainedAt
	// is when a read last took the output to its end after that.
	exitedAt  time.Time
	drainedAt time.Time
	changed   chan struct{} // closed and replaced on every update
}

func (p *proc) notify() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// procs tracks background processes by sandbox and PID.
//
// Records are bounded: an exited process is dropped procTTL after it exited,
// or procDrainGrace after a read took its output to the end, whichever is
// first. At most procCap are kept; past that the longest-exited go first.
// A running process is never evicted, so the cap can be exceeded while more
// than procCap are running at once. A sandbox's records are dropped when it
// is killed or paused through this server or the API reports it gone.
type procs struct {
	mu  sync.Mutex
	m   map[string]*proc
	now func() time.Time // time.Now when nil; replaced in tests
}

const (
	procTTL        = 10 * time.Minute
	procDrainGrace = time.Minute
	procCap        = 256
)

func (ps *procs) clock() time.Time {
	if ps.now != nil {
		return ps.now()
	}
	return time.Now()
}

// exitTimes returns when p exited and was last read to the end; done is
// false for a running process.
func (p *proc) exitTimes() (exited, drained time.Time, done bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitedAt, p.drainedAt, !p.running
}

// sweepLocked drops exited processes past their retention. ps.mu is held.
func (ps *procs) sweepLocked() {
	now := ps.clock()
	for k, p := range ps.m {
		exited, drained, done := p.exitTimes()
		if !done {
			continue
		}
		if now.Sub(exited) >= procTTL || (!drained.IsZero() && now.Sub(drained) >= procDrainGrace) {
			delete(ps.m, k)
		}
	}
}

// enforceCapLocked evicts the longest-exited processes until at most procCap
// remain, or only running ones are left. ps.mu is held.
func (ps *procs) enforceCapLocked() {
	for len(ps.m) > procCap {
		var oldestKey string
		var oldest time.Time
		for k, p := range ps.m {
			exited, _, done := p.exitTimes()
			if done && (oldestKey == "" || exited.Before(oldest)) {
				oldestKey, oldest = k, exited
			}
		}
		if oldestKey == "" {
			return
		}
		delete(ps.m, oldestKey)
	}
}

// noteRead records whether a read of p reached the end of its output.
func (ps *procs) noteRead(p *proc, atEnd bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if atEnd && !p.running {
		p.drainedAt = ps.clock()
	} else {
		p.drainedAt = time.Time{}
	}
}

func procKey(sandbox string, pid uint32) string { return fmt.Sprintf("%s/%d", sandbox, pid) }

func (ps *procs) get(sandbox string, pid uint32) *proc {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.sweepLocked()
	return ps.m[procKey(sandbox, pid)]
}

func (ps *procs) forget(sandbox string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for k, p := range ps.m {
		if p.sandbox == sandbox {
			delete(ps.m, k)
		}
	}
}

func (ps *procs) list(sandbox string) []*proc {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.sweepLocked()
	var out []*proc
	for _, p := range ps.m {
		if sandbox == "" || p.sandbox == sandbox {
			out = append(out, p)
		}
	}
	return out
}

// start launches command and keeps reading its output in the background
// until it exits. It returns once envd reports the PID.
func (ps *procs) start(ctx context.Context, ec *envd.Client, sandbox string, req envd.StartRequest, command string) (*proc, error) {
	// The stream outlives the tool call: it must not use the call's context.
	sctx, cancel := context.WithCancel(context.Background())
	stream, err := ec.Start(sctx, req, 0)
	if err != nil {
		cancel()
		return nil, err
	}
	first := make(chan error, 1)
	p := &proc{sandbox: sandbox, command: command, started: ps.clock(), client: ec, running: true, changed: make(chan struct{})}
	go func() {
		defer cancel()
		defer stream.Close()
		gotPID := false
		for {
			ev, err := stream.Next()
			if err != nil {
				p.mu.Lock()
				if p.running {
					p.running = false
					p.exitedAt = ps.clock()
					if !errors.Is(err, io.EOF) {
						p.err = err.Error()
					}
				}
				p.notify()
				p.mu.Unlock()
				if !gotPID {
					first <- err
				}
				return
			}
			switch {
			case ev.Start != nil:
				p.pid = ev.Start.PID
				ps.mu.Lock()
				ps.m[procKey(sandbox, p.pid)] = p
				ps.sweepLocked()
				ps.enforceCapLocked()
				ps.mu.Unlock()
				gotPID = true
				first <- nil
			case ev.Data != nil:
				p.mu.Lock()
				p.stdout.write(ev.Data.Stdout)
				p.stdout.write(ev.Data.Pty)
				p.stderr.write(ev.Data.Stderr)
				p.notify()
				p.mu.Unlock()
			case ev.End != nil:
				p.mu.Lock()
				p.running = false
				p.exitedAt = ps.clock()
				code := int(ev.End.ExitCode)
				p.exitCode = &code
				p.status = ev.End.Status
				if ev.End.Error != nil {
					p.err = *ev.End.Error
				}
				p.notify()
				p.mu.Unlock()
			}
		}
	}()
	select {
	case err := <-first:
		if err != nil {
			return nil, fmt.Errorf("start process: %w", err)
		}
		return p, nil
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	}
}
