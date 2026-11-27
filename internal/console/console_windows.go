//go:build windows

// Package console управляет консольным окном процесса на Windows:
// в обычном режиме (-H=windowsgui) окно не создаётся системой, поэтому
// приложение выделяет его само, чтобы показать статус и запросить код
// привязки. После подключения телефона консоль полностью освобождается
// (FreeConsole) — окно исчезает из панели задач и Alt+Tab; при отключении
// создаётся заново.
package console

import (
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	swShow    = 5
	swRestore = 9
	// Кодовая страница UTF-8, чтобы корректно выводить русский текст.
	cpUTF8 = 65001
)

var (
	mu        sync.Mutex
	allocated bool
	onShow    func()

	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	user32   = windows.NewLazySystemDLL("user32.dll")

	procAllocConsole          = kernel32.NewProc("AllocConsole")
	procFreeConsole           = kernel32.NewProc("FreeConsole")
	procGetConsoleWindow      = kernel32.NewProc("GetConsoleWindow")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	procSetConsoleOutputCP    = kernel32.NewProc("SetConsoleOutputCP")
	procShowWindow            = user32.NewProc("ShowWindow")
)

func consoleWindow() uintptr {
	h, _, _ := procGetConsoleWindow.Call()
	return h
}

// ownConsole сообщает, что консоль принадлежит только этому процессу
// (запуск двойным щелчком или выделенная консоль GUI-приложения), а не
// разделена с родительским терминалом. Позволяет безопасно освобождать окно,
// не закрывая чужую консоль cmd/PowerShell.
func ownConsole() bool {
	if allocated {
		return true
	}
	var pids [64]uint32
	n, _, _ := procGetConsoleProcessList.Call(
		uintptr(unsafe.Pointer(&pids[0])),
		uintptr(len(pids)),
	)
	return n <= 1
}

// allocConsole создаёт консоль, подключает stdin/stdout/stderr и UTF-8.
func allocConsole() bool {
	if ret, _, _ := procAllocConsole.Call(); ret == 0 {
		return false
	}
	if in, err := os.OpenFile("CONIN$", os.O_RDWR, 0); err == nil {
		os.Stdin = in
	}
	if out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
		os.Stdout = out
		os.Stderr = out
	}
	procSetConsoleOutputCP.Call(cpUTF8)
	allocated = true
	return true
}

// SetOnShow задаёт колбэк, который заново печатает содержимое окна после
// повторного создания консоли.
func SetOnShow(fn func()) {
	mu.Lock()
	onShow = fn
	mu.Unlock()
}

// EnsureVisible выделяет консоль, если её нет, и показывает окно.
func EnsureVisible() {
	mu.Lock()
	defer mu.Unlock()

	h := consoleWindow()
	if h == 0 {
		if !allocConsole() {
			return
		}
		h = consoleWindow()
	}
	if h != 0 {
		procShowWindow.Call(h, swShow)
	}
}

// Hide полностью освобождает консоль: окно исчезает из панели задач,
// из Alt+Tab и из трея. Процесс продолжает работу в фоне.
func Hide() {
	mu.Lock()
	defer mu.Unlock()
	if !ownConsole() {
		return
	}
	// Сначала прячем окно, затем отсоединяем процесс — консоль закрывается.
	if h := consoleWindow(); h != 0 {
		procShowWindow.Call(h, 0) // SW_HIDE
	}
	procFreeConsole.Call()
	if out, err := os.OpenFile("NUL", os.O_WRONLY, 0); err == nil {
		os.Stdout = out
		os.Stderr = out
	}
	allocated = false
}

// Show создаёт консоль заново (если была освобождена) и показывает окно.
func Show() {
	mu.Lock()
	var redraw func()
	if consoleWindow() == 0 {
		if !allocConsole() {
			mu.Unlock()
			return
		}
		redraw = onShow
	}
	if h := consoleWindow(); h != 0 {
		procShowWindow.Call(h, swRestore)
	}
	mu.Unlock()
	if redraw != nil {
		redraw()
	}
}
