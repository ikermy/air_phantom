//go:build !windows

package overlay

// stubWindow — заглушка для не-Windows сборок: окна нет, события игнорируются.
type stubWindow struct{}

func newPlatformWindow(_ *Overlay) platformWindow { return stubWindow{} }

func (stubWindow) Render()          {}
func (stubWindow) Close()           {}
func (stubWindow) Scroll(delta int) {}
func (stubWindow) Page(delta int)   {}
