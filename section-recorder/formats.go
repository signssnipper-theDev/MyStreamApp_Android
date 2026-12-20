package main

// Recording formats.
const (
	fmtMP4 = iota
	fmtAVI
)

var formatNames = []string{
	"MP4 (H.264) - smaller files",
	"AVI (Motion JPEG) - safest",
}

// Frame rates offered (frames per second).
var fpsChoices = []int{1, 2, 5, 10, 12, 15, 20, 24, 25, 30, 48, 50, 60, 90, 120}

// fpsDefault is the index of 30 fps in fpsChoices.
const fpsDefault = 9
