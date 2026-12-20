package main

import "sort"

// detectLayout finds the visual blocks of a window screenshot (panels, video
// tiles, toolbars...) by repeatedly cutting it along blank gaps and straight
// edges. It works for any app, including ones that don't describe their
// layout to Windows (games, players, custom-drawn apps).
//
// pix is top-down BGRA, w x h. Returned rects are in pixel coordinates.
func detectLayout(pix []byte, w, h int) []sectionItem {
	if w < 32 || h < 32 || len(pix) < w*h*4 {
		return nil
	}
	// Work on a smaller grayscale copy for speed.
	step := 1
	for (w/step)*(h/step) > 700*450 {
		step++
	}
	g := &grayImg{w: w / step, h: h / step}
	g.p = make([]uint8, g.w*g.h)
	for y := 0; y < g.h; y++ {
		for x := 0; x < g.w; x++ {
			i := ((y*step)*w + x*step) * 4
			b, gg, r := int(pix[i]), int(pix[i+1]), int(pix[i+2])
			g.p[y*g.w+x] = uint8((r*77 + gg*150 + b*29) >> 8)
		}
	}
	var out []sectionItem
	minSize := max(4, 16/step)
	g.panels(0, 0, g.w, g.h, 0, true, minSize*4, &out)
	g.segment(0, 0, g.w, g.h, 0, true, minSize, &out)
	g.segment(0, 0, g.w, g.h, 0, false, minSize, &out)
	for i := range out {
		r := &out[i].R
		r.X, r.Y, r.W, r.H = r.X*step, r.Y*step, r.W*step, r.H*step
	}
	return out
}

type grayImg struct {
	w, h int
	p    []uint8
}

func (g *grayImg) at(x, y int) int { return int(g.p[y*g.w+x]) }

// lineInfo describes one row (or column) across the current region.
// flat: nearly a single color. edgeBefore: differs strongly from the previous line.
func (g *grayImg) lineInfo(horiz bool, pos, a0, a1 int) (flat, edgeBefore bool) {
	n := a1 - a0
	if n <= 0 {
		return true, false
	}
	get := func(i int) int {
		if horiz {
			return g.at(i, pos)
		}
		return g.at(pos, i)
	}
	prev := func(i int) int {
		if horiz {
			return g.at(i, pos-1)
		}
		return g.at(pos-1, i)
	}
	first := get(a0)
	off, diff := 0, 0
	for i := a0; i < a1; i++ {
		v := get(i)
		if d := v - first; d > 10 || d < -10 {
			off++
		}
		if pos > 0 {
			if d := v - prev(i); d > 22 || d < -22 {
				diff++
			}
		}
	}
	flat = off*50 <= n // at most 2% of pixels differ
	edgeBefore = pos > 0 && diff*100 >= n*85
	return
}

type span struct{ a, b int }

// cuts splits [p0, p1) along blank gaps (largest gaps first) and full-length edges.
func (g *grayImg) cuts(horiz bool, p0, p1, a0, a1, minSize int) []span {
	n := p1 - p0
	flat := make([]bool, n)
	edge := make([]bool, n)
	for i := 0; i < n; i++ {
		flat[i], edge[i] = g.lineInfo(horiz, p0+i, a0, a1)
	}
	edge[0] = false

	// Blank runs, not counting ones touching the region border.
	type run struct{ s, e int }
	var gaps []run
	for i := 0; i < n; {
		if !flat[i] {
			i++
			continue
		}
		j := i
		for j < n && flat[j] {
			j++
		}
		if i > 0 && j < n && (j-i)*10 <= n*4 { // long blank areas are panels, not gaps
			gaps = append(gaps, run{i, j})
		}
		i = j
	}
	biggest := 0
	for _, r := range gaps {
		biggest = max(biggest, r.e-r.s)
	}
	cutAt := make([]bool, n) // true = this line is a separator
	for _, r := range gaps {
		if r.e-r.s >= max(1, biggest/2) {
			for k := r.s; k < r.e; k++ {
				cutAt[k] = true
			}
		}
	}

	var parts []span
	start := -1
	flush := func(end int) {
		if start >= 0 && end-start >= minSize {
			parts = append(parts, span{p0 + start, p0 + end})
		}
		start = -1
	}
	for i := 0; i < n; i++ {
		if cutAt[i] {
			flush(i)
			continue
		}
		if edge[i] && start >= 0 && i-start >= minSize {
			flush(i)
		}
		if start < 0 {
			start = i
		}
	}
	flush(n)
	return parts
}

// trim shrinks a region to its non-blank content.
func (g *grayImg) trim(x0, y0, x1, y1 int) (int, int, int, int, bool) {
	for y0 < y1 {
		if f, _ := g.lineInfo(true, y0, x0, x1); !f {
			break
		}
		y0++
	}
	for y1 > y0 {
		if f, _ := g.lineInfo(true, y1-1, x0, x1); !f {
			break
		}
		y1--
	}
	for x0 < x1 {
		if f, _ := g.lineInfo(false, x0, y0, y1); !f {
			break
		}
		x0++
	}
	for x1 > x0 {
		if f, _ := g.lineInfo(false, x1-1, y0, y1); !f {
			break
		}
		x1--
	}
	return x0, y0, x1, y1, x1 > x0 && y1 > y0
}

func (g *grayImg) segment(x0, y0, x1, y1, depth int, horizFirst bool, minSize int, out *[]sectionItem) {
	if depth > 8 || x1-x0 < minSize*2 || y1-y0 < minSize*2 || len(*out) > 4000 {
		return
	}
	for attempt := 0; attempt < 2; attempt++ {
		horiz := horizFirst == (attempt == 0) // horiz = cutting into rows
		var parts []span
		if horiz {
			parts = g.cuts(true, y0, y1, x0, x1, minSize)
		} else {
			parts = g.cuts(false, x0, x1, y0, y1, minSize)
		}
		if len(parts) < 2 {
			continue
		}
		for _, p := range parts {
			bx0, by0, bx1, by1 := x0, p.a, x1, p.b
			if !horiz {
				bx0, by0, bx1, by1 = p.a, y0, p.b, y1
			}
			tx0, ty0, tx1, ty1, ok := g.trim(bx0, by0, bx1, by1)
			if !ok { // a blank panel: keep it as is
				tx0, ty0, tx1, ty1 = bx0, by0, bx1, by1
			}
			if tx1-tx0 < minSize || ty1-ty0 < minSize {
				continue
			}
			*out = append(*out, sectionItem{R: Rect{tx0, ty0, tx1 - tx0, ty1 - ty0}, Label: "Area"})
			if ok {
				g.segment(tx0, ty0, tx1, ty1, depth+1, !horiz, minSize, out)
			}
		}
		return
	}
}

// mergeSections combines detections, preferring named (UI Automation) items
// over visual "Area" items when they cover almost the same rectangle.
func mergeSections(cw, ch int, lists ...[]sectionItem) []sectionItem {
	var all []sectionItem
	for _, l := range lists {
		all = append(all, l...)
	}
	all = clipAndDedupe(all, cw, ch)
	rank := func(s sectionItem) int {
		switch s.Label {
		case "Area":
			return 0
		case "Panel":
			return 1
		case "Panel area":
			return 1
		}
		return 2
	}
	sort.SliceStable(all, func(i, j int) bool { return rank(all[i]) > rank(all[j]) })
	var out []sectionItem
	for _, it := range all {
		dup := false
		for k := range out {
			if nearlySame(out[k].R, it.R) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, it)
		}
		if len(out) >= 6000 {
			break
		}
	}
	return out
}

func nearlySame(a, b Rect) bool {
	tol := max(3, min(min(a.W, a.H), min(b.W, b.H))/25)
	return abs(a.X-b.X) <= tol && abs(a.Y-b.Y) <= tol &&
		abs(a.X+a.W-b.X-b.W) <= tol && abs(a.Y+a.H-b.Y-b.H) <= tol
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// panels finds big areas divided by straight full-length lines, such as the
// borders between an app's side bar, video area and chat, even when there is
// no blank gap between them. Each is offered as a "Panel area".
func (g *grayImg) panels(x0, y0, x1, y1, depth int, horiz bool, minSize int, out *[]sectionItem) {
	if depth > 8 || x1-x0 < minSize*2 && y1-y0 < minSize*2 || len(*out) > 4000 {
		return
	}
	for attempt := 0; attempt < 2; attempt++ {
		h := horiz == (attempt == 0)
		p0, p1, a0, a1 := y0, y1, x0, x1
		if !h {
			p0, p1, a0, a1 = x0, x1, y0, y1
		}
		var cuts []int
		last := p0
		for p := p0 + minSize; p <= p1-minSize; p++ {
			if _, edge := g.lineInfo(h, p, a0, a1); edge && p-last >= minSize {
				cuts = append(cuts, p)
				last = p
			}
		}
		if len(cuts) == 0 {
			continue
		}
		bounds := append(append([]int{p0}, cuts...), p1)
		var parts []Rect
		for i := 0; i+1 < len(bounds); i++ {
			a, b := bounds[i], bounds[i+1]
			if b-a < minSize {
				continue
			}
			if h {
				parts = append(parts, Rect{x0, a, x1 - x0, b - a})
			} else {
				parts = append(parts, Rect{a, y0, b - a, y1 - y0})
			}
		}
		if len(parts) < 2 {
			continue
		}
		for _, r := range parts {
			*out = append(*out, sectionItem{R: r, Label: "Panel area"})
			g.panels(r.X, r.Y, r.X+r.W, r.Y+r.H, depth+1, !h, minSize, out)
		}
		return
	}
}
