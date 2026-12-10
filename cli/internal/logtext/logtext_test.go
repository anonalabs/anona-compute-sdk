package logtext

import "testing"

func TestEscape(t *testing.T) {
	for in, want := range map[string]string{
		"plain\ttab":       "plain\ttab",
		"a\rb\nc":          `a\rb\nc`,
		"\x1b[31m\x7f\x00": `\x1b[31m\x7f\x00`,
		"\u0085\u009f":     `\u0085\u009f`,
		"x\u202ey\u2066":   "x\\u202ey\\u2066",
		"bad\xffbyte":      `bad\xffbyte`,
		"héllo 日本":         "héllo 日本",
	} {
		if got := Escape(in); got != want {
			t.Errorf("Escape(%q) = %q, want %q", in, got, want)
		}
	}
}
