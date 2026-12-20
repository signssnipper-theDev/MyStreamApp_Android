//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// MP4 (H.264 + AAC) writing with Windows Media Foundation, built into
// Windows 10/11.
//
// Encoders differ a lot between PCs, so several ways of setting one up are
// tried in turn (mp4Strategies). Files are written as fragmented MP4, so a
// file stays playable even if finishing it fails or hangs.

var (
	mfplat                     = syscall.NewLazyDLL("mfplat.dll")
	mfreadwrite                = syscall.NewLazyDLL("mfreadwrite.dll")
	pMFStartup                 = mfplat.NewProc("MFStartup")
	pMFShutdown                = mfplat.NewProc("MFShutdown")
	pMFCreateAttributes        = mfplat.NewProc("MFCreateAttributes")
	pMFCreateMediaType         = mfplat.NewProc("MFCreateMediaType")
	pMFCreateSample            = mfplat.NewProc("MFCreateSample")
	pMFCreateMemoryBuffer      = mfplat.NewProc("MFCreateMemoryBuffer")
	pMFCreateSinkWriterFromURL = mfreadwrite.NewProc("MFCreateSinkWriterFromURL")
)

// mp4Strategy is one way of setting up the H.264 encoder.
type mp4Strategy struct {
	name string
	hw   bool // allow the graphics card's encoder
	pad  bool // round the frame up to a multiple of 16 pixels
}

// Tried in this order. The software encoder comes first since 1.5.2: it is
// slower but the most dependable; graphics card encoders hang on some PCs.
var mp4Strategies = []mp4Strategy{
	{"Windows software encoder", false, false},
	{"Windows software encoder (16-pixel frame)", false, true},
	{"graphics card encoder", true, true},
	{"graphics card encoder (exact frame)", true, false},
}

// Strategies that stopped responding on this PC are skipped from then on
// (remembered in settings.json as badMp4).
var (
	skipMu      sync.Mutex
	skippedMP4s = map[int]bool{}
)

func skipMP4(i int, skip bool) { skipMu.Lock(); skippedMP4s[i] = skip; skipMu.Unlock() }
func isSkippedMP4(i int) bool  { skipMu.Lock(); defer skipMu.Unlock(); return skippedMP4s[i] }

// IMFAttributes vtable slots (shared by media types and samples)
const (
	attrSetUINT32  = 21
	attrSetUINT64  = 22
	attrSetGUID    = 24
	smpSetTime     = 36
	smpSetDuration = 38
	smpAddBuffer   = 42
	bufLock        = 3
	bufUnlock      = 4
	bufSetLength   = 6
	swAddStream    = 3
	swSetInputType = 4
	swBeginWriting = 5
	swWriteSample  = 6
	swFinalize     = 11
)

func hrErr(what string, hr uintptr) error {
	return fmt.Errorf("%s failed (0x%08X)", what, uint32(hr))
}

func setU32(obj uintptr, key *GUID, v uint32) uintptr {
	return comCall(obj, attrSetUINT32, uintptr(unsafe.Pointer(key)), uintptr(v))
}
func setU64(obj uintptr, key *GUID, hi, lo uint32) uintptr {
	return comCall(obj, attrSetUINT64, uintptr(unsafe.Pointer(key)), uintptr(uint64(hi)<<32|uint64(lo)))
}
func setGUID(obj uintptr, key, v *GUID) uintptr {
	return comCall(obj, attrSetGUID, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(v)))
}

func mfAvailable() bool {
	return mfplat.Load() == nil && mfreadwrite.Load() == nil && pMFCreateSinkWriterFromURL.Find() == nil
}

type mp4Writer struct {
	path     string
	sw       uintptr
	video    uint32
	audio    uint32
	sound    bool // has a sound track
	rate     int  // sound sample rate wanted (0 = no sound)
	w, h     int  // picture size
	fw, fh   int  // frame size given to the encoder (maybe padded)
	fps      int
	bgra     []byte
	nv12     []byte
	t        int64 // next video timestamp, 100 ns units
	at       int64 // next sound timestamp, 100 ns units
	samples  int   // video samples written
	strat    int   // index into mp4Strategies in use
	soundErr string
	high     bool // High profile
	tuned    bool // our quality settings were accepted
}

// newMP4WriterAudio creates an MP4 file, trying the encoder strategies from
// `start` onwards. rate is the sound sample rate (0 = no sound track).
// It must be called on a thread that has COM initialized.
func newMP4WriterAudio(path string, w, h, fps, rate, start int) (*mp4Writer, error) {
	if !mfAvailable() {
		logf("MP4: Media Foundation not available")
		return nil, fmt.Errorf("Media Foundation isn't available on this PC (on Windows N editions, install the Media Feature Pack)")
	}
	if hr := call(pMFStartup, 0x00020070, 0); hr != 0 {
		logf("MP4: MFStartup 0x%08X", uint32(hr))
		return nil, hrErr("MFStartup", hr)
	}
	m := &mp4Writer{path: path, w: w, h: h, fps: fps, rate: rate}
	if err := m.openFrom(start); err != nil {
		call(pMFShutdown)
		return nil, err
	}
	return m, nil
}

// openFrom tries the strategies from start onwards until one works.
func (m *mp4Writer) openFrom(start int) error {
	var errs []string
	for i := start; i < len(mp4Strategies); i++ {
		st := mp4Strategies[i]
		if isSkippedMP4(i) {
			errs = append(errs, st.name+": stopped responding here before, skipped")
			continue
		}
		os.Remove(m.path)
		if err := m.open(st); err != nil {
			logf("MP4: %s: %v", st.name, err)
			errs = append(errs, st.name+": "+err.Error())
			continue
		}
		m.strat = i
		logf("MP4: using %s, %dx%d (frame %dx%d) at %d fps, %d kbit/s, High profile %v, quality settings %v",
			st.name, m.w, m.h, m.fw, m.fh, m.fps, mp4Bitrate(m.w, m.h, m.fps)/1000, m.high, m.tuned)
		return nil
	}
	return fmt.Errorf("%s", strings.Join(errs, "; "))
}

// open sets up one strategy. It asks for the best picture first (High
// profile and quality-based encoding) and settles for less if the encoder
// refuses; without sound if the sound track can't be added.
func (m *mp4Writer) open(st mp4Strategy) error {
	var err error
	for _, t := range []struct{ high, tuned bool }{{true, true}, {false, true}, {false, false}} {
		if err = m.openSound(st, t.high, t.tuned); err == nil {
			m.high, m.tuned = t.high, t.tuned
			return nil
		}
		if strings.HasPrefix(err.Error(), "Creating the MP4 file") || strings.HasPrefix(err.Error(), "MFCreate") {
			break // not the encoder's settings
		}
		logf("MP4: %s (High profile %v, quality settings %v): %v", st.name, t.high, t.tuned, err)
		os.Remove(m.path)
	}
	return err
}

func (m *mp4Writer) openSound(st mp4Strategy, high, tuned bool) error {
	if m.rate <= 0 {
		return m.openWith(st, false, high, tuned)
	}
	err := m.openWith(st, true, high, tuned)
	if err != nil && strings.HasPrefix(err.Error(), "Adding the sound track") {
		logf("MP4: %v; recording without sound", err)
		m.soundErr = err.Error()
		os.Remove(m.path)
		return m.openWith(st, false, high, tuned)
	}
	return err
}

func (m *mp4Writer) openWith(st mp4Strategy, withSound, high, tuned bool) error {
	m.fw, m.fh = m.w, m.h
	if st.pad {
		m.fw, m.fh = pad16(m.w), pad16(m.h)
	}
	var attrs uintptr
	if hr := call(pMFCreateAttributes, uintptr(unsafe.Pointer(&attrs)), 3); hr != 0 {
		return hrErr("MFCreateAttributes", hr)
	}
	defer comRelease(attrs)
	hw := uint32(0)
	if st.hw {
		hw = 1
	}
	setU32(attrs, &mfReadwriteEnableHW, hw)
	setU32(attrs, &mfSinkWriterNoThrottle, 1)

	// Fragmented MP4 first: it stays playable even if finishing fails.
	var sw uintptr
	setGUID(attrs, &mfTranscodeContType, &mfContainerFMPEG4)
	hr := call(pMFCreateSinkWriterFromURL, uintptr(unsafe.Pointer(wp(m.path))), 0, attrs, uintptr(unsafe.Pointer(&sw)))
	if hr != 0 {
		logf("MP4: fragmented MP4 not available (0x%08X), using standard MP4", uint32(hr))
		setGUID(attrs, &mfTranscodeContType, &mfContainerMPEG4)
		hr = call(pMFCreateSinkWriterFromURL, uintptr(unsafe.Pointer(wp(m.path))), 0, attrs, uintptr(unsafe.Pointer(&sw)))
	}
	if hr != 0 {
		return hrErr("Creating the MP4 file", hr)
	}
	ok := false
	defer func() {
		if !ok {
			comRelease(sw)
		}
	}()

	// Output: H.264
	var out uintptr
	if hr := call(pMFCreateMediaType, uintptr(unsafe.Pointer(&out))); hr != 0 {
		return hrErr("MFCreateMediaType", hr)
	}
	defer comRelease(out)
	setGUID(out, &mfMTMajorType, &mfMediaTypeVideo)
	setGUID(out, &mfMTSubtype, &mfVideoFormatH264)
	setU32(out, &mfMTAvgBitrate, mp4Bitrate(m.w, m.h, m.fps))
	setU32(out, &mfMTInterlaceMode, 2) // progressive
	setU64(out, &mfMTFrameSize, uint32(m.fw), uint32(m.fh))
	setU64(out, &mfMTFrameRate, uint32(m.fps), 1)
	setU64(out, &mfMTPixelAspect, 1, 1)
	if high {
		setU32(out, &mfMTMpeg2Profile, 100) // eAVEncH264VProfile_High
	}
	var video uint32
	if hr := comCall(sw, swAddStream, out, uintptr(unsafe.Pointer(&video))); hr != 0 {
		return hrErr("Setting up the H.264 encoder", hr)
	}

	// Input: NV12 frames
	var in uintptr
	if hr := call(pMFCreateMediaType, uintptr(unsafe.Pointer(&in))); hr != 0 {
		return hrErr("MFCreateMediaType", hr)
	}
	defer comRelease(in)
	setGUID(in, &mfMTMajorType, &mfMediaTypeVideo)
	setGUID(in, &mfMTSubtype, &mfVideoFormatNV12)
	setU32(in, &mfMTInterlaceMode, 2)
	setU64(in, &mfMTFrameSize, uint32(m.fw), uint32(m.fh))
	setU64(in, &mfMTFrameRate, uint32(m.fps), 1)
	setU64(in, &mfMTPixelAspect, 1, 1)
	setU32(in, &mfMTYUVMatrix, 1)    // BT.709
	setU32(in, &mfMTNominalRange, 2) // 16-235
	var params uintptr
	if tuned {
		params = encoderParams(st, mp4Bitrate(m.w, m.h, m.fps), m.fps)
		defer comRelease(params)
	}
	if hr := comCall(sw, swSetInputType, uintptr(video), in, params); hr != 0 {
		return hrErr("Setting the encoder input", hr)
	}

	var audio uint32
	if withSound {
		a, err := addAACStream(sw, m.rate)
		if err != nil {
			return err
		}
		audio = a
	}
	if hr := comCall(sw, swBeginWriting); hr != 0 {
		return hrErr("Starting the MP4 file", hr)
	}
	m.sw, m.video, m.audio, m.sound = sw, video, audio, withSound
	m.nv12 = make([]byte, m.fw*m.fh*3/2)
	if m.bgra != nil {
		bgraToNV12Padded(m.bgra, m.w, m.h, m.nv12, m.fw, m.fh)
	}
	ok = true
	return nil
}

// encoderParams are the H.264 encoder settings for good-looking video.
// Windows' software encoder gets quality-based encoding, which spends more
// bits when people move instead of turning blocky; graphics card encoders
// (which often don't offer that) get variable bitrate around a generous
// average. A key frame every 2 seconds keeps seeking quick.
func encoderParams(st mp4Strategy, bitrate uint32, fps int) uintptr {
	var a uintptr
	if call(pMFCreateAttributes, uintptr(unsafe.Pointer(&a)), 4) != 0 {
		return 0
	}
	if st.hw {
		setU32(a, &codecRateControlMode, 2) // eAVEncCommonRateControlMode_UnconstrainedVBR
		setU32(a, &codecMeanBitRate, bitrate)
	} else {
		setU32(a, &codecRateControlMode, 3) // eAVEncCommonRateControlMode_Quality
		setU32(a, &codecQuality, mp4Quality)
	}
	setU32(a, &codecGOPSize, uint32(max(fps*2, 1)))
	return a
}

// mp4Quality is the software encoder's quality setting (0-100).
const mp4Quality = 75

// addAACStream adds a 2-channel AAC sound track fed with 16-bit PCM.
func addAACStream(sw uintptr, rate int) (uint32, error) {
	var out uintptr
	if hr := call(pMFCreateMediaType, uintptr(unsafe.Pointer(&out))); hr != 0 {
		return 0, hrErr("Adding the sound track (MFCreateMediaType)", hr)
	}
	defer comRelease(out)
	setGUID(out, &mfMTMajorType, &mfMediaTypeAudio)
	setGUID(out, &mfMTSubtype, &mfAudioFormatAAC)
	setU32(out, &mfMTAudioBits, 16)
	setU32(out, &mfMTAudioRate, uint32(rate))
	setU32(out, &mfMTAudioChannels, 2)
	setU32(out, &mfMTAudioBytesPerSec, 24000) // 192 kbit/s
	setU32(out, &mfMTAACPayloadType, 0)       // raw AAC
	setU32(out, &mfMTAACProfileLevel, 0x29)   // AAC-LC
	var stream uint32
	if hr := comCall(sw, swAddStream, out, uintptr(unsafe.Pointer(&stream))); hr != 0 {
		return 0, hrErr("Adding the sound track (AAC encoder)", hr)
	}

	var in uintptr
	if hr := call(pMFCreateMediaType, uintptr(unsafe.Pointer(&in))); hr != 0 {
		return 0, hrErr("Adding the sound track (MFCreateMediaType)", hr)
	}
	defer comRelease(in)
	setGUID(in, &mfMTMajorType, &mfMediaTypeAudio)
	setGUID(in, &mfMTSubtype, &mfAudioFormatPCM)
	setU32(in, &mfMTAudioBits, 16)
	setU32(in, &mfMTAudioRate, uint32(rate))
	setU32(in, &mfMTAudioChannels, 2)
	setU32(in, &mfMTAudioBlockAlign, 4)
	setU32(in, &mfMTAudioBytesPerSec, uint32(rate*4))
	if hr := comCall(sw, swSetInputType, uintptr(stream), in, 0); hr != 0 {
		return 0, hrErr("Adding the sound track (PCM input)", hr)
	}
	return stream, nil
}

// Strategy reports which strategy is in use.
func (m *mp4Writer) Strategy() (int, string) { return m.strat, mp4Strategies[m.strat].name }

// HasSound reports whether the file has a sound track.
func (m *mp4Writer) HasSound() bool { return m.sound }

// WriteAudio adds interleaved stereo 16-bit samples at the writer's rate.
func (m *mp4Writer) WriteAudio(pcm []int16) error {
	if !m.sound || len(pcm) < 2 {
		return nil
	}
	n := len(pcm) * 2
	var buf uintptr
	if hr := call(pMFCreateMemoryBuffer, uintptr(n), uintptr(unsafe.Pointer(&buf))); hr != 0 {
		return hrErr("MFCreateMemoryBuffer", hr)
	}
	defer comRelease(buf)
	var p uintptr
	if hr := comCall(buf, bufLock, uintptr(unsafe.Pointer(&p)), 0, 0); hr != 0 {
		return hrErr("Locking a sound buffer", hr)
	}
	copy(unsafe.Slice((*int16)(unsafe.Pointer(p)), len(pcm)), pcm)
	comCall(buf, bufUnlock)
	comCall(buf, bufSetLength, uintptr(n))

	var smp uintptr
	if hr := call(pMFCreateSample, uintptr(unsafe.Pointer(&smp))); hr != 0 {
		return hrErr("MFCreateSample", hr)
	}
	defer comRelease(smp)
	comCall(smp, smpAddBuffer, buf)
	dur := int64(len(pcm)/2) * 10_000_000 / int64(m.rate)
	comCall(smp, smpSetTime, uintptr(m.at))
	comCall(smp, smpSetDuration, uintptr(dur))
	m.at += dur
	if hr := comCall(m.sw, swWriteSample, uintptr(m.audio), smp); hr != 0 {
		return hrErr("Encoding sound", hr)
	}
	return nil
}

// Update converts a new BGRA frame; it's used by the following Write calls.
func (m *mp4Writer) Update(bgra []byte) {
	m.bgra = bgra
	bgraToNV12Padded(bgra, m.w, m.h, m.nv12, m.fw, m.fh)
}

// Write adds the current frame, shown for `frames` frame durations.
// If the encoder refuses the very first frame, the next strategy is tried.
func (m *mp4Writer) Write(frames int) error {
	err := m.writeSample(frames)
	if err == nil || m.samples > 0 {
		return err
	}
	logf("MP4: %s refused the first frame: %v", mp4Strategies[m.strat].name, err)
	comRelease(m.sw)
	m.sw = 0
	m.t, m.at = 0, 0
	if err2 := m.openFrom(m.strat + 1); err2 != nil {
		return fmt.Errorf("%v; %v", err, err2)
	}
	if err := m.writeSample(frames); err != nil {
		logf("MP4: %s: %v", mp4Strategies[m.strat].name, err)
		return err
	}
	return nil
}

func (m *mp4Writer) writeSample(frames int) error {
	n := len(m.nv12)
	var buf uintptr
	if hr := call(pMFCreateMemoryBuffer, uintptr(n), uintptr(unsafe.Pointer(&buf))); hr != 0 {
		return hrErr("MFCreateMemoryBuffer", hr)
	}
	defer comRelease(buf)
	var p uintptr
	if hr := comCall(buf, bufLock, uintptr(unsafe.Pointer(&p)), 0, 0); hr != 0 {
		return hrErr("Locking a video buffer", hr)
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(p)), n), m.nv12)
	comCall(buf, bufUnlock)
	comCall(buf, bufSetLength, uintptr(n))

	var smp uintptr
	if hr := call(pMFCreateSample, uintptr(unsafe.Pointer(&smp))); hr != 0 {
		return hrErr("MFCreateSample", hr)
	}
	defer comRelease(smp)
	comCall(smp, smpAddBuffer, buf)
	dur := int64(frames) * 10_000_000 / int64(m.fps)
	comCall(smp, smpSetTime, uintptr(m.t))
	comCall(smp, smpSetDuration, uintptr(dur))
	m.t += dur
	if hr := comCall(m.sw, swWriteSample, uintptr(m.video), smp); hr != 0 {
		return hrErr("Encoding a frame", hr)
	}
	m.samples++
	return nil
}

// Close finishes the file. It can take a while (or, with some graphics card
// encoders, hang: the recorder gives up after hangTimeout).
func (m *mp4Writer) Close() error {
	var err error
	if m.sw != 0 {
		t0 := time.Now()
		logf("MP4: finishing %s (%s, %d samples)", filepath.Base(m.path), mp4Strategies[m.strat].name, m.samples)
		defer func() { logf("MP4: finished in %v", time.Since(t0).Round(time.Millisecond)) }()
		if hr := comCall(m.sw, swFinalize); hr != 0 {
			err = hrErr("Finishing the MP4 file", hr)
			logf("MP4: %v", err)
		}
		comRelease(m.sw)
		m.sw = 0
		call(pMFShutdown)
	}
	return err
}
