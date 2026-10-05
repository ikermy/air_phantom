package domain

import "time"

// Source — источник аудио.
type Source string

const (
	SourceMic    Source = "mic"
	SourceSystem Source = "system"
)

// Origin — канал, породивший запрос/ответ. Используется как маркер, чтобы
// раскладывать ответы по местам (console/PWA) и связывать delta/done.
type Origin string

const (
	OriginMic        Origin = "mic"        // ответ на mic_prompt
	OriginLoopback   Origin = "loopback"   // ответ на вопрос из входящего звука
	OriginScreenshot Origin = "screenshot" // ответ на скриншоты
	OriginText       Origin = "text"       // текстовый запрос/команда с телефона
)

// Screenshot — кадр в буфере ядра.
type Screenshot struct {
	ID      string    `json:"id"`
	Path    string    `json:"path"`
	Width   int       `json:"width"`
	Height  int       `json:"height"`
	Monitor int       `json:"monitor"`
	Time    time.Time `json:"time"`
}

// Event — событие от ядра в Sink (hub/console) и команда от клиента.
type Event struct {
	Type       string          `json:"type"`
	Source     Source          `json:"source,omitempty"`
	Text       string          `json:"text,omitempty"`
	Final      bool            `json:"final,omitempty"`
	Message    string          `json:"message,omitempty"`
	Mic        *bool           `json:"mic,omitempty"`
	Loopback   *bool           `json:"loopback,omitempty"`
	Count      int             `json:"count,omitempty"`
	Screenshot *Screenshot     `json:"screenshot,omitempty"`
	Context    string          `json:"context,omitempty"`
	Prompt     string          `json:"prompt,omitempty"`
	Command    string          `json:"command,omitempty"`
	Contexts   []ContextConfig `json:"contexts,omitempty"`

	// Origin/RequestID — маркеры потока ответа: канал-источник и id запроса
	// (для склейки delta/done и раскладки ответов в мобильном приложении).
	Origin    Origin `json:"origin,omitempty"`
	RequestID string `json:"request_id,omitempty"`

	// Scroll — шаг прокрутки контента на клиенте (положительный — вниз).
	Scroll int `json:"scroll,omitempty"`

	// Nav — переход между ответами ИИ: -1 — предыдущий (старый), +1 — следующий (новый).
	Nav int `json:"nav,omitempty"`

	// Tab — переключение вкладки канала: -1 — назад, +1 — вперёд.
	Tab int `json:"tab,omitempty"`
}

// Redis — параметры подключения (заполняются в main.go из env).
type Redis struct {
	RedisAddr     string
	RedisPassword string
	RedisDB       int
}
