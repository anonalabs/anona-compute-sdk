package cli

import (
	"testing"
	"time"
)

func TestProjectionShown(t *testing.T) {
	for asOf, want := range map[string]bool{
		"2027-01-01T00:30:00Z": false,
		"2027-01-03T23:59:59Z": false,
		"2027-01-04T00:00:00Z": true,
		"2027-01-31T23:59:00Z": true,
		"2027-02-03T12:00:00Z": false,
		"2027-02-04T00:00:00Z": true,
		// The UTC day counts, not the offset's: 3 January in UTC, then 4 January.
		"2027-01-04T05:00:00+05:30": false,
		"2027-01-03T20:00:00-05:00": true,
	} {
		at, err := time.Parse(time.RFC3339, asOf)
		if err != nil {
			t.Fatal(err)
		}
		if got := projectionShown(at); got != want {
			t.Errorf("projectionShown(%s) = %v, want %v", asOf, got, want)
		}
	}
}
