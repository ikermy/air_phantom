package phantom

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"air_phantom/internal/domain"

	"github.com/ikermy/air-common/v2/pkg/model"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// Model — минимальный контракт air-common, нужный ядру.
type Model interface {
	RequestStreaming(userID uint64, dialogID uint64, text string, onDelta func(delta string, done bool) error, files ...model.FileUpload) error
	TranscribeAudio(userID uint64, audioData []byte, fileName string) (string, error)

	// Realtime STT (только распознавание). Может не поддерживаться провайдером —
	// тогда StartRealtimeTranscription возвращает ошибку, и ядро откатывается на batch.
	StartRealtimeTranscription(userID uint64, dialogID, respId uint64) error
	SendRealtimeAudio(userID uint64, respId uint64, pcm16 []byte) error
	SubscribeRealtimeEvents(userID uint64, respId uint64) (<-chan model.RealtimeEvent, error)
	UnsubscribeRealtimeEvents(userID uint64, respId uint64, sub <-chan model.RealtimeEvent)
	CloseRealtimeSession(respId uint64)
}

// Phantom — ядро канала: владелец буфера кадров, тумблеров, аудио и хоткеев.
type Phantom struct {
	ctx    context.Context
	cfg    *domain.Config
	model  Model
	sinks  []Sink
	doneCh chan struct{} // закрывается после регистрации всех комбинаций

	audio   *AudioManager
	capture *Capture
	hotkeys *Hotkeys
	stt     *STT
	rtSTT   *RealtimeSTT

	mu          sync.Mutex
	buffer      []*domain.Screenshot
	contextName string
	context     string
	// recent — общий буфер последних реплик диалога (mic+loopback): компенсирует
	// раздельные dialogID, чтобы модель видела, о чём был разговор.
	recent []dialogTurn

	// Два dialogID: общий для mic/screenshot/text (общая история + контекст)
	// и отдельный для loopback (параллельные быстрые ответы).
	dialogMain uint64
	dialogLoop uint64

	// Очереди запросов. mainHigh — приоритет mic, mainLow — screenshot/text,
	// loopQ — loopback (свой worker, не блокирует main).
	mainHigh chan pendingReq
	mainLow  chan pendingReq
	loopQ    chan pendingReq
	reqSeq   atomic.Uint64

	mic          atomic.Bool
	loop         atomic.Bool
	seq          atomic.Uint64
	lastSt       atomic.Value // string — последний распознанный текст (для промпта)
	micDataOnce  atomic.Bool  // первая порция данных с микрофона (диагностика)
	loopDataOnce atomic.Bool  // первая порция данных с loopback (диагностика)
	loopPeak     atomic.Int64 // макс. амплитуда loopback с последнего отчёта (диагностика)
	loopChunks   atomic.Int64 // счётчик чанков loopback (диагностика)

	// onShutdown вызывается по команде shutdown от клиента (завершение приложения).
	onShutdown func()
}

// dialogTurn — одна реплика диалога: либо распознанная речь, либо ответ ИИ.
type dialogTurn struct {
	source    domain.Source
	text      string
	assistant bool // true — ответ ИИ (подмешивается в контекст loopback)
}

// pendingReq — запрос к модели, поставленный в очередь канала.
type pendingReq struct {
	prompt    string
	files     []model.FileUpload
	origin    domain.Origin
	requestID string
	onDone    func()
}

// New создаёт ядро. model может быть nil — тогда vision/STT недоступны.
func New(ctx context.Context, cfg *domain.Config, m Model, doneCh chan struct{}, sinks ...Sink) *Phantom {
	p := &Phantom{
		ctx:    ctx,
		cfg:    cfg,
		model:  m,
		sinks:  sinks,
		doneCh: doneCh,
	}
	if len(cfg.Contexts) > 0 {
		p.contextName = cfg.Contexts[0].Name
		p.context = cfg.Contexts[0].Prompt
	}
	p.mainHigh = make(chan pendingReq, 16)
	p.mainLow = make(chan pendingReq, 16)
	p.loopQ = make(chan pendingReq, 16)
	p.lastSt.Store("")
	return p
}

// SetOnShutdown задаёт обработчик завершения сервера по команде shutdown.
func (p *Phantom) SetOnShutdown(fn func()) {
	p.onShutdown = fn
}

// AddSink добавляет приёмник событий (например, WebSocket-хаб).
func (p *Phantom) AddSink(s Sink) {
	if s == nil {
		return
	}
	p.mu.Lock()
	p.sinks = append(p.sinks, s)
	p.mu.Unlock()
}

// Start инициализирует захват, аудио и горячие клавиши.
func (p *Phantom) Start() error {
	cap, err := NewCapture(p.cfg.Image.JPEGQuality, p.cfg.Image.CaptureMode)
	if err != nil {
		return err
	}
	p.capture = cap

	if p.model != nil {
		p.stt = NewSTT(p.model, p.cfg.UID, p.onTranscript)
		logger.Info("Phantom: STT активен")
	} else {
		logger.Warn("Phantom: STT недоступен (нет модели/ключа) — распознавание речи отключено")
	}

	am, err := NewAudioManager(p.cfg, p.onAudio)
	if err != nil {
		return err
	}
	p.audio = am
	if err := am.Start(); err != nil {
		return err
	}

	p.startRealtimeSTT()

	go p.mainWorker()
	go p.loopWorker()

	p.registerHotkeys()
	p.emitStatus()
	logger.Info("Phantom: ядро запущено (uid=%d, тестовый режим=%v)", p.cfg.UID, p.cfg.TestMode)
	return nil
}

// startRealtimeSTT пытается поднять realtime-распознавание на каждый источник.
// Если провайдер не поддерживает режим «только транскрипция», остаётся batch-STT.
func (p *Phantom) startRealtimeSTT() {
	if p.model == nil {
		return
	}
	p.rtSTT = NewRealtimeSTT(p.model, p.cfg.UID, p.onTranscript)
	// STT-сессии используют свои уникальные respId (не связаны с chat dialogID).
	base := uint64(time.Now().UnixNano())
	any := false
	for _, src := range []domain.Source{domain.SourceMic, domain.SourceSystem} {
		id := base + uint64(srcID(src))
		if err := p.rtSTT.Start(src, id, id); err != nil {
			logger.Warn("RealtimeSTT (%s) недоступен, использую batch: %v", src, err)
			continue
		}
		logger.Info("RealtimeSTT: сессия %s запущена (respId=%d)", src, id)
		any = true
	}
	if !any {
		p.rtSTT.Close()
		p.rtSTT = nil
		logger.Warn("RealtimeSTT недоступен ни для одного источника — распознавание через batch-STT")
	}
}

func srcID(s domain.Source) int {
	if s == domain.SourceMic {
		return 1
	}
	return 2
}

// Stop освобождает ресурсы.
func (p *Phantom) Stop() {
	if p.hotkeys != nil {
		p.hotkeys.Stop()
	}
	if p.audio != nil {
		p.audio.Close()
	}
	p.flushSTT(domain.SourceMic)
	p.flushSTT(domain.SourceSystem)
	if p.stt != nil {
		p.stt.Close()
	}
	if p.rtSTT != nil {
		p.rtSTT.Close()
	}
	if p.capture != nil {
		p.capture.Cleanup()
	}
}

func (p *Phantom) registerHotkeys() {
	actions := []HotkeyAction{
		// Микрофон — push-to-talk: включён, пока удерживается комбинация.
		{Key: domain.HotkeyToggleMic, Combo: p.cfg.Hotkey(domain.HotkeyToggleMic), Label: domain.HotkeyLabel(domain.HotkeyToggleMic), Hold: true},
		{Key: domain.HotkeyToggleLoopback, Combo: p.cfg.Hotkey(domain.HotkeyToggleLoopback), Label: domain.HotkeyLabel(domain.HotkeyToggleLoopback)},
		{Key: domain.HotkeyScreenshot, Combo: p.cfg.Hotkey(domain.HotkeyScreenshot), Label: domain.HotkeyLabel(domain.HotkeyScreenshot)},
		{Key: domain.HotkeySendScreens, Combo: p.cfg.Hotkey(domain.HotkeySendScreens), Label: domain.HotkeyLabel(domain.HotkeySendScreens)},
		{Key: domain.HotkeyClearBuffer, Combo: p.cfg.Hotkey(domain.HotkeyClearBuffer), Label: domain.HotkeyLabel(domain.HotkeyClearBuffer)},
		{Key: domain.HotkeyScrollUp, Combo: p.cfg.Hotkey(domain.HotkeyScrollUp), Label: domain.HotkeyLabel(domain.HotkeyScrollUp), Repeat: true},
		{Key: domain.HotkeyScrollDown, Combo: p.cfg.Hotkey(domain.HotkeyScrollDown), Label: domain.HotkeyLabel(domain.HotkeyScrollDown), Repeat: true},
		{Key: domain.HotkeyNavPrev, Combo: p.cfg.Hotkey(domain.HotkeyNavPrev), Label: domain.HotkeyLabel(domain.HotkeyNavPrev), Repeat: true},
		{Key: domain.HotkeyNavNext, Combo: p.cfg.Hotkey(domain.HotkeyNavNext), Label: domain.HotkeyLabel(domain.HotkeyNavNext), Repeat: true},
		{Key: domain.HotkeyTabPrev, Combo: p.cfg.Hotkey(domain.HotkeyTabPrev), Label: domain.HotkeyLabel(domain.HotkeyTabPrev)},
		{Key: domain.HotkeyTabNext, Combo: p.cfg.Hotkey(domain.HotkeyTabNext), Label: domain.HotkeyLabel(domain.HotkeyTabNext)},
		{Key: domain.HotkeyResetContext, Combo: p.cfg.Hotkey(domain.HotkeyResetContext), Label: domain.HotkeyLabel(domain.HotkeyResetContext)},
		{Key: domain.HotkeySendSelection, Combo: p.cfg.Hotkey(domain.HotkeySendSelection), Label: domain.HotkeyLabel(domain.HotkeySendSelection)},
	}
	// Ctrl+Shift+1..9 — быстрый выбор контекста по порядку contexts[].
	limit := len(p.cfg.Contexts)
	if limit > 9 {
		limit = 9
	}
	for i := 1; i <= limit; i++ {
		actions = append(actions, HotkeyAction{
			Key:   fmt.Sprintf("%s%d", contextHotkeyPrefix, i),
			Combo: fmt.Sprintf("ctrl+shift+%d", i),
			Label: fmt.Sprintf("контекст %d: %s", i, p.cfg.Contexts[i-1].Name),
		})
	}
	p.hotkeys = NewHotkeys(actions, p.runAction, p.runRelease, p.doneCh)
	if err := p.hotkeys.Start(); err != nil {
		logger.Error("Phantom: горячие клавиши недоступны: %v", err)
	}
}

// contextHotkeyPrefix — префикс ключей хоткеев выбора контекста (context_1..9).
const contextHotkeyPrefix = "context_"

func (p *Phantom) runAction(a HotkeyAction) {
	if n, ok := contextHotkeyIndex(a.Key); ok {
		p.ActivateContext(n)
		return
	}
	switch a.Key {
	case domain.HotkeyToggleMic:
		if a.Hold {
			p.SetMic(true)
		} else {
			p.ToggleMic()
		}
	case domain.HotkeyToggleLoopback:
		p.ToggleLoopback()
	case domain.HotkeyScreenshot:
		p.TakeScreenshot()
	case domain.HotkeySendScreens:
		p.SendScreenshots("")
	case domain.HotkeyClearBuffer:
		p.ClearBuffer()
	case domain.HotkeyScrollUp:
		p.Scroll(-1)
	case domain.HotkeyScrollDown:
		p.Scroll(1)
	case domain.HotkeyNavPrev:
		p.Nav(-1)
	case domain.HotkeyNavNext:
		p.Nav(1)
	case domain.HotkeyTabPrev:
		p.SwitchTab(-1)
	case domain.HotkeyTabNext:
		p.SwitchTab(1)
	case domain.HotkeyResetContext:
		p.ResetContext()
	case domain.HotkeySendSelection:
		p.SendSelection()
	}
}

// contextHotkeyIndex разбирает ключ вида "context_3" → 3.
func contextHotkeyIndex(key string) (int, bool) {
	if !strings.HasPrefix(key, contextHotkeyPrefix) {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(key, contextHotkeyPrefix))
	if err != nil || n < 1 || n > 9 {
		return 0, false
	}
	return n, true
}

// ResetContext сбрасывает контекст: следующие запросы пойдут в новый dialogID,
// чтобы модель не «циклилась» на одном и том же диалоге/истории.
func (p *Phantom) ResetContext() {
	p.mu.Lock()
	p.dialogMain = 0
	p.dialogLoop = 0
	p.recent = nil
	p.mu.Unlock()
	p.lastSt.Store("")
	p.emit(domain.Event{Type: domain.EventContextReset})
	p.emit(domain.Event{Type: domain.EventInfo, Message: "контекст сброшен: новый dialogID"})
}

// SendSelection отправляет в ИИ выделенный текст (аналог Ctrl+C).
func (p *Phantom) SendSelection() {
	text, err := readSelectedText()
	if err != nil || strings.TrimSpace(text) == "" {
		p.emit(domain.Event{Type: domain.EventError, Message: "не удалось получить выделенный текст"})
		return
	}
	p.emit(domain.Event{Type: domain.EventInfo, Message: "отправка выделенного текста"})
	p.Ask(text)
}

// Scroll отправляет клиентам (телефон/PWA) событие прокрутки контента.
// delta: отрицательный — вверх, положительный — вниз.
func (p *Phantom) Scroll(delta int) {
	logger.Info("Phantom: scroll %+d → клиенты", delta)
	p.emit(domain.Event{Type: domain.EventScroll, Scroll: delta})
}

// Nav отправляет клиентам переход между ответами ИИ.
// direction: -1 — предыдущий (старый) ответ, +1 — следующий (новый).
func (p *Phantom) Nav(direction int) {
	logger.Info("Phantom: nav %+d → клиенты", direction)
	p.emit(domain.Event{Type: domain.EventNav, Nav: direction})
}

// SwitchTab отправляет клиентам переключение вкладки канала.
// direction: -1 — предыдущая, +1 — следующая (mic → lop → src → txt).
func (p *Phantom) SwitchTab(direction int) {
	logger.Info("Phantom: tab %+d → клиенты", direction)
	p.emit(domain.Event{Type: domain.EventTab, Tab: direction})
}

// runRelease обрабатывает отпускание комбинаций режима удержания.
func (p *Phantom) runRelease(a HotkeyAction) {
	if a.Key == domain.HotkeyToggleMic && a.Hold {
		p.SetMic(false)
	}
}

// ToggleMic инвертирует состояние микрофона (команда с телефона / не-hold хоткей).
func (p *Phantom) ToggleMic() {
	p.SetMic(!p.mic.Load())
}

// SetMic включает/выключает микрофон идемпотентно (используется push-to-talk).
func (p *Phantom) SetMic(v bool) {
	if p.mic.Load() == v {
		return
	}
	p.mic.Store(v)
	if p.audio != nil {
		p.audio.SetEnabled(domain.SourceMic, v)
	}
	if v {
		p.micDataOnce.Store(false)
		if p.stt == nil {
			p.emit(domain.Event{Type: domain.EventError, Message: "STT недоступен: модель/ключ не инициализированы (проверьте DB_HOST и API-ключ)"})
		}
	} else {
		// Выключили микрофон — распознаём накопленное, не дожидаясь паузы тишины.
		p.flushSTT(domain.SourceMic)
	}
	p.emitStatus()
}

// ToggleLoopback включает/выключает входящий звук.
func (p *Phantom) ToggleLoopback() {
	v := !p.loop.Load()
	p.loop.Store(v)
	if v {
		// Сбрасываем диагностику, чтобы при каждом включении видеть данные.
		p.loopDataOnce.Store(false)
		p.loopPeak.Store(0)
		p.loopChunks.Store(0)
	}
	if p.audio != nil {
		p.audio.SetEnabled(domain.SourceSystem, v)
	}
	// Realtime-сессия loopback не переживает длительную паузу: поднимаем её
	// заново при каждом включении, а при выключении закрываем.
	if p.rtSTT != nil {
		if v {
			p.restartRealtime(domain.SourceSystem)
		} else {
			p.rtSTT.Stop(domain.SourceSystem)
		}
	}
	if !v {
		p.flushSTT(domain.SourceSystem)
	}
	p.emitStatus()
}

// restartRealtime пересоздаёт realtime-сессию источника с новым respId.
func (p *Phantom) restartRealtime(source domain.Source) {
	p.rtSTT.Stop(source)
	id := uint64(time.Now().UnixNano()) + uint64(srcID(source))
	if err := p.rtSTT.Start(source, id, id); err != nil {
		logger.Warn("RealtimeSTT (%s): перезапуск не удался, использую batch: %v", source, err)
		return
	}
	logger.Info("RealtimeSTT: сессия %s перезапущена", source)
}

// flushSTT принудительно завершает сегмент источника (только для batch-STT).
func (p *Phantom) flushSTT(source domain.Source) {
	if p.rtSTT != nil && p.rtSTT.Active(source) {
		return
	}
	if p.stt != nil {
		p.stt.Flush(source)
	}
}

// TakeScreenshot делает кадр и кладёт его в буфер.
func (p *Phantom) TakeScreenshot() {
	if p.capture == nil {
		p.emit(domain.Event{Type: domain.EventError, Message: "захват экрана недоступен"})
		return
	}
	shot, err := p.capture.Grab()
	if err != nil {
		p.emit(domain.Event{Type: domain.EventError, Message: err.Error()})
		return
	}

	p.mu.Lock()
	p.buffer = append(p.buffer, shot)
	if max := p.cfg.Image.MaxBuffer; max > 0 && len(p.buffer) > max {
		// удаляем самый старый кадр
		_ = os.Remove(p.buffer[0].Path)
		p.buffer = p.buffer[1:]
	}
	count := len(p.buffer)
	p.mu.Unlock()

	p.emit(domain.Event{Type: domain.EventScreenshotAdded, Screenshot: shot, Count: count})
}

// ClearBuffer очищает буфер кадров.
func (p *Phantom) ClearBuffer() {
	p.mu.Lock()
	for _, s := range p.buffer {
		_ = os.Remove(s.Path)
	}
	p.buffer = nil
	p.mu.Unlock()
	p.emit(domain.Event{Type: domain.EventScreenshotClear, Count: 0})
	// Сбрасываем и метку "+N" (контекст loopback у последнего скриншота).
	p.emit(domain.Event{Type: domain.EventScreenshotContext, Origin: domain.OriginScreenshot, Count: 0})
}

// BufferSnapshot возвращает копию буфера.
func (p *Phantom) BufferSnapshot() []*domain.Screenshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*domain.Screenshot, len(p.buffer))
	copy(out, p.buffer)
	return out
}

// ScreenshotByID возвращает путь к кадру по id.
func (p *Phantom) ScreenshotByID(id string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, s := range p.buffer {
		if s.ID == id {
			return s.Path, true
		}
	}
	return "", false
}

// SetContext переключает контекст (системный промпт) по имени.
func (p *Phantom) SetContext(name string) bool {
	prompt, ok := p.cfg.ContextPrompt(name)
	if !ok {
		return false
	}
	p.mu.Lock()
	p.contextName = name
	p.context = prompt
	p.mu.Unlock()
	p.emit(domain.Event{Type: domain.EventContext, Context: name})
	return true
}

// ActivateContext переключает контекст по номеру (1-based) из contexts[].
func (p *Phantom) ActivateContext(n int) {
	if n < 1 || n > len(p.cfg.Contexts) {
		p.emit(domain.Event{Type: domain.EventError, Message: fmt.Sprintf("контекст %d не задан", n)})
		return
	}
	p.SetContext(p.cfg.Contexts[n-1].Name)
}

// SetPrompt задаёт произвольный системный промпт.
func (p *Phantom) SetPrompt(prompt string) {
	p.mu.Lock()
	p.context = prompt
	p.mu.Unlock()
	p.emit(domain.Event{Type: domain.EventInfo, Message: "Системный промпт обновлён"})
}

// HandleCommand обрабатывает команду с телефона.
func (p *Phantom) HandleCommand(ev domain.Event) {
	switch ev.Command {
	case domain.CmdAsk:
		p.Ask(ev.Text)
	case domain.CmdSendScreens:
		p.SendScreenshots(ev.Text)
	case domain.CmdClear:
		p.ClearBuffer()
	case domain.CmdToggleMic:
		p.ToggleMic()
	case domain.CmdToggleLoop:
		p.ToggleLoopback()
	case domain.CmdScreenshot:
		p.TakeScreenshot()
	case domain.CmdSetPrompt:
		p.SetPrompt(ev.Prompt)
	case domain.CmdSetContext:
		if !p.SetContext(ev.Context) {
			p.emit(domain.Event{Type: domain.EventError, Message: "неизвестный контекст: " + ev.Context})
		}
	case domain.CmdResetContext:
		p.ResetContext()
	case domain.CmdShutdown:
		logger.Info("Phantom: получена команда shutdown — завершаю сервер")
		p.emit(domain.Event{Type: domain.EventInfo, Message: "сервер завершает работу"})
		if p.onShutdown != nil {
			go p.onShutdown()
		}
	default:
		p.emit(domain.Event{Type: domain.EventError, Message: "неизвестная команда: " + ev.Command})
	}
}

// Status отдаёт текущее состояние.
func (p *Phantom) Status() domain.Event {
	mic := p.mic.Load()
	loop := p.loop.Load()
	return domain.Event{
		Type:     domain.EventStatus,
		Mic:      &mic,
		Loopback: &loop,
		Count:    len(p.BufferSnapshot()),
		Context:  p.contextName,
	}
}

// Contexts возвращает список доступных контекстов.
func (p *Phantom) Contexts() []domain.ContextConfig { return p.cfg.Contexts }

// Snapshot повторно отправляет текущее состояние (status + contexts) во все sinks.
// Используется relay'ем, когда viewer подключается позже агента.
func (p *Phantom) Snapshot() {
	p.emit(p.Status())
	p.emit(domain.Event{Type: domain.EventInfo, Message: "contexts", Contexts: p.Contexts()})
}

func (p *Phantom) onAudio(source domain.Source, pcm []byte) {
	if source == domain.SourceMic && len(pcm) > 0 && p.micDataOnce.CompareAndSwap(false, true) {
		logger.Info("Audio: первые данные с микрофона (%d байт/чанк)", len(pcm))
	}
	if source == domain.SourceSystem && len(pcm) > 0 {
		// Пик показывает, идёт ли реальный звук (0 — устройство отдаёт тишину,
		// значит выбран не тот endpoint loopback).
		var peak int
		for _, v := range bytesToInt16(pcm) {
			if a := absInt16(v); a > peak {
				peak = a
			}
		}
		if p.loopDataOnce.CompareAndSwap(false, true) {
			logger.Info("Audio: первые данные с loopback (%d байт/чанк, пик=%d)", len(pcm), peak)
		}
		// Отчёт о максимальном уровне примерно раз в 2 секунды (320 байт =
		// 10 мс при 16 кГц → 200 чанков). Помогает понять, слышит ли loopback
		// хоть что-то, даже если речи/пауз ещё не хватило на сегмент.
		for {
			old := p.loopPeak.Load()
			if int64(peak) <= old || p.loopPeak.CompareAndSwap(old, int64(peak)) {
				break
			}
		}
		if p.loopChunks.Add(1)%200 == 0 {
			logger.Info("Audio: loopback уровень (~2с), макс=%d", p.loopPeak.Swap(0))
		}
	}
	// Realtime-распознавание (если доступно) — иначе batch.
	if p.rtSTT != nil && p.rtSTT.Active(source) {
		p.rtSTT.Send(source, pcm)
		return
	}
	if p.stt == nil {
		return
	}
	p.stt.Feed(source, pcm)
}

func (p *Phantom) onTranscript(source domain.Source, text string, final bool) {
	if text != "" {
		p.lastSt.Store(text)
	}
	p.emit(domain.Event{Type: domain.EventSTT, Source: source, Text: text, Final: final})
	if final && strings.TrimSpace(text) != "" {
		// Запоминаем реплику в общий буфер диалога (для контекста всех каналов).
		p.addRecent(dialogTurn{source: source, text: text})

		// Отвечаем на распознанный вопрос. mic — основной диалог с приоритетом,
		// loopback — отдельный диалог (параллельно, не блокирует основной поток).
		if source == domain.SourceMic {
			p.submit(domain.OriginMic, p.composePromptWith("", p.cfg.MicPrompt), nil, nil)
		} else {
			p.submit(domain.OriginLoopback, p.composePromptWith("", p.cfg.LoopbackPrompt), nil, nil)
		}
	}
}

// addRecent добавляет реплику в общий буфер диалога, удерживая последние 8.
func (p *Phantom) addRecent(t dialogTurn) {
	p.mu.Lock()
	p.recent = append(p.recent, t)
	if len(p.recent) > 8 {
		p.recent = p.recent[len(p.recent)-8:]
	}
	p.mu.Unlock()
}

// dialogIDFor возвращает dialogID для канала: общий для mic/screenshot/text,
// отдельный для loopback.
func (p *Phantom) dialogIDFor(origin domain.Origin) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Наносекунды — чтобы после сброса гарантированно получился новый dialogID.
	base := uint64(time.Now().UnixNano())
	if origin == domain.OriginLoopback {
		if p.dialogLoop == 0 {
			p.dialogLoop = base + 2
		}
		return p.dialogLoop
	}
	if p.dialogMain == 0 {
		p.dialogMain = base + 1
	}
	return p.dialogMain
}

// resetDialogFor сбрасывает dialogID канала, чтобы следующий запрос ушёл в
// новый диалог. Применяется после ошибки модели, когда старый респондент
// «залип» и перестаёт отвечать. История (recent) сохраняется — она
// подмешивается в промпт.
func (p *Phantom) resetDialogFor(origin domain.Origin) {
	p.mu.Lock()
	if origin == domain.OriginLoopback {
		p.dialogLoop = 0
	} else {
		p.dialogMain = 0
	}
	p.mu.Unlock()
}

// submit ставит запрос в очередь канала. mic — высокий приоритет в основном
// диалоге, loopback — отдельный worker, screenshot/text — низкий приоритет.
func (p *Phantom) submit(origin domain.Origin, prompt string, files []model.FileUpload, onDone func()) {
	req := pendingReq{
		prompt:    prompt,
		files:     files,
		origin:    origin,
		requestID: fmt.Sprintf("%d-%d", time.Now().UnixNano(), p.reqSeq.Add(1)),
		onDone:    onDone,
	}
	var ch chan pendingReq
	switch origin {
	case domain.OriginMic:
		ch = p.mainHigh
	case domain.OriginLoopback:
		ch = p.loopQ
	default:
		ch = p.mainLow
	}
	select {
	case ch <- req:
	default:
		logger.Warn("Phantom: очередь запросов переполнена (origin=%s), запрос отброшен", origin)
		if onDone != nil {
			onDone()
		}
	}
}

// mainWorker последовательно обслуживает основной диалог, отдавая приоритет mic.
func (p *Phantom) mainWorker() {
	for {
		// Сначала дренируем высокий приоритет.
		select {
		case req := <-p.mainHigh:
			p.executeRequest(req)
			continue
		default:
		}
		select {
		case req := <-p.mainHigh:
			p.executeRequest(req)
		case req := <-p.mainLow:
			p.executeRequest(req)
		case <-p.ctx.Done():
			return
		}
	}
}

// loopWorker обслуживает loopback в отдельном диалоге — параллельно основному.
func (p *Phantom) loopWorker() {
	for {
		select {
		case req := <-p.loopQ:
			p.executeRequest(req)
		case <-p.ctx.Done():
			return
		}
	}
}

// executeRequest выполняет запрос к модели и публикует ответ с маркерами origin/requestID.
func (p *Phantom) executeRequest(req pendingReq) {
	if req.onDone != nil {
		defer req.onDone()
	}
	if p.model == nil {
		p.emit(domain.Event{Type: domain.EventError, Message: "модель недоступна", Origin: req.origin, RequestID: req.requestID})
		return
	}
	dialogID := p.dialogIDFor(req.origin)

	// Маркер старта: клиент (телефон) сразу переключается на канал ответа.
	p.emit(domain.Event{Type: domain.EventRequestStarted, Origin: req.origin, RequestID: req.requestID})

	if di, ok := p.model.(interface {
		EnsureDialog(userID uint64, dialogID uint64) error
	}); ok {
		if err := di.EnsureDialog(p.cfg.UID, dialogID); err != nil {
			p.emit(domain.Event{Type: domain.EventError, Message: fmt.Sprintf("инициализация диалога: %v", err), Origin: req.origin, RequestID: req.requestID})
			// Диалог/респондент сломан — пересоздадим при следующем запросе.
			p.resetDialogFor(req.origin)
			return
		}
	}

	var acc strings.Builder
	var streamed string
	emitted := false
	err := p.model.RequestStreaming(p.cfg.UID, dialogID, req.prompt, func(delta string, done bool) error {
		if done {
			return nil
		}
		acc.WriteString(delta)
		raw := acc.String()

		if msg, found := extractMessagePartial(raw); found {
			switch {
			case strings.HasPrefix(msg, streamed):
				if tail := msg[len(streamed):]; tail != "" {
					p.emit(domain.Event{Type: domain.EventAnswerDelta, Text: tail, Origin: req.origin, RequestID: req.requestID})
					streamed = msg
					emitted = true
				}
			case msg != streamed:
				p.emit(domain.Event{Type: domain.EventAnswerDelta, Text: msg, Origin: req.origin, RequestID: req.requestID})
				streamed = msg
				emitted = true
			}
			return nil
		}
		if !strings.Contains(raw, "{") && !strings.Contains(raw, "```") {
			p.emit(domain.Event{Type: domain.EventAnswerDelta, Text: delta, Origin: req.origin, RequestID: req.requestID})
			emitted = true
		}
		return nil
	}, req.files...)
	if err != nil {
		msg := sanitizeError(err.Error())
		logger.Error("Phantom: ошибка модели (origin=%s): %s", req.origin, msg)
		p.emit(domain.Event{Type: domain.EventError, Message: "модель: " + msg, Origin: req.origin, RequestID: req.requestID})
		// Сессия могла «залипнуть» на сломанном респонденте — сбрасываем
		// dialogID канала, чтобы следующий запрос продолжил работу с новым.
		p.resetDialogFor(req.origin)
		return
	}
	finalMsg := extractAssistantMessage(acc.String())
	// Пустой message = «молчи» (например, loopback услышал не вопрос) — ничего не публикуем.
	if strings.TrimSpace(finalMsg) == "" && !emitted {
		return
	}
	// Ответы ИИ (mic/screenshot/text) подмешиваем в общий буфер диалога, чтобы
	// loopback видел, что ассистент уже отвечал. Свои же ответы loopback не
	// добавляем — иначе контекст зацикливается сам на себе.
	if s := strings.TrimSpace(finalMsg); s != "" && req.origin != domain.OriginLoopback {
		p.addRecent(dialogTurn{text: s, assistant: true})
	}
	p.emit(domain.Event{Type: domain.EventAnswerDone, Message: finalMsg, Origin: req.origin, RequestID: req.requestID})
}

func (p *Phantom) lastTranscript() string {
	if v, ok := p.lastSt.Load().(string); ok {
		return v
	}
	return ""
}

func (p *Phantom) emit(ev domain.Event) {
	for _, s := range p.sinks {
		s.Emit(ev)
	}
}

func (p *Phantom) emitStatus() {
	p.emit(p.Status())
}

// composePrompt собирает промпт из системного контекста, последней реплики и запроса.
func (p *Phantom) composePrompt(extra string) string {
	return p.composePromptWith(extra, "")
}

// composePromptWith добавляет к общему промпту дополнительную инструкцию канала
// (например, для send_screenshots). Контекст и dialogID остаются общими.
func (p *Phantom) composePromptWith(extra, instruction string) string {
	p.mu.Lock()
	ctxPrompt := p.context
	recent := make([]dialogTurn, len(p.recent))
	copy(recent, p.recent)
	p.mu.Unlock()

	var b strings.Builder
	if ctxPrompt != "" {
		b.WriteString(ctxPrompt)
	}
	if len(recent) > 0 {
		b.WriteString("\n\nПоследние реплики диалога:")
		for _, t := range recent {
			role := "Пользователь"
			switch {
			case t.assistant:
				role = "Ассистент"
			case t.source == domain.SourceSystem:
				role = "Собеседник"
			}
			b.WriteString("\n")
			b.WriteString(role)
			b.WriteString(": ")
			b.WriteString(t.text)
		}
	}
	if instruction != "" {
		b.WriteString("\n\n")
		b.WriteString(instruction)
	}
	if extra != "" {
		b.WriteString("\n\nЗапрос: ")
		b.WriteString(extra)
	}
	if b.Len() == 0 {
		return "Проанализируй приложенные изображения и помоги."
	}
	return b.String()
}

// loopbackTurns возвращает последние n реплик собеседника (loopback)
// в хронологическом порядке.
func (p *Phantom) loopbackTurns(n int) []dialogTurn {
	if n <= 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]dialogTurn, 0, n)
	for i := len(p.recent) - 1; i >= 0 && len(out) < n; i-- {
		if p.recent[i].source == domain.SourceSystem {
			out = append(out, p.recent[i])
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// base64Re находит длинные base64/hex-последовательности (напр. data-URI картинок).
var base64Re = regexp.MustCompile(`[A-Za-z0-9+/]{100,}={0,2}`)

// sanitizeError вырезает огромные base64-полотна из текста ошибки провайдера
// (API часто эхом возвращает тело запроса с data-URI) и ограничивает длину,
// чтобы не гнать мегабайты на телефон по WebSocket.
func sanitizeError(s string) string {
	s = base64Re.ReplaceAllString(s, "<data>")
	const max = 600
	if len(s) > max {
		s = s[:max] + "…"
	}
	return s
}

// extractAssistantMessage достаёт поле message из JSON-ответа air-common
// (может содержать несколько JSON-объектов, напр. message и token_usage).
// Поддерживает обёртку в markdown-фенс ```json ... ```. Если ответ не JSON — возвращает как есть.
func extractAssistantMessage(s string) string {
	s = stripCodeFence(strings.TrimSpace(s))
	if s == "" || !strings.HasPrefix(s, "{") {
		return s
	}
	dec := json.NewDecoder(strings.NewReader(s))
	var msg string
	parsed := false
	for {
		var obj map[string]any
		if err := dec.Decode(&obj); err != nil {
			break
		}
		parsed = true
		if m, ok := obj["message"].(string); ok && m != "" {
			msg = m
		}
	}
	if parsed {
		// Это JSON-протокол агента. Пустой message = «молчи» (возвращаем "").
		return msg
	}
	return s
}

// stripCodeFence убирает markdown-обёртку ```json ... ``` (в т.ч. незакрытую).
func stripCodeFence(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	// Убираем первую строку целиком (```json / ```).
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = s[nl+1:]
	} else {
		s = strings.TrimPrefix(s, "```json")
		s = strings.TrimPrefix(s, "```")
	}
	// Убираем закрывающий фенс, если он уже пришёл.
	if idx := strings.LastIndex(s, "```"); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

// extractMessagePartial извлекает текущее значение поля "message" из (возможно
// ещё не дописанного) JSON-стрима агента air-common. found=true, как только
// найден ключ "message" и открывающая кавычка; text может быть частичным.
func extractMessagePartial(raw string) (text string, found bool) {
	i := strings.Index(raw, `"message"`)
	if i < 0 {
		return "", false
	}
	j := i + len(`"message"`)
	for j < len(raw) {
		c := raw[j]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ':' {
			j++
			continue
		}
		break
	}
	if j >= len(raw) || raw[j] != '"' {
		return "", false
	}
	j++
	var b strings.Builder
	for j < len(raw) {
		c := raw[j]
		if c == '\\' {
			j++
			if j >= len(raw) {
				break
			}
			switch raw[j] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			case '/':
				b.WriteByte('/')
			case 'u':
				if j+4 < len(raw) {
					if code, err := strconv.ParseUint(raw[j+1:j+5], 16, 32); err == nil {
						b.WriteRune(rune(code))
						j += 4
					}
				}
			default:
				b.WriteByte(raw[j])
			}
			j++
			continue
		}
		if c == '"' {
			return b.String(), true
		}
		b.WriteByte(c)
		j++
	}
	return b.String(), true
}

// Ask отправляет текстовый запрос без изображений.
func (p *Phantom) Ask(text string) {
	if p.model == nil {
		p.emit(domain.Event{Type: domain.EventError, Message: "модель недоступна (нет БД/ключа)"})
		return
	}
	if strings.TrimSpace(text) == "" {
		p.emit(domain.Event{Type: domain.EventError, Message: "пустой запрос"})
		return
	}
	p.submit(domain.OriginText, p.composePromptWith(text, p.cfg.TextPrompt), nil, nil)
}

// SendScreenshots отправляет накопленные кадры модели.
func (p *Phantom) SendScreenshots(extra string) {
	if p.model == nil {
		p.emit(domain.Event{Type: domain.EventError, Message: "модель недоступна (нет БД/ключа)"})
		return
	}
	shots := p.BufferSnapshot()
	if len(shots) == 0 {
		p.emit(domain.Event{Type: domain.EventError, Message: "буфер кадров пуст"})
		return
	}
	files := make([]model.FileUpload, 0, len(shots))
	for _, s := range shots {
		files = append(files, model.FileUpload{
			Name:     filepath.Base(s.Path),
			MimeType: "image/jpeg",
			Path:     s.Path,
		})
	}
	p.emit(domain.Event{
		Type:    domain.EventInfo,
		Message: fmt.Sprintf("отправлено в ИИ скриншотов: %d", len(files)),
		Count:   len(files),
	})

	// Контекст последних реплик собеседника (loopback) — по настройке.
	var ctxTurns []dialogTurn
	if n := p.cfg.ScreenshotContextMessages; n > 0 {
		ctxTurns = p.loopbackTurns(n)
	}
	if len(ctxTurns) > 0 {
		var b strings.Builder
		b.WriteString("Контекст последних реплик собеседника (loopback):")
		for _, t := range ctxTurns {
			b.WriteString("\nСобеседник: ")
			b.WriteString(t.text)
		}
		extra = b.String() + "\n\n" + extra
		logger.Info("Phantom: скриншоты + контекст loopback (%d реплик)", len(ctxTurns))
	}
	// Всегда сообщаем клиенту число приложенных реплик (0 — сбросить значок "+N").
	p.emit(domain.Event{
		Type:    domain.EventScreenshotContext,
		Origin:  domain.OriginScreenshot,
		Message: fmt.Sprintf("скриншот с контекстом loopback: %d", len(ctxTurns)),
		Count:   len(ctxTurns),
	})

	// Буфер очищаем сразу (UI), но файлы удаляем только после запроса:
	// air-common читает изображения по путям лениво при сборке запроса.
	paths := make([]string, len(shots))
	p.mu.Lock()
	for i, s := range shots {
		paths[i] = s.Path
	}
	p.buffer = nil
	p.mu.Unlock()
	p.emitStatus()

	p.submit(domain.OriginScreenshot, p.composePromptWith(extra, p.cfg.ScreenshotPrompt), files, func() {
		for _, path := range paths {
			_ = os.Remove(path)
		}
	})
}
