//go:build !windows

package phantom

import "errors"

// readSelectedText не поддерживается вне Windows.
func readSelectedText() (string, error) {
	return "", errors.New("отправка выделенного текста поддерживается только на Windows")
}
