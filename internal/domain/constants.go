package domain

// Технические дефолты. Горячие клавиши здесь не хранятся — они читаются из phantom.yaml.
const (
	DefaultHTTPAddr    = "0.0.0.0:8090"
	DefaultJPEGQuality = 80
	DefaultMaxBuffer   = 6
	DefaultSegmentMS   = 800
	DefaultSampleRate  = 16000
	DefaultCaptureMode = "window"

	// Production cloud control-plane и data-plane.
	DefaultAPIURL       = "https://kermy.org"
	DefaultGRPCEndpoint = "kermy.org:50443"

	// Оверлей ответов на ПК.
	DefaultOverlayWidth     = 720
	DefaultOverlayHeight    = 420
	DefaultOverlayMinWidth  = 320
	DefaultOverlayMinHeight = 160
	DefaultOverlayFontSize  = 18
	MinOverlayFontSize      = 8
	MaxOverlayFontSize      = 48
	DefaultOverlayOpacity   = 235
	MinOverlayOpacity       = 40
	MaxOverlayOpacity       = 255
	DefaultOverlayStatePath = "config/overlay.state.json"
)

// Режимы захвата области экрана.
const (
	CaptureWindow  = "window"  // активное окно
	CaptureMonitor = "monitor" // активный монитор
	CapturePrimary = "primary" // основной монитор
)

// Ключи горячих клавиш (используются как ключи конфигурации HotkeysConfig).
const (
	HotkeyToggleMic      = "toggle_mic"
	HotkeyToggleLoopback = "toggle_loopback"
	HotkeyScreenshot     = "screenshot"
	HotkeySendScreens    = "send_screenshots"
	HotkeyClearBuffer    = "clear_buffer"
	HotkeyScrollUp       = "scroll_up"
	HotkeyScrollDown     = "scroll_down"
	HotkeyNavPrev        = "nav_prev" // переход к предыдущему (старому) ответу ИИ
	HotkeyNavNext        = "nav_next" // переход к следующему (новому) ответу ИИ
	HotkeyTabPrev        = "tab_prev" // предыдущая вкладка канала (mic/lop/src/txt)
	HotkeyTabNext        = "tab_next" // следующая вкладка канала
	HotkeyResetContext   = "reset_context"
	HotkeySendSelection  = "send_selection"
)

// Дефолтные комбинации горячих клавиш (fallback, если в конфиге пусто).
var defaultHotkeys = map[string]string{
	HotkeyToggleMic:      "ctrl+m",
	HotkeyToggleLoopback: "ctrl+alt+a",
	HotkeyScreenshot:     "ctrl+alt+s",
	HotkeySendScreens:    "ctrl+alt+enter",
	HotkeyClearBuffer:    "ctrl+alt+c",
	HotkeyScrollUp:       "ctrl+alt+up",
	HotkeyScrollDown:     "ctrl+alt+down",
	HotkeyNavPrev:        "ctrl+alt+left",
	HotkeyNavNext:        "ctrl+alt+right",
	HotkeyTabPrev:        "ctrl+shift+,",
	HotkeyTabNext:        "ctrl+shift+.",
	HotkeyResetContext:   "ctrl+alt+r",
	HotkeySendSelection:  "ctrl+alt+q",
}

// Человекочитаемые описания действий горячих клавиш.
var hotkeyLabels = map[string]string{
	HotkeyToggleMic:      "вкл/выкл микрофон",
	HotkeyToggleLoopback: "вкл/выкл входящий звук (loopback)",
	HotkeyScreenshot:     "скриншот → буфер",
	HotkeySendScreens:    "отправить буфер скриншотов в ИИ",
	HotkeyClearBuffer:    "очистить буфер скриншотов",
	HotkeyScrollUp:       "прокрутить контент на телефоне вверх",
	HotkeyScrollDown:     "прокрутить контент на телефоне вниз",
	HotkeyNavPrev:        "предыдущий ответ ИИ",
	HotkeyNavNext:        "следующий ответ ИИ",
	HotkeyTabPrev:        "переключить вкладку назад (mic/lop/src/txt)",
	HotkeyTabNext:        "переключить вкладку вперёд (mic/lop/src/txt)",
	HotkeyResetContext:   "сбросить контекст (новый dialogID)",
	HotkeySendSelection:  "отправить выделенный текст в ИИ",
}

// HotkeyLabel возвращает описание действия по ключу хоткея.
func HotkeyLabel(key string) string {
	if l, ok := hotkeyLabels[key]; ok {
		return l
	}
	return key
}

// Типы событий, публикуемых ядром в Sink (hub / console).
const (
	EventStatus            = "status"
	EventSTT               = "stt"
	EventRequestStarted    = "request_started"
	EventAnswerDelta       = "answer_delta"
	EventAnswerDone        = "answer_done"
	EventScroll            = "scroll"        // прокрутка контента на клиенте (телефон/ПК-пульт)
	EventNav               = "nav"           // переход между ответами ИИ (←/→)
	EventTab               = "tab"           // переключение вкладки канала (mic/lop/src/txt)
	EventContextReset      = "context_reset" // контекст сброшен (новый dialogID)
	EventScreenshotAdded   = "screenshot_added"
	EventScreenshotClear   = "screenshot_cleared"
	EventScreenshotContext = "screenshot_context" // скриншот отправлен с контекстом loopback
	EventContext           = "context_changed"
	EventError             = "error"
	EventInfo              = "info"
)

// Команды с телефона.
const (
	CmdAsk          = "ask"
	CmdSendScreens  = "send_screenshots"
	CmdClear        = "clear"
	CmdToggleMic    = "toggle_mic"
	CmdToggleLoop   = "toggle_loopback"
	CmdScreenshot   = "screenshot"
	CmdSetPrompt    = "set_prompt"
	CmdSetContext   = "set_context"
	CmdReloadConfig = "reload_config"
	CmdResetContext = "reset_context"
	CmdShutdown     = "shutdown" // приложение-клиент завершено — гасим сервер
)
