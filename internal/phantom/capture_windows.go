//go:build windows

package phantom

import (
	"image"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	monitorDefaultToNearest  = 2
	dwmwaExtendedFrameBounds = 9
)

var (
	dwmapiDll = windows.NewLazySystemDLL("dwmapi.dll")

	procGetForegroundWindow   = user32dll.NewProc("GetForegroundWindow")
	procGetWindowRect         = user32dll.NewProc("GetWindowRect")
	procIsIconic              = user32dll.NewProc("IsIconic")
	procMonitorFromWindow     = user32dll.NewProc("MonitorFromWindow")
	procMonitorFromPoint      = user32dll.NewProc("MonitorFromPoint")
	procGetMonitorInfoW       = user32dll.NewProc("GetMonitorInfoW")
	procGetCursorPos          = user32dll.NewProc("GetCursorPos")
	procDwmGetWindowAttribute = dwmapiDll.NewProc("DwmGetWindowAttribute")
)

type rect32 struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect32
	RcWork    rect32
	DwFlags   uint32
}

// activeWindowRect возвращает прямоугольник активного окна в координатах экрана.
func activeWindowRect() (image.Rectangle, bool) {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return image.Rectangle{}, false
	}
	if iconic, _, _ := procIsIconic.Call(hwnd); iconic != 0 {
		return image.Rectangle{}, false // свёрнутое окно не захватываем
	}

	var r rect32
	hr, _, _ := procDwmGetWindowAttribute.Call(
		hwnd,
		dwmwaExtendedFrameBounds,
		uintptr(unsafe.Pointer(&r)),
		unsafe.Sizeof(r),
	)
	if int32(hr) != 0 {
		if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
			return image.Rectangle{}, false
		}
	}
	if r.Right <= r.Left || r.Bottom <= r.Top {
		return image.Rectangle{}, false
	}
	return image.Rect(int(r.Left), int(r.Top), int(r.Right), int(r.Bottom)), true
}

// activeMonitorBounds возвращает прямоугольник монитора активного окна.
func activeMonitorBounds() (image.Rectangle, bool) {
	hwnd, _, _ := procGetForegroundWindow.Call()
	if hwnd == 0 {
		return image.Rectangle{}, false
	}
	mon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToNearest)
	if mon == 0 {
		return image.Rectangle{}, false
	}
	return monitorRect(mon)
}

// cursorMonitorBounds возвращает прямоугольник монитора под курсором.
func cursorMonitorBounds() (image.Rectangle, bool) {
	var pt pointStruct
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok == 0 {
		return image.Rectangle{}, false
	}
	packed := uintptr(uint32(pt.X)) | uintptr(uint32(pt.Y))<<32
	mon, _, _ := procMonitorFromPoint.Call(packed, monitorDefaultToNearest)
	if mon == 0 {
		return image.Rectangle{}, false
	}
	return monitorRect(mon)
}

func monitorRect(mon uintptr) (image.Rectangle, bool) {
	mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	if ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); ok == 0 {
		return image.Rectangle{}, false
	}
	r := mi.RcMonitor
	if r.Right <= r.Left || r.Bottom <= r.Top {
		return image.Rectangle{}, false
	}
	return image.Rect(int(r.Left), int(r.Top), int(r.Right), int(r.Bottom)), true
}
