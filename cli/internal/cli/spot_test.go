package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

func TestCapacityViewAndCells(t *testing.T) {
	md := map[string]string{
		api.MetaCapacity:          "spot",
		api.MetaInterruption:      "notice",
		api.MetaInterruptionSince: "2026-12-01T10:00:00Z",
		api.MetaInterruptAt:       "2026-12-01T10:02:00Z",
	}
	v := viewOfListed(&api.ListedSandbox{SandboxID: "s", Metadata: md})
	want := time.Date(2026, 12, 1, 10, 2, 0, 0, time.UTC)
	if v.Capacity != "spot" || v.Interruption != "notice" || v.InterruptAt == nil || !v.InterruptAt.Equal(want) {
		t.Fatalf("view: %+v", v)
	}
	if got := capacityCell(md); got != "spot (notice)" {
		t.Errorf("cell %q", got)
	}
	if got := capacityCell(map[string]string{api.MetaCapacity: "spot"}); got != "spot" {
		t.Errorf("cell %q", got)
	}
	if got := capacityCell(nil); got != "on-demand" {
		t.Errorf("on-demand cell %q", got)
	}
	if v := viewOfDetail(&api.SandboxDetail{SandboxID: "s"}); v.Capacity != "on-demand" || v.Interruption != "" || v.InterruptAt != nil {
		t.Errorf("on-demand view: %+v", v)
	}
	// An unknown level is no warning.
	if in := api.InterruptionOf(map[string]string{api.MetaInterruption: "soon"}); in.Level != "" {
		t.Errorf("unknown level read as %q", in.Level)
	}
	s := describeInterruption(api.InterruptionOf(md))
	if !strings.HasPrefix(s, "notice") || !strings.Contains(s, "stops at") || !strings.Contains(s, "SIGTERM") {
		t.Errorf("describe: %q", s)
	}
}
