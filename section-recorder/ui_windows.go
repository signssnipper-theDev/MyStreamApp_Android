//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// ---------------------------------------------------------------------------
// App state
// ---------------------------------------------------------------------------
type winItem struct {
	hwnd  uintptr
	title string
}

// source is one thing to record: an app window and a section of it.
type source struct {
	hwnd         uintptr
	title        string
	haveSel      bool
	sel          Rect
	baseW, baseH int
	mode         Mode
}

const maxSources = 8

const (
	idWinCombo = 101 + iota
	idRefresh
	idSelect
	idMode
	idFps
	idFolder
	idBrowse
	idStart
	idPause
	idStop
	idShow
	idTop
	idSelLabel
	idStatus
	idDriveOn
	idDriveFolder
	idDriveBrowse
	idDriveDetect
	idFormat
	idAutoSave
	idAutoSaveMin
	idAutoStop
	idTrigger
	idWatchLabel
	idChooseArea
	idSaveTarget
	idHold
	idSens
	idTest
	idKeepMin
	idSrcCombo
	idAddSrc
	idRemoveSrc
	idVersion
)

const readyText = "Ready   ·   Hotkeys: Ctrl+Alt+R start/stop, Ctrl+Alt+P pause, Ctrl+Alt+H show hidden apps"

// Main window size, in 96-dpi pixels.
const mainW, mainH = 540, 640

var (
	hInst                          uintptr
	mainHwnd, pickerHwnd           uintptr
	fontNormal, fontBold           uintptr
	dpi                            = 96
	ctl                            = map[int]uintptr{}
	windows                        []winItem
	sources                        = []*source{{}}
	cur                            int
	recs                           []*recorder
	lastPath                       string
	enumCB                         uintptr
	arrowCursor, crossCur, handCur uintptr
	appIcon                        uintptr
	stopPressedAt                  time.Time

	// auto-stop
	targetThumb []uint8
	targetSize  Rect   // the area the target screen was saved from
	targetBase  [2]int // window size then
	watchArea   *Rect  // custom area to watch (source 1), nil = the recorded section
	watchBase   [2]int // window size when the area was chosen
)

func sc(v int) int { return v * dpi / 96 }

func curSource() *source {
	if cur >= 0 && cur < len(sources) {
		return sources[cur]
	}
	return nil
}

func recording() bool { return len(recs) > 0 }

func addCtl(parent uintptr, class, text string, style, ex uintptr, x, y, w, h, id int, font uintptr) uintptr {
	hw := call(pCreateWindowExW, ex,
		uintptr(unsafe.Pointer(wp(class))), uintptr(unsafe.Pointer(wp(text))),
		WS_CHILD|WS_VISIBLE|style,
		uintptr(sc(x)), uintptr(sc(y)), uintptr(sc(w)), uintptr(sc(h)),
		parent, uintptr(id), hInst, 0)
	call(pSendMessageW, hw, WM_SETFONT, font, 1)
	if parent == mainHwnd && id != 0 {
		ctl[id] = hw
	}
	return hw
}

func fillCombo(id int, items []string) {
	for _, s := range items {
		call(pSendMessageW, ctl[id], CB_ADDSTRING, 0, uintptr(unsafe.Pointer(wp(s))))
	}
}

func setCombo(id, i int) { call(pSendMessageW, ctl[id], CB_SETCURSEL, uintptr(i), 0) }

// comboIdx returns a combo box's selection, or def if it's out of range.
func comboIdx(id, n, def int) int {
	i := int(call(pSendMessageW, ctl[id], CB_GETCURSEL, 0, 0))
	if i < 0 || i >= n {
		return def
	}
	return i
}

// ---------------------------------------------------------------------------
// Main window
// ---------------------------------------------------------------------------
func buildMainUI() {
	h := mainHwnd
	const dd = CBS_DROPDOWNLIST | WS_VSCROLL | WS_TABSTOP
	addCtl(h, "STATIC", "1.  Source", 0, 0, 12, 10, 200, 18, 0, fontBold)
	addCtl(h, "COMBOBOX", "", dd, 0, 12, 32, 300, 300, idSrcCombo, fontNormal)
	addCtl(h, "BUTTON", "+ Add source", WS_TABSTOP, 0, 320, 31, 110, 27, idAddSrc, fontNormal)
	addCtl(h, "BUTTON", "Remove", WS_TABSTOP, 0, 436, 31, 92, 27, idRemoveSrc, fontNormal)
	addCtl(h, "COMBOBOX", "", dd, 0, 12, 66, 418, 320, idWinCombo, fontNormal)
	addCtl(h, "BUTTON", "Refresh", WS_TABSTOP, 0, 436, 65, 92, 27, idRefresh, fontNormal)

	addCtl(h, "STATIC", "2.  Section", 0, 0, 12, 104, 200, 18, 0, fontBold)
	addCtl(h, "BUTTON", "Select section...", WS_TABSTOP, 0, 12, 126, 130, 28, idSelect, fontNormal)
	addCtl(h, "STATIC", "No section selected", SS_ENDELLIPSIS, 0, 150, 132, 150, 20, idSelLabel, fontNormal)
	addCtl(h, "COMBOBOX", "", dd, 0, 304, 128, 224, 220, idMode, fontNormal)

	addCtl(h, "STATIC", "3.  Settings", 0, 0, 12, 166, 200, 18, 0, fontBold)
	addCtl(h, "STATIC", "Frames per second:", 0, 0, 12, 192, 118, 20, 0, fontNormal)
	addCtl(h, "COMBOBOX", "", dd, 0, 132, 188, 64, 300, idFps, fontNormal)
	addCtl(h, "STATIC", "Format:", 0, 0, 212, 192, 50, 20, 0, fontNormal)
	addCtl(h, "COMBOBOX", "", dd, 0, 262, 188, 266, 120, idFormat, fontNormal)
	addCtl(h, "BUTTON", "Auto-save every", BS_AUTOCHECKBOX|WS_TABSTOP, 0, 12, 222, 118, 22, idAutoSave, fontNormal)
	addCtl(h, "COMBOBOX", "", dd, 0, 132, 220, 80, 220, idAutoSaveMin, fontNormal)
	addCtl(h, "BUTTON", "Keep this window on top", BS_AUTOCHECKBOX|WS_TABSTOP, 0, 232, 222, 200, 22, idTop, fontNormal)
	addCtl(h, "BUTTON", "Keep recording when the app is minimized", BS_AUTOCHECKBOX|WS_TABSTOP, 0, 12, 250, 300, 22, idKeepMin, fontNormal)
	addCtl(h, "BUTTON", "Test MP4", WS_TABSTOP, 0, 436, 247, 92, 27, idTest, fontNormal)
	addCtl(h, "STATIC", "Record to:", 0, 0, 12, 286, 64, 20, 0, fontNormal)
	addCtl(h, "EDIT", "", ES_AUTOHSCROLL|WS_TABSTOP, WS_EX_CLIENTEDGE, 80, 282, 350, 25, idFolder, fontNormal)
	addCtl(h, "BUTTON", "Browse...", WS_TABSTOP, 0, 436, 281, 92, 27, idBrowse, fontNormal)

	addCtl(h, "STATIC", "4.  Google Drive", 0, 0, 12, 320, 200, 18, 0, fontBold)
	addCtl(h, "BUTTON", "When a recording finishes, move it to my Google Drive folder", BS_AUTOCHECKBOX|WS_TABSTOP, 0,
		12, 342, 516, 22, idDriveOn, fontNormal)
	addCtl(h, "STATIC", "Drive folder:", 0, 0, 12, 376, 70, 20, 0, fontNormal)
	addCtl(h, "EDIT", "", ES_AUTOHSCROLL|WS_TABSTOP, WS_EX_CLIENTEDGE, 86, 372, 260, 25, idDriveFolder, fontNormal)
	addCtl(h, "BUTTON", "Browse...", WS_TABSTOP, 0, 352, 371, 84, 27, idDriveBrowse, fontNormal)
	addCtl(h, "BUTTON", "Detect", WS_TABSTOP, 0, 442, 371, 86, 27, idDriveDetect, fontNormal)

	addCtl(h, "STATIC", "5.  Auto-stop", 0, 0, 12, 410, 200, 18, 0, fontBold)
	addCtl(h, "BUTTON", "Stop recording when", BS_AUTOCHECKBOX|WS_TABSTOP, 0, 12, 434, 148, 22, idAutoStop, fontNormal)
	addCtl(h, "COMBOBOX", "", dd, 0, 162, 432, 366, 200, idTrigger, fontNormal)
	addCtl(h, "STATIC", "Watch:", 0, 0, 12, 468, 50, 20, 0, fontNormal)
	addCtl(h, "STATIC", "", SS_ENDELLIPSIS, 0, 62, 468, 244, 20, idWatchLabel, fontNormal)
	addCtl(h, "BUTTON", "Choose area...", WS_TABSTOP, 0, 310, 463, 106, 27, idChooseArea, fontNormal)
	addCtl(h, "BUTTON", "Save target screen...", WS_TABSTOP, 0, 380, 463, 148, 27, idSaveTarget, fontNormal)
	addCtl(h, "STATIC", "Must last:", 0, 0, 12, 502, 64, 20, 0, fontNormal)
	addCtl(h, "COMBOBOX", "", dd, 0, 80, 498, 90, 220, idHold, fontNormal)
	addCtl(h, "STATIC", "Sensitivity:", 0, 0, 190, 502, 70, 20, 0, fontNormal)
	addCtl(h, "COMBOBOX", "", dd, 0, 262, 498, 100, 120, idSens, fontNormal)

	addCtl(h, "BUTTON", "Start", WS_TABSTOP, 0, 12, 540, 116, 34, idStart, fontBold)
	addCtl(h, "BUTTON", "Pause", WS_TABSTOP, 0, 136, 540, 116, 34, idPause, fontNormal)
	addCtl(h, "BUTTON", "Stop", WS_TABSTOP, 0, 260, 540, 116, 34, idStop, fontNormal)
	addCtl(h, "BUTTON", "Show file", WS_TABSTOP, 0, 412, 540, 116, 34, idShow, fontNormal)

	addCtl(h, "STATIC", readyText, SS_ENDELLIPSIS, 0, 12, 586, 516, 22, idStatus, fontBold)
	addCtl(h, "STATIC", "v"+appVersion, SS_RIGHT, 0, 428, 614, 100, 18, idVersion, fontNormal)

	fillCombo(idMode, modeNames)
	for _, f := range fpsChoices {
		call(pSendMessageW, ctl[idFps], CB_ADDSTRING, 0, uintptr(unsafe.Pointer(wp(fmt.Sprint(f)))))
	}
	fillCombo(idFormat, formatNames)
	fillCombo(idAutoSaveMin, autoSaveNames)
	fillCombo(idTrigger, triggerNames)
	fillCombo(idHold, holdNames)
	fillCombo(idSens, sensNames)
	call(pSendMessageW, ctl[idWinCombo], CB_SETDROPWIDTH, uintptr(sc(560)), 0)

	// Restore saved settings
	s := loadSettings()
	if s.SaveFolder == "" {
		s.SaveFolder = defaultFolder()
	}
	setText(ctl[idFolder], s.SaveFolder)
	fi := fpsDefault
	for i, f := range fpsChoices {
		if f == s.FPS {
			fi = i
		}
	}
	setCombo(idFps, fi)
	if s.Mode < 0 || s.Mode >= len(modeNames) {
		s.Mode = 0
	}
	sources[0].mode = Mode(s.Mode)
	setCombo(idMode, s.Mode)
	setCombo(idFormat, min(max(s.Format, 0), len(formatNames)-1))
	setCheck(idAutoSave, s.AutoSave)
	setCombo(idAutoSaveMin, min(max(s.AutoSaveIdx, 0), len(autoSaveNames)-1))
	if s.KeepOnTop {
		setCheck(idTop, true)
		toggleTop()
	}
	setCheck(idKeepMin, !s.KeepMinimizedOff)
	setText(ctl[idDriveFolder], s.DriveFolder)
	setCheck(idDriveOn, s.DriveEnabled)
	setCheck(idAutoStop, s.AutoStop)
	setCombo(idTrigger, min(max(s.Trigger, 0), len(triggerNames)-1))
	setCombo(idHold, min(max(s.HoldIdx, 0), len(holdNames)-1))
	setCombo(idSens, min(max(s.Sens, 0), len(sensNames)-1))
	targetThumb = decodeThumb(s.Target)
	for _, i := range s.BadMP4 {
		skipMP4(i, true)
	}

	updateAutoStopUI()
	enable(ctl[idPause], false)
	enable(ctl[idStop], false)
	enable(ctl[idShow], false)
	refreshSourceCombo()
}

func defaultFolder() string {
	home := os.Getenv("USERPROFILE")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, "Videos", "Section Recordings")
}

func enumProc(hwnd, _ uintptr) uintptr {
	if hwnd == mainHwnd || hwnd == pickerHwnd || call(pIsWindowVisible, hwnd) == 0 || isCloaked(hwnd) {
		return 1
	}
	exStyle := call(pGetWindowLongPtrW, hwnd, ^uintptr(19)) // GWL_EXSTYLE (-20)
	if exStyle&WS_EX_TOOLWINDOW != 0 && !isGhosted(hwnd) {
		return 1
	}
	title := strings.TrimSpace(getText(hwnd))
	if title == "" {
		return 1
	}
	if call(pIsIconic, hwnd) == 0 {
		if w, h := clientSize(hwnd); w < 40 || h < 40 {
			return 1
		}
	}
	windows = append(windows, winItem{hwnd, title})
	return 1
}

// sourceName is the name of a source in the source list.
func sourceName(i int) string {
	s := sources[i]
	t := "(pick a window)"
	if s.hwnd != 0 {
		t = s.title
		if r := []rune(t); len(r) > 40 {
			t = string(r[:37]) + "..."
		}
	}
	return fmt.Sprintf("Source %d: %s", i+1, t)
}

func refreshSourceCombo() {
	cb := ctl[idSrcCombo]
	call(pSendMessageW, cb, CB_RESETCONTENT, 0, 0)
	for i := range sources {
		call(pSendMessageW, cb, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(wp(sourceName(i)))))
	}
	call(pSendMessageW, cb, CB_SETCURSEL, uintptr(cur), 0)
	enable(ctl[idAddSrc], !recording() && len(sources) < maxSources)
	enable(ctl[idRemoveSrc], !recording() && len(sources) > 1)
}

// showSource shows source i's window, section and resize behaviour.
func showSource(i int) {
	cur = min(max(i, 0), len(sources)-1)
	call(pSendMessageW, ctl[idSrcCombo], CB_SETCURSEL, uintptr(cur), 0)
	s := sources[cur]
	found := -1
	for k, w := range windows {
		if w.hwnd == s.hwnd {
			found = k
		}
	}
	call(pSendMessageW, ctl[idWinCombo], CB_SETCURSEL, uintptr(found), 0) // -1 clears it
	setCombo(idMode, int(s.mode))
	updateSelLabel()
	updateAutoStopUI()
}

func updateSelLabel() {
	s := curSource()
	if s != nil && s.haveSel {
		setText(ctl[idSelLabel], fmt.Sprintf("%d x %d at (%d, %d)", s.sel.W, s.sel.H, s.sel.X, s.sel.Y))
	} else {
		setText(ctl[idSelLabel], "No section selected")
	}
}

func addSource() {
	if recording() || len(sources) >= maxSources {
		return
	}
	m := Mode(comboIdx(idMode, len(modeNames), 0))
	sources = append(sources, &source{mode: m})
	cur = len(sources) - 1
	refreshSourceCombo()
	showSource(cur)
	setText(ctl[idStatus], fmt.Sprintf("Added source %d: pick its window and select a section.", cur+1))
}

func removeSource() {
	if recording() || len(sources) <= 1 {
		return
	}
	if cur == 0 {
		watchArea = nil // the custom watch area belongs to source 1
	}
	sources = append(sources[:cur:cur], sources[cur+1:]...)
	if cur >= len(sources) {
		cur = len(sources) - 1
	}
	refreshSourceCombo()
	showSource(cur)
}

func onSourcePicked() {
	i := int(call(pSendMessageW, ctl[idSrcCombo], CB_GETCURSEL, 0, 0))
	if i >= 0 && i < len(sources) {
		showSource(i)
	}
}

func refreshWindows() {
	windows = windows[:0]
	call(pEnumWindows, enumCB, 0)
	cb := ctl[idWinCombo]
	call(pSendMessageW, cb, CB_RESETCONTENT, 0, 0)
	for _, w := range windows {
		t := w.title
		if r := []rune(t); len(r) > 90 {
			t = string(r[:87]) + "..."
		}
		call(pSendMessageW, cb, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(wp(t))))
	}
	// Forget windows that are gone.
	for _, s := range sources {
		if s.hwnd != 0 && call(pIsWindow, s.hwnd) == 0 {
			s.hwnd, s.title, s.haveSel = 0, "", false
		}
	}
	refreshSourceCombo()
	showSource(cur)
}

func onWindowPicked() {
	i := int(call(pSendMessageW, ctl[idWinCombo], CB_GETCURSEL, 0, 0))
	s := curSource()
	if i < 0 || i >= len(windows) || s == nil {
		return
	}
	if windows[i].hwnd != s.hwnd {
		s.hwnd = windows[i].hwnd
		s.haveSel = false
		if cur == 0 {
			watchArea = nil
		}
	}
	s.title = windows[i].title
	updateSelLabel()
	updateAutoStopUI()
	refreshSourceCombo()
}

// checkWindow makes sure a source's window still exists.
func checkWindow(s *source, name string) bool {
	if s.hwnd == 0 {
		msgBox("Pick the app window for "+name+" first.", MB_ICONINFO)
		return false
	}
	if call(pIsWindow, s.hwnd) == 0 {
		msgBox("The window for "+name+" is gone. Click Refresh and pick it again.", MB_ICONWARNING)
		refreshWindows()
		return false
	}
	return true
}

func browseFolder(id int, title string) {
	var name [260]uint16
	bi := BROWSEINFOW{
		HwndOwner:      mainHwnd,
		PszDisplayName: &name[0],
		LpszTitle:      wp(title),
		UlFlags:        0x1 | 0x40, // BIF_RETURNONLYFSDIRS | BIF_NEWDIALOGSTYLE
	}
	pidl := call(pSHBrowseForFolderW, uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return
	}
	var path [1024]uint16
	if call(pSHGetPathFromIDListW, pidl, uintptr(unsafe.Pointer(&path[0]))) != 0 {
		setText(ctl[id], syscall.UTF16ToString(path[:]))
	}
	call(pCoTaskMemFree, pidl)
}

// updateAutoStopUI enables the auto-stop controls that apply and describes
// what is watched.
func updateAutoStopUI() {
	trig := comboIdx(idTrigger, len(triggerNames), 0)
	on := isChecked(idAutoStop) && !recording()
	for _, id := range []int{idTrigger, idHold, idSens} {
		enable(ctl[id], on)
	}
	isTarget := trig == trigTarget
	call(pShowWindow, ctl[idSaveTarget], b2i(isTarget)*5)
	call(pShowWindow, ctl[idChooseArea], b2i(!isTarget)*5)
	enable(ctl[idSaveTarget], on)
	enable(ctl[idChooseArea], on)
	of := ""
	if len(sources) > 1 {
		of = " (source 1)"
	}
	switch {
	case isTarget && targetThumb != nil && targetSize.W > 0:
		setText(ctl[idWatchLabel], fmt.Sprintf("Target screen (%d x %d)%s", targetSize.W, targetSize.H, of))
	case isTarget && targetThumb != nil:
		setText(ctl[idWatchLabel], "Target screen saved"+of)
	case isTarget:
		setText(ctl[idWatchLabel], "No target screen saved yet")
	case watchArea != nil:
		setText(ctl[idWatchLabel], fmt.Sprintf("Custom area (%d x %d)%s", watchArea.W, watchArea.H, of))
	default:
		setText(ctl[idWatchLabel], "The recorded section"+of)
	}
}

func b2i(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

func currentSettings() settings {
	s := settings{
		SaveFolder:       strings.TrimSpace(getText(ctl[idFolder])),
		FPS:              fpsChoices[comboIdx(idFps, len(fpsChoices), fpsDefault)],
		Mode:             comboIdx(idMode, len(modeNames), 0),
		KeepOnTop:        isChecked(idTop),
		DriveEnabled:     isChecked(idDriveOn),
		DriveFolder:      strings.TrimSpace(getText(ctl[idDriveFolder])),
		Format:           comboIdx(idFormat, len(formatNames), fmtMP4),
		AutoSave:         isChecked(idAutoSave),
		AutoSaveIdx:      comboIdx(idAutoSaveMin, len(autoSaveChoices), 2),
		AutoStop:         isChecked(idAutoStop),
		Trigger:          comboIdx(idTrigger, len(triggerNames), 0),
		HoldIdx:          comboIdx(idHold, len(holdChoices), 2),
		Sens:             comboIdx(idSens, len(sensNames), 1),
		KeepMinimizedOff: !isChecked(idKeepMin),
	}
	if targetThumb != nil {
		s.Target = encodeThumb(targetThumb)
	}
	for i := range mp4Strategies {
		if isSkippedMP4(i) {
			s.BadMP4 = append(s.BadMP4, i)
		}
	}
	return s
}

func detectDrive() bool {
	d := detectDriveFolder()
	if d == "" {
		msgBox("Couldn't find Google Drive on this PC.\n\n"+
			"1. Install Google Drive for desktop from google.com/drive/download and sign in.\n"+
			"2. Click Detect again (or Browse... and pick a folder inside \"My Drive\").", MB_ICONINFO)
		return false
	}
	setText(ctl[idDriveFolder], d)
	saveSettings(currentSettings())
	return true
}

func onDriveToggle() {
	if isChecked(idDriveOn) && strings.TrimSpace(getText(ctl[idDriveFolder])) == "" {
		if !detectDrive() {
			setCheck(idDriveOn, false)
		}
	}
	saveSettings(currentSettings())
}

func setRecordingUI(on bool) {
	for _, id := range []int{idWinCombo, idRefresh, idSelect, idMode, idFps, idFolder, idBrowse, idFormat,
		idAutoSave, idAutoSaveMin, idDriveOn, idDriveFolder, idDriveBrowse, idDriveDetect, idAutoStop, idTest, idKeepMin} {
		enable(ctl[id], !on)
	}
	refreshSourceCombo()
	updateAutoStopUI()
	enable(ctl[idStart], !on)
	enable(ctl[idPause], on)
	enable(ctl[idStop], on)
	setText(ctl[idPause], "Pause")
	if on {
		enable(ctl[idShow], false)
	}
}

// ---------------------------------------------------------------------------
// Recording
// ---------------------------------------------------------------------------
func startRecording() {
	if recording() || pickerHwnd != 0 {
		return
	}
	for i, s := range sources {
		name := "recording"
		if len(sources) > 1 {
			name = fmt.Sprintf("source %d", i+1)
		}
		if !checkWindow(s, name) {
			showSource(i)
			return
		}
		if !s.haveSel {
			showSource(i)
			msgBox("Select the section to record for "+name+" first (click \"Select section...\").", MB_ICONINFO)
			return
		}
	}
	fps := fpsChoices[comboIdx(idFps, len(fpsChoices), fpsDefault)]
	dir := strings.TrimSpace(getText(ctl[idFolder]))
	if dir == "" {
		dir = defaultFolder()
		setText(ctl[idFolder], dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		msgBox("Can't use that folder:\n"+err.Error(), MB_ICONWARNING)
		return
	}
	driveDir := ""
	if isChecked(idDriveOn) {
		driveDir = strings.TrimSpace(getText(ctl[idDriveFolder]))
		if driveDir == "" {
			msgBox("Pick your Google Drive folder first (click Detect or Browse...), or untick the Google Drive option.", MB_ICONINFO)
			return
		}
		if err := os.MkdirAll(driveDir, 0o755); err != nil {
			msgBox("Can't reach the Google Drive folder:\n"+driveDir+"\n\n"+err.Error()+
				"\n\nIs Google Drive for desktop running and signed in?", MB_ICONWARNING)
			return
		}
	}
	var w *watcher
	if isChecked(idAutoStop) {
		trig := comboIdx(idTrigger, len(triggerNames), 0)
		if trig == trigTarget && targetThumb == nil {
			msgBox("Save the target screen first: when the screen you're waiting for is showing, "+
				"click \"Save target screen...\" and select it.\n\nOr untick Auto-stop.", MB_ICONINFO)
			return
		}
		w = newWatcher(trig, holdChoices[comboIdx(idHold, len(holdChoices), 2)],
			comboIdx(idSens, len(sensNames), 1), targetThumb, time.Now())
	}
	saveSettings(currentSettings())
	keepMinimized = isChecked(idKeepMin)

	format := comboIdx(idFormat, len(formatNames), fmtMP4)
	base := "Recording_" + time.Now().Format("2006-01-02_15-04-05")
	var segFrames int64
	split := isChecked(idAutoSave)
	if split {
		segFrames = int64(autoSaveChoices[comboIdx(idAutoSaveMin, len(autoSaveChoices), 2)]) * 60 * int64(fps)
	}
	recs = nil
	for i, s := range sources {
		b := base
		if len(sources) > 1 {
			b += fmt.Sprintf("_S%d", i+1)
		}
		r := &recorder{
			hwnd: s.hwnd, sel: s.sel, baseW: s.baseW, baseH: s.baseH, mode: s.mode,
			fps: fps, dir: dir, driveDir: driveDir, format: format, base: b,
			ow: evenSize(s.sel.W), oh: evenSize(s.sel.H), index: i + 1,
			segFrames: segFrames, split: split,
			done: make(chan struct{}),
		}
		if i == 0 && w != nil {
			r.watch = w
			if w.trigger == trigTarget && targetSize.W > 0 {
				a := targetSize
				r.watchArea, r.watchBase = &a, targetBase
			} else if w.trigger != trigTarget && watchArea != nil {
				a := *watchArea
				r.watchArea, r.watchBase = &a, watchBase
			}
		}
		recs = append(recs, r)
	}
	for _, r := range recs {
		go r.run()
	}
	logf("Started recording %d source(s) at %d fps, format %d", len(recs), fps, format)
	stopPressedAt = time.Time{}
	setRecordingUI(true)
	call(pSetTimer, mainHwnd, statusTimerID, 500, 0)
	updateStatus()
	if keepMinimized {
		for _, r := range recs {
			if call(pIsIconic, r.hwnd) != 0 {
				ghost(r.hwnd)
			}
		}
	}
}

func togglePause() {
	if !recording() || recs[0].stop.Load() {
		return
	}
	p := !recs[0].paused.Load()
	for _, r := range recs {
		r.paused.Store(p)
	}
	if p {
		setText(ctl[idPause], "Resume")
	} else {
		setText(ctl[idPause], "Pause")
	}
	updateStatus()
}

func stopRecording() {
	if !recording() {
		return
	}
	if stopPressedAt.IsZero() {
		stopPressedAt = time.Now()
		logf("Stop pressed")
	}
	for _, r := range recs {
		r.stop.Store(true)
	}
	enable(ctl[idPause], false)
	enable(ctl[idStop], false)
	setText(ctl[idStatus], "Saving...")
}

// checkHang gives up on recordings whose video file won't finish after Stop.
func checkHang() {
	if !recording() || stopPressedAt.IsZero() {
		return
	}
	waited := time.Since(stopPressedAt)
	if waited < hangTimeout {
		setText(ctl[idStatus], fmt.Sprintf("Saving... finishing the video file (%ds)", int(waited.Seconds())))
		return
	}
	gaveUp := false
	for _, r := range recs {
		if isDone(r) {
			continue
		}
		gaveUp = true
		logf("Source %d didn't finish %v after Stop (encoder: %s); giving up", r.index, hangTimeout.Round(time.Second), r.encoder)
		if r.format == fmtMP4 && r.encoder != "ffmpeg" && r.encoder != "AVI" && r.encoder != "" {
			skipMP4(r.mp4Start, true)
		}
		if r.err == "" {
			r.err = "The video encoder stopped responding while finishing the file."
		}
	}
	if gaveUp {
		s := currentSettings()
		saveSettings(s)
		finishRecording()
	}
}

func updateStatus() {
	updateLinkStatus()
	if !recording() {
		return
	}
	r := recs[0]
	if r.stop.Load() {
		for _, x := range recs {
			if x.moving.Load() {
				setText(ctl[idStatus], "Moving to Google Drive...")
				return
			}
		}
		return
	}
	s := r.seconds()
	t := fmt.Sprintf("%02d:%02d:%02d", s/3600, s%3600/60, s%60)
	if len(recs) > 1 {
		t += fmt.Sprintf("   ·   %d sources", len(recs))
	}
	if c := int(r.capFPS.Load()); c > 0 && !r.paused.Load() {
		if c < r.fps*9/10 {
			t += fmt.Sprintf("   ·   %d of %d fps", c, r.fps)
		} else {
			t += fmt.Sprintf("   ·   %d fps", r.fps)
		}
	}
	if p := r.part.Load(); p > 1 {
		t += fmt.Sprintf("   ·   part %d", p)
		if at := r.partAt.Load(); at > 0 {
			t += ", saved " + time.Unix(at, 0).Format("3:04 PM")
		}
	}
	for _, x := range recs {
		if isGhosted(x.hwnd) {
			t += "   ·   minimized app still recording"
			break
		}
	}
	if r.watch != nil {
		if m := r.watchMsg.Load(); m != nil {
			t += "   ·   auto-stop: " + *m
		} else {
			t += "   ·   auto-stop on"
		}
	}
	if r.paused.Load() {
		setText(ctl[idStatus], "Paused   "+t)
	} else {
		setText(ctl[idStatus], "●  Recording   "+t)
	}
}

// onRecorderDone runs when a recorder goroutine has finished.
func onRecorderDone() {
	for _, lr := range links {
		if isDone(lr.r) {
			finishLink(lr)
		}
	}
	if !recording() {
		return
	}
	all := true
	for _, r := range recs {
		if !isDone(r) {
			all = false
		} else if r.autoStopped != "" || r.err != "" {
			stopRecording() // one source stopped: stop them all
		}
	}
	if all {
		finishRecording()
	}
}

func finishRecording() {
	done := recs
	recs = nil
	call(pKillTimer, mainHwnd, statusTimerID)
	if !isAnyRecording() {
		unghostAll(true)
	}
	setRecordingUI(false)

	var files, msgs []string
	auto := ""
	where := "Saved"
	for _, r := range done {
		fl := r.fileList()
		files = append(files, fl...)
		prefix := ""
		if len(done) > 1 {
			prefix = fmt.Sprintf("Source %d: ", r.index)
		}
		if r.err != "" {
			msgs = append(msgs, prefix+r.err)
		}
		if r.note != "" && !containsStr(msgs, prefix+r.note) {
			msgs = append(msgs, prefix+r.note)
		}
		if r.autoStopped != "" {
			auto = r.autoStopped
		}
		if r.driveDir != "" && len(fl) > 0 && strings.HasPrefix(fl[0], r.driveDir) {
			where = "Saved to Google Drive"
		}
	}
	if len(files) > 0 {
		lastPath = files[0]
		enable(ctl[idShow], true)
		var msg string
		switch {
		case len(done) > 1:
			msg = fmt.Sprintf("%s: %d sources, %d files (%s ...)", where, len(done), len(files), filepath.Base(files[0]))
		case len(files) > 1:
			msg = fmt.Sprintf("%s: %d parts (%s ... %s)", where, len(files), filepath.Base(files[0]), filepath.Base(files[len(files)-1]))
		default:
			msg = where + ": " + filepath.Base(files[0])
		}
		if auto != "" {
			msg = "Auto-stopped at " + time.Now().Format("3:04 PM") + " (" + auto + ").  " + msg
		}
		setText(ctl[idStatus], msg)
	} else {
		setText(ctl[idStatus], readyText)
	}
	if auto != "" {
		call(pMessageBeep, 0x40)
	}
	if len(msgs) > 0 {
		msgBox(strings.Join(msgs, "\n\n"), MB_ICONWARNING)
	}
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// MP4 test
// ---------------------------------------------------------------------------
var test struct {
	mu      sync.Mutex
	running bool
	done    bool
	ok      bool
	msg     string
	path    string
}

func testMP4() {
	if recording() {
		return
	}
	w, h := 1280, 720
	if s := curSource(); s != nil && s.haveSel {
		w, h = evenSize(s.sel.W), evenSize(s.sel.H)
	}
	fps := fpsChoices[comboIdx(idFps, len(fpsChoices), fpsDefault)]
	setText(ctl[idStatus], fmt.Sprintf("Testing MP4 at %d x %d, %d fps...", w, h, fps))
	test.mu.Lock()
	if test.running {
		test.mu.Unlock()
		return
	}
	test.running, test.done = true, false
	test.mu.Unlock()
	enable(ctl[idTest], false)

	finish := func(ok bool, msg, path string) {
		test.mu.Lock()
		defer test.mu.Unlock()
		if test.done {
			return
		}
		test.done, test.ok, test.msg, test.path = true, ok, msg, path
		call(pPostMessageW, mainHwnd, WM_APP_TEST, 0, 0)
	}
	go func() { // watchdog: some encoders hang
		time.Sleep(hangTimeout)
		test.mu.Lock()
		hung := !test.done
		test.mu.Unlock()
		if hung {
			logf("MP4 test timed out")
			finish(false, "The MP4 test didn't finish: the video encoder stopped responding.\n\n"+
				"Recordings will try the next encoder automatically. Details are in the log: "+logPath(), "")
		}
	}()
	go func() {
		runtime.LockOSThread()
		call(pCoInitializeEx, 0, 0)
		ok, msg, path := runMP4Test(w, h, fps)
		finish(ok, msg, path)
		test.mu.Lock()
		test.running = false
		test.mu.Unlock()
		runtime.UnlockOSThread()
	}()
}

// runMP4Test writes a 2-second test video the way a recording would.
func runMP4Test(w, h, fps int) (bool, string, string) {
	path := filepath.Join(os.TempDir(), "SectionRecorder-test.mp4")
	logf("MP4 test at %dx%d, %d fps", w, h, fps)
	frame := make([]byte, w*h*4)
	paint := func(i int) {
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				p := (y*w + x) * 4
				frame[p], frame[p+1], frame[p+2], frame[p+3] = byte(x+i*4), byte(y+i*2), byte(i*8), 255
			}
		}
	}
	write := func(s videoSink) error {
		for i := 0; i < fps*2; i++ {
			paint(i)
			if err := s.Update(frame); err != nil {
				return err
			}
			if err := s.Write(1); err != nil {
				return err
			}
		}
		if err := s.Close(); err != nil {
			return err
		}
		if st, err := os.Stat(path); err != nil || st.Size() < 1000 {
			return fmt.Errorf("the test file came out empty")
		}
		return nil
	}
	m, err := newMP4WriterAudio(path, w, h, fps, 0, 0)
	if err == nil {
		_, name := m.Strategy()
		if err = write(mp4Sink{m}); err == nil {
			return true, fmt.Sprintf("MP4 works on this PC.\n\nEncoder: Windows %s\nTest: %d x %d at %d fps", name, w, h, fps), path
		}
	}
	fs, ferr := newFFmpegSinkAudio(path, w, h, fps, 0)
	if ferr == nil {
		if ferr = write(fs); ferr == nil {
			return true, fmt.Sprintf("MP4 works on this PC using ffmpeg (Windows' own encoder didn't: %s).\n\nTest: %d x %d at %d fps", err, w, h, fps), path
		}
	}
	os.Remove(path)
	return false, mp4FailNote(err.Error(), ferr.Error()), ""
}

func onTestDone() {
	test.mu.Lock()
	ok, msg, path := test.ok, test.msg, test.path
	test.mu.Unlock()
	enable(ctl[idTest], !recording())
	if ok {
		setText(ctl[idStatus], "MP4 test passed.")
		if msgBox(msg+"\n\nOpen the 2-second test video?", MB_YESNO|MB_ICONINFO) == IDYES {
			shellOpen("open", path, "")
		}
		return
	}
	setText(ctl[idStatus], "MP4 test failed - recordings will be saved as AVI.")
	if msgBox(msg+"\n\nOpen the folder with the log?", MB_YESNO|MB_ICONWARNING) == IDYES {
		shellOpen("open", "explorer.exe", `/select,"`+logPath()+`"`)
	}
}

func showFile() {
	if lastPath == "" {
		return
	}
	shellOpen("open", "explorer.exe", `/select,"`+lastPath+`"`)
}

func toggleTop() {
	after := hwndNoTopmost
	if isChecked(idTop) {
		after = hwndTopmost
	}
	call(pSetWindowPos, mainHwnd, after, 0, 0, 0, 0, 0x1|0x2) // SWP_NOSIZE|SWP_NOMOVE
}
