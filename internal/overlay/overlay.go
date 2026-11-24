// Package overlay показывает ответы модели в отдельном окне на экране ПК.
// Окно исключается из стандартного захвата (OBS/Zoom) через
// SetWindowDisplayAffinity на Windows; на других ОС — заглушка.
package overlay

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"air_phantom/internal/domain"
)

// platformWindow — платформенная реализация окна (Windows/заглушка).
type platformWindow interface {
	// Render просит окно перерисоваться (потокобезопасно).
	Render()
	// Close закрывает окна и завершает UI-поток.
	Close()
}

// Overlay — приёмник событий ядра (phantom.Sink) с окном на экране.
type Overlay struct {
	cfg domain.OverlayConfig

	mu           sync.Mutex
	answers      map[domain.Origin][]string
	selected     domain.Origin
	scroll       int // смещение вверх от «прилипания к низу», px
	mic          bool
	loopback     bool
	buffer       int
	contextName  string
	sttInterim   string
	sttFinals    []string
	aiActive     bool
	opacity      int
	clickThrough bool
	rect         persistState // текущая геометрия (x,y,w,h)

	win       platformWindow
	closeOnce sync.Once
	stopped   chan struct{}
	onClose   func() // вызывается при нажатии кнопки экстренного закрытия окна
}

var originOrder = []domain.Origin{
	domain.OriginMic,
	domain.OriginLoopback,
	domain.OriginScreenshot,
	domain.OriginText,
}

// New создаёт оверлей и запускает окно. По ctx.Done() окно закрывается.
func New(ctx context.Context, cfg domain.OverlayConfig) *Overlay {
	o := &Overlay{
		cfg:          cfg,
		answers:      make(map[domain.Origin][]string),
		selected:     domain.OriginMic,
		opacity:      clampOpacity(cfg.Opacity),
		clickThrough: cfg.ClickThrough,
		stopped:      make(chan struct{}),
	}
	o.rect = persistState{
		X:       cfg.X,
		Y:       cfg.Y,
		Width:   cfg.Width,
		Height:  cfg.Height,
		Opacity: o.opacity,
	}
	o.loadState()
	o.win = newPlatformWindow(o)
	go func() {
		select {
		case <-ctx.Done():
		case <-o.stopped:
		}
		o.Close()
	}()
	return o
}

// SetOnClose задаёт обработчик кнопки экстренного закрытия окна (крестик).
func (o *Overlay) SetOnClose(fn func()) {
	o.mu.Lock()
	o.onClose = fn
	o.mu.Unlock()
}

// notifyClosed вызывает обработчик закрытия (если задан) в отдельной горутине.
func (o *Overlay) notifyClosed() {
	o.mu.Lock()
	fn := o.onClose
	o.mu.Unlock()
	if fn != nil {
		go fn()
	}
}

// Close идемпотентно закрывает окно.
func (o *Overlay) Close() {
	o.closeOnce.Do(func() {
		if o.win != nil {
			o.win.Close()
		}
		close(o.stopped)
	})
}

// Emit реализует phantom.Sink: обновляет состояние и просит окно перерисоваться.
func (o *Overlay) Emit(ev domain.Event) {
	o.mu.Lock()

	switch ev.Type {
	case domain.EventStatus:
		if ev.Mic != nil {
			o.mic = *ev.Mic
		}
		if ev.Loopback != nil {
			o.loopback = *ev.Loopback
		}
		if ev.Count > 0 || ev.Screenshot == nil {
			o.buffer = ev.Count
		}
		if ev.Context != "" {
			o.contextName = ev.Context
		}

	case domain.EventSTT:
		if ev.Final {
			if s := strings.TrimSpace(ev.Text); s != "" {
				o.sttFinals = append(o.sttFinals, s)
				if len(o.sttFinals) > 3 {
					o.sttFinals = o.sttFinals[len(o.sttFinals)-3:]
				}
			}
			o.sttInterim = ""
		} else {
			o.sttInterim = ev.Text
		}

	case domain.EventRequestStarted:
		o.answers[ev.Origin] = append(o.answers[ev.Origin], "")
		o.scroll = 0
		o.aiActive = true
		// Показываем канал, по которому пришёл новый запрос.
		o.selected = ev.Origin

	case domain.EventAnswerDelta:
		list := o.answers[ev.Origin]
		if len(list) == 0 {
			list = []string{ev.Text}
		} else {
			list[len(list)-1] += ev.Text
		}
		o.answers[ev.Origin] = trimAnswers(list)
		o.aiActive = true
		o.scroll = 0 // автопрокрутка к свежему

	case domain.EventAnswerDone:
		o.aiActive = false
		list := o.answers[ev.Origin]
		msg := strings.TrimSpace(ev.Message)
		switch {
		case len(list) == 0:
			if msg != "" {
				list = []string{ev.Message}
			}
		case msg != "":
			// Финальный ответ авторитетнее накопленных дельт.
			list[len(list)-1] = ev.Message
		case strings.TrimSpace(list[len(list)-1]) == "":
			// Дельт не было и message пуст — пустую запись убираем.
			list = list[:len(list)-1]
		}
		o.answers[ev.Origin] = trimAnswers(list)
		o.scroll = 0

	case domain.EventScroll:
		// Scroll < 0 — вверх (показать более старое), > 0 — вниз.
		o.scroll -= ev.Scroll * scrollStep
		if o.scroll < 0 {
			o.scroll = 0
		}

	case domain.EventNav:
		o.scroll -= ev.Nav * scrollStep * 4
		if o.scroll < 0 {
			o.scroll = 0
		}

	case domain.EventTab:
		if n := len(originOrder); n > 0 {
			idx := 0
			for i, v := range originOrder {
				if v == o.selected {
					idx = i
					break
				}
			}
			idx = ((idx+ev.Tab)%n + n) % n
			o.selected = originOrder[idx]
			o.scroll = 0
		}

	case domain.EventContextReset:
		o.answers = make(map[domain.Origin][]string)
		o.selected = domain.OriginMic
		o.scroll = 0
		o.sttInterim = ""
		o.sttFinals = nil
		o.aiActive = false

	case domain.EventContext:
		o.contextName = ev.Context

	case domain.EventScreenshotAdded:
		o.buffer = ev.Count

	case domain.EventScreenshotClear:
		o.buffer = 0
	}

	o.mu.Unlock()

	if o.win != nil {
		o.win.Render()
	}
}

const scrollStep = 60

func trimAnswers(list []string) []string {
	const max = 20
	if len(list) > max {
		return list[len(list)-max:]
	}
	return list
}

// viewData — снимок для рендера.
type viewData struct {
	Status   string
	Body     string
	Scroll   int
	Mic      bool
	Loopback bool
	Buffer   int
	AIActive bool
}

// View отдаёт данные для отрисовки (вызывается из UI-потока).
func (o *Overlay) View() viewData {
	o.mu.Lock()
	defer o.mu.Unlock()

	status := fmt.Sprintf("mic %s   loop %s   buf %d   ctx: %s   [%s]",
		onOff(o.mic), onOff(o.loopback), o.buffer, orDash(o.contextName), originLabel(o.selected))

	var b strings.Builder
	list := o.answers[o.selected]
	for i, a := range list {
		if i > 0 {
			b.WriteString("\n\n")
		}
		a = strings.TrimRight(a, " \n\t\r")
		b.WriteString(a)
		if a == "" && i == len(list)-1 {
			b.WriteString("…")
		}
	}
	if b.Len() == 0 {
		b.WriteString("Ожидание ответа модели…")
	}

	if o.cfg.ShowSTT {
		var stt []string
		stt = append(stt, o.sttFinals...)
		if s := strings.TrimSpace(o.sttInterim); s != "" {
			stt = append(stt, s)
		}
		if len(stt) > 0 {
			b.WriteString("\n\n[речь]\n")
			b.WriteString(strings.Join(stt, "\n"))
		}
	}

	return viewData{
		Status:   status,
		Body:     b.String(),
		Scroll:   o.scroll,
		Mic:      o.mic,
		Loopback: o.loopback,
		Buffer:   o.buffer,
		AIActive: o.aiActive,
	}
}

func onOff(v bool) string {
	if v {
		return "[on] "
	}
	return "[off]"
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func originLabel(o domain.Origin) string {
	switch o {
	case domain.OriginMic:
		return "mic"
	case domain.OriginLoopback:
		return "loop"
	case domain.OriginScreenshot:
		return "src"
	case domain.OriginText:
		return "txt"
	default:
		return string(o)
	}
}

// --- runtime-настройки (читаются/меняются окном) ---

func (o *Overlay) Opacity() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.opacity
}

func (o *Overlay) ClickThrough() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.clickThrough
}

// SetOpacity меняет прозрачность (40..255), сохраняет state и возвращает значение.
func (o *Overlay) SetOpacity(v int) int {
	o.mu.Lock()
	o.opacity = clampOpacity(v)
	out := o.opacity
	o.mu.Unlock()
	o.writeState()
	return out
}

// ToggleClickThrough инвертирует режим «клики насквозь».
// Начальное значение задаётся в phantom.yaml (overlay.click_through).
func (o *Overlay) ToggleClickThrough() bool {
	o.mu.Lock()
	o.clickThrough = !o.clickThrough
	out := o.clickThrough
	o.mu.Unlock()
	return out
}

func (o *Overlay) FontSize() int { return o.cfg.FontSize }
func (o *Overlay) ShowSTT() bool { return o.cfg.ShowSTT }
func (o *Overlay) AlwaysOnTop() bool {
	return o.cfg.AlwaysOnTop
}
func (o *Overlay) ExcludeFromCapture() bool { return o.cfg.ExcludeFromCapture }

// Geometry возвращает текущие координаты/размер и ограничения ресайза.
func (o *Overlay) Geometry() (x, y, w, h, minW, minH int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.rect.X, o.rect.Y, o.rect.Width, o.rect.Height, o.cfg.MinWidth, o.cfg.MinHeight
}

// SaveGeometry сохраняет геометрию после перемещения/ресайза.
func (o *Overlay) SaveGeometry(x, y, w, h int) {
	if w < o.cfg.MinWidth {
		w = o.cfg.MinWidth
	}
	if h < o.cfg.MinHeight {
		h = o.cfg.MinHeight
	}
	o.mu.Lock()
	o.rect.X, o.rect.Y, o.rect.Width, o.rect.Height = x, y, w, h
	o.mu.Unlock()
	o.writeState()
}

// ScrollBy прокручивает контент на delta пикселей (положительное — вверх).
func (o *Overlay) ScrollBy(delta int) {
	o.mu.Lock()
	o.scroll += delta
	if o.scroll < 0 {
		o.scroll = 0
	}
	o.mu.Unlock()
}

func clampOpacity(v int) int {
	if v < domain.MinOverlayOpacity {
		return domain.MinOverlayOpacity
	}
	if v > domain.MaxOverlayOpacity {
		return domain.MaxOverlayOpacity
	}
	return v
}
