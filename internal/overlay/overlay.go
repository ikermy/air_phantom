// Package overlay показывает ответы модели в отдельном окне на экране ПК.
// Окно исключается из стандартного захвата (OBS/Zoom) через
// SetWindowDisplayAffinity на Windows; на других ОС — заглушка.
package overlay

import (
	"context"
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
	// Scroll прокручивает контент: >0 — вниз, <0 — вверх.
	Scroll(delta int)
	// Page переключает страницу: >0 — вниз, <0 — вверх.
	Page(delta int)
}

// Overlay — приёмник событий ядра (phantom.Sink) с окном на экране.
type Overlay struct {
	cfg domain.OverlayConfig

	mu           sync.Mutex
	answers      map[domain.Origin][]string
	selected     domain.Origin
	mic          bool
	loopback     bool
	buffer       int
	contextName  string
	sttInterim   string
	sttFinals    []string
	active       map[domain.Origin]bool // идёт получение ответа по каналу
	fontSize     int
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
		active:       make(map[domain.Origin]bool),
		selected:     domain.OriginMic,
		fontSize:     clampFontSize(cfg.FontSize),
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
	var scrollDelta, pageDelta int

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
		o.active[ev.Origin] = true
		// Если на выбранной вкладке ещё пусто — показываем новый канал.
		// Иначе оставляем выбор пользователя, а вкладка подсветится индикатором.
		if !o.hasContentLocked(o.selected) {
			o.selected = ev.Origin
		}

	case domain.EventAnswerDelta:
		list := o.answers[ev.Origin]
		if len(list) == 0 {
			list = []string{ev.Text}
		} else {
			list[len(list)-1] += ev.Text
		}
		o.answers[ev.Origin] = trimAnswers(list)
		o.active[ev.Origin] = true

	case domain.EventAnswerDone:
		o.active[ev.Origin] = false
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

	case domain.EventScroll:
		// Scroll < 0 — вверх, > 0 — вниз.
		scrollDelta = ev.Scroll

	case domain.EventNav:
		pageDelta = ev.Nav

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
		}

	case domain.EventContextReset:
		o.answers = make(map[domain.Origin][]string)
		o.selected = domain.OriginMic
		o.sttInterim = ""
		o.sttFinals = nil
		o.active = make(map[domain.Origin]bool)

	case domain.EventContext:
		o.contextName = ev.Context

	case domain.EventScreenshotAdded:
		o.buffer = ev.Count

	case domain.EventScreenshotClear:
		o.buffer = 0
	}

	o.mu.Unlock()

	if o.win != nil {
		if scrollDelta != 0 {
			o.win.Scroll(scrollDelta)
		}
		if pageDelta != 0 {
			o.win.Page(pageDelta)
		}
		o.win.Render()
	}
}

func trimAnswers(list []string) []string {
	const max = 20
	if len(list) > max {
		return list[len(list)-max:]
	}
	return list
}

func (o *Overlay) hasContentLocked(origin domain.Origin) bool {
	for _, s := range o.answers[origin] {
		if strings.TrimSpace(s) != "" {
			return true
		}
	}
	return false
}

// viewData — снимок для рендера.
type viewData struct {
	Body     string
	Mic      bool
	Loopback bool
	Buffer   int
	Active   map[domain.Origin]bool
	Context  string
	Origin   string
}

// View отдаёт данные для отрисовки (вызывается из UI-потока).
func (o *Overlay) View() viewData {
	o.mu.Lock()
	defer o.mu.Unlock()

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

	active := make(map[domain.Origin]bool, len(o.active))
	for k, v := range o.active {
		active[k] = v
	}

	return viewData{
		Body:     b.String(),
		Mic:      o.mic,
		Loopback: o.loopback,
		Buffer:   o.buffer,
		Active:   active,
		Context:  o.contextName,
		Origin:   originLabel(o.selected),
	}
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

func (o *Overlay) FontSize() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.fontSize
}

// SetFontSize меняет размер шрифта ответов (в pt) и возвращает новое значение.
func (o *Overlay) SetFontSize(v int) int {
	o.mu.Lock()
	old := o.fontSize
	o.fontSize = clampFontSize(v)
	out := o.fontSize
	o.mu.Unlock()
	if out != old {
		o.writeFontSize(out)
	}
	return out
}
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

// SelectOrigin переключает отображаемый канал ответов (mic/loop/src/txt).
func (o *Overlay) SelectOrigin(origin domain.Origin) {
	o.mu.Lock()
	o.selected = origin
	o.mu.Unlock()
	if o.win != nil {
		o.win.Render()
	}
}

func clampFontSize(v int) int {
	if v < domain.MinOverlayFontSize {
		return domain.MinOverlayFontSize
	}
	if v > domain.MaxOverlayFontSize {
		return domain.MaxOverlayFontSize
	}
	return v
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
