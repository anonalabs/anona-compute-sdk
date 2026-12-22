package cli

import (
	"math"
	"strconv"
	"testing"
	"time"
)

func TestParseWait(t *testing.T) {
	good := map[string]time.Duration{
		"10m": 10 * time.Minute, "90s": 90 * time.Second, "0": 0, " 600 ": 600 * time.Second,
		"600": 600 * time.Second, "1.5": 1500 * time.Millisecond, "0s": 0,
	}
	for in, want := range good {
		if got, ok := parseWait(in); !ok || got != want {
			t.Errorf("parseWait(%q) = %s, %v; want %s", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "abc", "-5", "-1m", "10 minutes", "NaN", "Inf", strconv.FormatFloat(math.MaxFloat64, 'g', -1, 64)} {
		if got, ok := parseWait(in); ok {
			t.Errorf("parseWait(%q) = %s, accepted; want refused", in, got)
		}
	}
}
