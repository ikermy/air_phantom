package domain

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config — корневая конфигурация air_phantom (config/phantom.yml).
type Config struct {
	// Source — путь к фактически загруженному файлу ("" — значения по умолчанию).
	Source   string        `yaml:"-"`
	TestMode bool          `yaml:"test_mode"`
	UID      uint64        `yaml:"uid"`
	Language string        `yaml:"language"`
	Server   ServerConfig  `yaml:"server"`
	Audio    AudioConfig   `yaml:"audio"`
	Image    ImageConfig   `yaml:"image"`
	Overlay  OverlayConfig `yaml:"overlay"`
	// Phone — Android-приложение/PWA (HTTP/WS-сервер и QR). nil — включено
	// (обратная совместимость со старыми конфигами без блока phone).
	Phone    *PhoneConfig    `yaml:"phone"`
	Hotkeys  HotkeysConfig   `yaml:"hotkeys"`
	Contexts []ContextConfig `yaml:"contexts"`
	// Task-промпты по каналам: уточняют, что именно делать и когда молчать.
	// Базовый системный промпт модели (в БД) остаётся общим для всех каналов.
	// ScreenshotPrompt — запросы с кадрами (send_screenshots).
	ScreenshotPrompt string `yaml:"screenshot_prompt"`
	// MicPrompt — вопросы с микрофона (toggle_mic, push-to-talk).
	MicPrompt string `yaml:"mic_prompt"`
	// LoopbackPrompt — входящий звук (собеседник): отвечать только на техвопросы.
	LoopbackPrompt string `yaml:"loopback_prompt"`
	// TextPrompt — текстовые запросы/команды с телефона.
	TextPrompt string `yaml:"text_prompt"`
	// ScreenshotContextMessages — сколько последних реплик loopback подмешивать
	// в промпт при отправке скриншотов (0 — только системный промпт/буфер).
	ScreenshotContextMessages int `yaml:"screenshot_context_messages"`
}

type ServerConfig struct {
	Addr string `yaml:"addr"`
	TLS  bool   `yaml:"tls"`
	// Host — внешний адрес (IP/имя), попадающий в QR-ссылку. Пусто — определяется автоматически.
	Host  string `yaml:"host"`
	Token string `yaml:"token"`
}

type AudioConfig struct {
	MicDevice      string `yaml:"mic_device"`
	LoopbackDevice string `yaml:"loopback_device"`
	SampleRate     int    `yaml:"sample_rate"`
	SegmentMS      int    `yaml:"segment_ms"`
}

type ImageConfig struct {
	JPEGQuality int `yaml:"jpeg_quality"`
	MaxBuffer   int `yaml:"max_buffer"`
	// CaptureMode: "window" — активное окно, "monitor" — активный монитор,
	// "primary" — основной монитор. По умолчанию "window".
	CaptureMode string `yaml:"capture_mode"`
}

// PhoneConfig — вывод ответов на Android-приложение/PWA (HTTP/WS + QR).
type PhoneConfig struct {
	Enabled bool `yaml:"enabled"`
}

// OverlayConfig — экранное окно ответов ИИ на ПК (невидимое для захвата).
type OverlayConfig struct {
	Enabled bool `yaml:"enabled"`
	// X/Y — начальная позиция; отрицательные — авто (правый верхний угол экрана).
	X int `yaml:"x"`
	Y int `yaml:"y"`
	// Width/Height — начальный размер окна в пикселях.
	Width  int `yaml:"width"`
	Height int `yaml:"height"`
	// MinWidth/MinHeight — ограничение ресайза мышью.
	MinWidth  int `yaml:"min_width"`
	MinHeight int `yaml:"min_height"`
	// FontSize — размер шрифта ответов в pt.
	FontSize int `yaml:"font_size"`
	// Opacity — прозрачность 40..255 (255 — непрозрачно).
	Opacity            int  `yaml:"opacity"`
	AlwaysOnTop        bool `yaml:"always_on_top"`
	ClickThrough       bool `yaml:"click_through"`
	ExcludeFromCapture bool `yaml:"exclude_from_capture"`
	ShowSTT            bool `yaml:"show_stt"`
	// StatePath/Persist — сохранение геометрии/прозрачности/режима между запусками.
	StatePath string `yaml:"state_path"`
	Persist   bool   `yaml:"persist"`
}

type HotkeysConfig struct {
	ToggleMic       string `yaml:"toggle_mic"`
	ToggleLoopback  string `yaml:"toggle_loopback"`
	Screenshot      string `yaml:"screenshot"`
	SendScreenshots string `yaml:"send_screenshots"`
	ClearBuffer     string `yaml:"clear_buffer"`
	ScrollUp        string `yaml:"scroll_up"`
	ScrollDown      string `yaml:"scroll_down"`
	NavPrev         string `yaml:"nav_prev"`
	NavNext         string `yaml:"nav_next"`
	TabPrev         string `yaml:"tab_prev"`
	TabNext         string `yaml:"tab_next"`
	ResetContext    string `yaml:"reset_context"`
	SendSelection   string `yaml:"send_selection"`
}

type ContextConfig struct {
	Name   string `yaml:"name"`
	Prompt string `yaml:"prompt"`
}

// Load читает конфигурацию. Если файл не найден, пробуются альтернативные
// расширения (.yml ⇄ .yaml); если и их нет — берутся значения по умолчанию.
func Load(path string) (*Config, error) {
	c := &Config{}
	data, used, err := readConfig(path)
	if err != nil {
		return nil, err
	}
	if used != "" {
		if err := yaml.Unmarshal(data, c); err != nil {
			return nil, fmt.Errorf("phantom config %s: %w", used, err)
		}
		c.Source = used
	}
	c.applyDefaults()
	return c, nil
}

// FindConfig возвращает первый существующий файл конфигурации среди кандидатов.
// Если ничего не найдено — возвращает первый кандидат (для понятного сообщения).
func FindConfig() string {
	candidates := []string{
		"config/phantom.yml",
		"config/phantom.yaml",
		"phantom.yml",
		"phantom.yaml",
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return candidates[0]
}

// readConfig читает файл, при отсутствии пробует сменить расширение .yml/.yaml.
func readConfig(path string) ([]byte, string, error) {
	if path == "" {
		return nil, "", nil
	}
	data, err := os.ReadFile(path)
	if err == nil {
		return data, path, nil
	}
	if !os.IsNotExist(err) {
		return nil, path, fmt.Errorf("phantom config: %w", err)
	}
	if alt := swapExt(path); alt != "" {
		if data, err2 := os.ReadFile(alt); err2 == nil {
			return data, alt, nil
		}
	}
	return nil, "", nil // нет файла — дефолты
}

func swapExt(path string) string {
	switch {
	case strings.HasSuffix(path, ".yaml"):
		return strings.TrimSuffix(path, ".yaml") + ".yml"
	case strings.HasSuffix(path, ".yml"):
		return strings.TrimSuffix(path, ".yml") + ".yaml"
	default:
		return ""
	}
}

func (c *Config) applyDefaults() {
	if c.Server.Addr == "" {
		c.Server.Addr = DefaultHTTPAddr
	}
	if c.Image.JPEGQuality <= 0 || c.Image.JPEGQuality > 100 {
		c.Image.JPEGQuality = DefaultJPEGQuality
	}
	if c.Image.MaxBuffer <= 0 {
		c.Image.MaxBuffer = DefaultMaxBuffer
	}
	if c.Image.CaptureMode == "" {
		c.Image.CaptureMode = DefaultCaptureMode
	}
	// Оверлей: размеры/шрифт/прозрачность по умолчанию (0 = не задано в конфиге).
	if c.Overlay.Width <= 0 {
		c.Overlay.Width = DefaultOverlayWidth
	}
	if c.Overlay.Height <= 0 {
		c.Overlay.Height = DefaultOverlayHeight
	}
	if c.Overlay.MinWidth <= 0 {
		c.Overlay.MinWidth = DefaultOverlayMinWidth
	}
	if c.Overlay.MinHeight <= 0 {
		c.Overlay.MinHeight = DefaultOverlayMinHeight
	}
	if c.Overlay.FontSize <= 0 {
		c.Overlay.FontSize = DefaultOverlayFontSize
	}
	if c.Overlay.Opacity == 0 {
		c.Overlay.Opacity = DefaultOverlayOpacity
	}
	if c.Overlay.Opacity < MinOverlayOpacity {
		c.Overlay.Opacity = MinOverlayOpacity
	}
	if c.Overlay.Opacity > MaxOverlayOpacity {
		c.Overlay.Opacity = MaxOverlayOpacity
	}
	if c.Overlay.StatePath == "" {
		c.Overlay.StatePath = DefaultOverlayStatePath
	}
	if c.Audio.SampleRate <= 0 {
		c.Audio.SampleRate = DefaultSampleRate
	}
	if c.Audio.SegmentMS <= 0 {
		c.Audio.SegmentMS = DefaultSegmentMS
	}
	if c.UID == 0 {
		c.UID = 1
	}
	// Контекст по умолчанию.
	if len(c.Contexts) == 0 {
		c.Contexts = []ContextConfig{{
			Name:   "Общий",
			Prompt: "Ты ассистент, помогающий на техническом собеседовании. Отвечай кратко и по делу.",
		}}
	}
}

// Hotkey возвращает комбинацию по ключу, подставляя дефолт, если не задана.
func (c *Config) Hotkey(key string) string {
	var v string
	switch key {
	case HotkeyToggleMic:
		v = c.Hotkeys.ToggleMic
	case HotkeyToggleLoopback:
		v = c.Hotkeys.ToggleLoopback
	case HotkeyScreenshot:
		v = c.Hotkeys.Screenshot
	case HotkeySendScreens:
		v = c.Hotkeys.SendScreenshots
	case HotkeyClearBuffer:
		v = c.Hotkeys.ClearBuffer
	case HotkeyScrollUp:
		v = c.Hotkeys.ScrollUp
	case HotkeyScrollDown:
		v = c.Hotkeys.ScrollDown
	case HotkeyNavPrev:
		v = c.Hotkeys.NavPrev
	case HotkeyNavNext:
		v = c.Hotkeys.NavNext
	case HotkeyTabPrev:
		v = c.Hotkeys.TabPrev
	case HotkeyTabNext:
		v = c.Hotkeys.TabNext
	case HotkeyResetContext:
		v = c.Hotkeys.ResetContext
	case HotkeySendSelection:
		v = c.Hotkeys.SendSelection
	}
	if v == "" {
		v = defaultHotkeys[key]
	}
	return v
}

// ContextPrompt возвращает системный промпт контекста по имени.
func (c *Config) ContextPrompt(name string) (string, bool) {
	for _, ctx := range c.Contexts {
		if ctx.Name == name {
			return ctx.Prompt, true
		}
	}
	return "", false
}

// PhoneEnabled сообщает, включён ли вывод на телефон/PWA.
// Отсутствие блока phone в конфиге считается включённым режимом.
func (c *Config) PhoneEnabled() bool {
	if c.Phone == nil {
		return true
	}
	return c.Phone.Enabled
}

// EnsureToken возвращает токен доступа, генерируя его при отсутствии.
func (c *Config) EnsureToken() string {
	if c.Server.Token == "" {
		c.Server.Token = GenerateToken()
	}
	return c.Server.Token
}

// GenerateToken создаёт короткий hex-токен.
func GenerateToken() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "phantom"
	}
	return hex.EncodeToString(b)
}
