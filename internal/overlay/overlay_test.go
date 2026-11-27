package overlay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"air_phantom/internal/domain"
)

func newTestOverlay() *Overlay {
	return &Overlay{
		cfg:      domain.OverlayConfig{ShowSTT: true},
		answers:  map[domain.Origin][]string{},
		active:   map[domain.Origin]bool{},
		selected: domain.OriginMic,
		stopped:  make(chan struct{}),
	}
}

func TestEmitAnswerStream(t *testing.T) {
	o := newTestOverlay()

	o.Emit(domain.Event{Type: domain.EventRequestStarted, Origin: domain.OriginMic})
	o.Emit(domain.Event{Type: domain.EventAnswerDelta, Origin: domain.OriginMic, Text: "hel"})
	o.Emit(domain.Event{Type: domain.EventAnswerDelta, Origin: domain.OriginMic, Text: "lo"})
	if v := o.View(); !strings.Contains(v.Body, "hello") {
		t.Fatalf("ожидался стрим 'hello', получено: %q", v.Body)
	}

	o.Emit(domain.Event{Type: domain.EventAnswerDone, Origin: domain.OriginMic, Message: "hello world"})
	if v := o.View(); !strings.Contains(v.Body, "hello world") {
		t.Fatalf("ожидался финальный ответ, получено: %q", v.Body)
	}
}

func TestTabSwitchesOrigin(t *testing.T) {
	o := newTestOverlay()
	o.Emit(domain.Event{Type: domain.EventTab, Tab: 1})
	if o.selected != domain.OriginLoopback {
		t.Fatalf("ожидался loopback, получено %q", o.selected)
	}
	o.Emit(domain.Event{Type: domain.EventTab, Tab: -1})
	if o.selected != domain.OriginMic {
		t.Fatalf("ожидался mic, получено %q", o.selected)
	}
}

func TestWriteFontSize(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "phantom.yaml")
	content := `overlay:
  enabled: true
  font_size: 18  # размер шрифта
  opacity: 235

phone:
  enabled: true
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	o := &Overlay{cfg: domain.OverlayConfig{Source: path}}
	o.writeFontSize(24)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	if !strings.Contains(text, "font_size: 24  # размер шрифта") {
		t.Errorf("font_size не обновился с сохранением комментария:\n%s", text)
	}
	if !strings.Contains(text, "phone:\n  enabled: true") {
		t.Errorf("остальной конфиг повреждён:\n%s", text)
	}
}

func TestClampOpacity(t *testing.T) {
	if got := clampOpacity(0); got != domain.MinOverlayOpacity {
		t.Fatalf("clampOpacity(0)=%d", got)
	}
	if got := clampOpacity(1000); got != domain.MaxOverlayOpacity {
		t.Fatalf("clampOpacity(1000)=%d", got)
	}
	if got := clampOpacity(200); got != 200 {
		t.Fatalf("clampOpacity(200)=%d", got)
	}
}
