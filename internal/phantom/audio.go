package phantom

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unsafe"

	"air_phantom/internal/domain"

	"github.com/gen2brain/malgo"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// DataHandler принимает PCM16-чанки от источника.
type DataHandler func(source domain.Source, pcm []byte)

// audioVirtualMarkers — подстроки имён виртуальных/пространственных
// render-устройств. WASAPI-loopback с таких устройств часто отдаёт тишину,
// поэтому предупреждаем и советуем выбрать физический выход.
var audioVirtualMarkers = []string{
	"spatial", "thx", "virtual", "voicemeeter", "vb-audio", "cable",
	"steam streaming", "nvidia broadcast", "sonic",
}

func isVirtualAudioName(name string) bool {
	n := strings.ToLower(name)
	for _, m := range audioVirtualMarkers {
		if strings.Contains(n, m) {
			return true
		}
	}
	return false
}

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
	m.logDeviceList(source, enumKind)

	var deviceID unsafe.Pointer
	var desc string
	var err error
	// Для loopback с дефолтной настройкой берём устройство «по умолчанию для
	// связи»: туда WebRTC-звонки (Meet/Zoom/Teams) рендерят звук, в отличие от
	// multimedia-default, где играет обычное аудио (YouTube и т.п.).
	if kind == malgo.Loopback && spec == "" {
		if id, d, ok := m.findCommsLoopback(); ok {
			deviceID, desc = id, d
		} else {
			logger.Warn("Audio: устройство связи по умолчанию не найдено — loopback берётся " +
				"с multimedia-дефолта; если звук звонка рендерится на другое устройство, " +
				"задайте audio.loopback_device")
			deviceID, desc, err = m.findDevice(enumKind, "")
			if err != nil {
				return nil, err
			}
		}
	} else {
		deviceID, desc, err = m.findDevice(enumKind, spec)
		if err != nil {
			return nil, err
		}
	}
	if deviceID != nil {
		deviceConfig.Capture.DeviceID = deviceID
	}
	logger.Info("Audio: %s — открываю устройство: %s (формат %d Гц, mono, S16)", source, desc, sampleRate)
	if kind == malgo.Loopback && isVirtualAudioName(desc) {
		logger.Warn("Audio: loopback смотрит на виртуальное/пространственное устройство %q — "+
			"WASAPI-loopback с него часто отдаёт тишину; задайте audio.loopback_device "+
			"физическим устройством вывода (например, Realtek)", desc)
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

// logDeviceList печатает список устройств нужного вида (для диагностики выбора).
func (m *AudioManager) logDeviceList(source domain.Source, kind malgo.DeviceType) {
	devices, err := m.ctx.Devices(kind)
	if err != nil {
		logger.Warn("Audio: не удалось перечислить устройства (%s): %v", source, err)
		return
	}
	if len(devices) == 0 {
		logger.Warn("Audio: устройства (%s) не найдены", source)
		return
	}
	logger.Info("Audio: устройства (%s), всего %d:", source, len(devices))
	for i := range devices {
		d := &devices[i]
		mark := ""
		if d.IsDefault != 0 {
			mark = " [по умолчанию]"
		}
		logger.Info("  [%d] %s%s%s", i, d.Name(), mark, formatList(d.Formats))
	}
}

// formatList кратко описывает поддерживаемые форматы устройства.
func formatList(formats []malgo.DataFormat) string {
	if len(formats) == 0 {
		return ""
	}
	seen := make(map[string]bool, len(formats))
	parts := make([]string, 0, len(formats))
	for _, f := range formats {
		s := fmt.Sprintf("%dГц/%dch", f.SampleRate, f.Channels)
		if seen[s] {
			continue
		}
		seen[s] = true
		parts = append(parts, s)
		if len(parts) >= 6 {
			break
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// findDevice выбирает устройство по спецификации ("" / "default" — системное
// по умолчанию, число — индекс, иначе — подстрока имени). Возвращает указатель
// на ID, человекочитаемое описание выбранного устройства и ошибку.
func (m *AudioManager) findDevice(kind malgo.DeviceType, spec string) (unsafe.Pointer, string, error) {
	spec = strings.TrimSpace(spec)
	devices, err := m.ctx.Devices(kind)
	if err != nil {
		return nil, "", fmt.Errorf("audio: enumerate devices: %w", err)
	}

	if spec == "" || strings.EqualFold(spec, "default") {
		for i := range devices {
			if devices[i].IsDefault != 0 {
				return nil, fmt.Sprintf("по умолчанию [%d] %s", i, devices[i].Name()), nil
			}
		}
		return nil, "по умолчанию (системное)", nil
	}
	if n, err := strconv.Atoi(spec); err == nil {
		if n < 0 || n >= len(devices) {
			return nil, "", fmt.Errorf("audio: устройство с индексом %d не найдено", n)
		}
		return devices[n].ID.Pointer(), fmt.Sprintf("[%d] %s", n, devices[n].Name()), nil
	}
	for i := range devices {
		if strings.Contains(strings.ToLower(devices[i].Name()), strings.ToLower(spec)) {
			return devices[i].ID.Pointer(), fmt.Sprintf("[%d] %s", i, devices[i].Name()), nil
		}
	}
	return nil, "", fmt.Errorf("audio: устройство %q не найдено", spec)
}

// findCommsLoopback находит playback-устройство, соответствующее дефолтному
// «устройству связи» (communications): именно туда рендерится звук звонков.
// Возвращает ID для miniaudio, описание и признак успеха.
func (m *AudioManager) findCommsLoopback() (unsafe.Pointer, string, bool) {
	commsID, err := commDefaultRenderID()
	if err != nil {
		logger.Debug("Audio: устройство связи по умолчанию недоступно: %v", err)
		return nil, "", false
	}
	if commsID == "" {
		return nil, "", false
	}
	devices, err := m.ctx.Devices(malgo.Playback)
	if err != nil {
		return nil, "", false
	}
	for i := range devices {
		if strings.EqualFold(deviceEndpointID(devices[i].ID), commsID) {
			logger.Info("Audio: loopback → устройство связи по умолчанию [%d] %s", i, devices[i].Name())
			return devices[i].ID.Pointer(), fmt.Sprintf("связь по умолчанию [%d] %s", i, devices[i].Name()), true
		}
	}
	logger.Debug("Audio: устройство связи %q не найдено среди playback-устройств", commsID)
	return nil, "", false
}

// deviceEndpointID декодирует miniaudio DeviceID (WASAPI-поле — UTF-16LE
// строка endpoint ID) в обычную строку.
func deviceEndpointID(id malgo.DeviceID) string {
	n := len(id)
	if n > 128 { // wchar_t wasapi[64]
		n = 128
	}
	u := make([]uint16, 0, 64)
	for i := 0; i+1 < n; i += 2 {
		c := uint16(id[i]) | uint16(id[i+1])<<8
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return string(utf16.Decode(u))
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
