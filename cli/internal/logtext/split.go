package logtext

import (
	"time"
	"unicode/utf8"
)

// Output arrives in chunks cut at any byte, and each chunk becomes a JSON
// string of its own, where half a character turns into replacement
// characters. SplitHold is how long the first half may be kept back for the
// rest: the two normally arrive together, and a byte that is no character at
// all must still be shown.
const SplitHold = time.Second

// Whole is the length of p without a character cut off at its end. Bytes that
// cannot become a valid character are not cut off, so they count as whole.
func Whole(p []byte) int {
	for i := len(p) - 1; i >= 0 && i > len(p)-utf8.UTFMax; i-- {
		if utf8.RuneStart(p[i]) {
			if utf8.FullRune(p[i:]) {
				break
			}
			return i
		}
	}
	return len(p)
}
