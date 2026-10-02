package phantom

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"air_phantom/internal/domain"

	"github.com/gen2brain/malgo"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// DataHandler принимает PCM16-чанки от источника.
type DataHandler func(source domain.Source, pcm []byte)

// AudioManager управляет захватом микрофона и loopback.
type AudioManager struct {
	ctx    *malgo.AllocatedContext
	onData DataHandler

	mu   sync.Mutex
	mic  *audioSource
	loop *audioSource
}

type audioSource struct {
	source  domain.Source
	device  *malgo.Device
	enabled atomic.Bool
}

// NewAudioManager инициализирует контекст и устройства (без старта).
func NewAudioManager(cfg *domain.Config, onData DataHandler) (*AudioManager, error) {
	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, func(message string) {
		logger.Debug("malgo: %s", message)
	})
	if err != nil {
		return nil, fmt.Errorf("audio: init context: %w", err)
	}

	m := &AudioManager{ctx: ctx, onData: onData}

	mic, err := m.newSource(domain.SourceMic, malgo.Capture, cfg.Audio.MicDevice, cfg.Audio.SampleRate)
	if err != nil {
		ctx.Uninit()
		ctx.Free()
		return nil, err
	}
	m.mic = mic

	loop, err := m.newSource(domain.SourceSystem, malgo.Loopback, cfg.Audio.LoopbackDevice, cfg.Audio.SampleRate)
	if err != nil {
		m.mic.device.Uninit()
		ctx.Uninit()
		ctx.Free()
		return nil, err
	}
	m.loop = loop

	return m, nil
}

func (m *AudioManager) newSource(source domain.Source, kind malgo.DeviceType, spec string, sampleRate int) (*audioSource, error) {
	deviceConfig := malgo.DefaultDeviceConfig(kind)
	deviceConfig.Capture.Format = malgo.FormatS16
	deviceConfig.Capture.Channels = 1
	deviceConfig.SampleRate = uint32(sampleRate)
	deviceConfig.Alsa.NoMMap = 1

	enumKind := kind
	if kind == malgo.Loopback {
		enumKind = malgo.Playback
	}
	deviceID, err := m.findDevice(enumKind, spec)
	if err != nil {
		return nil, err
	}
	if deviceID != nil {
		deviceConfig.Capture.DeviceID = deviceID
	}

	src := &audioSource{source: source}
	callbacks := malgo.DeviceCallbacks{
		Data: func(_, input []byte, framecount uint32) {
			if !src.enabled.Load() || len(input) == 0 {
				return
			}
			pcm := make([]byte, len(input))
			copy(pcm, input)
			if m.onData != nil {
				m.onData(source, pcm)
			}
		},
	}

	device, err := malgo.InitDevice(m.ctx.Context, deviceConfig, callbacks)
	if err != nil {
		return nil, fmt.Errorf("audio: init %s device: %w", source, err)
	}
	src.device = device
	return src, nil
}

func (m *AudioManager) findDevice(kind malgo.DeviceType, spec string) (unsafe.Pointer, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" || strings.EqualFold(spec, "default") {
		return nil, nil // устройство по умолчанию
	}
	devices, err := m.ctx.Devices(kind)
	if err != nil {
		return nil, fmt.Errorf("audio: enumerate devices: %w", err)
	}
	if n, err := strconv.Atoi(spec); err == nil {
		if n < 0 || n >= len(devices) {
			return nil, fmt.Errorf("audio: устройство с индексом %d не найдено", n)
		}
		return devices[n].ID.Pointer(), nil
	}
	for i := range devices {
		if strings.Contains(strings.ToLower(devices[i].Name()), strings.ToLower(spec)) {
			return devices[i].ID.Pointer(), nil
		}
	}
	return nil, fmt.Errorf("audio: устройство %q не найдено", spec)
}

// SetEnabled включает/выключает источник.
func (m *AudioManager) SetEnabled(source domain.Source, enabled bool) {
	src := m.source(source)
	if src == nil {
		return
	}
	src.enabled.Store(enabled)
	logger.Info("Audio: %s enabled=%v", source, enabled)
}

// Enabled сообщает состояние источника.
func (m *AudioManager) Enabled(source domain.Source) bool {
	src := m.source(source)
	if src == nil {
		return false
	}
	return src.enabled.Load()
}

func (m *AudioManager) source(source domain.Source) *audioSource {
	switch source {
	case domain.SourceMic:
		return m.mic
	case domain.SourceSystem:
		return m.loop
	default:
		return nil
	}
}

// Start запускает оба устройства.
func (m *AudioManager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, src := range []*audioSource{m.mic, m.loop} {
		if src == nil || src.device == nil {
			continue
		}
		if err := src.device.Start(); err != nil {
			return fmt.Errorf("audio: start %s: %w", src.source, err)
		}
	}
	return nil
}

// Close останавливает и освобождает устройства и контекст.
func (m *AudioManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, src := range []*audioSource{m.mic, m.loop} {
		if src != nil && src.device != nil {
			src.device.Uninit()
		}
	}
	if m.ctx != nil {
		_ = m.ctx.Uninit()
		m.ctx.Free()
	}
}
