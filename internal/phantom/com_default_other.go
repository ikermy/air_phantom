//go:build !windows

package phantom

// commDefaultRenderID не поддерживается вне Windows.
func commDefaultRenderID() (string, error) { return "", nil }
