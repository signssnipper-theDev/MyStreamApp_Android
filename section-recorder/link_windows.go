//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Recordings requested by MultiGridView ("Record this feed").
// The link server runs its sessions on their own goroutines; everything that
// touches the window or the settings happens on the UI thread.

const (
	WM_APP_LINK = 0x8004
	linkTimerID = 4
)

type linkRec struct {
	s       *linkSession
	r       *recorder
	feed    string
	started time.Time
	stopAt  time.Time
}

type linkReq struct {
	s    *linkSession
	m    linkMsg
	stop bool
	resp chan error
}

var (
	linkSrv  *linkServer
	links    = map[*linkSession]*linkRec{} // UI thread only
	linkReqs = make(chan *linkReq, 64)
)

type linkApp struct{}

func (linkApp) LinkStart(s *linkSession, m linkMsg) error {
	req := &linkReq{s: s, m: m, resp: make(chan error, 1)}
	linkReqs <- req
	call(pPostMessageW, mainHwnd, WM_APP_LINK, 0, 0)
	select {
	case err := <-req.resp:
		return err
	case <-time.After(15 * time.Second):
		return fmt.Errorf("Section Recorder is busy. Try again in a moment.")
	}
}

func (linkApp) LinkRect(s *linkSession, rc Rect) {
	if r, ok := s.Data.(*recorder); ok && rc.W >= 16 && rc.H >= 16 {
		r.linkRect.Store(&rc)
	}
}

func (linkApp) LinkAudio(s *linkSession, pcm []int16) {
	if r, ok := s.Data.(*recorder); ok && r.audio != nil {
		r.audio.Push(pcm)
	}
}

func (linkApp) LinkStop(s *linkSession) {
	if r, ok := s.Data.(*recorder); ok {
		r.stop.Store(true)
	}
	linkReqs <- &linkReq{s: s, stop: true}
	call(pPostMessageW, mainHwnd, WM_APP_LINK, 0, 0)
}

func startLinking() {
	srv, err := startLinkServer(linkApp{}, appVersion)
	if err != nil {
		logf("Link: couldn't start (%v)", err)
		return
	}
	linkSrv = srv
	if err := srv.WriteInfo(); err != nil {
		logf("Link: couldn't write %s (%v)", linkInfoPath(), err)
	}
	logf("Link: ready for MultiGridView on port %d", srv.Port())
}

func stopLinking() {
	if linkSrv == nil {
		return
	}
	linkSrv.Close()
	// Remove link.json only if it is still ours.
	if b, err := os.ReadFile(linkInfoPath()); err == nil && strings.Contains(string(b), linkSrv.token) {
		os.Remove(linkInfoPath())
	}
}

// onLinkMessage handles start/stop requests on the UI thread.
func onLinkMessage() {
	for {
		select {
		case req := <-linkReqs:
			if req.stop {
				if lr := links[req.s]; lr != nil && lr.stopAt.IsZero() {
					lr.stopAt = time.Now()
					logf("Link: %s stopped by MultiGridView", lr.feed)
				}
				continue
			}
			r, err := startLinkRecording(req.s, req.m)
			if err == nil {
				req.s.Data = r
			}
			req.resp <- err
			if err == nil {
				req.s.Send(linkMsg{Op: "started", Name: r.base})
			}
		default:
			return
		}
	}
}

func startLinkRecording(s *linkSession, m linkMsg) (*recorder, error) {
	hwnd := uintptr(m.Hwnd)
	if hwnd == 0 || call(pIsWindow, hwnd) == 0 {
		return nil, fmt.Errorf("Section Recorder couldn't find the MultiGridView window.")
	}
	if m.Rect == nil {
		return nil, fmt.Errorf("No tile position was sent.")
	}
	rc := m.Rect.Rect()
	cw, ch := clientSize(hwnd)
	if rc.W < 16 || rc.H < 16 || cw <= 0 || ch <= 0 {
		return nil, fmt.Errorf("The tile is too small to record.")
	}
	fps := fpsChoices[comboIdx(idFps, len(fpsChoices), 9)]
	dir := strings.TrimSpace(getText(ctl[idFolder]))
	if dir == "" {
		dir = defaultFolder()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("Section Recorder can't use its save folder (%v).", err)
	}
	driveDir := ""
	if isChecked(idDriveOn) {
		if d := strings.TrimSpace(getText(ctl[idDriveFolder])); d != "" && os.MkdirAll(d, 0o755) == nil {
			driveDir = d
		}
	}
	name := safeFileName(m.Feed)
	if name == "" {
		name = "MultiGridView"
	}
	r := &recorder{
		hwnd: hwnd, sel: rc, baseW: cw, baseH: ch, mode: ModeTopLeft,
		fps: fps, dir: dir, driveDir: driveDir, format: comboIdx(idFormat, len(formatNames), fmtMP4),
		base: "Recording_" + time.Now().Format("2006-01-02_15-04-05") + "_" + name,
		ow:   evenSize(rc.W), oh: evenSize(rc.H),
		done:     make(chan struct{}),
		audio:    newAudioFeed(m.Rate),
		feedName: m.Feed,
	}
	r.linkRect.Store(&rc)
	if isChecked(idAutoSave) {
		mins := autoSaveChoices[comboIdx(idAutoSaveMin, len(autoSaveChoices), 2)]
		r.segFrames = int64(mins) * 60 * int64(fps)
		r.split = true
	}
	links[s] = &linkRec{s: s, r: r, feed: m.Feed, started: time.Now()}
	go r.run()
	keepMinimized = isChecked(idKeepMin)
	if keepMinimized && call(pIsIconic, hwnd) != 0 {
		ghost(hwnd)
	}
	call(pSetTimer, mainHwnd, linkTimerID, 1000, 0)
	logf("Link: recording %s (%dx%d at %d,%d, sound %d Hz) as %s", m.Feed, rc.W, rc.H, rc.X, rc.Y, m.Rate, r.base)
	updateLinkStatus()
	return r, nil
}

// onLinkTimer sends each linked recording's progress to MultiGridView and
// gives up on any that won't finish after Stop.
func onLinkTimer() {
	for s, lr := range links {
		r := lr.r
		if isDone(r) {
			finishLink(lr)
			continue
		}
		if !lr.stopAt.IsZero() && time.Since(lr.stopAt) > hangTimeout {
			logf("Link: %s didn't finish %v after Stop (encoder: %s); giving up", lr.feed, hangTimeout, r.encoder)
			if r.format == fmtMP4 && r.encoder != "ffmpeg" && r.encoder != "" {
				skipMP4(r.mp4Start, true)
				saveSettings(currentSettings())
			}
			r.err = "The video encoder stopped responding while finishing the file."
			finishLink(lr)
			continue
		}
		peak, got := r.audio.TakePeak()
		sound := got && peak > 30
		paused := r.paused.Load()
		s.Send(linkMsg{Op: "status", Seconds: r.seconds(), Sound: &sound, Paused: &paused})
	}
	if len(links) == 0 {
		call(pKillTimer, mainHwnd, linkTimerID)
	}
	updateLinkStatus()
}

// finishLink tells MultiGridView the recording is saved and forgets it.
func finishLink(lr *linkRec) {
	delete(links, lr.s)
	r := lr.r
	files := r.fileList()
	msg := linkMsg{Op: "stopped", Files: files, Error: r.err}
	if r.err == "" && r.note != "" {
		msg.Message = r.note
	}
	lr.s.Send(msg)
	lr.s.Close()
	if len(files) > 0 {
		lastPath = files[len(files)-1]
		enable(ctl[idShow], true)
	}
	if !recording() {
		where := "Saved"
		if len(files) > 0 && r.driveDir != "" && strings.HasPrefix(files[0], r.driveDir) {
			where = "Saved to Google Drive"
		}
		switch {
		case r.err != "":
			setText(ctl[idStatus], "MultiGridView feed "+lr.feed+": "+strings.SplitN(r.err, "\n", 2)[0])
		case len(files) > 0:
			setText(ctl[idStatus], fmt.Sprintf("%s: MultiGridView feed %s (%s)", where, lr.feed, filepath.Base(files[0])))
		}
	}
	if !isAnyRecording() {
		unghostAll(true)
	}
	logf("Link: %s finished, %d file(s) %s", lr.feed, len(files), r.err)
}

func isAnyRecording() bool { return recording() || len(links) > 0 }

// updateLinkStatus shows linked recordings in the status line when the app
// isn't making its own recording.
func updateLinkStatus() {
	if recording() || len(links) == 0 {
		return
	}
	var parts []string
	for _, lr := range links {
		s := lr.r.seconds()
		parts = append(parts, fmt.Sprintf("%s %02d:%02d:%02d", lr.feed, s/3600, s%3600/60, s%60))
	}
	sort.Strings(parts)
	setText(ctl[idStatus], "●  Recording from MultiGridView:  "+strings.Join(parts, ",  "))
}

// stopAllLinks stops linked recordings (app closing) and waits for them.
func stopAllLinks() {
	for _, lr := range links {
		lr.r.stop.Store(true)
	}
	deadline := time.After(hangTimeout)
wait:
	for _, lr := range links {
		select {
		case <-lr.r.done:
		case <-deadline:
			break wait
		}
	}
	for _, lr := range links {
		finishLink(lr)
	}
}
