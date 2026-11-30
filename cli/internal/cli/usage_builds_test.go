package cli_test

import (
	"strings"
	"testing"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/fakee2b"
)

// Template builds are listed apart from sandboxes, by the template they
// built, and never counted as sandboxes.
func TestUsageShowsTemplateBuilds(t *testing.T) {
	e := newEnv(t)
	e.srv.Configure(func(s *fakee2b.Server) { s.UsageSandboxes = 2; s.UsageBuilds = 3 })
	r := e.must("usage")
	for _, want := range []string{"Top sandboxes (2 of 2)", "sbx-0", "sbx-1",
		"Template builds: 3, 0.75 hours, $0.1800 (billed as sandbox time at the builder's size)", "TEMPLATE", "my-image"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("usage output misses %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "build-0000000") {
		t.Errorf("a build is shown by its usage id, not its template:\n%s", r.stdout)
	}
	top, _, _ := strings.Cut(r.stdout, "Template builds:")
	if strings.Contains(top, "my-image") {
		t.Errorf("a build is listed among the sandboxes:\n%s", r.stdout)
	}
}
