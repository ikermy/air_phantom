package phantom

import "strings"

// HotkeyAction описывает одно действие горячей клавиши.
type HotkeyAction struct {
	// Key — логический ключ действия (domain.HotkeyScreenshot и т.п.).
	Key string
	// Combo — комбинация из конфига, напр. "ctrl+alt+s".
	Combo string
	// Label — человекочитаемое описание действия для логов.
	Label string
	// Hold — режим удержания: действие активно, пока комбинация удерживается
	// (нажатие → старт, отпускание → стоп). RegisterHotKey не сообщает об
	// отпускании, поэтому такие комбинации обслуживаются опросом состояния клавиш.
	Hold bool
	// Repeat — разрешить автоповтор при удержании (RegisterHotKey без MOD_NOREPEAT).
	// Нужно для плавной прокрутки.
	Repeat bool
}

// normalizeCombo приводит комбинацию к нижнему регистру без пробелов.
func normalizeCombo(combo string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(combo)), " ", "")
}
