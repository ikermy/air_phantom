//go:build windows

package phantom

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/ikermy/air-logger/v2/pkg/logger"
	"golang.org/x/sys/windows"
)

const (
	modAlt      = 0x0001
	modControl  = 0x0002
	modShift    = 0x0004
	modWin      = 0x0008
	modNoRepeat = 0x4000

	wmHotkey = 0x0312
	wmClose  = 0x0010

	vkShift   = 0x10
	vkControl = 0x11
	vkMenu    = 0x12
	vkLWin    = 0x5B
	vkRWin    = 0x5C
)

var (
	user32dll   = windows.NewLazySystemDLL("user32.dll")
	kernel32dll = windows.NewLazySystemDLL("kernel32.dll")

	procGetModuleHandleW = kernel32dll.NewProc("GetModuleHandleW")

	procRegisterClassExW = user32dll.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32dll.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32dll.NewProc("DefWindowProcW")
	procRegisterHotKey   = user32dll.NewProc("RegisterHotKey")
	procUnregisterHotKey = user32dll.NewProc("UnregisterHotKey")
	procGetMessageW      = user32dll.NewProc("GetMessageW")
	procTranslateMessage = user32dll.NewProc("TranslateMessage")
	procDispatchMessageW = user32dll.NewProc("DispatchMessageW")
	procPostMessageW     = user32dll.NewProc("PostMessageW")
	procPostQuitMessage  = user32dll.NewProc("PostQuitMessage")

	procGetAsyncKeyState = user32dll.NewProc("GetAsyncKeyState")
)

var (
	activeHotkeys   *Hotkeys
	activeHotkeysMu sync.RWMutex
)

type pointStruct struct {
	X int32
	Y int32
}

// msgStruct повторяет Win32 MSG.
type msgStruct struct {
	Hwnd     windows.Handle
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       pointStruct
	LPrivate uint32
}

// holdCombo — комбинация режима удержания.
type holdCombo struct {
	action HotkeyAction
	mods   uint32
	vk     uint32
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

// Hotkeys — менеджер глобальных горячих клавиш Windows.
type Hotkeys struct {
	actions map[string]HotkeyAction // key -> action
	combo   map[string]int          // normalized combo -> id
	onFire  func(HotkeyAction)

	onRelease func(HotkeyAction)
	holds     []holdCombo     // комбинации режима удержания
	holdDown  map[string]bool // normalized combo -> нажата
	seen      map[string]bool // защита от дублей среди всех комбинаций

	hwnd    windows.Handle
	runOnce sync.Once
	stop    chan struct{}
	errMu   sync.Mutex
	lastErr error

	doneCh chan struct{} // закрывается после регистрации всех комбинаций
}

// NewHotkeys создаёт менеджер. Комбинации могут повторяться — они будут пропущены с логом.
func NewHotkeys(actions []HotkeyAction, onFire, onRelease func(HotkeyAction), doneCh chan struct{}) *Hotkeys {
	h := &Hotkeys{
		actions:   make(map[string]HotkeyAction),
		combo:     make(map[string]int),
		holdDown:  make(map[string]bool),
		seen:      make(map[string]bool),
		onFire:    onFire,
		onRelease: onRelease,
		stop:      make(chan struct{}),
		doneCh:    doneCh,
	}
	id := 1
	for _, a := range actions {
		if a.Combo == "" {
			continue
		}
		norm := normalizeCombo(a.Combo)
		if h.seen[norm] {
			logger.Warn("Горячая клавиша %q указана более одного раза, пропускаю", a.Combo)
			continue
		}
		h.seen[norm] = true

		if a.Hold {
			mods, vk, ok := parseCombo(norm)
			if !ok {
				logger.Warn("Hotkeys: неверная комбинация %q", a.Combo)
				continue
			}
			h.holds = append(h.holds, holdCombo{action: a, mods: mods, vk: vk})
			continue
		}
		h.actions[a.Key] = a
		h.combo[norm] = id
		id++
	}
	return h
}

// Start запускает скрытое окно и цикл сообщений в отдельной горутине.
func (h *Hotkeys) Start() error {
	h.runOnce.Do(func() {
		go h.run()
	})
	return nil
}

// Stop останавливает цикл сообщений.
func (h *Hotkeys) Stop() {
	select {
	case <-h.stop:
		return
	default:
	}
	close(h.stop)
	if h.hwnd != 0 {
		procPostMessageW.Call(uintptr(h.hwnd), uintptr(wmClose), 0, 0)
	}
}

func (h *Hotkeys) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	className := "AirPhantomHotkeyWnd"
	hInstRaw, _, _ := procGetModuleHandleW.Call(0)
	hInst := windows.Handle(hInstRaw)
	clsPtr, _ := syscall.UTF16PtrFromString(className)
	titlePtr, _ := syscall.UTF16PtrFromString("air_phantom")

	wc := wndClassEx{
		Style:      0,
		WndProc:    windows.NewCallback(wndProc),
		Instance:   hInst,
		ClassName:  clsPtr,
		Background: 0,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	// Ошибка "класс уже зарегистрирован" игнорируется.
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		0, 0, 0, 0, 0,
		0, 0, uintptr(hInst), 0,
	)
	if hwnd == 0 {
		h.setErr(fmt.Errorf("create window: %v", err))
		logger.Error("Hotkeys: не удалось создать скрытое окно: %v", err)
		return
	}
	h.hwnd = windows.Handle(hwnd)

	activeHotkeysMu.Lock()
	activeHotkeys = h
	activeHotkeysMu.Unlock()

	for _, act := range h.actions {
		norm := normalizeCombo(act.Combo)
		id := h.combo[norm]
		mods, vk, ok := parseCombo(norm)
		if !ok {
			logger.Warn("Hotkeys: неверная комбинация %q", act.Combo)
			continue
		}
		label := act.Label
		if label == "" {
			label = act.Key
		}
		flags := mods
		if !act.Repeat {
			flags |= modNoRepeat // без повтора по умолчанию
		}
		r, _, e := procRegisterHotKey.Call(uintptr(h.hwnd), uintptr(id), uintptr(flags), uintptr(vk))
		if r == 0 {
			logger.Warn("Hotkeys: %s — %s (не зарегистрирована, занята другой программой): %v", norm, label, e)
		} else {
			logger.Info("Hotkeys: %s — %s", norm, label)
		}
	}

	// Комбинации режима удержания обслуживает низкоуровневый хук (см. installKeyboardHook).
	for _, hc := range h.holds {
		label := hc.action.Label
		if label == "" {
			label = hc.action.Key
		}
		logger.Info("Hotkeys: %s — %s (удержание)", normalizeCombo(hc.action.Combo), label)
	}

	h.LoggingDone()

	// Комбинации удержания отслеживаем опросом GetAsyncKeyState (без хука).
	if len(h.holds) > 0 {
		go h.pollHold()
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

	for a, id := range h.combo {
		_, _, _ = procUnregisterHotKey.Call(uintptr(h.hwnd), uintptr(id))
		_ = a
	}
	activeHotkeysMu.Lock()
	if activeHotkeys == h {
		activeHotkeys = nil
	}
	activeHotkeysMu.Unlock()
}

func (h *Hotkeys) LoggingDone() {
	if h.doneCh != nil {
		close(h.doneCh)
	}
}

func (h *Hotkeys) handle(id uintptr) {
	for norm, hid := range h.combo {
		if uintptr(hid) != id {
			continue
		}
		for key, a := range h.actions {
			if normalizeCombo(a.Combo) == norm && a.Key == key {
				if h.onFire != nil {
					go h.onFire(a)
				}
				return
			}
		}
	}
}

// pollHold периодически опрашивает состояние комбинаций удержания и вызывает
// onFire при нажатии / onRelease при отпускании. Опрос вместо хука — проще и
// не вмешивается в обработку клавиш другими приложениями.
func (h *Hotkeys) pollHold() {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-ticker.C:
			for _, hc := range h.holds {
				norm := normalizeCombo(hc.action.Combo)
				down := keyDown(hc.vk) && modsMatch(hc.mods)
				switch {
				case down && !h.holdDown[norm]:
					h.holdDown[norm] = true
					if h.onFire != nil {
						go h.onFire(hc.action)
					}
				case !down && h.holdDown[norm]:
					h.holdDown[norm] = false
					if h.onRelease != nil {
						go h.onRelease(hc.action)
					}
				}
			}
		}
	}
}

// modsMatch проверяет, что все требуемые модификаторы сейчас нажаты.
func modsMatch(required uint32) bool {
	if required&modControl != 0 && !keyDown(vkControl) {
		return false
	}
	if required&modAlt != 0 && !keyDown(vkMenu) {
		return false
	}
	if required&modShift != 0 && !keyDown(vkShift) {
		return false
	}
	if required&modWin != 0 && !keyDown(vkLWin) && !keyDown(vkRWin) {
		return false
	}
	return true
}

func keyDown(vk uint32) bool {
	r, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return r&0x8000 != 0
}

func (h *Hotkeys) setErr(err error) {
	h.errMu.Lock()
	h.lastErr = err
	h.errMu.Unlock()
}

func wndProc(hwnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmHotkey:
		activeHotkeysMu.RLock()
		hk := activeHotkeys
		activeHotkeysMu.RUnlock()
		if hk != nil {
			hk.handle(wParam)
		}
		return 0
	case wmClose:
		procPostQuitMessage.Call(0)
		return 0
	default:
		ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
		return ret
	}
}

// parseCombo разбирает "ctrl+alt+enter" в модификаторы и виртуальный код клавиши.
func parseCombo(combo string) (mods uint32, vk uint32, ok bool) {
	parts := strings.Split(normalizeCombo(combo), "+")
	if len(parts) == 0 {
		return 0, 0, false
	}
	for _, p := range parts {
		switch p {
		case "ctrl", "control":
			mods |= modControl
		case "alt":
			mods |= modAlt
		case "shift":
			mods |= modShift
		case "win", "super", "meta":
			mods |= modWin
		case "":
			continue
		default:
			code, found := keyCode(p)
			if !found {
				return 0, 0, false
			}
			vk = code
		}
	}
	if vk == 0 {
		return 0, 0, false
	}
	return mods, vk, true
}

func keyCode(name string) (uint32, bool) {
	switch name {
	case "enter", "return":
		return 0x0D, true
	case "space":
		return 0x20, true
	case "tab":
		return 0x09, true
	case "esc", "escape":
		return 0x1B, true
	case "backspace":
		return 0x08, true
	case "delete", "del":
		return 0x2E, true
	case "insert", "ins":
		return 0x2D, true
	case "home":
		return 0x24, true
	case "end":
		return 0x23, true
	case "pageup":
		return 0x21, true
	case "pagedown":
		return 0x22, true
	case "left":
		return 0x25, true
	case "up":
		return 0x26, true
	case "right":
		return 0x27, true
	case "down":
		return 0x28, true
	case ",", "comma", "oem_comma":
		return 0xBC, true
	case ".", "period", "dot", "oem_period":
		return 0xBE, true
	}
	if n, err := strconv.Atoi(name); err == nil && n >= 0 && n <= 9 {
		return uint32(0x30 + n), true
	}
	if len(name) == 1 {
		c := name[0]
		if c >= 'a' && c <= 'z' {
			return uint32('A' + (c - 'a')), true
		}
	}
	if strings.HasPrefix(name, "f") {
		if n, err := strconv.Atoi(name[1:]); err == nil && n >= 1 && n <= 24 {
			return uint32(0x70 + n - 1), true
		}
	}
	return 0, false
}
