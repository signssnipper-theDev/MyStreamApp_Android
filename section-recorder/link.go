package main

// The link with MultiGridView: a local connection (this PC only) over which
// MultiGridView asks Section Recorder to record one of its tiles, keeps it
// told where the tile is, and streams that feed's sound.
//
// Every message is a frame: uint32 length (little endian, of what follows),
// one type byte, then the payload.
//   'J'  JSON control message (see linkMsg)
//   'A'  sound: interleaved stereo 16-bit little-endian PCM at the rate given in "start"
//
// MultiGridView -> Section Recorder:
//   {"op":"hello","token":"…","app":"MultiGridView","version":"1.14.0"}
//   {"op":"start","feed":"@name","hwnd":123,"rect":{"x":0,"y":0,"w":360,"h":640},"rate":48000}
//   {"op":"rect","rect":{…}}      the tile moved or changed size (window client pixels)
//   {"op":"stop"}
// Section Recorder -> MultiGridView:
//   {"op":"welcome","version":"1.6.0"}
//   {"op":"started","name":"Recording_…"}
//   {"op":"status","seconds":12,"sound":true,"paused":false}
//   {"op":"stopped","files":["…"],"error":"…"}
//   {"op":"error","message":"…"}

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type linkRectMsg struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

func (r linkRectMsg) Rect() Rect { return Rect{r.X, r.Y, r.W, r.H} }

type linkMsg struct {
	Op      string       `json:"op"`
	Token   string       `json:"token,omitempty"`
	App     string       `json:"app,omitempty"`
	Version string       `json:"version,omitempty"`
	Feed    string       `json:"feed,omitempty"`
	Hwnd    uint64       `json:"hwnd,omitempty"`
	Rect    *linkRectMsg `json:"rect,omitempty"`
	Rate    int          `json:"rate,omitempty"`
	Name    string       `json:"name,omitempty"`
	Seconds int64        `json:"seconds,omitempty"`
	Sound   *bool        `json:"sound,omitempty"`
	Paused  *bool        `json:"paused,omitempty"`
	Files   []string     `json:"files,omitempty"`
	Error   string       `json:"error,omitempty"`
	Message string       `json:"message,omitempty"`
}

const (
	frameJSON  = 'J'
	frameAudio = 'A'
	maxFrame   = 4 << 20
)

func writeFrame(w io.Writer, typ byte, payload []byte) error {
	hdr := make([]byte, 5, 5+len(payload))
	le.PutUint32(hdr, uint32(1+len(payload)))
	hdr[4] = typ
	_, err := w.Write(append(hdr, payload...))
	return err
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var h [4]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := le.Uint32(h[:])
	if n < 1 || n > maxFrame {
		return 0, nil, fmt.Errorf("bad frame size %d", n)
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return 0, nil, err
	}
	return b[0], b[1:], nil
}

// linkHandler is what a session drives (the Windows app, or a test).
type linkHandler interface {
	LinkStart(s *linkSession, m linkMsg) error
	LinkRect(s *linkSession, r Rect)
	LinkAudio(s *linkSession, pcm []int16)
	LinkStop(s *linkSession)
}

type linkSession struct {
	conn    net.Conn
	wmu     sync.Mutex
	Feed    string
	Started bool
	Data    any // the handler's own state (the recorder)
	closed  chan struct{}
	once    sync.Once
}

// Send writes a JSON message to MultiGridView.
func (s *linkSession) Send(m linkMsg) error {
	b, _ := json.Marshal(m)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return writeFrame(s.conn, frameJSON, b)
}

// Close ends the session (MultiGridView sees the connection close).
func (s *linkSession) Close() {
	s.once.Do(func() { close(s.closed); s.conn.Close() })
}

type linkServer struct {
	ln      net.Listener
	token   string
	handler linkHandler
	version string
}

// startLinkServer listens on 127.0.0.1 (a free port) and returns the server.
func startLinkServer(h linkHandler, version string) (*linkServer, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := make([]byte, 16)
	rand.Read(b)
	s := &linkServer{ln: ln, token: hex.EncodeToString(b), handler: h, version: version}
	go s.accept()
	return s, nil
}

func (s *linkServer) Port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *linkServer) Close() { s.ln.Close() }

// linkInfo is written to %APPDATA%\SectionRecorder\link.json so MultiGridView
// can find (and if needed start) Section Recorder.
type linkInfo struct {
	Port    int    `json:"port"`
	Token   string `json:"token"`
	PID     int    `json:"pid"`
	Exe     string `json:"exe"`
	Version string `json:"version"`
}

func linkInfoPath() string { return filepath.Join(filepath.Dir(settingsPath()), "link.json") }

func (s *linkServer) WriteInfo() error {
	exe, _ := os.Executable()
	b, _ := json.MarshalIndent(linkInfo{Port: s.Port(), Token: s.token, PID: os.Getpid(), Exe: exe, Version: s.version}, "", "  ")
	os.MkdirAll(filepath.Dir(linkInfoPath()), 0o755)
	return os.WriteFile(linkInfoPath(), b, 0o600)
}

func (s *linkServer) accept() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.serve(c)
	}
}

var errLinkToken = errors.New("wrong link token")

func (s *linkServer) serve(c net.Conn) {
	sess := &linkSession{conn: c, closed: make(chan struct{})}
	defer func() {
		if sess.Started {
			s.handler.LinkStop(sess)
		}
		sess.Close()
	}()
	// The first message must be hello with the right token, within 10 s.
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	typ, p, err := readFrame(c)
	var hello linkMsg
	if err != nil || typ != frameJSON || json.Unmarshal(p, &hello) != nil || hello.Op != "hello" || hello.Token != s.token {
		sess.Send(linkMsg{Op: "error", Message: "Section Recorder didn't recognise this connection. Restart MultiGridView."})
		return
	}
	sess.Send(linkMsg{Op: "welcome", Version: s.version})
	c.SetReadDeadline(time.Time{})
	for {
		typ, p, err := readFrame(c)
		if err != nil {
			return
		}
		switch typ {
		case frameAudio:
			if sess.Started && len(p) >= 4 {
				pcm := make([]int16, len(p)/2)
				for i := range pcm {
					pcm[i] = int16(le.Uint16(p[i*2:]))
				}
				s.handler.LinkAudio(sess, pcm)
			}
		case frameJSON:
			var m linkMsg
			if json.Unmarshal(p, &m) != nil {
				continue
			}
			switch m.Op {
			case "start":
				if sess.Started {
					continue
				}
				sess.Feed = m.Feed
				if err := s.handler.LinkStart(sess, m); err != nil {
					sess.Send(linkMsg{Op: "error", Message: err.Error()})
					return
				}
				sess.Started = true
			case "rect":
				if sess.Started && m.Rect != nil {
					s.handler.LinkRect(sess, m.Rect.Rect())
				}
			case "stop":
				if sess.Started {
					sess.Started = false
					s.handler.LinkStop(sess)
				}
				// keep the connection open until the handler sends "stopped"
			}
		}
	}
}

// safeFileName keeps a feed name usable in a file name.
func safeFileName(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimPrefix(s, "@") {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			b.WriteRune(r)
		}
		if b.Len() >= 40 {
			break
		}
	}
	return strings.Trim(b.String(), ".")
}
