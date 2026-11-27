//go:build !windows

package cloud

import (
	"encoding/base64"
	"fmt"
)

// Non-Windows fallback: base64 only. This is for development only; production
// agents run on Windows and use DPAPI. The file permissions (0600) are the only
// protection here.
func protect(data []byte) ([]byte, error) {
	out := make([]byte, base64.StdEncoding.EncodedLen(len(data)))
	base64.StdEncoding.Encode(out, data)
	return out, nil
}

func unprotect(data []byte) ([]byte, error) {
	out := make([]byte, base64.StdEncoding.DecodedLen(len(data)))
	n, err := base64.StdEncoding.Decode(out, data)
	if err != nil {
		return nil, fmt.Errorf("base64 store: %w", err)
	}
	return out[:n], nil
}
