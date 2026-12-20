//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// MP4 through ffmpeg, used only when Windows' own encoders don't work.
// ffmpeg is found next to SectionRecorder.exe or on the PATH
// (installing it with "winget install ffmpeg" puts it on the PATH).
//
// With sound, the picture goes to name.video-only.mp4 and the sound to
// name.sound.wav while recording; when the file is closed ffmpeg combines
// them into name.mp4.

func findFFmpeg() string {
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "ffmpeg.exe")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("ffmpeg.exe"); err == nil {
		return p
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		p := filepath.Join(la, "Microsoft", "WinGet", "Links", "ffmpeg.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

type ffmpegSink struct {
	bin       string
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	frame     []byte
	errBuf    *lockedBuf
	path      string // final file
	videoPath string // where ffmpeg writes the picture (path, or .video-only.mp4 with sound)
	wavPath   string
	wav       *os.File
	wavBytes  int64
	rate      int
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.b.Len() < 16<<10 {
		l.b.Write(p)
	}
	return len(p), nil
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.TrimSpace(l.b.String())
}

var hiddenProc = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW

// ffmpegCRF is the x264 quality (lower = better, bigger; 23 up to 1.6.0).
const ffmpegCRF = "19"

func newFFmpegSinkAudio(path string, w, h, fps, rate int) (*ffmpegSink, error) {
	bin := findFFmpeg()
	if bin == "" {
		return nil, fmt.Errorf("ffmpeg isn't installed")
	}
	os.Remove(path)
	s := &ffmpegSink{bin: bin, path: path, videoPath: path, rate: rate}
	stem := strings.TrimSuffix(path, filepath.Ext(path))
	if rate > 0 {
		s.videoPath = stem + ".video-only.mp4"
		s.wavPath = stem + ".sound.wav"
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-y",
		"-f", "rawvideo", "-pix_fmt", "bgra", "-s", fmt.Sprintf("%dx%d", w, h),
		"-framerate", strconv.Itoa(fps), "-i", "-",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", ffmpegCRF, "-pix_fmt", "yuv420p",
		"-movflags", "+faststart", s.videoPath}
	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = hiddenProc
	eb := &lockedBuf{}
	cmd.Stderr = eb
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	logf("MP4: using ffmpeg (%s), %dx%d at %d fps", bin, w, h, fps)
	s.cmd, s.stdin, s.errBuf, s.frame = cmd, in, eb, make([]byte, w*h*4)
	if rate > 0 {
		f, err := os.OpenFile(s.wavPath, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o644)
		if err == nil {
			f.Write(wavHeader(rate, 0))
			s.wav = f
		}
	}
	return s, nil
}

// wavHeader is a 44-byte header for 16-bit stereo PCM.
func wavHeader(rate int, dataBytes int64) []byte {
	b := make([]byte, 44)
	le := binary.LittleEndian
	copy(b[0:], "RIFF")
	le.PutUint32(b[4:], uint32(36+dataBytes))
	copy(b[8:], "WAVEfmt ")
	le.PutUint32(b[16:], 16)
	le.PutUint16(b[20:], 1) // PCM
	le.PutUint16(b[22:], 2) // channels
	le.PutUint32(b[24:], uint32(rate))
	le.PutUint32(b[28:], uint32(rate*4))
	le.PutUint16(b[32:], 4)
	le.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	le.PutUint32(b[40:], uint32(dataBytes))
	return b
}

func (s *ffmpegSink) HasSound() bool { return s.wav != nil }

func (s *ffmpegSink) WriteAudio(pcm []int16) error {
	if s.wav == nil || len(pcm) == 0 {
		return nil
	}
	b := make([]byte, len(pcm)*2)
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(b[i*2:], uint16(v))
	}
	n, err := s.wav.Write(b)
	s.wavBytes += int64(n)
	return err
}

func (s *ffmpegSink) Update(bgra []byte) error { copy(s.frame, bgra); return nil }

func (s *ffmpegSink) Write(n int) error {
	for i := 0; i < n; i++ {
		if _, err := s.stdin.Write(s.frame); err != nil {
			msg := s.errBuf.String()
			if msg == "" {
				msg = err.Error()
			}
			logf("MP4: ffmpeg: %s", msg)
			return fmt.Errorf("ffmpeg stopped: %s", msg)
		}
	}
	return nil
}

func (s *ffmpegSink) Size() int64 { return 0 }

func (s *ffmpegSink) Close() error {
	s.stdin.Close()
	err := s.cmd.Wait()
	if err != nil {
		msg := s.errBuf.String()
		logf("MP4: ffmpeg finished with error: %v %s", err, msg)
		err = fmt.Errorf("ffmpeg: %v %s", err, msg)
	}
	if s.wav == nil {
		return err
	}
	s.wav.WriteAt(wavHeader(s.rate, s.wavBytes), 0)
	s.wav.Close()
	if err != nil {
		os.Rename(s.videoPath, s.path)
		os.Remove(s.wavPath)
		return err
	}
	// Combine picture and sound.
	cmd := exec.Command(s.bin, "-hide_banner", "-loglevel", "error", "-y",
		"-i", s.videoPath, "-i", s.wavPath, "-map", "0:v", "-map", "1:a",
		"-c:v", "copy", "-c:a", "aac", "-b:a", "192k", "-shortest", "-movflags", "+faststart", s.path)
	cmd.SysProcAttr = hiddenProc
	if out, merr := cmd.CombinedOutput(); merr != nil {
		logf("MP4: ffmpeg couldn't add the sound: %v %s", merr, strings.TrimSpace(string(out)))
		os.Rename(s.videoPath, s.path)
		os.Remove(s.wavPath)
		return fmt.Errorf("couldn't add the sound track: %v", merr)
	}
	os.Remove(s.videoPath)
	os.Remove(s.wavPath)
	return nil
}
