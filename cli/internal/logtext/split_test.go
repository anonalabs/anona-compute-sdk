package logtext

import "testing"

func TestWhole(t *testing.T) {
	for in, want := range map[string]int{
		"": 0, "a": 1, "é": 2, "😀": 4, "a😀": 5,
		"a\xc3": 1, "\xe2": 0, "é\xe2\x82": 2, "\xf0\x9f\x98": 0,
		// Not the start of any character.
		"\xff": 1, "\x80": 1, "\xe2(": 2, "\xc3\xc3": 1, "\xed\xa0": 2, "\xc0": 1, "\x80\x80\x80\x80": 4,
	} {
		if got := Whole([]byte(in)); got != want {
			t.Errorf("Whole(%q) = %d, want %d", in, got, want)
		}
	}
}
