//go:build !windows

// Package console — заглушка для не-Windows платформ.
package console

// EnsureVisible ничего не делает.
func EnsureVisible() {}

// Hide ничего не делает.
func Hide() {}

// Show ничего не делает.
func Show() {}
