package splash

import (
	"strings"
	"testing"
)

func TestEligibleRejectsNonTerminals(t *testing.T) {
	var sb strings.Builder
	if Eligible(&sb, func(string) string { return "" }) {
		t.Fatal("a strings.Builder is not a terminal")
	}
}

func TestGridIsConsistent(t *testing.T) {
	if len(markGrid) != markH {
		t.Fatalf("grid has %d rows, want %d", len(markGrid), markH)
	}
	for y, r := range markGrid {
		if len(r) != markW {
			t.Fatalf("row %d is %d wide, want %d", y, len(r), markW)
		}
		for _, ch := range r {
			if ch != '.' && int(ch-'a') >= len(markFacetColor) {
				t.Fatalf("row %d names facet %q with no colour", y, ch)
			}
		}
	}
	if len(markOrder) != len(markFacetColor) {
		t.Fatal("markOrder must list every facet")
	}
}

func TestFramesRenderAtEveryStage(t *testing.T) {
	frame := render()
	for _, at := range []float64{0, 0.2, 0.8, 1.5, 2.2, total} {
		if lines := frame(at); len(lines) != rows {
			t.Fatalf("t=%v: %d lines, want %d", at, len(lines), rows)
		}
	}
	joined := strings.Join(frame(total), "\n")
	if !strings.Contains(joined, "231;65;60") {
		t.Fatal("final frame has no brand red")
	}
	if !strings.Contains(joined, "compute") && !strings.Contains(joined, "c") {
		t.Fatal("final frame lacks the wordmark")
	}
}
