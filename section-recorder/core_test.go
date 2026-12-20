package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"
)

func TestComputeRect(t *testing.T) {
	cases := []struct {
		sel  Rect
		mode Mode
		want Rect
	}{
		{Rect{10, 20, 100, 50}, ModeTopLeft, Rect{10, 20, 100, 50}},
		{Rect{690, 20, 100, 50}, ModeTopRight, Rect{890, 20, 100, 50}},
		{Rect{10, 540, 100, 50}, ModeBottomLeft, Rect{10, 640, 100, 50}},
		{Rect{10, 540, 100, 50}, ModeBottomRight, Rect{210, 640, 100, 50}},
		{Rect{350, 275, 100, 50}, ModeCenter, Rect{450, 325, 100, 50}},
		{Rect{100, 100, 200, 100}, ModeScale, Rect{125, 117, 250, 117}},
	}
	for _, c := range cases {
		got := computeRect(c.sel, 800, 600, 1000, 700, c.mode)
		if got != c.want {
			t.Errorf("mode %d: got %+v want %+v", c.mode, got, c.want)
		}
	}
}

func TestAVI(t *testing.T) {
	path := os.Getenv("AVI_OUT")
	if path == "" {
		path = t.TempDir() + "/t.avi"
	}
	a, err := newAVIWriter(path, 320, 180, 30)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 90; i++ {
		img := image.NewRGBA(image.Rect(0, 0, 320, 180))
		c := color.RGBA{uint8(i * 2), 80, 200, 255}
		for p := 0; p < len(img.Pix); p += 4 {
			img.Pix[p], img.Pix[p+1], img.Pix[p+2], img.Pix[p+3] = c.R, c.G, c.B, 255
		}
		var buf bytes.Buffer
		jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
		if err := a.WriteFrame(buf.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
}
