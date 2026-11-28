//go:build windows

package overlay

import (
	"fmt"
	"runtime"
	"strings"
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
	wsPopup        = 0x80000000
	wsVisible      = 0x10000000
	wsChild        = 0x40000000
	wsClipChildren = 0x02000000
	wsVScroll      = 0x00200000

	esMultiline   = 0x0004
	esAutoVScroll = 0x0040
	esNoHideSel   = 0x0100
	esReadOnly    = 0x0800

	wsExTopmost     = 0x00000008
	wsExTransparent = 0x00000020
	wsExToolWindow  = 0x00000080
	wsExLayered     = 0x00080000
	wsExNoActivate  = 0x08000000

	// GWL_EXSTYLE = -20 (two's complement, low 32 bits).
	gwlExStyle = 0xFFFFFFEC
	// GWLP_WNDPROC = -4.
	gwlWndProc = 0xFFFFFFFC

	swShow = 5

	wmTimer = 0x0113

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020

	wmPaint          = 0x000F
	wmEraseBkgnd     = 0x0014
	wmGetMinMaxInfo  = 0x0024
	wmSetFont        = 0x0030
	wmSize           = 0x0005
	wmVScroll        = 0x0115
	wmCtlColorEdit   = 0x0133
	wmCtlColorStatic = 0x0138
	wmMove           = 0x0003
	wmClose          = 0x0010
	wmDestroy        = 0x0002
	wmNCHitTest      = 0x0084
	wmLButtonDown    = 0x0201
	wmMouseWheel     = 0x020A
	wmExitSizeMove   = 0x0232
	wmApp            = 0x8000
	wmOverlayRender  = wmApp + 1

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

	sbVert     = 1
	sbLineUp   = 0
	sbLineDown = 1
	sbPageUp   = 2
	sbPageDown = 3
	sbTop      = 6
	sbBottom   = 7

	emGetSel = 0x00B0
	emSetSel = 0x00B1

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

	vkControl = 0x11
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
	colOff     uint32 = 0x006E635A // #5a636e (выключено)
	colTabSel  uint32 = 0x00EB6F1F // #1f6feb (выбранная вкладка)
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
	procSetTimer         = user32.NewProc("SetTimer")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procGetWindowRect    = user32.NewProc("GetWindowRect")
	procGetClientRect    = user32.NewProc("GetClientRect")
	procBeginPaint       = user32.NewProc("BeginPaint")
	procEndPaint         = user32.NewProc("EndPaint")
	procInvalidateRect   = user32.NewProc("InvalidateRect")
	procSetWindowRgn     = user32.NewProc("SetWindowRgn")
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	procGetDpiForWindow  = user32.NewProc("GetDpiForWindow")
	procSendMessageW     = user32.NewProc("SendMessageW")
	procMoveWindow       = user32.NewProc("MoveWindow")
	procSetWindowTextW   = user32.NewProc("SetWindowTextW")
	procSetFocus         = user32.NewProc("SetFocus")
	procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")
	procShowScrollBar    = user32.NewProc("ShowScrollBar")
	procCallWindowProcW  = user32.NewProc("CallWindowProcW")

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
	procSetBkColor             = gdi32.NewProc("SetBkColor")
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

	hInst       windows.Handle
	content     windows.Handle
	chrome      windows.Handle
	edit        windows.Handle
	editAt      atomic.Uintptr
	editOldProc uintptr
	editFont    uintptr
	bgBrush     uintptr
	lastText    string
	chromeAt    atomic.Uintptr

	barH   int32
	border int32
	minW   int32
	minH   int32

	buttons  [4]winRect // CT, opacity-, opacity+, close
	tabs     [4]winRect // mic, loop, src, txt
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

	// В интерактивном режиме окно ответов может получать фокус (для выделения
	// текста и Ctrl+C), в click-through — не активируется и пропускает клики.
	exContent := uint32(wsExToolWindow | wsExLayered)
	exChrome := uint32(wsExToolWindow | wsExNoActivate | wsExLayered)
	if w.o.AlwaysOnTop() {
		exContent |= wsExTopmost
		exChrome |= wsExTopmost
	}
	if w.o.ClickThrough() {
		exContent |= wsExTransparent | wsExNoActivate
	}

	content, _, err := procCreateWindowExW.Call(
		uintptr(exContent),
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(wsPopup|wsVisible|wsClipChildren),
		uintptr(inner.Left), uintptr(inner.Top),
		uintptr(inner.Right-inner.Left), uintptr(inner.Bottom-inner.Top),
		0, 0, uintptr(w.hInst), 0,
	)
	if content == 0 {
		return fmt.Errorf("CreateWindowEx(content): %v", err)
	}
	w.content = windows.Handle(content)
	winByHwnd.Store(w.content, w)

	// Нативный read-only EDIT: выделение мышью, Ctrl+C, контекстное меню.
	editClass, _ := syscall.UTF16PtrFromString("EDIT")
	edit, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(editClass)),
		0,
		uintptr(wsChild|wsVisible|wsVScroll|esMultiline|esReadOnly|esAutoVScroll|esNoHideSel),
		10, 10,
		uintptr(inner.Right-inner.Left-20), uintptr(inner.Bottom-inner.Top-20),
		uintptr(w.content), 0, uintptr(w.hInst), 0,
	)
	if edit == 0 {
		return fmt.Errorf("CreateWindowEx(edit): %v", err)
	}
	w.edit = windows.Handle(edit)
	w.editAt.Store(edit)
	winByHwnd.Store(w.edit, w)
	// Сабкласс EDIT: колесо мыши превращаем в WM_VSCROLL.
	w.editOldProc, _, _ = procSetWindowLongPtrW.Call(
		uintptr(w.edit), uintptr(gwlWndProc), windows.NewCallback(editWndProc))
	w.bgBrush, _, _ = procCreateSolidBrush.Call(uintptr(colBg))
	w.editFont = createFont(w.fontPx(w.o.FontSize()), "Consolas")
	if w.editFont != 0 {
		procSendMessageW.Call(uintptr(w.edit), wmSetFont, w.editFont, 1)
	}
	// Скроллбар нужен EDIT для прокрутки колесом, но визуально скрываем.
	procShowScrollBar.Call(uintptr(w.edit), sbVert, 0)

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
		// Некоторые приложения переставляют z-order; периодически поднимаем окна.
		procSetTimer.Call(uintptr(w.content), 1, 1500, 0)
	}

	w.updateRegion()
	w.applyOpacity()
	w.applyAffinity()
	w.layoutEdit()
	w.updateEditText()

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

// layoutEdit растягивает EDIT на клиентскую область content с отступами.
func (w *overlayWindow) layoutEdit() {
	if w.content == 0 || w.edit == 0 {
		return
	}
	var rc winRect
	procGetClientRect.Call(uintptr(w.content), uintptr(unsafe.Pointer(&rc)))
	const pad = int32(8)
	cw := rc.Right - rc.Left - 2*pad
	ch := rc.Bottom - rc.Top - 2*pad
	if cw < 10 {
		cw = 10
	}
	if ch < 10 {
		ch = 10
	}
	procMoveWindow.Call(uintptr(w.edit),
		uintptr(pad), uintptr(pad), uintptr(cw), uintptr(ch), 1)
}

// updateEditText обновляет текст ответов в EDIT и прокручивает к свежему.
func (w *overlayWindow) updateEditText() {
	if w.edit == 0 {
		return
	}
	vd := w.o.View()
	if vd.Body == w.lastText {
		return
	}
	w.lastText = vd.Body
	// Сохраняем пользовательское выделение при стриме.
	var selStart, selEnd uint32
	procSendMessageW.Call(uintptr(w.edit), emGetSel,
		uintptr(unsafe.Pointer(&selStart)), uintptr(unsafe.Pointer(&selEnd)))

	// EDIT ожидает CRLF для переводов строк.
	body := strings.ReplaceAll(vd.Body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\n", "\r\n")
	p, _ := syscall.UTF16PtrFromString(body)
	procSetWindowTextW.Call(uintptr(w.edit), uintptr(unsafe.Pointer(p)))

	if selEnd > selStart {
		procSendMessageW.Call(uintptr(w.edit), emSetSel, uintptr(selStart), uintptr(selEnd))
	} else {
		// Автопрокрутка к свежему ответу, если ничего не выделено.
		procSendMessageW.Call(uintptr(w.edit), wmVScroll, sbBottom, 0)
	}
}

// Scroll — прокрутка строками (вызывается из Emit, вне UI-потока).
func (w *overlayWindow) Scroll(delta int) {
	h := w.editAt.Load()
	if h == 0 || delta == 0 {
		return
	}
	code := uintptr(sbLineUp)
	if delta > 0 {
		code = sbLineDown
	}
	n := delta
	if n < 0 {
		n = -n
	}
	if n > 30 {
		n = 30
	}
	for i := 0; i < n; i++ {
		procSendMessageW.Call(h, wmVScroll, code, 0)
	}
}

// Page — прокрутка страницами.
func (w *overlayWindow) Page(delta int) {
	h := w.editAt.Load()
	if h == 0 || delta == 0 {
		return
	}
	code := uintptr(sbPageUp)
	if delta > 0 {
		code = sbPageDown
	}
	n := delta
	if n < 0 {
		n = -n
	}
	if n > 10 {
		n = 10
	}
	for i := 0; i < n; i++ {
		procSendMessageW.Call(h, wmVScroll, code, 0)
	}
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

// applyFont пересоздаёт шрифт EDIT после изменения размера.
func (w *overlayWindow) applyFont() {
	if w.edit == 0 {
		return
	}
	old := w.editFont
	w.editFont = createFont(w.fontPx(w.o.FontSize()), "Consolas")
	if w.editFont != 0 {
		procSendMessageW.Call(uintptr(w.edit), wmSetFont, w.editFont, 1)
	}
	if old != 0 {
		procDeleteObject.Call(old)
	}
	w.layoutEdit()
}

func (w *overlayWindow) applyClickThrough(on bool) {
	if w.content == 0 {
		return
	}
	ex, _, _ := procGetWindowLongPtrW.Call(uintptr(w.content), uintptr(gwlExStyle))
	if on {
		// Сквозные клики: не активируемся и пропускаем мышь.
		ex |= wsExTransparent | wsExNoActivate
	} else {
		// Интерактивный режим: можно ставить фокус и выделять текст.
		ex &^= wsExTransparent | wsExNoActivate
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

	// Вкладки каналов: mic / loop / src / txt.
	tw := [4]int32{34, 46, 34, 34}
	tx := lx + bw + 10
	for i := range w.tabs {
		w.tabs[i] = winRect{tx, by, tx + tw[i], by + bh}
		tx += tw[i] + 4
	}
	tabsEnd := tx - 4

	// Правая группа: click-through и закрытие (крестик — крайний справа).
	rx := cw - pad
	rx -= bw
	w.buttons[3] = winRect{rx, by, rx + bw, by + bh}
	rx -= gap
	ctw := int32(32)
	rx -= ctw
	if min := tabsEnd + 8; rx < min {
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
		for _, tr := range w.tabs {
			if cx >= tr.Left && cx < tr.Right && cy >= tr.Top && cy < tr.Bottom {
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
	// Ctrl зажат → −/+ меняют размер шрифта, иначе — прозрачность.
	ctrl := false
	if k, _, _ := procGetAsyncKeyState.Call(vkControl); int16(k) < 0 {
		ctrl = true
	}

	for i, br := range w.buttons {
		if cx < br.Left || cx >= br.Right || cy < br.Top || cy >= br.Bottom {
			continue
		}
		switch i {
		case 0:
			w.applyClickThrough(w.o.ToggleClickThrough())
			logger.Info("Overlay: click_through=%v", w.o.ClickThrough())
		case 1:
			if ctrl {
				w.o.SetFontSize(w.o.FontSize() - 1)
				w.applyFont()
				logger.Info("Overlay: font_size=%d", w.o.FontSize())
			} else {
				w.o.SetOpacity(w.o.Opacity() - 20)
				w.applyOpacity()
			}
		case 2:
			if ctrl {
				w.o.SetFontSize(w.o.FontSize() + 1)
				w.applyFont()
				logger.Info("Overlay: font_size=%d", w.o.FontSize())
			} else {
				w.o.SetOpacity(w.o.Opacity() + 20)
				w.applyOpacity()
			}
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

	// Клик по вкладке канала переключает отображаемые ответы.
	for i, tr := range w.tabs {
		if cx < tr.Left || cx >= tr.Right || cy < tr.Top || cy >= tr.Bottom {
			continue
		}
		if i < len(originOrder) {
			w.o.SelectOrigin(originOrder[i])
		}
		if w.content != 0 {
			procInvalidateRect.Call(uintptr(w.content), 0, 0)
		}
		procInvalidateRect.Call(uintptr(w.chrome), 0, 0)
		return
	}
}

// --- WndProc ---

// editWndProc — сабкласс нативного EDIT. Колесо мыши прокручивает текст
// через WM_VSCROLL (работает независимо от фокуса и системных настроек).
func editWndProc(hwnd windows.Handle, msg uint32, wp, lp uintptr) uintptr {
	v, ok := winByHwnd.Load(hwnd)
	var w *overlayWindow
	if ok {
		w, _ = v.(*overlayWindow)
	}

	switch msg {
	case wmMouseWheel:
		if w != nil && w.edit != 0 {
			w.scrollWheel(wp)
		}
		return 0
	case wmDestroy:
		winByHwnd.Delete(hwnd)
	}

	if w == nil {
		r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wp, lp)
		return r
	}
	r, _, _ := procCallWindowProcW.Call(w.editOldProc, uintptr(hwnd), uintptr(msg), wp, lp)
	return r
}

func (w *overlayWindow) scrollWheel(wp uintptr) {
	delta := int32(int16(uint16((wp >> 16) & 0xffff)))
	notches := int(delta) / 120
	if notches == 0 {
		if delta > 0 {
			notches = 1
		} else if delta < 0 {
			notches = -1
		} else {
			return
		}
	}
	code := uintptr(sbLineUp)
	if notches < 0 {
		code = sbLineDown
		notches = -notches
	}
	if notches > 10 {
		notches = 10
	}
	for i := 0; i < notches; i++ {
		procSendMessageW.Call(uintptr(w.edit), wmVScroll, code, 0)
	}
}

func overlayWndProc(hwnd windows.Handle, msg uint32, wp, lp uintptr) uintptr {
	v, ok := winByHwnd.Load(hwnd)
	var w *overlayWindow
	if ok {
		w, _ = v.(*overlayWindow)
	}

	switch msg {
	case wmTimer:
		if w != nil && w.o.AlwaysOnTop() {
			if w.content != 0 {
				procSetWindowPos.Call(uintptr(w.content), hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
			}
			if h := w.chromeAt.Load(); h != 0 {
				procSetWindowPos.Call(h, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate)
			}
		}
		return 0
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
		if w != nil {
			switch {
			case hwnd == w.chrome:
				w.onChromeClick(lp)
			case hwnd == w.content && w.edit != 0:
				// Клик по области ответов — фокус на текст (Ctrl+C после выделения).
				procSetFocus.Call(uintptr(w.edit))
			}
		}
		return 0
	case wmMouseWheel:
		// Колесо над отступами контента — пробрасываем в EDIT.
		if w != nil && hwnd == w.content && w.edit != 0 {
			procSendMessageW.Call(uintptr(w.edit), wmMouseWheel, wp, lp)
			return 0
		}
	case wmCtlColorStatic, wmCtlColorEdit:
		if w != nil && w.bgBrush != 0 {
			procSetTextColor.Call(wp, uintptr(colText))
			procSetBkColor.Call(wp, uintptr(colBg))
			return w.bgBrush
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
			if hwnd == w.content {
				w.layoutEdit()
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
			w.updateEditText()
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
				procDestroyWindow.Call(uintptr(c))
				w.content = 0
			}
			w.chromeAt.Store(0)
		}
		procDestroyWindow.Call(uintptr(hwnd))
		return 0
	case wmDestroy:
		winByHwnd.Delete(hwnd)
		if w != nil {
			if hwnd == w.content {
				w.editAt.Store(0)
				w.edit = 0
				if w.editFont != 0 {
					procDeleteObject.Call(w.editFont)
					w.editFont = 0
				}
				if w.bgBrush != 0 {
					procDeleteObject.Call(w.bgBrush)
					w.bgBrush = 0
				}
			}
			if hwnd == w.chrome {
				w.chromeAt.Store(0)
				procPostQuitMessage.Call(0)
			}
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
	// Текст рисует дочерний EDIT (выделение/Ctrl+C); здесь только фон.
	fillRect(hdc, winRect{0, 0, cw, ch}, colBg)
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

	tabFont := createFont(w.fontPx(12), "Segoe UI")
	if tabFont != 0 {
		defer procDeleteObject.Call(tabFont)
	} else {
		tabFont = uiFont
	}

	vd := w.o.View()
	w.layoutButtons(cw)

	// Индикаторы работы приложения (как на телефоне): mic, loopback,
	// буфер скриншотов со счётчиком, активность ИИ.
	iconFont := createFont(w.fontPx(15), "Segoe UI Emoji")
	if iconFont != 0 {
		defer procDeleteObject.Call(iconFont)
	}

	// Кликабельные вкладки каналов: активная подсвечена, а канал, по которому
	// сейчас идёт ответ ИИ, обведён золотой рамкой.
	tabLabels := [4]string{"mic", "loop", "src", "txt"}
	for i, tr := range w.tabs {
		bg := colButton
		fg := colAccent
		if tabLabels[i] == vd.Origin {
			bg = colTabSel
			fg = colText
		}
		fillRect(hdc, tr, bg)
		trText := tr
		trText.Left += 3
		trText.Right -= 3
		drawText(hdc, tabLabels[i], trText,
			dtCenter|dtVCenter|dtSingleLine|dtNoprefix, fg, tabFont)
		if i < len(originOrder) && vd.Active[originOrder[i]] {
			fillRect(hdc, winRect{tr.Left, tr.Top, tr.Right, tr.Top + 2}, colSparkle)
			fillRect(hdc, winRect{tr.Left, tr.Bottom - 2, tr.Right, tr.Bottom}, colSparkle)
			fillRect(hdc, winRect{tr.Left, tr.Top, tr.Left + 2, tr.Bottom}, colSparkle)
			fillRect(hdc, winRect{tr.Right - 2, tr.Top, tr.Right, tr.Bottom}, colSparkle)
		}
	}

	// Служебная информация справа от вкладок.
	maxX := w.buttons[0].Left - 10
	x := w.tabs[3].Right + 12
	y0 := w.border
	y1 := w.border + w.barH

	draw := func(text string, f uintptr, color uint32, width int32, center bool) bool {
		if f == 0 || text == "" || width <= 0 || x+width > maxX {
			return false
		}
		r := winRect{x, y0, x + width, y1}
		flags := uint32(dtLeft | dtVCenter | dtSingleLine | dtNoprefix)
		if center {
			flags = dtCenter | dtVCenter | dtSingleLine | dtNoprefix
		}
		drawText(hdc, text, r, flags, color, f)
		x += width
		return true
	}
	text := func(s string, color uint32) {
		draw(s, uiFont, color, measureTextW(hdc, s, uiFont)+4, false)
	}
	icon := func(glyph string, color uint32) {
		if draw(glyph, iconFont, color, 22, true) {
			x += 2
		}
	}
	gap := func(px int32) { x += px }

	// Микрофон: красный при записи, серый когда выключен.
	micColor := colOff
	if vd.Mic {
		micColor = colMic
	}
	icon("\U0001F3A4", micColor) // 🎤
	gap(12)

	// Loopback (входящий звук): цвет иконки показывает состояние.
	loopColor := colOff
	if vd.Loopback {
		loopColor = colLoop
	}
	icon("\U0001F442", loopColor) // 👂
	gap(12)

	// Буфер скриншотов: значок + счётчик (всегда, включая 0).
	icon("\U0001F5BC", colBuffer) // 🖼
	text(fmt.Sprintf("%d", vd.Buffer), colBuffer)
	gap(10)

	// Текущий контекст (канал показан вкладками выше).
	ctx := vd.Context
	if ctx == "" {
		ctx = "-"
	}
	text(fmt.Sprintf("ctx: %s", ctx), colAccent)

	// Кнопки: −/+ (слева), click-through (иконка мыши) и красный крестик.
	labels := [4]string{"", "−", "+", "×"}
	for i, br := range w.buttons {
		bg := colButton
		if i == 3 {
			bg = colClose
		}
		fillRect(hdc, br, bg)

		if i == 0 {
			// Иконка мыши: цвет показывает режим click-through.
			color := colOff
			if w.o.ClickThrough() {
				color = colLoop
			}
			f := iconFont
			if f == 0 {
				f = uiFont
			}
			drawText(hdc, "\U0001F5B1", br,
				dtCenter|dtVCenter|dtSingleLine|dtNoprefix, color, f)
			continue
		}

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

func measureTextW(hdc uintptr, text string, hfont uintptr) int32 {
	if text == "" || hfont == 0 {
		return 0
	}
	procSelectObject.Call(hdc, hfont)
	r := winRect{}
	u := utf16.Encode([]rune(text))
	if len(u) == 0 {
		return 0
	}
	procDrawTextW.Call(hdc,
		uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)),
		uintptr(unsafe.Pointer(&r)),
		uintptr(dtCalcRect|dtSingleLine|dtNoprefix))
	return r.Right - r.Left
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
