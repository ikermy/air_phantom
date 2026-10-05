//go:build windows

package phantom

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

const (
	vkControlSel   = 0x11
	keyeventfKeyup = 0x0002
	cfUnicodeText  = 13
)

var (
	procKeybdEvent                 = user32dll.NewProc("keybd_event")
	procOpenClipboard              = user32dll.NewProc("OpenClipboard")
	procCloseClipboard             = user32dll.NewProc("CloseClipboard")
	procGetClipboardData           = user32dll.NewProc("GetClipboardData")
	procIsClipboardFormatAvailable = user32dll.NewProc("IsClipboardFormatAvailable")

	procGlobalSize    = kernel32dll.NewProc("GlobalSize")
	procRtlMoveMemory = kernel32dll.NewProc("RtlMoveMemory")
)

// readSelectedText имитирует Ctrl+C для активного окна и читает текст из буфера обмена.
func readSelectedText() (string, error) {
	// Ждём отпускания Alt/Shift/Win: иначе синтетический Ctrl+C, наложившись на
	// ещё зажатую комбинацию хоткея (ctrl+alt+q), превратится в ctrl+alt+c и
	// заодно вызовет clear_buffer.
	waitModifiersUp(400 * time.Millisecond)
	procKeybdEvent.Call(uintptr(vkControlSel), 0, 0, 0)
	procKeybdEvent.Call(uintptr('C'), 0, 0, 0)
	procKeybdEvent.Call(uintptr('C'), 0, uintptr(keyeventfKeyup), 0)
	procKeybdEvent.Call(uintptr(vkControlSel), 0, uintptr(keyeventfKeyup), 0)
	time.Sleep(90 * time.Millisecond)
	return readClipboardUnicode()
}

// waitModifiersUp ждёт, пока не будут нажаты Alt/Shift/Win (не дольше timeout).
func waitModifiersUp(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !keyDown(vkMenu) && !keyDown(vkShift) && !keyDown(vkLWin) && !keyDown(vkRWin) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// readClipboardUnicode читает CF_UNICODETEXT, копируя память в Go-срез
// (без преобразования uintptr → unsafe.Pointer).
func readClipboardUnicode() (string, error) {
	if r, _, _ := procIsClipboardFormatAvailable.Call(cfUnicodeText); r == 0 {
		return "", fmt.Errorf("clipboard: нет текста")
	}
	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		return "", fmt.Errorf("clipboard: OpenClipboard не удался")
	}
	defer procCloseClipboard.Call()

	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return "", fmt.Errorf("clipboard: нет данных")
	}
	size, _, _ := procGlobalSize.Call(h)
	if size == 0 {
		return "", fmt.Errorf("clipboard: пустые данные")
	}

	n := int(size)/2 + 1
	buf := make([]uint16, n)
	procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&buf[0])), h, size)
	return syscall.UTF16ToString(buf), nil
}
