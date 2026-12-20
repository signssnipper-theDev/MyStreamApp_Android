package main

import (
	"encoding/base64"
	"fmt"
	"time"
)

// Auto-stop "macro": watch an area of the window and stop recording when a
// condition holds for a while. Comparisons use small grayscale thumbnails.

const thumbW, thumbH = 64, 36

const (
	trigTarget  = iota // the area shows a saved target screen
	trigChanged        // the area looks different from when recording started
	trigFrozen         // the picture in the area stops moving
)

var triggerNames = []string{
	"it shows my saved target screen",
	"the area looks different from the start",
	"the picture freezes",
}

var holdChoices = []int{1, 2, 3, 5, 10, 15, 30, 60} // seconds
var holdNames = []string{"1 sec", "2 sec", "3 sec", "5 sec", "10 sec", "15 sec", "30 sec", "1 min"}

var sensNames = []string{"Low", "Medium", "High"}

var autoSaveChoices = []int{1, 2, 5, 10, 15, 30, 60} // minutes
var autoSaveNames = []string{"1 min", "2 min", "5 min", "10 min", "15 min", "30 min", "60 min"}

// changedFrac is the fraction of thumbnail cells that differ noticeably.
func changedFrac(a, b []uint8) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 1
	}
	n := 0
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d > 24 || d < -24 {
			n++
		}
	}
	return float64(n) / float64(len(a))
}

// stillFrac is like changedFrac but with a tight tolerance, for freeze detection.
func stillDiff(a, b []uint8) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 1
	}
	n := 0
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d > 3 || d < -3 {
			n++
		}
	}
	return float64(n) / float64(len(a))
}

type watcher struct {
	trigger int
	hold    time.Duration
	sens    int // 0 low, 1 medium, 2 high
	target  []uint8

	baseline []uint8
	prev     []uint8
	since    time.Time // when the condition started holding (zero = not holding)
	started  time.Time
	score    float64 // last measurement, for the status line
}

func newWatcher(trigger, holdSec, sens int, target []uint8, now time.Time) *watcher {
	return &watcher{trigger: trigger, hold: time.Duration(holdSec) * time.Second,
		sens: min(max(sens, 0), 2), target: target, started: now}
}

// reset forgets a partly-held condition (used when recording is paused).
func (w *watcher) reset() { w.since = time.Time{}; w.prev = nil }

// condition reports whether the trigger condition is true for this thumbnail.
func (w *watcher) condition(t []uint8, now time.Time) bool {
	switch w.trigger {
	case trigTarget:
		need := []float64{0.95, 0.90, 0.85}[w.sens] // similarity needed
		w.score = 1 - changedFrac(t, w.target)
		return w.score >= need
	case trigChanged:
		if w.baseline == nil {
			if now.Sub(w.started) < time.Second { // let the app settle first
				return false
			}
			w.baseline = append([]uint8(nil), t...)
			return false
		}
		need := []float64{0.60, 0.40, 0.25}[w.sens] // share of the area that changed
		w.score = changedFrac(t, w.baseline)
		return w.score >= need
	case trigFrozen:
		p := w.prev
		w.prev = append(w.prev[:0:0], t...)
		if p == nil {
			return false
		}
		allow := []float64{0.002, 0.01, 0.03}[w.sens] // share allowed to flicker
		w.score = stillDiff(t, p)
		return w.score <= allow
	}
	return false
}

// check feeds a new thumbnail; it returns true once the condition has held
// for the hold time.
func (w *watcher) check(t []uint8, now time.Time) bool {
	if !w.condition(t, now) {
		w.since = time.Time{}
		return false
	}
	if w.since.IsZero() {
		w.since = now
	}
	return now.Sub(w.since) >= w.hold
}

// status describes what the watcher sees, for the status line.
func (w *watcher) status(now time.Time) string {
	switch w.trigger {
	case trigTarget:
		return fmt.Sprintf("target match %d%%", int(w.score*100+0.5))
	case trigChanged:
		if w.baseline == nil {
			return "learning the start picture"
		}
		return fmt.Sprintf("changed %d%%", int(w.score*100+0.5))
	case trigFrozen:
		if w.since.IsZero() {
			return "picture moving"
		}
		return fmt.Sprintf("still for %ds", int(now.Sub(w.since).Seconds()))
	}
	return ""
}

func (w *watcher) reason() string {
	switch w.trigger {
	case trigTarget:
		return "your target screen appeared"
	case trigChanged:
		return "the watched area changed"
	case trigFrozen:
		return "the picture froze"
	}
	return "the condition was met"
}

// grayFromBGRA turns a thumbW x thumbH BGRA buffer into grayscale.
func grayFromBGRA(bgra []byte) []uint8 {
	g := make([]uint8, thumbW*thumbH)
	for i := range g {
		b, gg, r := int(bgra[i*4]), int(bgra[i*4+1]), int(bgra[i*4+2])
		g[i] = uint8((r*77 + gg*150 + b*29) >> 8)
	}
	return g
}

func encodeThumb(t []uint8) string { return base64.StdEncoding.EncodeToString(t) }

func decodeThumb(s string) []uint8 {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != thumbW*thumbH {
		return nil
	}
	return b
}

// partName builds file names: Recording_x.mp4, or Recording_x_part01.mp4 when
// the recording is split into parts.
func partName(base string, part int, split bool, ext string) string {
	if split {
		return fmt.Sprintf("%s_part%02d%s", base, part, ext)
	}
	if part <= 1 {
		return base + ext
	}
	return fmt.Sprintf("%s_part%d%s", base, part, ext)
}
