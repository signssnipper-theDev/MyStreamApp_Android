//go:build windows

package main

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// hangTimeout is how long Stop waits for a video file to be finished before
// giving up (some graphics card encoders never finish).
const hangTimeout = 20 * time.Second

// jpegQuality is used for AVI (Motion JPEG) frames (85 up to 1.6.0).
const jpegQuality = 93

// ---------------------------------------------------------------------------
// Window capture
// ---------------------------------------------------------------------------
type gdiFrame struct {
	dc, bmp, old uintptr
	w, h         int
}

// grabWindow captures a window's client area into a memory DC.
// It works even when the window is covered by other windows.
func grabWindow(hwnd uintptr) (*gdiFrame, bool) {
	w, h := clientSize(hwnd)
	if w <= 0 || h <= 0 {
		return nil, false
	}
	hdc := call(pGetDC, hwnd)
	if hdc == 0 {
		return nil, false
	}
	defer call(pReleaseDC, hwnd, hdc)
	mdc := call(pCreateCompatibleDC, hdc)
	bmp := call(pCreateCompatibleBitmap, hdc, uintptr(w), uintptr(h))
	if mdc == 0 || bmp == 0 {
		if bmp != 0 {
			call(pDeleteObject, bmp)
		}
		if mdc != 0 {
			call(pDeleteDC, mdc)
		}
		return nil, false
	}
	old := call(pSelectObject, mdc, bmp)
	if call(pPrintWindow, hwnd, mdc, PW_FLAGS) == 0 {
		call(pBitBlt, mdc, 0, 0, uintptr(w), uintptr(h), hdc, 0, 0, SRCCOPY)
	}
	return &gdiFrame{dc: mdc, bmp: bmp, old: old, w: w, h: h}, true
}

func (f *gdiFrame) free() {
	call(pSelectObject, f.dc, f.old)
	call(pDeleteObject, f.bmp)
	call(pDeleteDC, f.dc)
}

// readDIB reads a bitmap's pixels as top-down BGRA. The bitmap must not be
// selected into a DC while this runs, so it is swapped out of dc briefly.
func readDIB(dc, bmp, old uintptr, w, h int, pix []byte) bool {
	var bi BITMAPINFO
	bi.Header.BiSize = uint32(unsafe.Sizeof(bi.Header))
	bi.Header.BiWidth = int32(w)
	bi.Header.BiHeight = -int32(h)
	bi.Header.BiPlanes = 1
	bi.Header.BiBitCount = 32
	call(pSelectObject, dc, old)
	lines := call(pGetDIBits, dc, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&pix[0])), uintptr(unsafe.Pointer(&bi)), 0)
	call(pSelectObject, dc, bmp)
	return int(lines) == h
}

// thumbOf makes a small grayscale picture of part of a captured frame, for
// auto-stop comparisons.
func thumbOf(src uintptr, r Rect) []uint8 {
	sdc := call(pGetDC, 0)
	dc := call(pCreateCompatibleDC, sdc)
	bmp := call(pCreateCompatibleBitmap, sdc, thumbW, thumbH)
	call(pReleaseDC, 0, sdc)
	old := call(pSelectObject, dc, bmp)
	defer func() {
		call(pSelectObject, dc, old)
		call(pDeleteObject, bmp)
		call(pDeleteDC, dc)
	}()
	call(pSetStretchBltMode, dc, HALFTONE)
	call(pSetBrushOrgEx, dc, 0, 0, 0)
	call(pStretchBlt, dc, 0, 0, thumbW, thumbH, src, uintptr(r.X), uintptr(r.Y), uintptr(r.W), uintptr(r.H), SRCCOPY)
	pix := make([]byte, thumbW*thumbH*4)
	if !readDIB(dc, bmp, old, thumbW, thumbH, pix) {
		return nil
	}
	t := grayFromBGRA(pix)
	if len(t) != thumbW*thumbH {
		return nil
	}
	return t
}

// ---------------------------------------------------------------------------
// Video sinks: where frames go (MP4 via Windows, MP4 via ffmpeg, or AVI)
// ---------------------------------------------------------------------------
type videoSink interface {
	Update(bgra []byte) error // a new picture, used by the following Writes
	Write(frames int) error   // add the current picture for this many frames
	WriteAudio(pcm []int16) error
	HasSound() bool
	Size() int64
	Close() error
}

type nopSink struct{}

func (nopSink) Update([]byte) error      { return nil }
func (nopSink) Write(int) error          { return nil }
func (nopSink) WriteAudio([]int16) error { return nil }
func (nopSink) HasSound() bool           { return false }
func (nopSink) Size() int64              { return 0 }
func (nopSink) Close() error             { return nil }

type mp4Sink struct{ m *mp4Writer }

func (s mp4Sink) Update(bgra []byte) error { s.m.Update(bgra); return nil }
func (s mp4Sink) Write(n int) error {
	return s.m.Write(n)
}
func (s mp4Sink) WriteAudio(pcm []int16) error { return s.m.WriteAudio(pcm) }
func (s mp4Sink) HasSound() bool               { return s.m.HasSound() }
func (s mp4Sink) Size() int64                  { return 0 }
func (s mp4Sink) Close() error                 { return s.m.Close() }

// mp4FailNote explains why a recording was saved as AVI instead of MP4.
func mp4FailNote(winErr, ffErr string) string {
	s := "MP4 recording didn't work on this PC, so this recording was saved as AVI instead.\n\nWindows encoder: " + winErr + "\n"
	if strings.Contains(ffErr, "isn't installed") {
		s += "\nTip: installing ffmpeg gives Section Recorder another way to make MP4 files. Open Command Prompt and run:  winget install ffmpeg\n"
	} else {
		s += "ffmpeg: " + ffErr + "\n"
	}
	return s + "\nDetails are in the log: " + logPath()
}

type aviSink struct {
	a    *aviWriter
	img  *image.RGBA
	jbuf bytes.Buffer
	last []byte
}

func (s *aviSink) Update(bgra []byte) error {
	p := s.img.Pix
	for i := 0; i+3 < len(p) && i+3 < len(bgra); i += 4 {
		p[i], p[i+1], p[i+2], p[i+3] = bgra[i+2], bgra[i+1], bgra[i], 255
	}
	s.jbuf.Reset()
	if err := jpeg.Encode(&s.jbuf, s.img, &jpeg.Options{Quality: jpegQuality}); err != nil {
		return err
	}
	s.last = append(s.last[:0], s.jbuf.Bytes()...)
	return nil
}

func (s *aviSink) Write(n int) error {
	for i := 0; i < n; i++ {
		if err := s.a.WriteFrame(s.last); err != nil {
			return err
		}
	}
	return nil
}

func (s *aviSink) Size() int64                  { return s.a.Size() }
func (s *aviSink) WriteAudio(pcm []int16) error { return s.a.WriteAudio(pcm) }
func (s *aviSink) HasSound() bool               { return s.a.rate > 0 }

func (s *aviSink) Close() error {
	if s.a == nil {
		return nil
	}
	err := s.a.Close()
	s.a = nil
	return err
}

// ---------------------------------------------------------------------------
// Recorder: one source (an app window and a section of it)
// ---------------------------------------------------------------------------
type recorder struct {
	hwnd         uintptr
	sel          Rect
	baseW, baseH int
	mode         Mode
	fps          int
	dir, base    string
	driveDir     string
	format       int
	ow, oh       int // output picture size
	index        int // source number (1-based) for messages

	segFrames int64 // auto-save: frames per part (0 = one file)
	split     bool  // file names get _partNN
	watch     *watcher
	watchArea *Rect  // custom area to watch for auto-stop (nil = the recorded section)
	watchBase [2]int // window size when watchArea was chosen

	audio    *audioFeed // sound sent by MultiGridView (nil = no sound)
	feedName string
	linkRect atomic.Pointer[Rect] // where MultiGridView's tile is now

	stop     atomic.Bool
	paused   atomic.Bool
	moving   atomic.Bool
	frames   atomic.Int64
	capFPS   atomic.Int32 // frames actually captured in the last second
	part     atomic.Int32
	partAt   atomic.Int64 // when the last part was saved (unix seconds)
	watchMsg atomic.Pointer[string]
	done     chan struct{}
	stopAt   time.Time

	err         string // shown to the user when the recording finishes
	note        string // shown too, but not an error
	autoStopped string // why auto-stop stopped it ("" = it didn't)
	encoder     string // MP4 encoder in use
	mp4Start    int    // MP4 strategy in use (later parts start there)
	mp4Failed   bool   // MP4 didn't work: the rest is AVI

	filesMu  sync.Mutex
	files    []string
	moveCh   chan []string
	moveWG   sync.WaitGroup
	moveErrs []string

	outDC, outBmp, outOld uintptr
	pix                   []byte
	nextWatch             time.Time
}

func (r *recorder) seconds() int64 { return r.frames.Load() / int64(r.fps) }

func (r *recorder) addFile(p string) {
	r.filesMu.Lock()
	defer r.filesMu.Unlock()
	r.files = append(r.files, p)
}

func (r *recorder) fileList() []string {
	r.filesMu.Lock()
	defer r.filesMu.Unlock()
	return append([]string(nil), r.files...)
}

func (r *recorder) setFile(i int, p string) {
	r.filesMu.Lock()
	defer r.filesMu.Unlock()
	if i < len(r.files) {
		r.files[i] = p
	}
}

func isDone(r *recorder) bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// grabPixels captures the section into r.pix (r.ow x r.oh BGRA).
func (r *recorder) grabPixels() bool {
	f, ok := grabWindow(r.hwnd)
	if !ok {
		return false
	}
	defer f.free()

	// Auto-stop check, 4 times a second.
	if r.watch != nil && !time.Now().Before(r.nextWatch) {
		r.nextWatch = time.Now().Add(250 * time.Millisecond)
		if t := r.watchThumb(f); t != nil {
			now := time.Now()
			if r.watch.check(t, now) {
				r.autoStopped = r.watch.reason()
				r.stop.Store(true)
			}
			msg := r.watch.status(now)
			r.watchMsg.Store(&msg)
		}
	}

	var rr Rect
	stretch := r.mode == ModeScale
	if lr := r.linkRect.Load(); lr != nil {
		rr = *lr
		stretch = true
	} else {
		rr = computeRect(r.sel, r.baseW, r.baseH, f.w, f.h, r.mode)
	}
	if !stretch {
		rr.W, rr.H = r.ow, r.oh
	}
	full := RECT{0, 0, int32(r.ow), int32(r.oh)}
	call(pFillRect, r.outDC, uintptr(unsafe.Pointer(&full)), call(pGetStockObject, 4)) // BLACK_BRUSH

	ix0, iy0 := max(rr.X, 0), max(rr.Y, 0)
	ix1, iy1 := min(rr.X+rr.W, f.w), min(rr.Y+rr.H, f.h)
	if ix1 > ix0 && iy1 > iy0 {
		if rr.W == r.ow && rr.H == r.oh {
			call(pBitBlt, r.outDC, uintptr(ix0-rr.X), uintptr(iy0-rr.Y), uintptr(ix1-ix0), uintptr(iy1-iy0),
				f.dc, uintptr(ix0), uintptr(iy0), SRCCOPY)
		} else {
			sx := float64(r.ow) / float64(rr.W)
			sy := float64(r.oh) / float64(rr.H)
			dx0 := int(math.Round(float64(ix0-rr.X) * sx))
			dy0 := int(math.Round(float64(iy0-rr.Y) * sy))
			dx1 := int(math.Round(float64(ix1-rr.X) * sx))
			dy1 := int(math.Round(float64(iy1-rr.Y) * sy))
			call(pStretchBlt, r.outDC, uintptr(dx0), uintptr(dy0), uintptr(dx1-dx0), uintptr(dy1-dy0),
				f.dc, uintptr(ix0), uintptr(iy0), uintptr(ix1-ix0), uintptr(iy1-iy0), SRCCOPY)
		}
	}
	return readDIB(r.outDC, r.outBmp, r.outOld, r.ow, r.oh, r.pix)
}

// watchThumb makes the auto-stop thumbnail of the watched area.
func (r *recorder) watchThumb(f *gdiFrame) []uint8 {
	area, bw, bh := r.sel, r.baseW, r.baseH
	if r.watchArea != nil {
		area, bw, bh = *r.watchArea, r.watchBase[0], r.watchBase[1]
	}
	rr := computeRect(area, bw, bh, f.w, f.h, r.mode)
	if rr.W <= 0 || rr.H <= 0 {
		return nil
	}
	return thumbOf(f.dc, rr)
}

// openSink starts the file for a part: MP4 through Windows, then MP4 through
// ffmpeg, then AVI.
func (r *recorder) openSink(part int) (videoSink, error) {
	rate := 0
	if r.audio != nil {
		rate = audioRate
	}
	if r.format == fmtMP4 && !r.mp4Failed {
		path := filepath.Join(r.dir, partName(r.base, part, r.split, ".mp4"))
		m, err := newMP4WriterAudio(path, r.ow, r.oh, r.fps, rate, r.mp4Start)
		if err == nil {
			r.addFile(path)
			r.mp4Start, r.encoder = m.Strategy()
			if rate > 0 && !m.HasSound() && r.note == "" {
				r.note = "This recording has no sound: Windows couldn't add the sound track.\n(" + m.soundErr + ")"
			}
			return mp4Sink{m}, nil
		}
		fs, ferr := newFFmpegSinkAudio(path, r.ow, r.oh, r.fps, rate)
		if ferr == nil {
			r.addFile(path)
			r.encoder = "ffmpeg"
			return fs, nil
		}
		os.Remove(path)
		r.note = mp4FailNote(err.Error(), ferr.Error())
		logf("MP4 not possible, recording AVI. Windows: %s | ffmpeg: %s", err, ferr)
		r.mp4Failed = true
	}
	path := filepath.Join(r.dir, partName(r.base, part, r.split, ".avi"))
	a, err := newAVIWriterAudio(path, r.ow, r.oh, r.fps, rate)
	if err != nil {
		return nil, err
	}
	r.addFile(path)
	r.encoder = "AVI"
	return &aviSink{a: a, img: image.NewRGBA(image.Rect(0, 0, r.ow, r.oh))}, nil
}

// startMover moves finished parts into the Google Drive folder while
// recording goes on.
func (r *recorder) startMover() {
	if r.driveDir == "" {
		return
	}
	r.moveCh = make(chan []string, 64)
	r.moveWG.Add(1)
	go func() {
		defer r.moveWG.Done()
		for batch := range r.moveCh {
			for _, f := range batch {
				r.moving.Store(true)
				if _, err := os.Stat(f); err != nil {
					continue
				}
				dst, err := moveFile(f, r.driveDir)
				r.filesMu.Lock()
				if err == nil {
					for i := range r.files {
						if r.files[i] == f {
							r.files[i] = dst
						}
					}
				} else {
					r.moveErrs = append(r.moveErrs, filepath.Base(f)+": "+err.Error())
				}
				r.filesMu.Unlock()
			}
			r.moving.Store(false)
		}
	}()
}

// queueMove hands finished files to the mover.
func (r *recorder) queueMove(files []string) {
	if r.moveCh != nil && len(files) > 0 {
		r.moveCh <- files
	}
}

func (r *recorder) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer func() {
		if p := recover(); p != nil && r.err == "" {
			r.err = fmt.Sprintf("Recording stopped because of an error: %v", p)
		}
		close(r.done)
		call(pPostMessageW, mainHwnd, WM_APP_DONE, 0, 0)
	}()
	r.startMover()
	call(pCoInitializeEx, 0, 0) // COINIT_MULTITHREADED, for Media Foundation
	call(pTimeBeginPeriod, 1)   // 1 ms timer for smooth high frame rates
	r.record()
	call(pTimeEndPeriod, 1)
	call(pCoUninitialize)

	if r.moveCh != nil {
		close(r.moveCh)
		r.moveWG.Wait()
	}
	if len(r.moveErrs) > 0 {
		msg := "Couldn't move some recordings to Google Drive, so they were kept here:\n" +
			r.dir + "\n\n" + strings.Join(r.moveErrs, "\n")
		if r.err != "" {
			r.err += "\n\n" + msg
		} else {
			r.err = msg
		}
	}
}

func (r *recorder) record() {
	sdc := call(pGetDC, 0)
	r.outDC = call(pCreateCompatibleDC, sdc)
	r.outBmp = call(pCreateCompatibleBitmap, sdc, uintptr(r.ow), uintptr(r.oh))
	call(pReleaseDC, 0, sdc)
	r.outOld = call(pSelectObject, r.outDC, r.outBmp)
	call(pSetStretchBltMode, r.outDC, HALFTONE)
	call(pSetBrushOrgEx, r.outDC, 0, 0, 0)
	defer func() {
		call(pSelectObject, r.outDC, r.outOld)
		call(pDeleteObject, r.outBmp)
		call(pDeleteDC, r.outDC)
	}()
	r.pix = make([]byte, r.ow*r.oh*4)
	frame := make([]byte, r.ow*r.oh*4) // black until the first capture

	part := 1
	r.part.Store(1)
	sink, err := r.openSink(part)
	if err != nil {
		r.err = "Couldn't create the video file:\n" + err.Error()
		return
	}
	defer func() {
		if sink != nil {
			if err := sink.Close(); err != nil && r.err == "" {
				r.err = "The last part of the video may be incomplete:\n" + err.Error()
			}
			r.queueMove(r.fileList()[len(r.fileList())-1:])
		}
	}()
	sink.Update(frame)

	var clock audioClock
	soundLogged := false
	interval := time.Second / time.Duration(r.fps)
	next := time.Now()
	partFrames := int64(0)
	captured, capStart := 0, time.Now()
	if r.audio != nil {
		r.audio.Discard() // only sound from now on
	}
	for !r.stop.Load() {
		if r.paused.Load() {
			if r.audio != nil {
				r.audio.Discard()
			}
			if r.watch != nil {
				r.watch.reset()
			}
			time.Sleep(50 * time.Millisecond)
			next = time.Now()
			continue
		}
		if wait := time.Until(next); wait > 0 {
			time.Sleep(min(wait, 5*time.Millisecond))
			continue
		}
		if call(pIsWindow, r.hwnd) == 0 {
			r.err = "The app window was closed, so recording stopped.\nWhat was recorded has been saved."
			break
		}
		// A minimized window isn't drawn (unless it was hidden to keep it
		// drawn): keep showing the last picture.
		if call(pIsIconic, r.hwnd) == 0 || isGhosted(r.hwnd) {
			if r.grabPixels() {
				copy(frame, r.pix)
				if err := sink.Update(frame); err != nil {
					r.err = "Couldn't encode a frame:\n" + err.Error()
					return
				}
				captured++
			}
		}
		if el := time.Since(capStart); el >= time.Second {
			r.capFPS.Store(int32(math.Round(float64(captured) / el.Seconds())))
			captured, capStart = 0, time.Now()
		}

		// Write as many frames as are due so the video runs in real time
		due := int(time.Since(next)/interval) + 1
		if due > r.fps {
			due = r.fps
		}
		for i := 0; i < due; i++ {
			newPart := r.segFrames > 0 && partFrames >= r.segFrames
			if !newPart && sink.Size() > maxAVIBytes {
				newPart = true
			}
			if newPart {
				if err := sink.Close(); err != nil {
					logf("Source %d: finishing part %d: %v", r.index, part, err)
				}
				r.queueMove(r.fileList()[len(r.fileList())-1:])
				r.partAt.Store(time.Now().Unix())
				part++
				r.part.Store(int32(part))
				partFrames = 0
				clock = audioClock{}
				sink, err = r.openSink(part)
				if err != nil {
					sink = nil
					r.err = "Couldn't start the next part of the recording:\n" + err.Error()
					return
				}
				sink.Update(frame)
			}
			if err := sink.Write(1); err != nil {
				r.err = "Couldn't write to the video file (is the disk full?):\n" + err.Error()
				return
			}
			partFrames++
			r.frames.Add(1)
		}
		if r.audio != nil && sink.HasSound() {
			if pcm := clock.next(r.audio, partFrames, r.fps); len(pcm) > 0 {
				if err := sink.WriteAudio(pcm); err != nil && !soundLogged {
					logf("Sound: %v", err)
					soundLogged = true
				}
			}
		}
		next = next.Add(time.Duration(due) * interval)
		if time.Since(next) > time.Second {
			next = time.Now()
		}
	}
}
