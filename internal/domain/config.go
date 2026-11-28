package domain

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config — корневая конфигурация air_phantom (config/phantom.yml).
type Config struct {
	// Source — путь к фактически загруженному файлу ("" — значения по умолчанию).
	Source   string `yaml:"-"`
	TestMode bool   `yaml:"test_mode"`
	// Mode: "cloud" (production, gateway) или "local" (dev, DB/Router).
	// Пустое значение = cloud: подключение только через air_front.
	// Локальный режим включается явно.
	Mode string `yaml:"mode"`
	// Cloud-настройки (используются при Mode=cloud).
	APIURL          string `yaml:"api_url"`
	GRPCEndpoint    string `yaml:"grpc_endpoint"`
	ProtocolVersion int    `yaml:"protocol_version"`
	// Output: overlay | web | both. Пусто — используются overlay.enabled/phone.enabled.
	Output string `yaml:"output"`
	// DeviceID/DeviceToken заполняются enrollment'ом, не читаются из yaml.
	DeviceID    string `yaml:"-"`
	DeviceToken string `yaml:"-"`
	// Debug оставляет консоль агента видимой; иначе окно скрывается после старта.
	Debug bool `yaml:"debug"`
	// RemoteConfigVersion — версия серверного конфига, применённая при старте.
	RemoteConfigVersion int64         `yaml:"-"`
	UID                 uint64        `yaml:"uid"`
	Language            string        `yaml:"language"`
	Server              ServerConfig  `yaml:"server"`
	Audio               AudioConfig   `yaml:"audio"`
	Image               ImageConfig   `yaml:"image"`
	Overlay             OverlayConfig `yaml:"overlay"`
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
	// Source — путь к phantom.yaml (для сохранения font_size). Не из yaml.
	Source string `yaml:"-"`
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
		c.Overlay.Source = used
	}
	c.applyDefaults()
	return c, nil
}

// EnsureUserConfig копирует шаблон phantom.example.yaml в пользовательский
// каталог данных при первом запуске (MSIX не даёт писать рядом с exe).
// Возвращает путь к пользовательскому phantom.yaml, если он существует/создан.
func EnsureUserConfig() (string, error) {
	dir := strings.TrimSpace(os.Getenv("PHANTOM_DATA_DIR"))
	if dir == "" {
		base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
		if base == "" {
			base = strings.TrimSpace(os.Getenv("APPDATA"))
		}
		if base == "" {
			return "", nil
		}
		dir = filepath.Join(base, "air_phantom")
	}
	dst := filepath.Join(dir, "phantom.yaml")
	if _, err := os.Stat(dst); err == nil {
		return dst, nil
	}
	srcCandidates := []string{"phantom.example.yaml", "config/phantom.example.yaml"}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		srcCandidates = append([]string{
			filepath.Join(dir, "phantom.example.yaml"),
			filepath.Join(dir, "config", "phantom.example.yaml"),
		}, srcCandidates...)
	}
	for _, src := range srcCandidates {
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("config dir: %w", err)
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			return "", fmt.Errorf("config copy: %w", err)
		}
		return dst, nil
	}
	return "", nil
}

// FindConfig возвращает первый существующий файл конфигурации среди кандидатов.
// Если ничего не найдено — возвращает первый кандидат (для понятного сообщения).
func FindConfig() string {
	candidates := []string{}
	if dir := strings.TrimSpace(os.Getenv("PHANTOM_DATA_DIR")); dir != "" {
		candidates = append(candidates,
			filepath.Join(dir, "phantom.yaml"),
			filepath.Join(dir, "phantom.yml"),
		)
	}
	if dir := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); dir != "" {
		candidates = append(candidates,
			filepath.Join(dir, "air_phantom", "phantom.yaml"),
			filepath.Join(dir, "air_phantom", "phantom.yml"),
		)
	}
	candidates = append(candidates,
		"config/phantom.yml",
		"config/phantom.yaml",
		"phantom.yml",
		"phantom.yaml",
	)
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
	c.Overlay.AlwaysOnTop = true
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
	if c.Overlay.FontSize < MinOverlayFontSize {
		c.Overlay.FontSize = MinOverlayFontSize
	}
	if c.Overlay.FontSize > MaxOverlayFontSize {
		c.Overlay.FontSize = MaxOverlayFontSize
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
	if c.Mode == "" {
		c.Mode = "cloud"
	}
	if c.ProtocolVersion == 0 {
		c.ProtocolVersion = 1
	}
	// service.output — единственный переключатель режимов вывода в cloud.
	// В local-режиме без output сохраняем историческое overlay.enabled/phone.enabled.
	if c.Mode == "cloud" && c.Output == "" {
		c.Output = "both"
	}
	c.ApplyOutput()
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

// ApplyRemoteJSON применяет серверную конфигурацию устройства (output_mode,
// language, hotkeys). Вызывается до запуска ядра, поэтому изменения из
// air_front вступают в силу при следующем запуске агента.
func (c *Config) ApplyRemoteJSON(raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	var remote struct {
		OutputMode string            `json:"output_mode"`
		Language   string            `json:"language"`
		Hotkeys    map[string]string `json:"hotkeys"`
		Debug      bool              `json:"debug"`
	}
	if err := json.Unmarshal(raw, &remote); err != nil {
		return err
	}
	c.Debug = remote.Debug
	switch remote.OutputMode {
	case "overlay", "web", "both":
		c.Output = remote.OutputMode
		c.ApplyOutput()
	}
	if v := strings.TrimSpace(remote.Language); v != "" {
		c.Language = v
	}
	for key, value := range remote.Hotkeys {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		switch key {
		case "toggle_mic":
			c.Hotkeys.ToggleMic = value
		case "toggle_loopback":
			c.Hotkeys.ToggleLoopback = value
		case "screenshot":
			c.Hotkeys.Screenshot = value
		case "send_screenshots":
			c.Hotkeys.SendScreenshots = value
		case "clear_buffer":
			c.Hotkeys.ClearBuffer = value
		case "scroll_up":
			c.Hotkeys.ScrollUp = value
		case "scroll_down":
			c.Hotkeys.ScrollDown = value
		case "nav_prev":
			c.Hotkeys.NavPrev = value
		case "nav_next":
			c.Hotkeys.NavNext = value
		case "tab_prev":
			c.Hotkeys.TabPrev = value
		case "tab_next":
			c.Hotkeys.TabNext = value
		case "reset_context":
			c.Hotkeys.ResetContext = value
		case "send_selection":
			c.Hotkeys.SendSelection = value
		}
	}
	return nil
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

// PhoneEnabled сообщает, включён ли локальный вывод на телефон/PWA.
// По умолчанию выключен: в production подключение идёт только через air_front.
// Локальный HTTP/WS-сервер и QR остаются опциональным dev-режимом (phone.enabled).
func (c *Config) PhoneEnabled() bool {
	if c.Phone == nil {
		return false
	}
	return c.Phone.Enabled
}

// CloudMode сообщает, что агент работает через облачный gateway (без БД).
func (c *Config) CloudMode() bool {
	return c.Mode == "cloud"
}

// WebOutput сообщает, что выбран вывод в web-viewer.
func (c *Config) WebOutput() bool {
	return c.Output == "web" || c.Output == "both"
}

// ApplyOutput применяет service.output к overlay/phone.
// В cloud-режиме локальный HTTP-сервер (phone) всегда выключен: web-viewer
// живёт в air_front.
func (c *Config) ApplyOutput() {
	if c.Mode == "cloud" {
		if c.Output == "" {
			c.Output = "both"
		}
		c.Phone = &PhoneConfig{Enabled: false}
	}
	switch c.Output {
	case "overlay":
		c.Overlay.Enabled = true
	case "web":
		c.Overlay.Enabled = false
	case "both":
		c.Overlay.Enabled = true
	}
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
