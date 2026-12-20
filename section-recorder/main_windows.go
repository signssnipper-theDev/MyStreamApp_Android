//go:build windows

package main

import (
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

func init() { runtime.LockOSThread() }

const appTitle = "Section Recorder"

// appVersion is set at build time (build.sh: -ldflags "-X main.appVersion=...").
var appVersion = "dev"

// ---------------------------------------------------------------------------
// Win32 bindings
// ---------------------------------------------------------------------------
var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	comctl32 = syscall.NewLazyDLL("comctl32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	shcore   = syscall.NewLazyDLL("shcore.dll")
	winmm    = syscall.NewLazyDLL("winmm.dll")

	pRegisterClassExW        = user32.NewProc("RegisterClassExW")
	pCreateWindowExW         = user32.NewProc("CreateWindowExW")
	pDefWindowProcW          = user32.NewProc("DefWindowProcW")
	pGetMessageW             = user32.NewProc("GetMessageW")
	pTranslateMessage        = user32.NewProc("TranslateMessage")
	pDispatchMessageW        = user32.NewProc("DispatchMessageW")
	pIsDialogMessageW        = user32.NewProc("IsDialogMessageW")
	pPostQuitMessage         = user32.NewProc("PostQuitMessage")
	pSendMessageW            = user32.NewProc("SendMessageW")
	pPostMessageW            = user32.NewProc("PostMessageW")
	pShowWindow              = user32.NewProc("ShowWindow")
	pUpdateWindow            = user32.NewProc("UpdateWindow")
	pEnableWindow            = user32.NewProc("EnableWindow")
	pDestroyWindow           = user32.NewProc("DestroyWindow")
	pSetWindowTextW          = user32.NewProc("SetWindowTextW")
	pGetWindowTextW          = user32.NewProc("GetWindowTextW")
	pGetWindowTextLengthW    = user32.NewProc("GetWindowTextLengthW")
	pEnumWindows             = user32.NewProc("EnumWindows")
	pIsWindow                = user32.NewProc("IsWindow")
	pIsWindowVisible         = user32.NewProc("IsWindowVisible")
	pIsIconic                = user32.NewProc("IsIconic")
	pGetClientRect           = user32.NewProc("GetClientRect")
	pGetDC                   = user32.NewProc("GetDC")
	pReleaseDC               = user32.NewProc("ReleaseDC")
	pPrintWindow             = user32.NewProc("PrintWindow")
	pBeginPaint              = user32.NewProc("BeginPaint")
	pEndPaint                = user32.NewProc("EndPaint")
	pInvalidateRect          = user32.NewProc("InvalidateRect")
	pLoadCursorW             = user32.NewProc("LoadCursorW")
	pLoadIconW               = user32.NewProc("LoadIconW")
	pSetCursor               = user32.NewProc("SetCursor")
	pGetCursorPos            = user32.NewProc("GetCursorPos")
	pScreenToClient          = user32.NewProc("ScreenToClient")
	pSetCapture              = user32.NewProc("SetCapture")
	pReleaseCapture          = user32.NewProc("ReleaseCapture")
	pMessageBoxW             = user32.NewProc("MessageBoxW")
	pMessageBeep             = user32.NewProc("MessageBeep")
	pSetTimer                = user32.NewProc("SetTimer")
	pKillTimer               = user32.NewProc("KillTimer")
	pRegisterHotKey          = user32.NewProc("RegisterHotKey")
	pUnregisterHotKey        = user32.NewProc("UnregisterHotKey")
	pSetWindowPos            = user32.NewProc("SetWindowPos")
	pFillRect                = user32.NewProc("FillRect")
	pGetWindowLongPtrW       = user32.NewProc("GetWindowLongPtrW")
	pSetForegroundWindow     = user32.NewProc("SetForegroundWindow")
	pSetFocus                = user32.NewProc("SetFocus")
	pAdjustWindowRectEx      = user32.NewProc("AdjustWindowRectEx")
	pSystemParametersInfoW   = user32.NewProc("SystemParametersInfoW")
	pGetSysColorBrush        = user32.NewProc("GetSysColorBrush")
	pSetProcessDpiAwarenessC = user32.NewProc("SetProcessDpiAwarenessContext")
	pSetProcessDPIAware      = user32.NewProc("SetProcessDPIAware")

	pCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	pCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	pSelectObject           = gdi32.NewProc("SelectObject")
	pDeleteObject           = gdi32.NewProc("DeleteObject")
	pDeleteDC               = gdi32.NewProc("DeleteDC")
	pBitBlt                 = gdi32.NewProc("BitBlt")
	pStretchBlt             = gdi32.NewProc("StretchBlt")
	pSetStretchBltMode      = gdi32.NewProc("SetStretchBltMode")
	pSetBrushOrgEx          = gdi32.NewProc("SetBrushOrgEx")
	pGetDIBits              = gdi32.NewProc("GetDIBits")
	pGetStockObject         = gdi32.NewProc("GetStockObject")
	pCreatePen              = gdi32.NewProc("CreatePen")
	pRectangle              = gdi32.NewProc("Rectangle")
	pCreateFontW            = gdi32.NewProc("CreateFontW")
	pGetDeviceCaps          = gdi32.NewProc("GetDeviceCaps")

	pGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")

	pShellExecuteW         = shell32.NewProc("ShellExecuteW")
	pSHBrowseForFolderW    = shell32.NewProc("SHBrowseForFolderW")
	pSHGetPathFromIDListW  = shell32.NewProc("SHGetPathFromIDListW")
	pCoInitializeEx        = ole32.NewProc("CoInitializeEx")
	pCoTaskMemFree         = ole32.NewProc("CoTaskMemFree")
	pInitCommonControlsEx  = comctl32.NewProc("InitCommonControlsEx")
	pDwmGetWindowAttribute = dwmapi.NewProc("DwmGetWindowAttribute")
	pSetProcessDpiAware2   = shcore.NewProc("SetProcessDpiAwareness")
	pTimeBeginPeriod       = winmm.NewProc("timeBeginPeriod")
	pTimeEndPeriod         = winmm.NewProc("timeEndPeriod")
)

//go:uintptrescapes
func call(p *syscall.LazyProc, a ...uintptr) uintptr {
	r, _, _ := p.Call(a...)
	return r
}

func wp(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", ""))
	if err != nil {
		p, _ = syscall.UTF16PtrFromString("")
	}
	return p
}

type POINT struct{ X, Y int32 }
type RECT struct{ Left, Top, Right, Bottom int32 }
type MSG struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       POINT
	LPrivate uint32
}
type WNDCLASSEXW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}
type PAINTSTRUCT struct {
	Hdc         uintptr
	FErase      int32
	RcPaint     RECT
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}
type BITMAPINFOHEADER struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}
type BITMAPINFO struct {
	Header BITMAPINFOHEADER
	Colors [3]uint32
}
type INITCOMMONCONTROLSEX struct{ DwSize, DwICC uint32 }
type BROWSEINFOW struct {
	HwndOwner      uintptr
	PidlRoot       uintptr
	PszDisplayName *uint16
	LpszTitle      *uint16
	UlFlags        uint32
	Lpfn           uintptr
	LParam         uintptr
	IImage         int32
}

const (
	WM_CREATE        = 0x0001
	WM_DESTROY       = 0x0002
	WM_PAINT         = 0x000F
	WM_CLOSE         = 0x0010
	WM_ERASEBKGND    = 0x0014
	WM_SETCURSOR     = 0x0020
	WM_SETFONT       = 0x0030
	WM_SETICON       = 0x0080
	WM_KEYDOWN       = 0x0100
	WM_COMMAND       = 0x0111
	WM_TIMER         = 0x0113
	WM_MOUSEMOVE     = 0x0200
	WM_LBUTTONDOWN   = 0x0201
	WM_LBUTTONUP     = 0x0202
	WM_LBUTTONDBLCLK = 0x0203
	WM_MOUSEWHEEL    = 0x020A
	WM_HOTKEY        = 0x0312
	WM_APP_DONE      = 0x8001 // a recorder finished
	WM_APP_SCAN      = 0x8002 // the section scan found more parts
	WM_APP_TEST      = 0x8003 // the MP4 test finished
	WS_OVERLAPPED    = 0x00000000
	WS_CAPTION       = 0x00C00000
	WS_SYSMENU       = 0x00080000
	WS_MINIMIZEBOX   = 0x00020000
	WS_CLIPCHILDREN  = 0x02000000
	WS_CHILD         = 0x40000000
	WS_VISIBLE       = 0x10000000
	WS_TABSTOP       = 0x00010000
	WS_VSCROLL       = 0x00200000
	WS_EX_CLIENTEDGE = 0x00000200
	WS_EX_TOOLWINDOW = 0x00000080
	BS_AUTOCHECKBOX  = 0x3
	CBS_DROPDOWNLIST = 0x3
	ES_AUTOHSCROLL   = 0x80
	SS_RIGHT         = 0x2
	SS_ENDELLIPSIS   = 0x4000
	CB_ADDSTRING     = 0x0143
	CB_GETCURSEL     = 0x0147
	CB_RESETCONTENT  = 0x014B
	CB_SETCURSEL     = 0x014E
	CB_SETDROPWIDTH  = 0x0160
	CBN_SELCHANGE    = 1
	BN_CLICKED       = 0
	BM_GETCHECK      = 0x00F0
	BM_SETCHECK      = 0x00F1
	MB_OK            = 0x0
	MB_YESNO         = 0x4
	MB_ICONWARNING   = 0x30
	MB_ICONINFO      = 0x40
	IDYES            = 6
	SRCCOPY          = 0x00CC0020
	HALFTONE         = 4
	PW_FLAGS         = 0x1 | 0x2 // PW_CLIENTONLY | PW_RENDERFULLCONTENT
	COLOR_BTNFACE    = 15
	HTCLIENT         = 1
	VK_RETURN        = 0x0D
	VK_ESCAPE        = 0x1B
	MOD_ALT          = 0x1
	MOD_CONTROL      = 0x2
	MOD_NOREPEAT     = 0x4000
	CS_DBLCLKS       = 0x8
)

var (
	hwndTopmost   = ^uintptr(0) // -1
	hwndNoTopmost = ^uintptr(1) // -2
)

// Timers on the main window.
const (
	statusTimerID = 1
	// ghostTimerID = 3 (ghost_windows.go), linkTimerID = 4 (link_windows.go)
)

// ---------------------------------------------------------------------------
// Small helpers
// ---------------------------------------------------------------------------
func setText(h uintptr, s string) { call(pSetWindowTextW, h, uintptr(unsafe.Pointer(wp(s)))) }

func getText(h uintptr) string {
	n := int(call(pGetWindowTextLengthW, h))
	if n <= 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	call(pGetWindowTextW, h, uintptr(unsafe.Pointer(&buf[0])), uintptr(n+1))
	return syscall.UTF16ToString(buf)
}

func enable(h uintptr, on bool) {
	v := uintptr(0)
	if on {
		v = 1
	}
	call(pEnableWindow, h, v)
}

func isChecked(id int) bool { return call(pSendMessageW, ctl[id], BM_GETCHECK, 0, 0) == 1 }

func setCheck(id int, on bool) {
	v := uintptr(0)
	if on {
		v = 1
	}
	call(pSendMessageW, ctl[id], BM_SETCHECK, v, 0)
}

func msgBox(text string, flags uintptr) uintptr {
	owner := mainHwnd
	if pickerHwnd != 0 {
		owner = pickerHwnd
	}
	return call(pMessageBoxW, owner, uintptr(unsafe.Pointer(wp(text))), uintptr(unsafe.Pointer(wp(appTitle))), flags)
}

func clientSize(hwnd uintptr) (int, int) {
	var r RECT
	if call(pGetClientRect, hwnd, uintptr(unsafe.Pointer(&r))) == 0 {
		return 0, 0
	}
	return int(r.Right - r.Left), int(r.Bottom - r.Top)
}

func isCloaked(hwnd uintptr) bool {
	if pDwmGetWindowAttribute.Find() != nil {
		return false
	}
	var v uint32
	hr := call(pDwmGetWindowAttribute, hwnd, 14, uintptr(unsafe.Pointer(&v)), 4)
	return hr == 0 && v != 0
}

func loword(v uintptr) int { return int(v & 0xFFFF) }
func hiword(v uintptr) int { return int((v >> 16) & 0xFFFF) }
func xyFromLParam(l uintptr) (int, int) {
	return int(int16(l & 0xFFFF)), int(int16((l >> 16) & 0xFFFF))
}

func rgb(r, g, b uint8) uintptr { return uintptr(r) | uintptr(g)<<8 | uintptr(b)<<16 }

func shellOpen(verb, file, args string) {
	var a uintptr
	if args != "" {
		a = uintptr(unsafe.Pointer(wp(args)))
	}
	call(pShellExecuteW, mainHwnd, uintptr(unsafe.Pointer(wp(verb))), uintptr(unsafe.Pointer(wp(file))), a, 0, 1)
}

// ---------------------------------------------------------------------------
// Main window procedure
// ---------------------------------------------------------------------------
func mainProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch uint32(msg) {
	case WM_COMMAND:
		id, code := loword(wParam), hiword(wParam)
		switch id {
		case idSrcCombo:
			if code == CBN_SELCHANGE {
				onSourcePicked()
			}
		case idAddSrc:
			addSource()
		case idRemoveSrc:
			removeSource()
		case idWinCombo:
			if code == CBN_SELCHANGE {
				onWindowPicked()
			}
		case idMode:
			if code == CBN_SELCHANGE {
				if s := curSource(); s != nil {
					s.mode = Mode(comboIdx(idMode, len(modeNames), 0))
				}
				saveSettings(currentSettings())
			}
		case idRefresh:
			refreshWindows()
		case idSelect:
			openPicker(pickSection)
		case idBrowse:
			browseFolder(idFolder, "Choose where to record to")
			saveSettings(currentSettings())
		case idDriveBrowse:
			browseFolder(idDriveFolder, "Choose a folder inside your Google Drive (My Drive)")
			saveSettings(currentSettings())
		case idDriveDetect:
			if detectDrive() {
				setText(ctl[idStatus], "Found Google Drive.")
			}
		case idDriveOn:
			onDriveToggle()
		case idStart:
			startRecording()
		case idPause:
			togglePause()
		case idStop:
			stopRecording()
		case idShow:
			showFile()
		case idTest:
			testMP4()
		case idTop:
			toggleTop()
			saveSettings(currentSettings())
		case idFps, idFormat, idAutoSaveMin, idHold, idSens:
			if code == CBN_SELCHANGE {
				saveSettings(currentSettings())
			}
		case idAutoSave, idKeepMin:
			saveSettings(currentSettings())
		case idAutoStop:
			updateAutoStopUI()
			saveSettings(currentSettings())
		case idTrigger:
			if code == CBN_SELCHANGE {
				updateAutoStopUI()
				saveSettings(currentSettings())
			}
		case idChooseArea:
			openPicker(pickArea)
		case idSaveTarget:
			openPicker(pickTarget)
		}
		return 0
	case WM_HOTKEY:
		switch wParam {
		case 1:
			if recording() {
				stopRecording()
			} else {
				startRecording()
			}
		case 2:
			togglePause()
		case 3: // show apps hidden while recording
			for h := range ghosts {
				unghost(h, false)
			}
			updateStatus()
		}
		return 0
	case WM_TIMER:
		switch wParam {
		case ghostTimerID:
			onGhostTimer()
		case linkTimerID:
			onLinkTimer()
		default:
			updateStatus()
			checkHang()
		}
		return 0
	case WM_APP_DONE:
		onRecorderDone()
		return 0
	case WM_APP_TEST:
		onTestDone()
		return 0
	case WM_APP_LINK:
		onLinkMessage()
		return 0
	case WM_CLOSE:
		if isAnyRecording() {
			if msgBox("A recording is in progress. Stop and save it, then quit?", MB_YESNO|MB_ICONWARNING) != IDYES {
				return 0
			}
			for _, r := range recs {
				r.stop.Store(true)
			}
			deadline := time.NewTimer(hangTimeout)
		wait:
			for _, r := range recs {
				select {
				case <-r.done:
				case <-deadline.C:
					break wait
				}
			}
			stopAllLinks()
		}
		unghostAll(true)
		saveSettings(currentSettings())
		call(pDestroyWindow, hwnd)
		return 0
	case WM_DESTROY:
		stopLinking()
		removeGhostHooks()
		unghostAll(false)
		for i := uintptr(1); i <= 3; i++ {
			call(pUnregisterHotKey, hwnd, i)
		}
		call(pTimeEndPeriod, 1)
		call(pPostQuitMessage, 0)
		return 0
	}
	return call(pDefWindowProcW, hwnd, msg, wParam, lParam)
}

// ---------------------------------------------------------------------------
// Startup
// ---------------------------------------------------------------------------
func setDPIAwareness() {
	if pSetProcessDpiAwarenessC.Find() == nil {
		if call(pSetProcessDpiAwarenessC, ^uintptr(3)) != 0 { // PER_MONITOR_AWARE_V2
			return
		}
	}
	if pSetProcessDpiAware2.Find() == nil {
		if call(pSetProcessDpiAware2, 2) == 0 {
			return
		}
	}
	call(pSetProcessDPIAware)
}

func makeFont(weight int) uintptr {
	h := -(9*dpi + 36) / 72
	return call(pCreateFontW, uintptr(h), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(wp("Segoe UI"))))
}

func registerClass(name string, proc uintptr, bg uintptr, style uint32) {
	wc := WNDCLASSEXW{
		Style:         style,
		LpfnWndProc:   proc,
		HInstance:     hInst,
		HIcon:         appIcon,
		HCursor:       arrowCursor,
		HbrBackground: bg,
		LpszClassName: wp(name),
		HIconSm:       appIcon,
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	call(pRegisterClassExW, uintptr(unsafe.Pointer(&wc)))
}

func main() {
	setDPIAwareness()
	icc := INITCOMMONCONTROLSEX{DwICC: 0x4000 | 0xFF}
	icc.DwSize = uint32(unsafe.Sizeof(icc))
	call(pInitCommonControlsEx, uintptr(unsafe.Pointer(&icc)))
	call(pCoInitializeEx, 0, 2) // COINIT_APARTMENTTHREADED
	hInst = call(pGetModuleHandleW, 0)

	sdc := call(pGetDC, 0)
	dpi = int(call(pGetDeviceCaps, sdc, 88)) // LOGPIXELSX
	call(pReleaseDC, 0, sdc)
	if dpi < 96 {
		dpi = 96
	}
	fontNormal = makeFont(400)
	fontBold = makeFont(700)
	arrowCursor = call(pLoadCursorW, 0, 32512)
	crossCur = call(pLoadCursorW, 0, 32515)
	handCur = call(pLoadCursorW, 0, 32649)
	appIcon = call(pLoadIconW, hInst, uintptr(unsafe.Pointer(wp("APP"))))

	enumCB = syscall.NewCallback(enumProc)
	enumChildCB = syscall.NewCallback(enumChildProc)
	registerClass("SRMain", syscall.NewCallback(mainProc), COLOR_BTNFACE+1, 0)
	registerClass("SRPicker", syscall.NewCallback(pickerProc), 0, CS_DBLCLKS)

	style := uintptr(WS_OVERLAPPED | WS_CAPTION | WS_SYSMENU | WS_MINIMIZEBOX)
	rc := RECT{0, 0, int32(sc(mainW)), int32(sc(mainH))}
	call(pAdjustWindowRectEx, uintptr(unsafe.Pointer(&rc)), style, 0, 0)
	ww, wh := int(rc.Right-rc.Left), int(rc.Bottom-rc.Top)
	var wa RECT
	call(pSystemParametersInfoW, 0x30, 0, uintptr(unsafe.Pointer(&wa)), 0)
	x := int(wa.Left) + (int(wa.Right-wa.Left)-ww)/2
	y := int(wa.Top) + max(0, (int(wa.Bottom-wa.Top)-wh)/2)

	mainHwnd = call(pCreateWindowExW, 0,
		uintptr(unsafe.Pointer(wp("SRMain"))), uintptr(unsafe.Pointer(wp(appTitle+" "+appVersion))),
		style, uintptr(x), uintptr(y), uintptr(ww), uintptr(wh), 0, 0, hInst, 0)
	if mainHwnd == 0 {
		return
	}
	restoreLeftoverGhosts()
	buildMainUI()
	refreshWindows()
	logf("Section Recorder %s started", appVersion)

	call(pRegisterHotKey, mainHwnd, 1, MOD_CONTROL|MOD_ALT|MOD_NOREPEAT, 'R')
	call(pRegisterHotKey, mainHwnd, 2, MOD_CONTROL|MOD_ALT|MOD_NOREPEAT, 'P')
	call(pRegisterHotKey, mainHwnd, 3, MOD_CONTROL|MOD_ALT|MOD_NOREPEAT, 'H')
	installGhostHooks()
	startLinking()

	call(pShowWindow, mainHwnd, 1)
	call(pUpdateWindow, mainHwnd)

	var m MSG
	for {
		r := int32(call(pGetMessageW, uintptr(unsafe.Pointer(&m)), 0, 0, 0))
		if r <= 0 {
			break
		}
		if call(pIsDialogMessageW, mainHwnd, uintptr(unsafe.Pointer(&m))) != 0 {
			continue
		}
		call(pTranslateMessage, uintptr(unsafe.Pointer(&m)))
		call(pDispatchMessageW, uintptr(unsafe.Pointer(&m)))
	}
}
