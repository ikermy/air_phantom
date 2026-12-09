//go:build !windows

package phantom

import "image"

func activeWindowRect() (image.Rectangle, bool)    { return image.Rectangle{}, false }
func activeMonitorBounds() (image.Rectangle, bool) { return image.Rectangle{}, false }
