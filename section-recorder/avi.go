package main

import (
	"bufio"
	"encoding/binary"
	"os"
)

// Split recordings into a new file before AVI's 2 GB limit.
const maxAVIBytes = 1800 << 20

var le = binary.LittleEndian

// aviWriter writes a Motion-JPEG AVI file, optionally with a 16-bit PCM
// stereo sound track.
type aviWriter struct {
	f        *os.File
	bw       *bufio.Writer
	w, h     int
	fps      int
	rate     int // audio sample rate, 0 = no sound
	pos      int64
	idx      []byte
	frames   uint32
	maxChunk uint32
	maxAud   uint32
	audBytes int64

	moviAt int64 // offset of the "movi" fourcc
	// offsets to patch on close
	riffSize, aviFrames, aviMaxBPS, aviSugBuf  int64
	vidLen, vidSugBuf, audLen, audSugBuf, movi int64
}

func newAVIWriter(path string, w, h, fps int) (*aviWriter, error) {
	return newAVIWriterAudio(path, w, h, fps, 0)
}

func newAVIWriterAudio(path string, w, h, fps, rate int) (*aviWriter, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	a := &aviWriter{f: f, bw: bufio.NewWriterSize(f, 1<<20), w: w, h: h, fps: fps, rate: rate}

	var b []byte
	u32 := func(v uint32) { b = le.AppendUint32(b, v) }
	u16 := func(v uint16) { b = le.AppendUint16(b, v) }
	cc := func(s string) { b = append(b, s...) }
	at := func() int64 { return int64(len(b)) }
	sizeAt := func(off int) { le.PutUint32(b[off:], uint32(len(b)-off-4)) }

	streams := uint32(1)
	if rate > 0 {
		streams = 2
	}

	cc("RIFF")
	a.riffSize = at()
	u32(0)
	cc("AVI ")

	cc("LIST")
	hdrlSize := len(b)
	u32(0)
	cc("hdrl")

	cc("avih")
	u32(56)
	u32(uint32(1000000 / fps)) // microseconds per frame
	a.aviMaxBPS = at()
	u32(0)    // max bytes per second
	u32(0)    // padding granularity
	u32(0x10) // AVIF_HASINDEX
	a.aviFrames = at()
	u32(0) // total frames
	u32(0) // initial frames
	u32(streams)
	a.aviSugBuf = at()
	u32(0) // suggested buffer size
	u32(uint32(w))
	u32(uint32(h))
	u32(0)
	u32(0)
	u32(0)
	u32(0)

	// Video stream
	cc("LIST")
	vl := len(b)
	u32(0)
	cc("strl")
	cc("strh")
	u32(56)
	cc("vids")
	cc("MJPG")
	u32(0)           // flags
	u16(0)           // priority
	u16(0)           // language
	u32(0)           // initial frames
	u32(1)           // scale
	u32(uint32(fps)) // rate
	u32(0)           // start
	a.vidLen = at()
	u32(0) // length (frames)
	a.vidSugBuf = at()
	u32(0)          // suggested buffer
	u32(0xFFFFFFFF) // quality
	u32(0)          // sample size
	u16(0)
	u16(0)
	u16(uint16(w))
	u16(uint16(h))
	cc("strf")
	u32(40)
	u32(40)
	u32(uint32(w))
	u32(uint32(h))
	u16(1)
	u16(24)
	cc("MJPG")
	u32(uint32(w * h * 3))
	u32(0)
	u32(0)
	u32(0)
	u32(0)
	sizeAt(vl)

	// Sound stream: PCM, 16-bit stereo
	if rate > 0 {
		block := uint32(4)
		cc("LIST")
		al := len(b)
		u32(0)
		cc("strl")
		cc("strh")
		u32(56)
		cc("auds")
		u32(1) // handler (PCM)
		u32(0)
		u16(0)
		u16(0)
		u32(0)
		u32(block)                // scale = block align
		u32(uint32(rate) * block) // rate = bytes per second
		u32(0)
		a.audLen = at()
		u32(0) // length (sample frames)
		a.audSugBuf = at()
		u32(0)
		u32(0xFFFFFFFF)
		u32(block) // sample size
		u16(0)
		u16(0)
		u16(0)
		u16(0)
		cc("strf")
		u32(18)
		u16(1) // WAVE_FORMAT_PCM
		u16(2) // channels
		u32(uint32(rate))
		u32(uint32(rate) * block)
		u16(uint16(block))
		u16(16) // bits
		u16(0)  // cbSize
		sizeAt(al)
	}
	sizeAt(hdrlSize)

	cc("LIST")
	a.movi = at()
	u32(0)
	a.moviAt = at()
	cc("movi")

	if _, err := a.bw.Write(b); err != nil {
		f.Close()
		return nil, err
	}
	a.pos = int64(len(b))
	return a, nil
}

func (a *aviWriter) Size() int64 { return a.pos }

func (a *aviWriter) chunk(id string, data []byte) error {
	n := uint32(len(data))
	var ch [8]byte
	copy(ch[:], id)
	le.PutUint32(ch[4:], n)
	if _, err := a.bw.Write(ch[:]); err != nil {
		return err
	}
	if _, err := a.bw.Write(data); err != nil {
		return err
	}
	pad := int64(n & 1)
	if pad == 1 {
		if err := a.bw.WriteByte(0); err != nil {
			return err
		}
	}
	var e [16]byte
	copy(e[:], id)
	le.PutUint32(e[4:], 0x10) // AVIIF_KEYFRAME
	le.PutUint32(e[8:], uint32(a.pos-a.moviAt))
	le.PutUint32(e[12:], n)
	a.idx = append(a.idx, e[:]...)
	a.pos += 8 + int64(n) + pad
	return nil
}

func (a *aviWriter) WriteFrame(jpg []byte) error {
	if err := a.chunk("00dc", jpg); err != nil {
		return err
	}
	a.frames++
	if n := uint32(len(jpg)); n > a.maxChunk {
		a.maxChunk = n
	}
	return nil
}

// WriteAudio adds interleaved 16-bit stereo samples.
func (a *aviWriter) WriteAudio(pcm []int16) error {
	if a.rate == 0 || len(pcm) == 0 {
		return nil
	}
	buf := make([]byte, len(pcm)*2)
	for i, v := range pcm {
		le.PutUint16(buf[i*2:], uint16(v))
	}
	if err := a.chunk("01wb", buf); err != nil {
		return err
	}
	a.audBytes += int64(len(buf))
	if n := uint32(len(buf)); n > a.maxAud {
		a.maxAud = n
	}
	return nil
}

func (a *aviWriter) Close() error {
	moviSize := uint32(a.pos - a.moviAt)
	var ih [8]byte
	copy(ih[:], "idx1")
	le.PutUint32(ih[4:], uint32(len(a.idx)))
	a.bw.Write(ih[:])
	a.bw.Write(a.idx)
	if err := a.bw.Flush(); err != nil {
		a.f.Close()
		return err
	}
	total := a.pos + 8 + int64(len(a.idx))

	patch := func(off int64, v uint32) {
		var b [4]byte
		le.PutUint32(b[:], v)
		a.f.WriteAt(b[:], off)
	}
	patch(a.riffSize, uint32(total-8))
	bps := a.maxChunk * uint32(a.fps)
	if a.rate > 0 {
		bps += uint32(a.rate) * 4
	}
	patch(a.aviMaxBPS, bps)
	patch(a.aviFrames, a.frames)
	patch(a.aviSugBuf, max(a.maxChunk, a.maxAud)+8)
	patch(a.vidLen, a.frames)
	patch(a.vidSugBuf, a.maxChunk+8)
	if a.rate > 0 {
		patch(a.audLen, uint32(a.audBytes/4))
		patch(a.audSugBuf, a.maxAud+8)
	}
	patch(a.movi, moviSize)
	return a.f.Close()
}
