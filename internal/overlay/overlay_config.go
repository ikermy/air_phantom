package overlay

import (
	"fmt"
	"os"
	"strings"
)

// writeFontSize сохраняет font_size обратно в phantom.yaml, меняя только
// соответствующую строку в блоке overlay (комментарии и порядок сохраняются).
func (o *Overlay) writeFontSize(size int) {
	path := o.cfg.Source
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	lines := strings.Split(string(data), "\n")

	inOverlay := false
	overlayIndent := 0
	lastBlockLine := -1
	changed := false

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))

		if !inOverlay {
			if strings.HasPrefix(trimmed, "overlay:") {
				inOverlay = true
				overlayIndent = indent
			}
			continue
		}
		// Конец блока overlay — следующий ключ того же/меньшего уровня.
		if indent <= overlayIndent {
			break
		}
		lastBlockLine = i

		if strings.HasPrefix(trimmed, "font_size:") {
			prefix := line[:indent]
			comment := ""
			if idx := strings.Index(line, "#"); idx >= 0 {
				comment = "  " + strings.TrimSpace(line[idx:])
			}
			lines[i] = fmt.Sprintf("%sfont_size: %d%s", prefix, size, comment)
			changed = true
			break
		}
	}

	if !changed {
		if lastBlockLine < 0 {
			return
		}
		indent := strings.Repeat(" ", overlayIndent+2)
		newLine := fmt.Sprintf("%sfont_size: %d", indent, size)
		lines = append(lines[:lastBlockLine+1],
			append([]string{newLine}, lines[lastBlockLine+1:]...)...)
	}

	out := strings.Join(lines, "\n")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(out), 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
	}
}
