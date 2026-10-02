package metrics

import (
	"net/http"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	registerOnce sync.Once

	HTTPSRequests       = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "air", Subsystem: "phantom", Name: "http_requests_total", Help: "Total number of HTTP requests handled by the service."}, []string{"method", "route", "status"})
	HTTPRequestDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: "air", Subsystem: "phantom", Name: "http_request_duration_seconds", Help: "Duration of HTTP requests handled by the service.", Buckets: prometheus.DefBuckets}, []string{"method", "route"})
	ActiveWS            = prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "air", Subsystem: "phantom", Name: "active_ws_connections", Help: "Current number of active WebSocket connections."})
	STTChunks           = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "air", Subsystem: "phantom", Name: "stt_chunks_total", Help: "Total number of audio chunks sent to realtime STT by source."}, []string{"source"})
	STTTranscripts      = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "air", Subsystem: "phantom", Name: "stt_transcripts_total", Help: "Total number of transcripts by source and kind."}, []string{"source", "kind"})
	VisionRequests      = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "air", Subsystem: "phantom", Name: "vision_requests_total", Help: "Total number of vision requests by status."}, []string{"status"})
	Screenshots         = prometheus.NewCounter(prometheus.CounterOpts{Namespace: "air", Subsystem: "phantom", Name: "screenshots_total", Help: "Total number of captured screenshots."})
	HotkeyActions       = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "air", Subsystem: "phantom", Name: "hotkey_actions_total", Help: "Total number of hotkey actions by name."}, []string{"action"})
)

// Register однократно регистрирует коллекторы в глобальном registry.
func Register() {
	registerOnce.Do(func() {
		registerCollector(collectors.NewGoCollector())
		registerCollector(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
		registerCollector(HTTPSRequests)
		registerCollector(HTTPRequestDuration)
		registerCollector(ActiveWS)
		registerCollector(STTChunks)
		registerCollector(STTTranscripts)
		registerCollector(VisionRequests)
		registerCollector(Screenshots)
		registerCollector(HotkeyActions)
	})
}

func registerCollector(collector prometheus.Collector) {
	if err := prometheus.Register(collector); err != nil {
		if _, ok := err.(prometheus.AlreadyRegisteredError); ok {
			return
		}
		panic(err)
	}
}

// Handler возвращает HTTP-хендлер метрик.
func Handler() http.Handler {
	Register()
	return promhttp.Handler()
}

// ObserveDuration фиксирует длительность операции.
func ObserveDuration(observer prometheus.Observer, startedAt time.Time) {
	observer.Observe(time.Since(startedAt).Seconds())
}
