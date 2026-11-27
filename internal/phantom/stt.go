package phantom

import (
	"bytes"
	"encoding/binary"
	"sync"

	"air_phantom/internal/domain"

	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// wavMimeType — формат сегмента, отдаваемого в STT.
// Внимание: третий аргумент TranscribeAudio в air-common неоднозначен —
// OpenAI/Mistral трактуют его как имя файла, а Google — как MIME-тип
// (create/google.go кладёт значение в inline_data.mime_type). Передаём MIME,
// как это уже делают air_tgbot/orchestrator; для OpenAI/Mistral безвредно.
const wavMimeType = "audio/wav"

// STT выполняет VAD-сегментацию аудио и распознавание речи.
// MVP: batch-режим (после сегмента). Realtime-STT — следующий этап.
type STT struct {
	model    Model
	uid      uint64
	onResult func(source domain.Source, text string, final bool)

	mu      sync.Mutex
	segs    map[domain.Source]*segmenter
	closed  bool
	samples int // порог тишины в сэмплах
}

type segmenter struct {
	buf          []int16
	speech       bool
	silence      int
	limit        int
	silenceLimit int
}

// NewSTT создаёт распознаватель.
func NewSTT(m Model, uid uint64, onResult func(domain.Source, string, bool)) *STT {
	return &STT{
		model:    m,
		uid:      uid,
		onResult: onResult,
		segs:     make(map[domain.Source]*segmenter),
	}
}

// SetSilenceMS задаёт длительность паузы для завершения сегмента.
func (s *STT) SetSilenceMS(sampleRate, ms int) {
	if sampleRate <= 0 || ms <= 0 {
		return
	}
	s.mu.Lock()
	s.samples = sampleRate * ms / 1000
	s.mu.Unlock()
}

// Feed принимает PCM16 чанк.
func (s *STT) Feed(source domain.Source, pcm []byte) {
	s.mu.Lock()
	if s.closed || s.model == nil {
		s.mu.Unlock()
		return
	}
	seg := s.segs[source]
	if seg == nil {
		seg = newSegmenter(16000)
		s.segs[source] = seg
	}
	silenceLimit := s.samples
	s.mu.Unlock()

	samples := bytesToInt16(pcm)
	var flush []int16
	var peak int
	for _, v := range samples {
		seg.buf = append(seg.buf, v)
		a := absInt16(v)
		if a > peak {
			peak = a
		}
		if a > 600 {
			if !seg.speech {
				logger.Info("STT: обнаружена речь (%s), пик=%d", source, peak)
			}
			seg.speech = true
			seg.silence = 0
		} else if seg.speech {
			seg.silence++
		}
	}
	if silenceLimit <= 0 {
		silenceLimit = 16000 * 800 / 1000
	}
	if seg.speech && seg.silence >= silenceLimit {
		flush = seg.buf[:len(seg.buf)-seg.silence]
		seg.reset()
	} else if len(seg.buf) > seg.limit {
		if seg.speech {
			flush = seg.buf
		}
		seg.reset()
	}

	if len(flush) > 0 {
		logger.Info("STT: сегмент %s готов (%.1f c), распознавание...", source, float64(len(flush))/16000.0)
		s.transcribe(source, flush)
	}
}

func (s *STT) transcribe(source domain.Source, samples []int16) {
	wav := encodeWAV(samples, 16000)
	go func() {
		text, err := s.model.TranscribeAudio(s.uid, wav, wavMimeType)
		if err != nil {
			logger.Error("STT: ошибка распознавания (%s): %v", source, err)
			return
		}
		if text == "" {
			logger.Info("STT: пустой результат распознавания (%s)", source)
			return
		}
		if s.onResult == nil {
			return
		}
		s.onResult(source, text, true)
	}()
}

// Flush принудительно завершает текущий сегмент источника (например, при
// выключении микрофона), даже если пауза тишины ещё не набралась.
func (s *STT) Flush(source domain.Source) {
	s.mu.Lock()
	if s.closed || s.model == nil {
		s.mu.Unlock()
		return
	}
	seg := s.segs[source]
	if seg == nil || !seg.speech || len(seg.buf) == 0 {
		s.mu.Unlock()
		return
	}
	end := len(seg.buf) - seg.silence
	if end <= 0 {
		end = len(seg.buf)
	}
	// Слишком короткий огрызок не распознаём (< 0.2 c).
	if end < 16000*200/1000 {
		seg.reset()
		s.mu.Unlock()
		return
	}
	flush := make([]int16, end)
	copy(flush, seg.buf[:end])
	seg.reset()
	s.mu.Unlock()

	logger.Info("STT: сегмент %s готов принудительно (%.1f c), распознавание...", source, float64(len(flush))/16000.0)
	s.transcribe(source, flush)
}

// Close останавливает обработку.
func (s *STT) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

func newSegmenter(sampleRate int) *segmenter {
	return &segmenter{
		limit:        sampleRate * 15, // максимум 15 c
		silenceLimit: sampleRate * 800 / 1000,
	}
}

func (sg *segmenter) reset() {
	sg.buf = sg.buf[:0]
	sg.speech = false
	sg.silence = 0
}

func absInt16(v int16) int {
	if v < 0 {
		return int(-v)
	}
	return int(v)
}

func bytesToInt16(b []byte) []int16 {
	n := len(b) / 2
	out := make([]int16, n)
	for i := 0; i < n; i++ {
		out[i] = int16(binary.LittleEndian.Uint16(b[i*2:]))
	}
	return out
}

// encodeWAV упаковывает PCM16 mono в WAV.
func encodeWAV(samples []int16, sampleRate int) []byte {
	var buf bytes.Buffer
	dataLen := len(samples) * 2

	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+dataLen))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // mono
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2)) // byte rate
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))            // block align
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))           // bits
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataLen))
	for _, s := range samples {
		_ = binary.Write(&buf, binary.LittleEndian, s)
	}
	return buf.Bytes()
}
