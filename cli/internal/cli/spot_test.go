package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

func TestCreateSpotFlag(t *testing.T) {
	o := &createOpts{spot: true, timeout: "300s"}
	req, err := o.request("base")
	if err != nil || req.Capacity != "spot" {
		t.Fatalf("--spot: %q %v, want spot", req.Capacity, err)
	}
	o = &createOpts{timeout: "300s"}
	if req, err := o.request("base"); err != nil || req.Capacity != "" {
		t.Fatalf("no --spot sent %q %v, want nothing", req.Capacity, err)
	}
	// --idle-pause off sends no autoPause, so it is allowed.
	o = &createOpts{spot: true, timeout: "300s", idlePause: "off"}
	if req, err := o.request("base"); err != nil || req.Capacity != "spot" || req.AutoPause != nil {
		t.Fatalf("--spot --idle-pause off: %+v %v", req, err)
	}
	for name, o := range map[string]*createOpts{
		"auto-pause":    {spot: true, timeout: "300s", autoPause: true},
		"idle-pause":    {spot: true, timeout: "300s", idlePause: "15m"},
		"from-snapshot": {spot: true, timeout: "300s", fromSnapshot: "snap"},
		"metadata":      {spot: true, timeout: "300s", metadata: []string{"anona.capacity=spot"}},
	} {
		if _, err := o.request("base"); err == nil || !strings.Contains(err.Error(), "--spot") {
			t.Errorf("--spot with %s: %v, want a usage error naming --spot", name, err)
		}
	}
}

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
	if got := capacityCell(nil); got != "-" {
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
