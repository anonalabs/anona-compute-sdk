package cli

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

// The line repeats about once a minute, not on every retry.
func TestCapacityNoticeOncePerMinute(t *testing.T) {
	var buf strings.Builder
	a := &app{stderr: &buf, getenv: func(string) string { return "" }}
	cl := &api.Client{}
	a.waitForCapacity(cl, 10*time.Minute, &sync.Mutex{}, true)
	for _, s := range []int{0, 5, 30, 59, 61, 90, 125} {
		cl.OnCapacityWait("sandbox_capacity_unavailable", 5*time.Second, time.Duration(s)*time.Second)
	}
	if n := strings.Count(buf.String(), "no room on this sandbox's server"); n != 3 {
		t.Errorf("lines = %d, want 3 (at 0s, 61s and 125s):\n%s", n, buf.String())
	}
	if !strings.Contains(buf.String(), "up to 10m0s") || !strings.Contains(buf.String(), "up to 7m55s") {
		t.Errorf("remaining time not shown:\n%s", buf.String())
	}
}
