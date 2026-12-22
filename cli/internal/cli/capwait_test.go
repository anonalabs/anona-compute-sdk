package cli_test

import (
	"strings"
	"testing"
)

// Bare seconds, as the SDKs and docs-site/sdk/*.mdx say, set --capacity-wait's
// default, which the help shows.
func TestCapacityWaitEnvSeconds(t *testing.T) {
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_CAPACITY_WAIT"] = "90"
	if r := e.must("create", "--help"); !strings.Contains(r.stdout, "(default 1m30s)") {
		t.Errorf("help does not show the 90 s default: %q", r.stdout)
	}
	e.extra["ANONA_COMPUTE_CAPACITY_WAIT"] = "2m"
	if r := e.must("create", "--help"); !strings.Contains(r.stdout, "(default 2m0s)") {
		t.Errorf("help does not show the 2m default: %q", r.stdout)
	}
}

// An unreadable value is ignored with a warning on stderr, not silently, and
// the command still works.
func TestCapacityWaitEnvUnreadableWarns(t *testing.T) {
	e := newEnv(t)
	e.extra["ANONA_COMPUTE_CAPACITY_WAIT"] = "ten minutes"
	r := e.must("create", "--json")
	if !strings.Contains(r.stderr, `ANONA_COMPUTE_CAPACITY_WAIT="ten minutes" is neither a duration`) {
		t.Errorf("no warning for an unreadable value: %q", r.stderr)
	}
	if strings.Count(r.stderr, "is neither a duration") != 1 {
		t.Errorf("warned more than once: %q", r.stderr)
	}
	if r := e.must("create", "--help"); strings.Contains(r.stderr, "neither a duration") || !strings.Contains(r.stdout, "(default 10m0s)") {
		t.Errorf("--help: stderr %q", r.stderr)
	}
	e.extra["ANONA_COMPUTE_CAPACITY_WAIT"] = "600"
	if r := e.must("create", "--json"); strings.Contains(r.stderr, "neither a duration") {
		t.Errorf("warned on a valid value: %q", r.stderr)
	}
}
