package main

import "sort"

// sectionItem is a detected part of the target app, in client coordinates.
type sectionItem struct {
	R     Rect
	Label string
}

// clipAndDedupe clips items to the client area, drops tiny ones, and removes
// duplicates (keeping the deepest label for identical rectangles).
func clipAndDedupe(items []sectionItem, cw, ch int) []sectionItem {
	seen := map[Rect]int{}
	var out []sectionItem
	for _, it := range items {
		x0, y0 := max(it.R.X, 0), max(it.R.Y, 0)
		x1, y1 := min(it.R.X+it.R.W, cw), min(it.R.Y+it.R.H, ch)
		if x1-x0 < 16 || y1-y0 < 16 {
			continue
		}
		r := Rect{x0, y0, x1 - x0, y1 - y0}
		if i, ok := seen[r]; ok {
			if it.Label != "" {
				out[i].Label = it.Label
			}
			continue
		}
		seen[r] = len(out)
		out = append(out, sectionItem{r, it.Label})
	}
	return out
}

// hitsAt returns every section containing (x, y), smallest first.
func hitsAt(items []sectionItem, x, y int) []sectionItem {
	var hits []sectionItem
	for _, it := range items {
		if x >= it.R.X && y >= it.R.Y && x < it.R.X+it.R.W && y < it.R.Y+it.R.H {
			hits = append(hits, it)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		return hits[i].R.W*hits[i].R.H < hits[j].R.W*hits[j].R.H
	})
	return hits
}
