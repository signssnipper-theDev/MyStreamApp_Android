package main

import "testing"

func TestNV12Padded(t *testing.T) {
	w, h, pw, ph := 6, 4, 16, 16
	src := make([]byte, w*h*4)
	for i := 0; i < w*h; i++ {
		src[i*4], src[i*4+1], src[i*4+2] = 255, 255, 255 // white
	}
	dst := make([]byte, pw*ph*3/2)
	bgraToNV12Padded(src, w, h, dst, pw, ph)
	for y := 0; y < ph; y++ {
		for x := 0; x < pw; x++ {
			if v := dst[y*pw+x]; v < 234 || v > 236 {
				t.Fatalf("luma at %d,%d = %d, want 235 (padding repeats the edge)", x, y, v)
			}
		}
	}
	for i := pw * ph; i < len(dst); i++ {
		if v := dst[i]; v < 127 || v > 129 {
			t.Fatalf("chroma %d = %d, want 128", i, v)
		}
	}
}

func TestMP4Bitrate(t *testing.T) {
	if b := mp4Bitrate(320, 568, 30); b != 4_000_000 {
		t.Errorf("small tile: %d, want the 4 Mbit/s floor", b)
	}
	if b := mp4Bitrate(1920, 1080, 30); b < 18_000_000 || b > 19_000_000 {
		t.Errorf("1080p30: %d", b)
	}
	if b := mp4Bitrate(3840, 2160, 120); b != 60_000_000 {
		t.Errorf("4K120: %d, want the 60 Mbit/s cap", b)
	}
}

func TestPartName(t *testing.T) {
	if s := partName("R", 1, false, ".mp4"); s != "R.mp4" {
		t.Error(s)
	}
	if s := partName("R", 2, false, ".avi"); s != "R_part2.avi" {
		t.Error(s)
	}
	if s := partName("R", 3, true, ".mp4"); s != "R_part03.mp4" {
		t.Error(s)
	}
}
