package phantom

import (
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"time"

	"air_phantom/internal/domain"

	"github.com/kbinani/screenshot"
)

// Capture выполняет захват области экрана и сохраняет кадр в JPEG-файл.
type Capture struct {
	quality int
	mode    string
	dir     string
}

// NewCapture создаёт захватчик. mode — domain.CaptureWindow/Monitor/Primary.
func NewCapture(quality int, mode string) (*Capture, error) {
	if mode == "" {
		mode = domain.CaptureWindow
	}
	dir := filepath.Join(os.TempDir(), "air_phantom")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("capture: temp dir: %w", err)
	}
	return &Capture{quality: quality, mode: mode, dir: dir}, nil
}

// Dir возвращает каталог временных кадров.
func (c *Capture) Dir() string { return c.dir }

// Grab делает снимок и возвращает метаданные с абсолютным путём к файлу.
func (c *Capture) Grab() (*domain.Screenshot, error) {
	img, rect, err := c.capture()
	if err != nil {
		// одна повторная попытка — GetDIBits иногда сбоит транзиторно
		img, rect, err = c.capture()
	}
	if err != nil {
		return nil, err
	}

	now := time.Now()
	id := fmt.Sprintf("%d", now.UnixNano())
	path := filepath.Join(c.dir, "screen_"+id+".jpg")

	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("capture: create file: %w", err)
	}
	defer f.Close()

	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: c.quality}); err != nil {
		return nil, fmt.Errorf("capture: encode: %w", err)
	}

	return &domain.Screenshot{
		ID:      id,
		Path:    path,
		Width:   rect.Dx(),
		Height:  rect.Dy(),
		Monitor: -1,
		Time:    now,
	}, nil
}

func (c *Capture) capture() (*image.RGBA, image.Rectangle, error) {
	rect, ok := c.region()
	if !ok || rect.Empty() {
		return nil, image.Rectangle{}, fmt.Errorf("capture: не удалось определить область захвата")
	}
	img, err := screenshot.CaptureRect(rect)
	if err != nil {
		return nil, rect, fmt.Errorf("capture: %w", err)
	}
	return img, rect, nil
}

// Cleanup удаляет все временные кадры.
func (c *Capture) Cleanup() {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			_ = os.Remove(filepath.Join(c.dir, e.Name()))
		}
	}
}

// region определяет прямоугольник захвата согласно режиму.
func (c *Capture) region() (image.Rectangle, bool) {
	switch c.mode {
	case domain.CaptureWindow:
		monitor, hasMonitor := activeMonitorBounds()
		if win, ok := activeWindowRect(); ok && !win.Empty() {
			// Обрезаем окно границами монитора — захват обязан быть в пределах
			// одного дисплея (иначе BitBlt/GetDIBits может сбоить).
			if hasMonitor {
				if inter := win.Intersect(monitor); !inter.Empty() {
					return inter, true
				}
			}
			return win, true
		}
		if hasMonitor {
			return monitor, true
		}
	case domain.CaptureMonitor:
		if monitor, ok := activeMonitorBounds(); ok {
			return monitor, true
		}
	}

	// primary / fallback — основной монитор.
	b := screenshot.GetDisplayBounds(0)
	return b, !b.Empty()
}
