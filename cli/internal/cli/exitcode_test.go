package cli

import (
	"net/http"
	"testing"

	"github.com/anonalabs/anona-compute-sdk/cli/internal/api"
)

// A plan limit is a quota (exit 5) whatever its HTTP status; a plain 403 is
// still a refused credential (exit 3).
func TestExitCodeForPlanLimits(t *testing.T) {
	for _, c := range []struct {
		err  error
		want int
	}{
		{&api.Error{Status: http.StatusForbidden, ErrorCode: "plan_limit_exceeded"}, ExitQuota},
		{&api.Error{Status: http.StatusTooManyRequests, ErrorCode: "plan_limit_exceeded"}, ExitQuota},
		// A team that is not active: the credential is fine, signing in again does not help.
		{&api.Error{Status: http.StatusForbidden, ErrorCode: "tenant_suspended"}, ExitError},
		{&api.Error{Status: http.StatusForbidden, ErrorCode: "tenant_past_due"}, ExitError},
		{&api.Error{Status: http.StatusTooManyRequests, ErrorCode: "rate_limited"}, ExitQuota},
		{&api.Error{Status: http.StatusForbidden}, ExitAuth},
	} {
		if got := exitCodeFor(c.err); got != c.want {
			t.Errorf("%v: exit %d, want %d", c.err, got, c.want)
		}
	}
}

// The error code decides before the status: quotas, credit and paid-plan
// features are exit 5 at any status, a network ceiling is exit 1, and the
// status rules still apply to everything else.
func TestExitCodeByErrorCode(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
		want   int
	}{
		{http.StatusPaymentRequired, "credit_exhausted", ExitQuota},
		{http.StatusPaymentRequired, "", ExitQuota},
		{http.StatusForbidden, "public_ports_paid_only", ExitQuota},
		{http.StatusBadRequest, "sandbox_quota_exceeded", ExitQuota},
		{http.StatusTooManyRequests, "sandbox_quota_exceeded", ExitQuota},
		{http.StatusForbidden, "network_ceiling", ExitError},
		{http.StatusForbidden, "network_scope_required", ExitAuth},
		{http.StatusUnauthorized, "", ExitAuth},
		{http.StatusNotFound, "", ExitNotFound},
		{http.StatusBadRequest, "invalid_request", ExitError},
		{http.StatusInternalServerError, "sandbox_create_failed", ExitError},
	} {
		err := &api.Error{Status: c.status, ErrorCode: c.code}
		if got := exitCodeFor(err); got != c.want {
			t.Errorf("HTTP %d %q: exit %d, want %d", c.status, c.code, got, c.want)
		}
	}
}
