package main

import "math"

// Rect is a rectangle in window client-area pixels.
type Rect struct{ X, Y, W, H int }

// Mode says how the section follows the window when it's resized.
type Mode int

const (
	ModeTopLeft Mode = iota
	ModeTopRight
	ModeBottomLeft
	ModeBottomRight
	ModeCenter
	ModeScale
)

var modeNames = []string{
	"On resize: keep at top-left",
	"On resize: keep at top-right",
	"On resize: keep at bottom-left",
	"On resize: keep at bottom-right",
	"On resize: keep centered",
	"On resize: scale with window",
}

// computeRect returns where the selected section is now, given the
// window's size when it was selected (base) and its current size.
func computeRect(sel Rect, baseW, baseH, curW, curH int, mode Mode) Rect {
	switch mode {
	case ModeScale:
		sx := float64(curW) / float64(baseW)
		sy := float64(curH) / float64(baseH)
		r := Rect{
			X: int(math.Round(float64(sel.X) * sx)),
			Y: int(math.Round(float64(sel.Y) * sy)),
			W: int(math.Round(float64(sel.W) * sx)),
			H: int(math.Round(float64(sel.H) * sy)),
		}
		if r.W < 1 {
			r.W = 1
		}
		if r.H < 1 {
			r.H = 1
		}
		return r
	case ModeCenter:
		return Rect{
			X: sel.X + int(math.Round(float64(curW-baseW)/2)),
			Y: sel.Y + int(math.Round(float64(curH-baseH)/2)),
			W: sel.W, H: sel.H,
		}
	}
	x, y := sel.X, sel.Y
	if mode == ModeTopRight || mode == ModeBottomRight {
		x = curW - (baseW - sel.X)
	}
	if mode == ModeBottomLeft || mode == ModeBottomRight {
		y = curH - (baseH - sel.Y)
	}
	return Rect{X: x, Y: y, W: sel.W, H: sel.H}
}

// evenSize keeps video dimensions even (many players require it).
func evenSize(n int) int {
	if n < 16 {
		return 16
	}
	return n - n%2
}
