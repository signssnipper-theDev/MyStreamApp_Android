package main

// bgraToNV12 converts top-down BGRA pixels (w, h even) to NV12 using
// BT.709 limited-range coefficients. dst must be w*h*3/2 bytes.
func bgraToNV12(src []byte, w, h int, dst []byte) {
	bgraToNV12Padded(src, w, h, dst, w, h)
}

// bgraToNV12Padded converts a w x h BGRA picture into a larger pw x ph NV12
// frame (pw >= w, ph >= h, all even). The extra columns and rows repeat the
// picture's last column and row, so the padding doesn't show as a hard edge
// (some encoders want frames in multiples of 16 pixels).
// dst must be pw*ph*3/2 bytes.
func bgraToNV12Padded(src []byte, w, h int, dst []byte, pw, ph int) {
	yPlane := dst[:pw*ph]
	uv := dst[pw*ph:]
	for y := 0; y < ph; y += 2 {
		sy0, sy1 := min(y, h-1), min(y+1, h-1)
		r0 := src[sy0*w*4:]
		r1 := src[sy1*w*4:]
		y0 := yPlane[y*pw:]
		y1 := yPlane[(y+1)*pw:]
		uvRow := uv[(y/2)*pw:]
		for x := 0; x < pw; x += 2 {
			var sr, sg, sb int
			for k := 0; k < 4; k++ {
				var p []byte
				var out []byte
				xx := x + k&1
				sx := min(xx, w-1)
				if k < 2 {
					p, out = r0[sx*4:], y0
				} else {
					p, out = r1[sx*4:], y1
				}
				b, g, r := int(p[0]), int(p[1]), int(p[2])
				out[xx] = uint8(((47*r + 157*g + 16*b + 128) >> 8) + 16)
				sr += r
				sg += g
				sb += b
			}
			r, g, b := sr/4, sg/4, sb/4
			uvRow[x] = clamp8(((-26*r - 87*g + 112*b + 128) >> 8) + 128)
			uvRow[x+1] = clamp8(((112*r - 102*g - 10*b + 128) >> 8) + 128)
		}
	}
}

func clamp8(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// pad16 rounds a frame size up to a multiple of 16.
func pad16(n int) int { return (n + 15) &^ 15 }

// mp4Bitrate picks the target bitrate. Recordings are often live camera
// video with lots of movement (not just still screens), so this allows about
// 0.3 bits per pixel per frame, at least 4 Mbit/s and at most 60 Mbit/s.
// (Up to 1.6.0 it was 0.15 and 2 Mbit/s, which turned blocky when people moved.)
func mp4Bitrate(w, h, fps int) uint32 {
	b := float64(w*h*fps) * 0.3
	if b < 4_000_000 {
		b = 4_000_000
	}
	if b > 60_000_000 {
		b = 60_000_000
	}
	return uint32(b)
}
