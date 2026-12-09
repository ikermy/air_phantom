package phantom

import (
	"strings"
	"sync"
	"time"

	"air_phantom/internal/domain"
	"air_phantom/internal/metrics"

	"github.com/ikermy/air-common/v2/pkg/model"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// realtimeDebounce — пауза без новых interim, после которой накопленная речь
// считается завершённой (end-of-utterance) и уходит на ответ. Не полагаемся на
// провайдерский final, который приходит не всегда.
const realtimeDebounce = 900 * time.Millisecond

// RealtimeSTT — realtime-распознавание речи (режим «только транскрипция»)
// по каждому источнику аудио. Провайдер, не поддерживающий такой режим,
// вернёт ошибку на Start — тогда ядро использует batch-STT (stt.go).
type RealtimeSTT struct {
	model        Model
	uid          uint64
	onTranscript func(source domain.Source, text string, final bool)

	mu       sync.Mutex
	sessions map[domain.Source]*rtSTTSession
}

type rtSTTSession struct {
	source   domain.Source
	respId   uint64
	dialogID uint64
	sub      <-chan model.RealtimeEvent
}

// NewRealtimeSTT создаёт менеджер realtime-сессий.
func NewRealtimeSTT(m Model, uid uint64, onTranscript func(domain.Source, string, bool)) *RealtimeSTT {
	return &RealtimeSTT{
		model:        m,
		uid:          uid,
		onTranscript: onTranscript,
		sessions:     make(map[domain.Source]*rtSTTSession),
	}
}

// Start поднимает realtime-сессию для источника. respId должен быть уникальным.
func (r *RealtimeSTT) Start(source domain.Source, dialogID, respId uint64) error {
	r.mu.Lock()
	if _, ok := r.sessions[source]; ok {
		r.mu.Unlock()
		return nil
	}
	r.mu.Unlock()

	if err := r.model.StartRealtimeTranscription(r.uid, dialogID, respId); err != nil {
		return err
	}
	sub, err := r.model.SubscribeRealtimeEvents(r.uid, respId)
	if err != nil {
		r.model.CloseRealtimeSession(respId)
		return err
	}

	s := &rtSTTSession{source: source, respId: respId, dialogID: dialogID, sub: sub}
	r.mu.Lock()
	r.sessions[source] = s
	r.mu.Unlock()

	go r.consume(s)
	return nil
}

// Active сообщает, активна ли realtime-сессия для источника.
func (r *RealtimeSTT) Active(source domain.Source) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions[source] != nil
}

// Send отправляет PCM16-чанк в realtime-сессию источника.
func (r *RealtimeSTT) Send(source domain.Source, pcm []byte) {
	r.mu.Lock()
	s := r.sessions[source]
	r.mu.Unlock()
	if s == nil {
		return
	}
	if err := r.model.SendRealtimeAudio(r.uid, s.respId, pcm); err != nil {
		logger.Error("RealtimeSTT (%s): отправка аудио: %v", source, err)
		return
	}
	metrics.STTChunks.WithLabelValues(string(source)).Inc()
}

// consume читает события сессии, публикует interim и завершает реплику по паузе.
func (r *RealtimeSTT) consume(s *rtSTTSession) {
	var buf strings.Builder
	var lastFinal string
	timer := time.NewTimer(realtimeDebounce)
	if !timer.Stop() {
		<-timer.C
	}
	reset := func() {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(realtimeDebounce)
	}
	finish := func(text string) {
		text = strings.TrimSpace(text)
		buf.Reset()
		// Дедупликация: пауза могла сработать раньше провайдерского done.
		if text == "" || text == lastFinal {
			return
		}
		lastFinal = text
		if r.onTranscript != nil {
			r.onTranscript(s.source, text, true)
		}
	}

	for {
		select {
		case ev, ok := <-s.sub:
			if !ok {
				timer.Stop()
				r.remove(s)
				return
			}
			switch ev.Type {
			case "input_transcript_delta":
				d := ev.Delta
				if d == "" {
					d = ev.Text
				}
				if d == "" {
					continue
				}
				buf.WriteString(d)
				if r.onTranscript != nil {
					r.onTranscript(s.source, buf.String(), false)
				}
				reset()
			case "input_transcript_done":
				timer.Stop()
				text := ev.Text
				if text == "" {
					text = buf.String()
				}
				finish(text)
			case "error":
				if ev.Err != nil {
					logger.Error("RealtimeSTT (%s): %v", s.source, ev.Err)
				} else if ev.Text != "" {
					logger.Error("RealtimeSTT (%s): %s", s.source, ev.Text)
				}
			}
		case <-timer.C:
			// Пауза после interim — считаем реплику завершённой.
			finish(buf.String())
		}
	}
}

// remove убирает завершившуюся сессию источника, если она всё ещё текущая.
// Пока сессия оставалась в map, Active возвращал true, onAudio бесконечно слал
// аудио в мёртвый respId и не падал на batch-STT — источник «замолкал».
func (r *RealtimeSTT) remove(s *rtSTTSession) {
	r.mu.Lock()
	removed := r.sessions[s.source] == s
	if removed {
		delete(r.sessions, s.source)
	}
	r.mu.Unlock()
	if removed {
		r.model.CloseRealtimeSession(s.respId)
	}
}

// Stop завершает realtime-сессию одного источника (например, при выключении
// loopback). Нужен, чтобы при повторном включении поднять свежую сессию: пока
// loopback выключен, серверная сессия «остывает» по idle-таймауту, но канал
// подписки при этом может не закрыться — тогда Send шлёт аудио впустую.
func (r *RealtimeSTT) Stop(source domain.Source) {
	r.mu.Lock()
	s := r.sessions[source]
	delete(r.sessions, source)
	r.mu.Unlock()
	if s == nil {
		return
	}
	r.model.UnsubscribeRealtimeEvents(r.uid, s.respId, s.sub)
	r.model.CloseRealtimeSession(s.respId)
}

// Close завершает все realtime-сессии.
func (r *RealtimeSTT) Close() {
	r.mu.Lock()
	sessions := r.sessions
	r.sessions = make(map[domain.Source]*rtSTTSession)
	r.mu.Unlock()

	for _, s := range sessions {
		r.model.UnsubscribeRealtimeEvents(r.uid, s.respId, s.sub)
		r.model.CloseRealtimeSession(s.respId)
	}
}
