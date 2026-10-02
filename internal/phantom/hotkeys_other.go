//go:build !windows

package phantom

import "errors"

// Hotkeys — заглушка для не-Windows платформ.
type Hotkeys struct {
	actions   []HotkeyAction
	onFire    func(HotkeyAction)
	onRelease func(HotkeyAction)
}

// NewHotkeys создаёт заглушку менеджера горячих клавиш.
func NewHotkeys(actions []HotkeyAction, onFire, onRelease func(HotkeyAction)) *Hotkeys {
	return &Hotkeys{actions: actions, onFire: onFire, onRelease: onRelease}
}

// Start возвращает ошибку: глобальные хоткеи поддерживаются только на Windows.
func (h *Hotkeys) Start() error {
	return errors.New("глобальные горячие клавиши поддерживаются только на Windows")
}

// Stop ничего не делает.
func (h *Hotkeys) Stop() {}
