//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

// Keep recording when the source app is minimized.
//
// Windows stops drawing minimized windows, so there is nothing to capture.
// Instead, when a recorded window is minimized we put it straight back,
// but invisible (layered with alpha 1) and click-through, so to the user it
// is gone, while Windows keeps drawing it. It also stays on top, so apps
// that pause when covered (browsers, Electron apps) keep drawing too.
// Clicking its taskbar button (or Alt+Tab) brings it back to normal.
// When recording ends it is minimized again, as the user left it.

var (
	pSetWindowLongPtrW          = user32.NewProc("SetWindowLongPtrW")
	pSetLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")
	pGetLayeredWindowAttributes = user32.NewProc("GetLayeredWindowAttributes")
	pSetWinEventHook            = user32.NewProc("SetWinEventHook")
	pUnhookWinEvent             = user32.NewProc("UnhookWinEvent")
	pRedrawWindow               = user32.NewProc("RedrawWindow")
	pShowWindowAsync            = user32.NewProc("ShowWindowAsync")
)

const (
	gwlExStyle         = ^uintptr(19) // GWL_EXSTYLE (-20)
	wsExLayered        = 0x00080000
	wsExTransparent    = 0x00000020
	wsExTopmost        = 0x00000008
	lwaAlpha           = 0x2
	eventForeground    = 0x0003
	eventMinimizeStart = 0x0016
	swShowNoActivate   = 4
	swShowMinNoActive  = 7
	swpNoMove          = 0x2
	swpNoSize          = 0x1
	swpNoActivate      = 0x10
	swpFrameChanged    = 0x20
	ghostTimerID       = 3
)

type ghostState struct {
	Hwnd       uint64 `json:"hwnd"`
	ExStyle    uint64 `json:"exStyle"`
	HadLayered bool   `json:"hadLayered"`
	Key        uint32 `json:"key"`
	Alpha      uint8  `json:"alpha"`
	Flags      uint32 `json:"flags"`
}

var (
	ghosts        = map[uintptr]*ghostState{}
	ghostPending  = map[uintptr]time.Time{}
	ghostHooks    []uintptr
	keepMinimized = true
)

func ghostFile() string { return filepath.Join(filepath.Dir(settingsPath()), "hidden-windows.json") }

func saveGhosts() {
	if len(ghosts) == 0 {
		os.Remove(ghostFile())
		return
	}
	var list []*ghostState
	for _, g := range ghosts {
		list = append(list, g)
	}
	b, _ := json.Marshal(list)
	os.MkdirAll(filepath.Dir(ghostFile()), 0o755)
	os.WriteFile(ghostFile(), b, 0o644)
}

func isGhosted(hwnd uintptr) bool { _, ok := ghosts[hwnd]; return ok }

// ghost hides a window while keeping it drawn (see top of file).
func ghost(hwnd uintptr) {
	if hwnd == 0 || isGhosted(hwnd) || call(pIsWindow, hwnd) == 0 {
		return
	}
	ex := call(pGetWindowLongPtrW, hwnd, gwlExStyle)
	g := &ghostState{Hwnd: uint64(hwnd), ExStyle: uint64(ex), HadLayered: ex&wsExLayered != 0}
	if g.HadLayered {
		var key uint32
		var alpha uint8
		var flags uint32
		call(pGetLayeredWindowAttributes, hwnd, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&alpha)), uintptr(unsafe.Pointer(&flags)))
		g.Key, g.Alpha, g.Flags = key, alpha, flags
	}
	ghosts[hwnd] = g
	saveGhosts() // so it can be restored even if this app crashes

	call(pSetWindowLongPtrW, hwnd, gwlExStyle, ex|wsExLayered|wsExTransparent)
	call(pSetLayeredWindowAttributes, hwnd, 0, 1, lwaAlpha)
	call(pSetWindowPos, hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	if call(pIsIconic, hwnd) != 0 {
		call(pShowWindowAsync, hwnd, swShowNoActivate)
	}
	logf("Hidden window %#x while recording (was minimized)", hwnd)
}

// unghost makes a hidden window normal again; minimize puts it back to
// minimized (as the user left it).
func unghost(hwnd uintptr, minimize bool) {
	g, ok := ghosts[hwnd]
	if !ok {
		return
	}
	delete(ghosts, hwnd)
	saveGhosts()
	restoreGhost(g, minimize)
}

func restoreGhost(g *ghostState, minimize bool) {
	hwnd := uintptr(g.Hwnd)
	if call(pIsWindow, hwnd) == 0 {
		return
	}
	call(pSetWindowLongPtrW, hwnd, gwlExStyle, uintptr(g.ExStyle))
	if g.HadLayered {
		call(pSetLayeredWindowAttributes, hwnd, uintptr(g.Key), uintptr(g.Alpha), uintptr(g.Flags))
	}
	after := hwndNoTopmost
	if g.ExStyle&wsExTopmost != 0 {
		after = hwndTopmost
	}
	call(pSetWindowPos, hwnd, after, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpFrameChanged)
	call(pRedrawWindow, hwnd, 0, 0, 0x1|0x4|0x80|0x400) // INVALIDATE|ERASE|ALLCHILDREN|FRAME
	if minimize {
		call(pShowWindowAsync, hwnd, swShowMinNoActive)
	}
	logf("Restored window %#x (minimize=%v)", hwnd, minimize)
}

func unghostAll(minimize bool) {
	for h := range ghosts {
		unghost(h, minimize)
	}
}

// restoreLeftoverGhosts fixes windows left hidden if this app crashed.
func restoreLeftoverGhosts() {
	b, err := os.ReadFile(ghostFile())
	if err != nil {
		return
	}
	var list []*ghostState
	json.Unmarshal(b, &list)
	for _, g := range list {
		hwnd := uintptr(g.Hwnd)
		if call(pIsWindow, hwnd) == 0 {
			continue
		}
		if ex := call(pGetWindowLongPtrW, hwnd, gwlExStyle); ex&(wsExLayered|wsExTransparent) == wsExLayered|wsExTransparent {
			restoreGhost(g, false)
		}
	}
	os.Remove(ghostFile())
}

// isRecordedWindow reports whether hwnd is a source being recorded now.
func isRecordedWindow(hwnd uintptr) bool {
	for _, r := range recs {
		if r.hwnd == hwnd && !r.stop.Load() {
			return true
		}
	}
	for _, lr := range links {
		if lr.r.hwnd == hwnd && !lr.r.stop.Load() {
			return true
		}
	}
	return false
}

func winEventProc(hook, event, hwnd, idObject, idChild, thread, ms uintptr) uintptr {
	if int32(idObject) != 0 || hwnd == 0 { // OBJID_WINDOW only
		return 0
	}
	switch uint32(event) {
	case eventMinimizeStart:
		// (a hidden window can be minimized again too, e.g. by Win+D)
		if keepMinimized && isRecordedWindow(hwnd) {
			ghostPending[hwnd] = time.Now()
			call(pSetTimer, mainHwnd, ghostTimerID, 120, 0)
		}
	case eventForeground:
		if isGhosted(hwnd) { // clicked on the taskbar / Alt+Tab: show it again
			unghost(hwnd, false)
		}
	}
	return 0
}

// onGhostTimer runs shortly after a minimize, once Windows has finished it.
func onGhostTimer() {
	for h := range ghostPending {
		delete(ghostPending, h)
		if !isRecordedWindow(h) || call(pIsIconic, h) == 0 {
			continue
		}
		if isGhosted(h) {
			call(pShowWindowAsync, h, swShowNoActivate) // keep it drawn
		} else {
			ghost(h)
		}
	}
	call(pKillTimer, mainHwnd, ghostTimerID)
}

func installGhostHooks() {
	cb := syscall.NewCallback(winEventProc)
	for _, ev := range []uintptr{eventForeground, eventMinimizeStart} {
		// WINEVENT_OUTOFCONTEXT | WINEVENT_SKIPOWNPROCESS
		if h := call(pSetWinEventHook, ev, ev, 0, cb, 0, 0, 0x0|0x2); h != 0 {
			ghostHooks = append(ghostHooks, h)
		}
	}
}

func removeGhostHooks() {
	for _, h := range ghostHooks {
		call(pUnhookWinEvent, h)
	}
	ghostHooks = nil
}
