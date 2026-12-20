//go:build windows

package main

import (
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode"
	"unsafe"
)

// Detecting the parts of an app (buttons, panels, video areas...) using
// Windows UI Automation, plus classic child windows as a fallback.

var (
	oleaut32           = syscall.NewLazyDLL("oleaut32.dll")
	pSysFreeString     = oleaut32.NewProc("SysFreeString")
	pSysStringLen      = oleaut32.NewProc("SysStringLen")
	pCoCreateInstance  = ole32.NewProc("CoCreateInstance")
	pCoUninitialize    = ole32.NewProc("CoUninitialize")
	pClientToScreen    = user32.NewProc("ClientToScreen")
	pEnumChildWindows  = user32.NewProc("EnumChildWindows")
	pGetWindowRect     = user32.NewProc("GetWindowRect")
	pGetClassNameW     = user32.NewProc("GetClassNameW")
	enumChildCB        uintptr
	enumChildMu        sync.Mutex
	enumChildCollected []uintptr
)

var (
	clsidCUIAutomation = GUID{0xFF48DBA4, 0x60EF, 0x4201, [8]byte{0xAA, 0x87, 0x54, 0x10, 0x3E, 0xEF, 0x59, 0x4E}}
	iidIUIAutomation   = GUID{0x30CBE57D, 0xD9D0, 0x452A, [8]byte{0xAB, 0x13, 0x7A, 0xC5, 0xAC, 0x48, 0x25, 0xEE}}
)

// vtable slots
const (
	uiaElementFromHandle      = 6
	uiaGetControlViewCond     = 18
	uiaCreateCacheRequest     = 20
	crAddProperty             = 3
	crPutAutomationElemMode   = 11
	elFindAllBuildCache       = 8
	elCachedLocalizedCtrlType = 54
	elCachedName              = 55
	elCachedIsOffscreen       = 70
	elCachedBoundingRectangle = 75
	arrGetLength              = 3
	arrGetElement             = 4
)

//go:uintptrescapes
func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	a := make([]uintptr, 0, len(args)+1)
	a = append(a, obj)
	a = append(a, args...)
	r, _, _ := syscall.SyscallN(fn, a...)
	return r
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

func bstrToString(b uintptr) string {
	if b == 0 {
		return ""
	}
	n := call(pSysStringLen, b)
	s := syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(b)), n))
	call(pSysFreeString, b)
	return s
}

func enumChildProc(hwnd, _ uintptr) uintptr {
	enumChildCollected = append(enumChildCollected, hwnd)
	return 1
}

func niceLabel(typ, name string) string {
	typ = strings.TrimSpace(typ)
	if typ == "" {
		typ = "area"
	}
	r := []rune(typ)
	r[0] = unicode.ToUpper(r[0])
	label := string(r)
	name = strings.Join(strings.Fields(name), " ")
	if name != "" {
		if rn := []rune(name); len(rn) > 40 {
			name = string(rn[:37]) + "..."
		}
		label += ` "` + name + `"`
	}
	return label
}

// scanSections finds the parts of the target window. Safe to call from a goroutine.
func scanSections(target uintptr) (items []sectionItem) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var org POINT
	call(pClientToScreen, target, uintptr(unsafe.Pointer(&org)))
	cw, ch := clientSize(target)
	add := func(sr RECT, label string) {
		items = append(items, sectionItem{
			R:     Rect{int(sr.Left - org.X), int(sr.Top - org.Y), int(sr.Right - sr.Left), int(sr.Bottom - sr.Top)},
			Label: label,
		})
	}
	defer func() {
		recover()
		items = clipAndDedupe(items, cw, ch)
	}()

	// Classic child windows (older apps, embedded video players...)
	enumChildMu.Lock()
	enumChildCollected = enumChildCollected[:0]
	call(pEnumChildWindows, target, enumChildCB, 0)
	children := append([]uintptr(nil), enumChildCollected...)
	enumChildMu.Unlock()
	for _, c := range children {
		if call(pIsWindowVisible, c) == 0 {
			continue
		}
		var rc RECT
		if call(pGetWindowRect, c, uintptr(unsafe.Pointer(&rc))) != 0 {
			add(rc, "Panel")
		}
	}

	// UI Automation (modern apps, browsers, Electron, WPF, UWP...)
	hr := call(pCoInitializeEx, 0, 0) // COINIT_MULTITHREADED
	if hr == 0 || hr == 1 {
		defer call(pCoUninitialize)
	}
	var uia uintptr
	if call(pCoCreateInstance, uintptr(unsafe.Pointer(&clsidCUIAutomation)), 0, 1,
		uintptr(unsafe.Pointer(&iidIUIAutomation)), uintptr(unsafe.Pointer(&uia))) != 0 || uia == 0 {
		return
	}
	defer comRelease(uia)

	var root uintptr
	if comCall(uia, uiaElementFromHandle, target, uintptr(unsafe.Pointer(&root))) != 0 || root == 0 {
		return
	}
	defer comRelease(root)

	var cond uintptr
	if comCall(uia, uiaGetControlViewCond, uintptr(unsafe.Pointer(&cond))) != 0 || cond == 0 {
		return
	}
	defer comRelease(cond)

	var cr uintptr
	if comCall(uia, uiaCreateCacheRequest, uintptr(unsafe.Pointer(&cr))) != 0 || cr == 0 {
		return
	}
	defer comRelease(cr)
	for _, prop := range []uintptr{30001, 30004, 30005, 30022} { // BoundingRectangle, LocalizedControlType, Name, IsOffscreen
		comCall(cr, crAddProperty, prop)
	}
	comCall(cr, crPutAutomationElemMode, 0) // AutomationElementMode_None: cached values only (faster)

	var arr uintptr
	if comCall(root, elFindAllBuildCache, 4 /* TreeScope_Descendants */, cond, cr, uintptr(unsafe.Pointer(&arr))) != 0 || arr == 0 {
		return
	}
	defer comRelease(arr)

	var n int32
	comCall(arr, arrGetLength, uintptr(unsafe.Pointer(&n)))
	if n > 20000 {
		n = 20000
	}
	for i := int32(0); i < n; i++ {
		var el uintptr
		if comCall(arr, arrGetElement, uintptr(i), uintptr(unsafe.Pointer(&el))) != 0 || el == 0 {
			continue
		}
		var off int32
		comCall(el, elCachedIsOffscreen, uintptr(unsafe.Pointer(&off)))
		if off == 0 {
			var rc RECT
			if comCall(el, elCachedBoundingRectangle, uintptr(unsafe.Pointer(&rc))) == 0 {
				var nameB, typeB uintptr
				comCall(el, elCachedName, uintptr(unsafe.Pointer(&nameB)))
				comCall(el, elCachedLocalizedCtrlType, uintptr(unsafe.Pointer(&typeB)))
				add(rc, niceLabel(bstrToString(typeB), bstrToString(nameB)))
			}
		}
		comRelease(el)
	}
	return
}
