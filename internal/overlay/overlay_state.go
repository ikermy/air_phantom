package overlay

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// persistState — сохраняемая между запусками геометрия и режим окна.
type persistState struct {
	X       int `json:"x"`
	Y       int `json:"y"`
	Width   int `json:"width"`
	Height  int `json:"height"`
	Opacity int `json:"opacity"`
}

// loadState накладывает сохранённое состояние поверх конфигурации.
func (o *Overlay) loadState() {
	if !o.cfg.Persist || o.cfg.StatePath == "" {
		return
	}
	data, err := os.ReadFile(o.cfg.StatePath)
	if err != nil {
		return
	}
	var ps persistState
	if err := json.Unmarshal(data, &ps); err != nil {
		return // битый файл — игнорируем
	}

	o.mu.Lock()
	if ps.Width > 0 {
		o.rect.Width = ps.Width
	}
	if ps.Height > 0 {
		o.rect.Height = ps.Height
	}
	o.rect.X = ps.X
	o.rect.Y = ps.Y
	if ps.Opacity > 0 {
		o.opacity = clampOpacity(ps.Opacity)
	}
	o.mu.Unlock()
}

// writeState сохраняет текущее состояние (мягко игнорирует ошибки записи).
func (o *Overlay) writeState() {
	if !o.cfg.Persist || o.cfg.StatePath == "" {
		return
	}
	o.mu.Lock()
	ps := o.rect
	ps.Opacity = o.opacity
	o.mu.Unlock()

	data, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	_ = os.MkdirAll(filepath.Dir(o.cfg.StatePath), 0o755)
	_ = os.WriteFile(o.cfg.StatePath, data, 0o644)
}
