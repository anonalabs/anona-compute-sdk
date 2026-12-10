// Package logtext makes sandbox log text safe to show a reader, human or model.
package logtext

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Escape makes a log message safe to print as one terminal line. A
// sandbox writes its own log, so a message can hold \r (overwriting the
// [sandbox] mark), \n (starting a line that looks like a platform entry),
// ANSI escapes, C1 controls or bidi overrides. Each of those, and any byte
// that is not UTF-8, is written as a Go-style escape. Tab is kept.
func Escape(s string) string {
	clean := true
	for _, r := range s {
		if needsEscape(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x80 && needsEscape(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		case needsEscape(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

func needsEscape(r rune) bool {
	switch {
	case r == '\t':
		return false
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true
	case r == utf8.RuneError:
		return true
	case r == 0x061c, r == 0x200e, r == 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		// Bidi marks, embeddings, overrides and isolates.
		return true
	}
	return false
}
