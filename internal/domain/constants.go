package domain

// Технические дефолты. Горячие клавиши здесь не хранятся — они читаются из phantom.yaml.
const (
	DefaultHTTPAddr    = "0.0.0.0:8090"
	DefaultJPEGQuality = 80
	DefaultMaxBuffer   = 6
	DefaultSegmentMS   = 800
	DefaultSampleRate  = 16000
	DefaultCaptureMode = "window"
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
	HotkeyPanic          = "panic"
)

// Дефолтные комбинации горячих клавиш (fallback, если в конфиге пусто).
var defaultHotkeys = map[string]string{
	HotkeyToggleMic:      "ctrl+m",
	HotkeyToggleLoopback: "ctrl+alt+a",
	HotkeyScreenshot:     "ctrl+alt+s",
	HotkeySendScreens:    "ctrl+alt+enter",
	HotkeyClearBuffer:    "ctrl+alt+c",
	HotkeyPanic:          "ctrl+alt+x",
}

// Человекочитаемые описания действий горячих клавиш.
var hotkeyLabels = map[string]string{
	HotkeyToggleMic:      "вкл/выкл микрофон",
	HotkeyToggleLoopback: "вкл/выкл входящий звук (loopback)",
	HotkeyScreenshot:     "скриншот → буфер",
	HotkeySendScreens:    "отправить буфер скриншотов в ИИ",
	HotkeyClearBuffer:    "очистить буфер скриншотов",
	HotkeyPanic:          "паника: стоп всего захвата",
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
	EventStatus          = "status"
	EventSTT             = "stt"
	EventAnswerDelta     = "answer_delta"
	EventAnswerDone      = "answer_done"
	EventScreenshotAdded = "screenshot_added"
	EventScreenshotClear = "screenshot_cleared"
	EventContext         = "context_changed"
	EventError           = "error"
	EventInfo            = "info"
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
)
