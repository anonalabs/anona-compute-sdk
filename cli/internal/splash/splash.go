// Package splash draws the Anona mark folding open in the terminal.
//
// It is shown once, after a first sign-in, on a real colour terminal. It
// redraws in place below the cursor (no screen clear, no alternate screen), so
// it leaves the scrollback intact and the final frame stays on screen. Play
// is meant to be called only after Eligible says yes.
package splash

import (
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
)

type rgb [3]int

var (
	crease  = rgb{74, 80, 89}
	white   = rgb{255, 255, 255}
	ink     = rgb{230, 232, 235}
	red     = rgb{231, 65, 60}
	redSoft = rgb{255, 122, 114}
	paper   = []rgb{{46, 196, 182}, {58, 134, 255}, {131, 56, 236}, {255, 0, 110}, {251, 86, 7},
		{6, 214, 160}, {76, 201, 240}, {247, 37, 133}}
)

const (
	rows    = markH / 2 // terminal rows the mark takes
	gap     = 4
	minCols = markW + gap + 16
	minRows = rows + 4

	foldDur   = 0.55
	foldStart = 0.35
	foldSpan  = 1.0
	paperHold = 0.7
	wordStart = foldStart + foldSpan + foldDur - 0.2
	wordDur   = 0.6
	total     = wordStart + wordDur + 0.6
	fps       = 25
)

// Eligible reports whether out is a terminal that can show the animation:
// a TTY, 24-bit colour, big enough, with NO_COLOR, CI and
// ANONA_COMPUTE_NO_SPLASH unset.
func Eligible(out io.Writer, getenv func(string) string) bool {
	f, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return false
	}
	if getenv("NO_COLOR") != "" || getenv("ANONA_COMPUTE_NO_SPLASH") != "" || getenv("CI") != "" {
		return false
	}
	if t := getenv("TERM"); t == "" || t == "dumb" {
		return false
	}
	if ct := getenv("COLORTERM"); ct != "truecolor" && ct != "24bit" {
		return false
	}
	cols, rws, err := term.GetSize(int(f.Fd()))
	return err == nil && cols >= minCols && rws >= minRows
}

// Play runs the animation on out. Call Eligible first.
func Play(out io.Writer) {
	frame := render()
	fmt.Fprint(out, "\x1b[?25l\n")
	defer fmt.Fprint(out, "\x1b[?25h\x1b[0m")
	t0 := time.Now()
	first := true
	for {
		t := time.Since(t0).Seconds()
		last := t >= total
		if last {
			t = total
		}
		if !first {
			fmt.Fprintf(out, "\x1b[%dA", rows)
		}
		first = false
		for _, line := range frame(t) {
			fmt.Fprint(out, "\r\x1b[2K", line, "\x1b[0m\n")
		}
		if last {
			return
		}
		time.Sleep(time.Second / fps)
	}
}

func mix(a, b rgb, k float64) rgb {
	k = math.Max(0, math.Min(1, k))
	var o rgb
	for i := range o {
		o[i] = int(math.Round(float64(a[i]) + float64(b[i]-a[i])*k))
	}
	return o
}

func easeOut(p float64) float64 {
	p = math.Max(0, math.Min(1, p))
	return 1 - math.Pow(1-p, 3)
}

func hex(s string) rgb {
	var c rgb
	for i := range c {
		v, _ := strconv.ParseUint(s[1+2*i:3+2*i], 16, 8)
		c[i] = int(v)
	}
	return c
}

type facet struct {
	color, paper rgb
	start        float64
	min, max     float64 // extent along the unfold direction
	dx, dy       float64
	fx, fy       float64
}

func fg(c rgb) string  { return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", c[0], c[1], c[2]) }
func bgc(c rgb) string { return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", c[0], c[1], c[2]) }

// render precomputes the facets and returns a function drawing the frame at t.
func render() func(t float64) []string {
	n := len(markFacetColor)
	var cx, cy, cnt float64
	sx, sy, c := make([]float64, n), make([]float64, n), make([]float64, n)
	for y, row := range markGrid {
		for x, ch := range row {
			if ch == '.' {
				continue
			}
			i := int(ch - 'a')
			sx[i] += float64(x)
			sy[i] += float64(y)
			c[i]++
			cx += float64(x)
			cy += float64(y)
			cnt++
		}
	}
	cx, cy = cx/cnt, cy/cnt
	facets := make([]facet, n)
	for rank, i := range markOrder {
		f := facet{color: hex(markFacetColor[i]), paper: paper[rank%len(paper)],
			start: foldStart + foldSpan*float64(rank)/float64(n-1)}
		f.fx, f.fy = sx[i]/c[i], sy[i]/c[i]
		dx, dy := f.fx-cx, f.fy-cy
		if norm := math.Hypot(dx, dy); norm > 1 {
			dx, dy = dx/norm, dy/norm
		} else {
			dx, dy = 0, 1
		}
		f.dx, f.dy = dx, dy
		f.min, f.max = math.Inf(1), math.Inf(-1)
		facets[i] = f
	}
	for y, row := range markGrid {
		for x, ch := range row {
			if ch == '.' {
				continue
			}
			f := &facets[int(ch-'a')]
			p := (float64(x)-f.fx)*f.dx + (float64(y)-f.fy)*f.dy
			f.min, f.max = math.Min(f.min, p), math.Max(f.max, p)
		}
	}
	type pt struct{ x, y int }
	var creases []pt
	at := func(x, y int) byte {
		if y < 0 || y >= markH || x < 0 || x >= markW {
			return '.'
		}
		return markGrid[y][x]
	}
	maxd := 1.0
	for y := range markGrid {
		for x := 0; x < markW; x++ {
			ch := at(x, y)
			if ch == '.' {
				continue
			}
			maxd = math.Max(maxd, math.Hypot(float64(x)-cx, float64(y)-cy))
			if at(x+1, y) != ch || at(x-1, y) != ch || at(x, y+1) != ch || at(x, y-1) != ch {
				creases = append(creases, pt{x, y})
			}
		}
	}
	sheenStart := foldStart + foldSpan + foldDur
	word := []struct {
		text string
		col  rgb
	}{{"anona", ink}, {"compute", red}}

	pixels := func(t float64) [][]*rgb {
		px := make([][]*rgb, markH)
		for y := range px {
			px[y] = make([]*rgb, markW)
		}
		reach := t / 0.5
		for _, p := range creases {
			if t > 0 && math.Hypot(float64(p.x)-cx, float64(p.y)-cy)/maxd <= reach {
				c := crease
				px[p.y][p.x] = &c
			}
		}
		for y, row := range markGrid {
			for x := 0; x < markW; x++ {
				if row[x] == '.' {
					continue
				}
				f := facets[int(row[x]-'a')]
				p := (t - f.start) / foldDur
				if p <= 0 {
					continue
				}
				span := f.max - f.min
				if span == 0 {
					span = 1
				}
				s := (((float64(x)-f.fx)*f.dx + (float64(y)-f.fy)*f.dy) - f.min) / span
				if s > easeOut(p)+1e-9 {
					continue
				}
				base := f.color
				switch {
				case p >= 1:
				case p < paperHold:
					base = f.paper
				default:
					base = mix(f.paper, f.color, (p-paperHold)/(1-paperHold))
				}
				if p < 1 && s > easeOut(p)-0.15 {
					base = mix(base, white, 0.35)
				}
				if d := t - sheenStart; d > 0 && d < 0.5 {
					u := (float64(x)/markW + float64(y)/markH) / 2
					if math.Abs(u-(-0.2+1.4*d/0.5)) < 0.07 {
						base = mix(base, white, 0.3)
					}
				}
				px[y][x] = &base
			}
		}
		return px
	}

	return func(t float64) []string {
		px := pixels(t)
		lines := make([]string, rows)
		wt := (t - wordStart) / wordDur
		for r := 0; r < rows; r++ {
			var b strings.Builder
			var state string
			set := func(s string) {
				if s != state {
					b.WriteString("\x1b[0m" + s)
					state = s
				}
			}
			for x := 0; x < markW; x++ {
				a, c := px[2*r][x], px[2*r+1][x]
				switch {
				case a == nil && c == nil:
					set("")
					b.WriteByte(' ')
				case c == nil:
					set(fg(*a))
					b.WriteString("▀")
				case a == nil:
					set(fg(*c))
					b.WriteString("▄")
				default:
					set(fg(*a) + bgc(*c))
					b.WriteString("▀")
				}
			}
			b.WriteString("\x1b[0m")
			if wi := r - (rows/2 - 1); wi >= 0 && wi < 2 && wt > 0 {
				w := word[wi]
				shown := int(math.Ceil(easeOut(wt) * float64(len(w.text))))
				b.WriteString(strings.Repeat(" ", gap))
				for i := 0; i < shown; i++ {
					col := w.col
					if wt < 1 && i == shown-1 {
						col = redSoft
					}
					b.WriteString("\x1b[1m" + fg(col) + w.text[i:i+1])
				}
			}
			lines[r] = b.String()
		}
		return lines
	}
}
