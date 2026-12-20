//go:build windows

package main

import (
	"fmt"
	"math"
	"sync"
	"time"
	"unsafe"
)

// ---------------------------------------------------------------------------
// Section picker: a snapshot of the app window where the user hovers to pick
// a detected part of the app, or drags a box. Also used to choose the
// auto-stop area and to save the auto-stop target screen.
// ---------------------------------------------------------------------------
const (
	idPkOK = 201 + iota
	idPkWhole
	idPkCancel
	idPkRescan
)

const (
	pickSection = iota // the section to record
	pickArea           // the area auto-stop watches
	pickTarget         // the screen auto-stop waits for
)

const hoverHelp = "Hover to highlight a part of the app, click to pick it (mouse wheel = bigger / smaller), or drag your own box."

var pk struct {
	purpose        int
	src            *source
	frame          *gdiFrame
	scale          float64
	dw, dh         int
	dragging, has  bool
	moved          bool
	x0, y0, x1, y1 int // display coords
	sel            Rect
	okBtn, info    uintptr

	items     []sectionItem // detected parts (window coords)
	hits      []sectionItem // parts under the mouse, smallest first
	level     int           // which of hits is highlighted (mouse wheel)
	hover     *sectionItem
	scanning  bool
	scanGen   int
	scanMu    sync.Mutex
	scanItems []sectionItem
	scanDone  bool
}

func openPicker(purpose int) {
	if pickerHwnd != 0 || recording() {
		return
	}
	si := cur
	if purpose != pickSection {
		si = 0 // auto-stop watches source 1
	}
	s := sources[si]
	name := "recording"
	if len(sources) > 1 {
		name = fmt.Sprintf("source %d", si+1)
	}
	if purpose != pickSection && len(sources) > 1 {
		name = "source 1"
	}
	if !checkWindow(s, name) {
		return
	}
	if call(pIsIconic, s.hwnd) != 0 {
		msgBox("That window is minimized. Restore it, then try again.", MB_ICONINFO)
		return
	}
	f, ok := grabWindow(s.hwnd)
	if !ok {
		msgBox("Couldn't capture that window.", MB_ICONWARNING)
		return
	}
	pk.purpose, pk.src, pk.frame = purpose, s, f
	pk.dragging, pk.has, pk.hover, pk.hits, pk.items = false, false, nil, nil, nil

	var wa RECT
	call(pSystemParametersInfoW, 0x30, 0, uintptr(unsafe.Pointer(&wa)), 0) // SPI_GETWORKAREA
	maxW := float64(wa.Right-wa.Left) * 0.85
	maxH := float64(wa.Bottom-wa.Top)*0.85 - float64(sc(110))
	pk.scale = math.Min(1, math.Min(maxW/float64(f.w), maxH/float64(f.h)))
	pk.dw = max(1, int(float64(f.w)*pk.scale))
	pk.dh = max(1, int(float64(f.h)*pk.scale))

	cw := max(pk.dw, sc(660))
	ch := pk.dh + sc(50)
	style := uintptr(WS_OVERLAPPED | WS_CAPTION | WS_SYSMENU | WS_CLIPCHILDREN)
	rc := RECT{0, 0, int32(cw), int32(ch)}
	call(pAdjustWindowRectEx, uintptr(unsafe.Pointer(&rc)), style, 0, 0)
	ww, wh := int(rc.Right-rc.Left), int(rc.Bottom-rc.Top)
	x := int(wa.Left) + (int(wa.Right-wa.Left)-ww)/2
	y := int(wa.Top) + (int(wa.Bottom-wa.Top)-wh)/2

	title := "choose the part to record"
	switch purpose {
	case pickArea:
		title = "choose the area to watch for auto-stop"
	case pickTarget:
		title = "select the target screen"
	}
	pickerHwnd = call(pCreateWindowExW, 0,
		uintptr(unsafe.Pointer(wp("SRPicker"))),
		uintptr(unsafe.Pointer(wp(appTitle+" - "+title))),
		style, uintptr(x), uintptr(y), uintptr(ww), uintptr(wh), mainHwnd, 0, hInst, 0)
	if pickerHwnd == 0 {
		f.free()
		pk.frame = nil
		msgBox("Couldn't open the section picker.", MB_ICONWARNING)
		return
	}

	// Bottom bar (positions in physical pixels)
	by := pk.dh + sc(10)
	mk := func(class, text string, style uintptr, x, w, id int, font uintptr) uintptr {
		h := call(pCreateWindowExW, 0, uintptr(unsafe.Pointer(wp(class))), uintptr(unsafe.Pointer(wp(text))),
			WS_CHILD|WS_VISIBLE|style, uintptr(x), uintptr(by), uintptr(w), uintptr(sc(30)), pickerHwnd, uintptr(id), hInst, 0)
		call(pSendMessageW, h, WM_SETFONT, font, 1)
		return h
	}
	okText := "Use this section"
	switch purpose {
	case pickArea:
		okText = "Watch this area"
	case pickTarget:
		okText = "Save as target"
	}
	right := cw - sc(10)
	mk("BUTTON", "Cancel", WS_TABSTOP, right-sc(80), sc(80), idPkCancel, fontNormal)
	mk("BUTTON", "Use whole window", WS_TABSTOP, right-sc(80)-sc(8)-sc(130), sc(130), idPkWhole, fontNormal)
	pk.okBtn = mk("BUTTON", okText, WS_TABSTOP, right-sc(80)-sc(16)-sc(260), sc(130), idPkOK, fontBold)
	mk("BUTTON", "Rescan app", WS_TABSTOP, right-sc(80)-sc(24)-sc(260)-sc(100), sc(100), idPkRescan, fontNormal)
	pk.info = call(pCreateWindowExW, 0, uintptr(unsafe.Pointer(wp("STATIC"))),
		uintptr(unsafe.Pointer(wp(hoverHelp))),
		WS_CHILD|WS_VISIBLE|SS_ENDELLIPSIS, uintptr(sc(10)), uintptr(by+sc(6)),
		uintptr(max(10, right-sc(80)-sc(24)-sc(260)-sc(100)-sc(20))), uintptr(sc(20)), pickerHwnd, 0, hInst, 0)
	call(pSendMessageW, pk.info, WM_SETFONT, fontNormal, 1)
	enable(pk.okBtn, false)

	// Show the previous choice if the window is the same size
	switch purpose {
	case pickSection:
		if s.haveSel && s.baseW == f.w && s.baseH == f.h {
			setChosen(s.sel)
		}
	case pickArea:
		if watchArea != nil && watchBase == [2]int{f.w, f.h} {
			setChosen(*watchArea)
		}
	}
	startScan()
	if pk.has {
		setText(pk.info, fmt.Sprintf("Selected %d x %d. Press Enter or click OK (or pick another).", pk.sel.W, pk.sel.H))
	}
	if purpose == pickTarget {
		setText(pk.info, "Select where the screen you're waiting for is showing right now (e.g. the \"stream ended\" message). Recording will stop when it looks like this again.")
	}

	enable(mainHwnd, false)
	call(pShowWindow, pickerHwnd, 1)
	call(pUpdateWindow, pickerHwnd)
	call(pSetFocus, pickerHwnd)
}

// frameBGRA copies a captured frame's pixels.
func frameBGRA(f *gdiFrame) []byte {
	pix := make([]byte, f.w*f.h*4)
	if !readDIB(f.dc, f.bmp, f.old, f.w, f.h, pix) {
		return nil
	}
	return pix
}

// startScan finds the parts of the app in the background: first from the
// picture, then from what the app tells Windows (UI Automation), then again
// a moment later for apps that build their UI lazily.
func startScan() {
	if pk.frame == nil {
		return
	}
	pk.scanGen++
	gen := pk.scanGen
	pk.scanning = true
	if pk.purpose != pickTarget {
		setText(pk.info, "Finding the parts of the app...  (you can drag a box meanwhile)")
	}
	hwnd, w, h := pk.src.hwnd, pk.frame.w, pk.frame.h
	pix := frameBGRA(pk.frame)
	post := func(items []sectionItem, done bool) {
		pk.scanMu.Lock()
		defer pk.scanMu.Unlock()
		if gen != pk.scanGen {
			return
		}
		pk.scanItems, pk.scanDone = items, done
		if pickerHwnd != 0 {
			call(pPostMessageW, pickerHwnd, WM_APP_SCAN, 0, 0)
		}
	}
	go func() {
		defer func() {
			if recover() != nil {
				post(nil, true)
			}
		}()
		visual := detectLayout(pix, w, h)
		items := mergeSections(w, h, visual)
		post(items, false)
		uia := scanSections(hwnd)
		items = mergeSections(w, h, uia, visual)
		post(items, false)
		time.Sleep(700 * time.Millisecond)
		uia2 := scanSections(hwnd)
		items = mergeSections(w, h, uia2, uia, visual)
		post(items, true)
	}()
}

func onScanDone() {
	pk.scanMu.Lock()
	items, done := pk.scanItems, pk.scanDone
	pk.scanMu.Unlock()
	pk.items = items
	pk.scanning = !done
	if pk.purpose == pickTarget || pk.has || pk.dragging {
		return
	}
	var pt POINT
	call(pGetCursorPos, uintptr(unsafe.Pointer(&pt)))
	call(pScreenToClient, pickerHwnd, uintptr(unsafe.Pointer(&pt)))
	if int(pt.X) < pk.dw && int(pt.Y) < pk.dh && pt.X >= 0 && pt.Y >= 0 {
		updateHover(int(pt.X), int(pt.Y))
	}
	switch {
	case done && len(items) == 0:
		setText(pk.info, "Couldn't find separate parts in this app, so drag a box over the part you want.")
	case !done:
		setText(pk.info, fmt.Sprintf("Found %d parts so far, still looking...  %s", len(items), hoverHelp))
	case pk.hover == nil:
		setText(pk.info, hoverHelp)
	}
	invalidateImage()
}

// setChosen marks r (window coords) as the current choice.
func setChosen(r Rect) {
	pk.sel, pk.has = r, true
	s := pk.scale
	pk.x0, pk.y0 = int(float64(r.X)*s), int(float64(r.Y)*s)
	pk.x1, pk.y1 = int(float64(r.X+r.W)*s), int(float64(r.Y+r.H)*s)
	enable(pk.okBtn, true)
}

func closePicker() {
	if pickerHwnd == 0 {
		return
	}
	pk.scanGen++ // ignore scans still running
	enable(mainHwnd, true)
	h := pickerHwnd
	call(pDestroyWindow, h)
	call(pSetForegroundWindow, mainHwnd)
}

func pickerFinishDrag() {
	s := pk.scale
	x0, x1 := min(pk.x0, pk.x1), max(pk.x0, pk.x1)
	y0, y1 := min(pk.y0, pk.y1), max(pk.y0, pk.y1)
	ix, iy := int(float64(x0)/s), int(float64(y0)/s)
	iw := min(pk.frame.w-ix, int(math.Round(float64(x1-x0)/s)))
	ih := min(pk.frame.h-iy, int(math.Round(float64(y1-y0)/s)))
	if iw < 16 || ih < 16 {
		pk.has = false
		enable(pk.okBtn, false)
		setText(pk.info, "That box is too small. Drag a bigger one.")
	} else {
		pk.has = true
		pk.sel = Rect{ix, iy, iw, ih}
		enable(pk.okBtn, true)
		setText(pk.info, fmt.Sprintf("Selected %d x %d. Press Enter, double-click, or click OK.", iw, ih))
	}
	invalidateImage()
}

func showHoverInfo() {
	if pk.hover == nil {
		return
	}
	lv := ""
	if len(pk.hits) > 1 {
		lv = fmt.Sprintf("   ·   level %d of %d (mouse wheel)", pk.level+1, len(pk.hits))
	}
	label := pk.hover.Label
	if label == "" {
		label = "Area"
	}
	setText(pk.info, fmt.Sprintf("%s  ·  %d x %d  ·  click to pick%s", label, pk.hover.R.W, pk.hover.R.H, lv))
}

// updateHover highlights the detected part under display point (x, y).
func updateHover(x, y int) {
	ix, iy := int(float64(x)/pk.scale), int(float64(y)/pk.scale)
	pk.hits = hitsAt(pk.items, ix, iy)
	if len(pk.hits) == 0 {
		had := pk.hover != nil
		pk.hover = nil
		if had {
			setText(pk.info, hoverHelp)
			invalidateImage()
		}
		return
	}
	pk.level = min(pk.level, len(pk.hits)-1)
	h := pk.hits[pk.level]
	if pk.hover == nil || pk.hover.R != h.R {
		pk.hover = &h
		showHoverInfo()
		invalidateImage()
	}
}

func acceptSelection(r Rect) {
	f := pk.frame
	switch pk.purpose {
	case pickSection:
		s := pk.src
		s.sel, s.baseW, s.baseH, s.haveSel = r, f.w, f.h, true
		updateSelLabel()
	case pickArea:
		a := r
		watchArea, watchBase = &a, [2]int{f.w, f.h}
	case pickTarget:
		t := thumbOf(f.dc, r)
		if t == nil {
			msgBox("Couldn't save that target screen. Please try again.", MB_ICONWARNING)
			return
		}
		targetThumb, targetSize, targetBase = t, r, [2]int{f.w, f.h}
		saveSettings(currentSettings())
	}
	closePicker()
	updateAutoStopUI()
}

func invalidateImage() {
	rc := RECT{0, 0, int32(pk.dw), int32(pk.dh)}
	call(pInvalidateRect, pickerHwnd, uintptr(unsafe.Pointer(&rc)), 0)
}

func clampToImage(x, y int) (int, int) {
	return min(max(0, x), pk.dw), min(max(0, y), pk.dh)
}

// drawBox draws a rectangle outline (display coords).
func drawBox(dc uintptr, l, t, r, b int, color uintptr, width int) {
	pen := call(pCreatePen, 0, uintptr(width), color)
	op := call(pSelectObject, dc, pen)
	ob := call(pSelectObject, dc, call(pGetStockObject, 5)) // NULL_BRUSH
	call(pRectangle, dc, uintptr(l), uintptr(t), uintptr(r+1), uintptr(b+1))
	call(pSelectObject, dc, ob)
	call(pSelectObject, dc, op)
	call(pDeleteObject, pen)
}

func paintPicker(hwnd uintptr) {
	var ps PAINTSTRUCT
	hdc := call(pBeginPaint, hwnd, uintptr(unsafe.Pointer(&ps)))
	cw, ch := clientSize(hwnd)
	mdc := call(pCreateCompatibleDC, hdc)
	bmp := call(pCreateCompatibleBitmap, hdc, uintptr(cw), uintptr(ch))
	old := call(pSelectObject, mdc, bmp)

	all := RECT{0, 0, int32(cw), int32(ch)}
	call(pFillRect, mdc, uintptr(unsafe.Pointer(&all)), call(pGetSysColorBrush, COLOR_BTNFACE))
	if pk.frame != nil {
		call(pSetStretchBltMode, mdc, HALFTONE)
		call(pSetBrushOrgEx, mdc, 0, 0, 0)
		call(pStretchBlt, mdc, 0, 0, uintptr(pk.dw), uintptr(pk.dh),
			pk.frame.dc, 0, 0, uintptr(pk.frame.w), uintptr(pk.frame.h), SRCCOPY)
	}
	if pk.hover != nil && !pk.dragging {
		s := pk.scale
		r := pk.hover.R
		drawBox(mdc, int(float64(r.X)*s), int(float64(r.Y)*s), int(float64(r.X+r.W)*s)-1, int(float64(r.Y+r.H)*s)-1,
			rgb(0, 150, 255), max(2, sc(2)))
	}
	if pk.has || pk.dragging {
		l, r := min(pk.x0, pk.x1), max(pk.x0, pk.x1)
		t, b := min(pk.y0, pk.y1), max(pk.y0, pk.y1)
		drawBox(mdc, l, t, r, b, rgb(255, 59, 59), max(2, sc(2)))
	}
	call(pBitBlt, hdc, 0, 0, uintptr(cw), uintptr(ch), mdc, 0, 0, SRCCOPY)
	call(pSelectObject, mdc, old)
	call(pDeleteObject, bmp)
	call(pDeleteDC, mdc)
	call(pEndPaint, hwnd, uintptr(unsafe.Pointer(&ps)))
}

func pickerProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch uint32(msg) {
	case WM_ERASEBKGND:
		return 1
	case WM_PAINT:
		paintPicker(hwnd)
		return 0
	case WM_APP_SCAN:
		onScanDone()
		return 0
	case WM_SETCURSOR:
		if loword(lParam) == HTCLIENT {
			var pt POINT
			call(pGetCursorPos, uintptr(unsafe.Pointer(&pt)))
			call(pScreenToClient, hwnd, uintptr(unsafe.Pointer(&pt)))
			switch {
			case int(pt.X) >= pk.dw || int(pt.Y) >= pk.dh:
				call(pSetCursor, arrowCursor)
			case pk.hover != nil && !pk.dragging:
				call(pSetCursor, handCur)
			default:
				call(pSetCursor, crossCur)
			}
			return 1
		}
	case WM_LBUTTONDOWN:
		x, y := xyFromLParam(lParam)
		if x < pk.dw && y < pk.dh {
			pk.dragging, pk.moved = true, false
			pk.x0, pk.y0 = clampToImage(x, y)
			pk.x1, pk.y1 = pk.x0, pk.y0
			call(pSetCapture, hwnd)
			call(pSetFocus, hwnd)
		}
		return 0
	case WM_MOUSEMOVE:
		x, y := xyFromLParam(lParam)
		if pk.dragging {
			pk.x1, pk.y1 = clampToImage(x, y)
			if abs(pk.x1-pk.x0) > 4 || abs(pk.y1-pk.y0) > 4 {
				pk.moved = true
			}
			if pk.moved {
				w := int(math.Abs(float64(pk.x1-pk.x0)) / pk.scale)
				h := int(math.Abs(float64(pk.y1-pk.y0)) / pk.scale)
				setText(pk.info, fmt.Sprintf("%d x %d", w, h))
				invalidateImage()
			}
		} else if x < pk.dw && y < pk.dh && pk.purpose != pickTarget {
			updateHover(x, y)
		}
		return 0
	case WM_LBUTTONUP:
		if pk.dragging {
			x, y := xyFromLParam(lParam)
			pk.x1, pk.y1 = clampToImage(x, y)
			pk.dragging = false
			call(pReleaseCapture)
			if pk.moved || pk.hover == nil {
				pickerFinishDrag()
			} else {
				h := *pk.hover
				setChosen(h.R)
				label := h.Label
				if label == "" {
					label = "Area"
				}
				setText(pk.info, fmt.Sprintf("Picked %s (%d x %d). Press Enter, double-click, or click OK.", label, h.R.W, h.R.H))
				invalidateImage()
			}
		}
		return 0
	case WM_LBUTTONDBLCLK:
		x, y := xyFromLParam(lParam)
		if x < pk.dw && y < pk.dh {
			if pk.hover != nil && !pk.has {
				setChosen(pk.hover.R)
			}
			if pk.has {
				acceptSelection(pk.sel)
			}
		}
		return 0
	case WM_MOUSEWHEEL:
		if len(pk.hits) > 1 {
			delta := int16(hiword(wParam))
			if delta > 0 {
				pk.level = min(pk.level+1, len(pk.hits)-1) // bigger
			} else {
				pk.level = max(pk.level-1, 0) // smaller
			}
			h := pk.hits[pk.level]
			pk.hover = &h
			showHoverInfo()
			invalidateImage()
		}
		return 0
	case WM_KEYDOWN:
		switch wParam {
		case VK_RETURN:
			if pk.has {
				acceptSelection(pk.sel)
			}
		case VK_ESCAPE:
			closePicker()
		}
		return 0
	case WM_COMMAND:
		switch loword(wParam) {
		case idPkOK:
			if pk.has {
				acceptSelection(pk.sel)
			}
		case idPkWhole:
			acceptSelection(Rect{0, 0, pk.frame.w, pk.frame.h})
		case idPkCancel:
			closePicker()
		case idPkRescan:
			startScan()
		}
		return 0
	case WM_CLOSE:
		closePicker()
		return 0
	case WM_DESTROY:
		if pk.frame != nil {
			pk.frame.free()
			pk.frame = nil
		}
		pickerHwnd = 0
		enable(mainHwnd, true)
		return 0
	}
	return call(pDefWindowProcW, hwnd, msg, wParam, lParam)
}
