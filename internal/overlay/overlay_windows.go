//go:build windows

package overlay

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/ikermy/air-logger/v2/pkg/logger"
	"golang.org/x/sys/windows"
)

// --- Win32 константы ---

const (
	wsPopup   = 0x80000000
	wsVisible = 0x10000000

	wsExTopmost     = 0x00000008
	wsExTransparent = 0x00000020
	wsExToolWindow  = 0x00000080
	wsExLayered     = 0x00080000
	wsExNoActivate  = 0x08000000

	// GWL_EXSTYLE = -20 (two's complement, low 32 bits).
	gwlExStyle = 0xFFFFFFEC

	swShow = 5

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020

	wmPaint         = 0x000F
	wmEraseBkgnd    = 0x0014
	wmGetMinMaxInfo = 0x0024
	wmSize          = 0x0005
	wmMove          = 0x0003
	wmClose         = 0x0010
	wmDestroy       = 0x0002
	wmNCHitTest     = 0x0084
	wmLButtonDown   = 0x0201
	wmMouseWheel    = 0x020A
	wmExitSizeMove  = 0x0232
	wmApp           = 0x8000
	wmOverlayRender = wmApp + 1

	htClient      = 1
	htCaption     = 2
	htLeft        = 10
	htRight       = 11
	htTop         = 12
	htTopLeft     = 13
	htTopRight    = 14
	htBottom      = 15
	htBottomLeft  = 16
	htBottomRight = 17

	lwaAlpha = 0x00000002

	wdaNone               = 0x00000000
	wdaMonitor            = 0x00000001
	wdaExcludeFromCapture = 0x00000011

	rgnDiff = 4

	dtLeft        = 0x0000
	dtTop         = 0x0000
	dtCenter      = 0x0001
	dtVCenter     = 0x0004
	dtSingleLine  = 0x0020
	dtWordBreak   = 0x0010
	dtNoprefix    = 0x0800
	dtCalcRect    = 0x0400
	dtEndEllipsis = 0x8000

	transparentBk = 1

	srccopy = 0x00CC0020

	fwNormal         = 400
	defaultCharset   = 1
	cleartypeQuality = 5

	smCXScreen = 0
	smCYScreen = 1
)

// COLORREF = 0x00BBGGRR
const (
	colBg      uint32 = 0x0016110E // #0e1116
	colText    uint32 = 0x00F3EDE6 // #e6edf3
	colAccent  uint32 = 0x00C5BEB0 // #b0bec5
	colBarBg   uint32 = 0x00221B16 // #161b22
	colBorder  uint32 = 0x003D3630 // #30363d
	colButton  uint32 = 0x002D2621 // #21262d
	colClose   uint32 = 0x001C1CB7 // #b71c1c
	colMic     uint32 = 0x003539E5 // #e53935
	colLoop    uint32 = 0x00C5BEB0 // #b0bec5
	colBuffer  uint32 = 0x00F3EDE6 // #e6edf3
	colSparkle uint32 = 0x004FD5FF // #ffd54f
)

// --- Win32 структуры ---

type winRect struct {
	Left, Top, Right, Bottom int32
}

type point struct {
	X, Y int32
}

type msgStruct struct {
	Hwnd     windows.Handle
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       point
	LPrivate uint32
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type paintStruct struct {
	Hdc         windows.Handle
	FErase      int32
	RcPaint     winRect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type minMaxInfo struct {
	PtReserved     point
	PtMaxSize      point
	PtMaxPosition  point
	PtMinTrackSize point
	PtMaxTrackSize point
}

// --- Win32 проки ---

var (
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	ntdll    = windows.NewLazySystemDLL("ntdll.dll")

	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")

	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procPostMessageW     = user32.NewProc("PostMessageW")
	procShowWindow       = user32.NewProc("ShowWindow")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procGetWindowRect    = user32.NewProc("GetWindowRect")
	procGetClientRect    = user32.NewProc("GetClientRect")
	procBeginPaint       = user32.NewProc("BeginPaint")
	procEndPaint         = user32.NewProc("EndPaint")
	procInvalidateRect   = user32.NewProc("InvalidateRect")
	procSetWindowRgn     = user32.NewProc("SetWindowRgn")
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	procGetDpiForWindow  = user32.NewProc("GetDpiForWindow")

	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")

	shcore                     = windows.NewLazySystemDLL("shcore.dll")
	procSetProcessDpiAwareness = shcore.NewProc("SetProcessDpiAwareness")

	procSetWindowDisplayAffinity   = user32.NewProc("SetWindowDisplayAffinity")
	procSetLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")
	procGetWindowLongPtrW          = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW          = user32.NewProc("SetWindowLongPtrW")
	procFillRect                   = user32.NewProc("FillRect")
	procDrawTextW                  = user32.NewProc("DrawTextW")

	procCreateSolidBrush       = gdi32.NewProc("CreateSolidBrush")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
	procSetBkMode              = gdi32.NewProc("SetBkMode")
	procSetTextColor           = gdi32.NewProc("SetTextColor")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procCreateFontW            = gdi32.NewProc("CreateFontW")
	procCreateRectRgn          = gdi32.NewProc("CreateRectRgn")
	procCombineRgn             = gdi32.NewProc("CombineRgn")
	procSaveDC                 = gdi32.NewProc("SaveDC")
	procRestoreDC              = gdi32.NewProc("RestoreDC")
	procIntersectClipRect      = gdi32.NewProc("IntersectClipRect")

	procRtlGetVersion = ntdll.NewProc("RtlGetVersion")
	procRtlMoveMemory = ntdll.NewProc("RtlMoveMemory")

	hwndTopmost = ^uintptr(0)
)

// --- окно ---

type overlayWindow struct {
	o *Overlay

	hInst    windows.Handle
	content  windows.Handle
	chrome   windows.Handle
	chromeAt atomic.Uintptr

	barH   int32
	border int32
	minW   int32
	minH   int32

	buttons  [4]winRect // CT, opacity-, opacity+, close
	affinity uint32
	ready    bool
}

var winByHwnd sync.Map // windows.Handle -> *overlayWindow

func newPlatformWindow(o *Overlay) platformWindow {
	w := &overlayWindow{o: o, barH: 30, border: 6}
	go w.run()
	return w
}

// Render просит UI-поток перерисовать окна.
func (w *overlayWindow) Render() {
	if h := w.chromeAt.Load(); h != 0 {
		procPostMessageW.Call(h, wmOverlayRender, 0, 0)
	}
}

// Close просит закрыть окна и завершить message loop.
func (w *overlayWindow) Close() {
	if h := w.chromeAt.Load(); h != 0 {
		procPostMessageW.Call(h, wmClose, 0, 0)
	}
}

func (w *overlayWindow) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := w.init(); err != nil {
		logger.Error("Overlay: %v", err)
		return
	}

	var msg msgStruct
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

// enableDPIAwareness переключает процесс в per-monitor DPI awareness, чтобы
// окно не масштабировалось системой (чёткий текст, корректные координаты).
func enableDPIAwareness() {
	if procSetProcessDpiAwarenessContext.Find() == nil {
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
		if r, _, _ := procSetProcessDpiAwarenessContext.Call(^uintptr(3)); r != 0 {
			return
		}
	}
	if procSetProcessDpiAwareness.Find() == nil {
		// PROCESS_PER_MONITOR_DPI_AWARE = 2; S_OK = 0
		if r, _, _ := procSetProcessDpiAwareness.Call(2); r == 0 {
			return
		}
	}
	_, _, _ = procSetProcessDPIAware.Call()
}

func (w *overlayWindow) init() error {
	enableDPIAwareness()
	hInstRaw, _, _ := procGetModuleHandleW.Call(0)
	w.hInst = windows.Handle(hInstRaw)

	className := "AirPhantomOverlay"
	clsPtr, _ := syscall.UTF16PtrFromString(className)
	titlePtr, _ := syscall.UTF16PtrFromString("air_phantom")

	wc := wndClassEx{
		WndProc:   windows.NewCallback(overlayWndProc),
		Instance:  w.hInst,
		ClassName: clsPtr,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	// Класс мог быть уже зарегистрирован — ошибку игнорируем.
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	x, y, width, height, minW, minH := w.o.Geometry()
	if minW <= 0 {
		minW = 320
	}
	if minH <= 0 {
		minH = 160
	}
	if width < minW {
		width = minW
	}
	if height < minH {
		height = minH
	}
	if x < 0 || y < 0 {
		sw, _, _ := procGetSystemMetrics.Call(smCXScreen)
		x = int(int32(uint32(sw))) - width - 20
		y = 20
	}
	w.minW, w.minH = int32(minW), int32(minH)

	outer := winRect{
		Left:   int32(x),
		Top:    int32(y),
		Right:  int32(x + width),
		Bottom: int32(y + height),
	}
	inner := w.innerRect(outer)

	exContent := uint32(wsExToolWindow | wsExNoActivate | wsExLayered)
	exChrome := uint32(wsExToolWindow | wsExNoActivate | wsExLayered)
	if w.o.AlwaysOnTop() {
		exContent |= wsExTopmost
		exChrome |= wsExTopmost
	}
	if w.o.ClickThrough() {
		exContent |= wsExTransparent
	}

	content, _, err := procCreateWindowExW.Call(
		uintptr(exContent),
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(wsPopup|wsVisible),
		uintptr(inner.Left), uintptr(inner.Top),
		uintptr(inner.Right-inner.Left), uintptr(inner.Bottom-inner.Top),
		0, 0, uintptr(w.hInst), 0,
	)
	if content == 0 {
		return fmt.Errorf("CreateWindowEx(content): %v", err)
	}
	w.content = windows.Handle(content)
	winByHwnd.Store(w.content, w)

	chrome, _, err := procCreateWindowExW.Call(
		uintptr(exChrome),
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(wsPopup|wsVisible),
		uintptr(outer.Left), uintptr(outer.Top),
		uintptr(outer.Right-outer.Left), uintptr(outer.Bottom-outer.Top),
		0, 0, uintptr(w.hInst), 0,
	)
	if chrome == 0 {
		return fmt.Errorf("CreateWindowEx(chrome): %v", err)
	}
	w.chrome = windows.Handle(chrome)
	winByHwnd.Store(w.chrome, w)
	w.chromeAt.Store(chrome)

	if w.o.AlwaysOnTop() {
		procSetWindowPos.Call(uintptr(w.content), hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
		procSetWindowPos.Call(uintptr(w.chrome), hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	}

	w.updateRegion()
	w.applyOpacity()
	w.applyAffinity()

	procShowWindow.Call(uintptr(w.chrome), swShow)
	procShowWindow.Call(uintptr(w.content), swShow)

	w.ready = true
	logger.Info("Overlay: окно ответов запущено (exclude=%v, wda=0x%x)", w.o.ExcludeFromCapture(), w.affinity)
	return nil
}

func (w *overlayWindow) innerRect(outer winRect) winRect {
	return winRect{
		Left:   outer.Left + w.border,
		Top:    outer.Top + w.border + w.barH,
		Right:  outer.Right - w.border,
		Bottom: outer.Bottom - w.border,
	}
}

func (w *overlayWindow) zOrder() uintptr {
	if w.o.AlwaysOnTop() {
		return hwndTopmost
	}
	return 0
}

// followChrome переставляет content в «дырку» рамки после перемещения/ресайза.
func (w *overlayWindow) followChrome() {
	if w.chrome == 0 || w.content == 0 {
		return
	}
	var r winRect
	procGetWindowRect.Call(uintptr(w.chrome), uintptr(unsafe.Pointer(&r)))
	inner := w.innerRect(r)
	iw := inner.Right - inner.Left
	ih := inner.Bottom - inner.Top
	if iw < 1 || ih < 1 {
		return
	}
	flags := uintptr(swpNoActivate)
	if !w.o.AlwaysOnTop() {
		flags |= swpNoZOrder
	}
	procSetWindowPos.Call(
		uintptr(w.content), w.zOrder(),
		uintptr(inner.Left), uintptr(inner.Top), uintptr(iw), uintptr(ih),
		flags,
	)
	// Рамка всегда должна оставаться поверх контента.
	if w.o.AlwaysOnTop() {
		procSetWindowPos.Call(uintptr(w.chrome), hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
	}
	w.updateRegion()
}

// updateRegion пересчитывает «рамку с дыркой» chrome под текущий размер.
func (w *overlayWindow) updateRegion() {
	if w.chrome == 0 {
		return
	}
	var rc winRect
	procGetClientRect.Call(uintptr(w.chrome), uintptr(unsafe.Pointer(&rc)))
	cw := rc.Right - rc.Left
	ch := rc.Bottom - rc.Top
	if cw <= 0 || ch <= 0 {
		return
	}
	inner := winRect{
		Left:   w.border,
		Top:    w.border + w.barH,
		Right:  cw - w.border,
		Bottom: ch - w.border,
	}
	if inner.Right <= inner.Left || inner.Bottom <= inner.Top {
		return
	}
	outerRgn, _, _ := procCreateRectRgn.Call(0, 0, uintptr(cw), uintptr(ch))
	innerRgn, _, _ := procCreateRectRgn.Call(
		uintptr(inner.Left), uintptr(inner.Top), uintptr(inner.Right), uintptr(inner.Bottom),
	)
	if outerRgn == 0 || innerRgn == 0 {
		return
	}
	procCombineRgn.Call(outerRgn, outerRgn, innerRgn, rgnDiff)
	// После SetWindowRgn регион принадлежит системе — не удаляем outerRgn.
	procSetWindowRgn.Call(uintptr(w.chrome), outerRgn, 1)
	procDeleteObject.Call(innerRgn)
}

func (w *overlayWindow) applyOpacity() {
	a := uintptr(uint8(clampOpacity(w.o.Opacity())))
	procSetLayeredWindowAttributes.Call(uintptr(w.content), 0, a, lwaAlpha)
	procSetLayeredWindowAttributes.Call(uintptr(w.chrome), 0, a, lwaAlpha)
}

func (w *overlayWindow) applyClickThrough(on bool) {
	if w.content == 0 {
		return
	}
	ex, _, _ := procGetWindowLongPtrW.Call(uintptr(w.content), uintptr(gwlExStyle))
	if on {
		ex |= wsExTransparent
	} else {
		ex &^= wsExTransparent
	}
	procSetWindowLongPtrW.Call(uintptr(w.content), uintptr(gwlExStyle), ex)
	// Применяем стиль немедленно (изменение ex-style требует frame change).
	procSetWindowPos.Call(uintptr(w.content), 0, 0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged)
}

func (w *overlayWindow) applyAffinity() {
	if !w.o.ExcludeFromCapture() {
		w.affinity = wdaNone
		return
	}
	w.affinity = detectAffinity()
	if r, _, _ := procSetWindowDisplayAffinity.Call(uintptr(w.content), uintptr(w.affinity)); r == 0 {
		logger.Warn("Overlay: SetWindowDisplayAffinity(content) не удался, фолбэк WDA_MONITOR")
		w.affinity = wdaMonitor
		procSetWindowDisplayAffinity.Call(uintptr(w.content), uintptr(w.affinity))
	}
	if r, _, _ := procSetWindowDisplayAffinity.Call(uintptr(w.chrome), uintptr(w.affinity)); r == 0 {
		procSetWindowDisplayAffinity.Call(uintptr(w.chrome), uintptr(wdaMonitor))
	}
}

func detectAffinity() uint32 {
	type osVersionInfoW struct {
		Size       uint32
		Major      uint32
		Minor      uint32
		Build      uint32
		Platform   uint32
		CSDVersion [128]uint16
	}
	v := osVersionInfoW{Size: uint32(unsafe.Sizeof(osVersionInfoW{}))}
	r, _, _ := procRtlGetVersion.Call(uintptr(unsafe.Pointer(&v)))
	if r != 0 {
		return wdaMonitor
	}
	if v.Major > 10 || (v.Major == 10 && v.Build >= 19041) {
		return wdaExcludeFromCapture
	}
	return wdaMonitor
}

func (w *overlayWindow) persistGeometry() {
	if w.chrome == 0 {
		return
	}
	var r winRect
	procGetWindowRect.Call(uintptr(w.chrome), uintptr(unsafe.Pointer(&r)))
	w.o.SaveGeometry(int(r.Left), int(r.Top), int(r.Right-r.Left), int(r.Bottom-r.Top))
}

// --- hit-testing и кнопки ---

func (w *overlayWindow) layoutButtons(cw int32) {
	const pad, gap, bw = int32(8), int32(6), int32(26)
	bh := w.barH - 8
	if bh < 12 {
		bh = 12
	}
	by := w.border + 4

	// Левая группа: прозрачность −/+.
	lx := w.border + pad
	w.buttons[1] = winRect{lx, by, lx + bw, by + bh}
	lx += bw + gap
	w.buttons[2] = winRect{lx, by, lx + bw, by + bh}

	// Правая группа: click-through и закрытие (крестик — крайний справа).
	rx := cw - pad
	rx -= bw
	w.buttons[3] = winRect{rx, by, rx + bw, by + bh}
	rx -= gap
	ctw := int32(64)
	rx -= ctw
	if min := lx + bw + gap; rx < min {
		rx = min
	}
	w.buttons[0] = winRect{rx, by, rx + ctw, by + bh}
}

func mouseClient(lp uintptr, r winRect) (int32, int32) {
	sx := int32(int16(uint16(lp & 0xffff)))
	sy := int32(int16(uint16((lp >> 16) & 0xffff)))
	return sx - r.Left, sy - r.Top
}

func (w *overlayWindow) hitTest(lp uintptr) uintptr {
	if w.chrome == 0 {
		return htClient
	}
	var r winRect
	procGetWindowRect.Call(uintptr(w.chrome), uintptr(unsafe.Pointer(&r)))
	cx, cy := mouseClient(lp, r)
	cw := r.Right - r.Left
	ch := r.Bottom - r.Top
	b := w.border

	left := cx < b
	right := cx >= cw-b
	top := cy < b
	bottom := cy >= ch-b
	switch {
	case top && left:
		return htTopLeft
	case top && right:
		return htTopRight
	case bottom && left:
		return htBottomLeft
	case bottom && right:
		return htBottomRight
	case left:
		return htLeft
	case right:
		return htRight
	case top:
		return htTop
	case bottom:
		return htBottom
	}

	if cy < b+w.barH {
		w.layoutButtons(cw)
		for _, br := range w.buttons {
			if cx >= br.Left && cx < br.Right && cy >= br.Top && cy < br.Bottom {
				return htClient
			}
		}
		return htCaption
	}
	return htClient
}

func (w *overlayWindow) onChromeClick(lp uintptr) {
	if w.chrome == 0 {
		return
	}
	// WM_LBUTTONDOWN приходит в клиентских координатах (не экранных).
	cx := int32(int16(uint16(lp & 0xffff)))
	cy := int32(int16(uint16((lp >> 16) & 0xffff)))
	var rc winRect
	procGetClientRect.Call(uintptr(w.chrome), uintptr(unsafe.Pointer(&rc)))
	w.layoutButtons(rc.Right - rc.Left)
	for i, br := range w.buttons {
		if cx < br.Left || cx >= br.Right || cy < br.Top || cy >= br.Bottom {
			continue
		}
		switch i {
		case 0:
			w.applyClickThrough(w.o.ToggleClickThrough())
			logger.Info("Overlay: click_through=%v", w.o.ClickThrough())
		case 1:
			w.o.SetOpacity(w.o.Opacity() - 20)
			w.applyOpacity()
		case 2:
			w.o.SetOpacity(w.o.Opacity() + 20)
			w.applyOpacity()
		case 3:
			// Экстренное закрытие окна.
			logger.Info("Overlay: окно закрыто кнопкой")
			procPostMessageW.Call(uintptr(w.chrome), wmClose, 0, 0)
			w.o.notifyClosed()
			return
		}
		procInvalidateRect.Call(uintptr(w.chrome), 0, 0)
		return
	}
}

// --- WndProc ---

func overlayWndProc(hwnd windows.Handle, msg uint32, wp, lp uintptr) uintptr {
	v, ok := winByHwnd.Load(hwnd)
	var w *overlayWindow
	if ok {
		w, _ = v.(*overlayWindow)
	}

	switch msg {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		if w != nil {
			w.paint(hwnd)
		}
		return 0
	case wmNCHitTest:
		if w != nil && hwnd == w.chrome {
			return w.hitTest(lp)
		}
		return htClient
	case wmLButtonDown:
		if w != nil && hwnd == w.chrome {
			w.onChromeClick(lp)
		}
		return 0
	case wmMouseWheel:
		if w != nil && hwnd == w.content {
			wheel := int32(int16(uint16((wp >> 16) & 0xffff)))
			w.o.ScrollBy(int(wheel) / 120 * scrollStep)
			procInvalidateRect.Call(uintptr(w.content), 0, 0)
			return 0
		}
	case wmGetMinMaxInfo:
		if w != nil && hwnd == w.chrome {
			// Копируем MINMAXINFO без uintptr→unsafe.Pointer (чисто для vet).
			var mmi minMaxInfo
			procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&mmi)), lp, unsafe.Sizeof(mmi))
			if w.minW > 0 {
				mmi.PtMinTrackSize.X = w.minW
			}
			if w.minH > 0 {
				mmi.PtMinTrackSize.Y = w.minH
			}
			procRtlMoveMemory.Call(lp, uintptr(unsafe.Pointer(&mmi)), unsafe.Sizeof(mmi))
			return 0
		}
	case wmSize, wmMove:
		if w != nil {
			if hwnd == w.chrome {
				w.followChrome()
			}
			procInvalidateRect.Call(uintptr(hwnd), 0, 0)
			return 0
		}
	case wmExitSizeMove:
		if w != nil && hwnd == w.chrome {
			w.persistGeometry()
		}
		return 0
	case wmOverlayRender:
		if w != nil {
			if w.content != 0 {
				procInvalidateRect.Call(uintptr(w.content), 0, 0)
			}
			if w.chrome != 0 {
				procInvalidateRect.Call(uintptr(w.chrome), 0, 0)
			}
		}
		return 0
	case wmClose:
		if w != nil && hwnd == w.chrome {
			if w.content != 0 {
				c := w.content
				w.content = 0
				procDestroyWindow.Call(uintptr(c))
			}
			w.chromeAt.Store(0)
		}
		procDestroyWindow.Call(uintptr(hwnd))
		return 0
	case wmDestroy:
		winByHwnd.Delete(hwnd)
		if w != nil && hwnd == w.chrome {
			w.chromeAt.Store(0)
			procPostQuitMessage.Call(0)
		}
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wp, lp)
	return ret
}

// --- отрисовка ---

func (w *overlayWindow) paint(hwnd windows.Handle) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&ps)))

	var rc winRect
	procGetClientRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rc)))
	cw := rc.Right - rc.Left
	ch := rc.Bottom - rc.Top
	if cw <= 0 || ch <= 0 {
		return
	}

	mem, _, _ := procCreateCompatibleDC.Call(hdc)
	bm, _, _ := procCreateCompatibleBitmap.Call(hdc, uintptr(cw), uintptr(ch))
	old, _, _ := procSelectObject.Call(mem, bm)

	if hwnd == w.content {
		w.paintContent(mem, cw, ch)
	} else {
		w.paintChrome(mem, cw, ch)
	}

	procBitBlt.Call(hdc, 0, 0, uintptr(cw), uintptr(ch), mem, 0, 0, srccopy)

	procSelectObject.Call(mem, old)
	procDeleteObject.Call(bm)
	procDeleteDC.Call(mem)
}

func (w *overlayWindow) paintContent(hdc uintptr, cw, ch int32) {
	fillRect(hdc, winRect{0, 0, cw, ch}, colBg)

	fontPx := w.fontPx(w.o.FontSize())
	hfont := createFont(fontPx, "Consolas")
	if hfont == 0 {
		return
	}
	defer procDeleteObject.Call(hfont)

	lineH := -fontPx
	if lineH <= 0 {
		lineH = 18
	}
	statusH := lineH + 6
	pad := int32(10)

	vd := w.o.View()

	// Статусная строка сверху.
	drawText(hdc, vd.Status,
		winRect{pad, pad, cw - pad, pad + statusH},
		dtSingleLine|dtVCenter|dtEndEllipsis|dtNoprefix, colAccent, hfont)

	// Тело ответов с прокруткой и прилипанием к низу.
	textW := cw - 2*pad
	if textW < 10 {
		textW = 10
	}
	total := measureText(hdc, vd.Body, textW, hfont)
	viewTop := pad + statusH + 4
	viewH := ch - viewTop - pad
	if viewH < 0 {
		viewH = 0
	}
	maxScroll := total - viewH
	if maxScroll < 0 {
		maxScroll = 0
	}
	scroll := int32(vd.Scroll)
	if scroll < 0 {
		scroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	top := viewTop - maxScroll + scroll

	saved, _, _ := procSaveDC.Call(hdc)
	procIntersectClipRect.Call(hdc,
		uintptr(pad), uintptr(viewTop), uintptr(cw-pad), uintptr(ch-pad))
	drawText(hdc, vd.Body,
		winRect{pad, top, cw - pad, top + total + pad*2},
		dtWordBreak|dtNoprefix, colText, hfont)
	procRestoreDC.Call(hdc, saved)
}

func (w *overlayWindow) paintChrome(hdc uintptr, cw, ch int32) {
	// Фон рамки, затем верхняя полоса.
	fillRect(hdc, winRect{0, 0, cw, ch}, colBorder)
	fillRect(hdc, winRect{w.border, w.border, cw - w.border, w.border + w.barH}, colBarBg)

	uiFont := createFont(w.fontPx(13), "Segoe UI")
	if uiFont == 0 {
		return
	}
	defer procDeleteObject.Call(uiFont)

	vd := w.o.View()
	w.layoutButtons(cw)

	// Индикаторы работы приложения (как на телефоне): mic, loopback,
	// буфер скриншотов со счётчиком, активность ИИ.
	iconFont := createFont(w.fontPx(15), "Segoe UI Emoji")
	symFont := createFont(w.fontPx(15), "Segoe UI Symbol")
	if iconFont != 0 {
		defer procDeleteObject.Call(iconFont)
	}
	if symFont != 0 {
		defer procDeleteObject.Call(symFont)
	}

	ix := w.buttons[2].Right + 12
	const iw = int32(24)
	iconRect := winRect{ix, w.border, ix + iw, w.border + w.barH}
	drawIcon := func(glyph string, color uint32, f uintptr) {
		if f == 0 || glyph == "" {
			return
		}
		drawText(hdc, glyph, iconRect,
			dtCenter|dtVCenter|dtSingleLine|dtNoprefix, color, f)
		iconRect.Left += iw
		iconRect.Right += iw
	}

	if vd.Mic {
		drawIcon("\U0001F3A4", colMic, iconFont) // 🎤
	}
	if vd.Loopback {
		drawIcon("\U0001F442", colLoop, iconFont) // 👂
	}
	if vd.Buffer > 0 {
		drawIcon("\U0001F5BC", colBuffer, iconFont) // 🖼
		txtRect := winRect{iconRect.Left, w.border, iconRect.Left + 20, w.border + w.barH}
		drawText(hdc, fmt.Sprintf("%d", vd.Buffer), txtRect,
			dtLeft|dtVCenter|dtSingleLine|dtNoprefix, colBuffer, uiFont)
		iconRect.Left += 20
		iconRect.Right += 20
	}
	if vd.AIActive {
		drawIcon("\u2728", colSparkle, symFont) // ✨
	}

	// Кнопки: −/+ (слева), CT и красный крестик (справа).
	labels := [4]string{"CT off", "−", "+", "×"}
	if w.o.ClickThrough() {
		labels[0] = "CT on"
	}
	for i, br := range w.buttons {
		bg := colButton
		if i == 3 {
			bg = colClose
		}
		fillRect(hdc, br, bg)
		drawText(hdc, labels[i], br,
			dtCenter|dtVCenter|dtSingleLine|dtNoprefix, colText, uiFont)
	}
}

// --- GDI helpers ---

func fillRect(hdc uintptr, r winRect, color uint32) {
	brush, _, _ := procCreateSolidBrush.Call(uintptr(color))
	if brush == 0 {
		return
	}
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), brush)
	procDeleteObject.Call(brush)
}

func drawText(hdc uintptr, text string, r winRect, flags uint32, color uint32, hfont uintptr) {
	if text == "" || hfont == 0 {
		return
	}
	procSelectObject.Call(hdc, hfont)
	procSetBkMode.Call(hdc, transparentBk)
	procSetTextColor.Call(hdc, uintptr(color))
	u := utf16.Encode([]rune(text))
	if len(u) == 0 {
		return
	}
	procDrawTextW.Call(hdc,
		uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)),
		uintptr(unsafe.Pointer(&r)), uintptr(flags))
}

func measureText(hdc uintptr, text string, width int32, hfont uintptr) int32 {
	if text == "" || hfont == 0 {
		return 0
	}
	procSelectObject.Call(hdc, hfont)
	r := winRect{0, 0, width, 0}
	u := utf16.Encode([]rune(text))
	if len(u) == 0 {
		return 0
	}
	procDrawTextW.Call(hdc,
		uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)),
		uintptr(unsafe.Pointer(&r)),
		uintptr(dtCalcRect|dtWordBreak|dtNoprefix))
	return r.Bottom - r.Top
}

func createFont(px int32, face string) uintptr {
	fp, err := syscall.UTF16PtrFromString(face)
	if err != nil {
		return 0
	}
	h, _, _ := procCreateFontW.Call(
		uintptr(uint32(px)), // negative = height in logical units
		0, 0, 0,
		uintptr(fwNormal),
		0, 0, 0,
		uintptr(defaultCharset),
		0, 0,
		uintptr(cleartypeQuality),
		0,
		uintptr(unsafe.Pointer(fp)),
	)
	return h
}

func (w *overlayWindow) fontPx(pt int) int32 {
	dpi := int32(96)
	hwnd := w.content
	if hwnd == 0 {
		hwnd = w.chrome
	}
	if hwnd != 0 && procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(uintptr(hwnd)); d != 0 {
			dpi = int32(uint32(d))
		}
	}
	px := int32(pt) * dpi / 72
	if px <= 0 {
		px = 16
	}
	return -px
}
