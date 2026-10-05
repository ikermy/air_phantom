package phantom

import (
	"fmt"
	"os"
	"strings"
	"sync"

	"air_phantom/internal/domain"
)

// Sink — приёмник событий ядра (телефонный hub и/или консоль).
type Sink interface {
	Emit(ev domain.Event)
}

// ConsoleSink выводит события в stdout (TEST MODE, работа без телефона).
type ConsoleSink struct {
	mu         sync.Mutex
	interimLen int    // длина последней interim-строки (для перезаписи через \r)
	answerReq  string // RequestID текущего стримящегося ответа
}

// NewConsoleSink создаёт консольный приёмник событий.
func NewConsoleSink() *ConsoleSink { return &ConsoleSink{} }

// Emit печатает событие в человекочитаемом виде.
func (c *ConsoleSink) Emit(ev domain.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Interim STT перезаписываем в одной строке — без спама новыми строками.
	if ev.Type == domain.EventSTT && !ev.Final {
		line := fmt.Sprintf("[STT/%s interim] %s", ev.Source, ev.Text)
		n := len([]rune(line))
		pad := c.interimLen - n
		if pad < 0 {
			pad = 0
		}
		fmt.Fprintf(os.Stdout, "\r%s%s", line, strings.Repeat(" ", pad))
		c.interimLen = n
		return
	}

	// Любое другое событие закрывает незавершённую interim-строку.
	c.clearInterim()

	switch ev.Type {
	case domain.EventSTT:
		fmt.Fprintf(os.Stdout, "[STT/%s final] %s\n", ev.Source, ev.Text)
	case domain.EventAnswerDelta:
		// Маркер origin печатаем один раз на поток (связка по RequestID).
		if ev.RequestID != c.answerReq {
			if c.answerReq != "" {
				fmt.Fprint(os.Stdout, "\n")
			}
			fmt.Fprintf(os.Stdout, "[%s] ", ev.Origin)
			c.answerReq = ev.RequestID
		}
		fmt.Fprint(os.Stdout, ev.Text)
	case domain.EventAnswerDone:
		if ev.RequestID == c.answerReq {
			// Текст уже был отстримлен дельтами — просто закрываем строку.
			fmt.Fprint(os.Stdout, "\n")
		} else {
			fmt.Fprintf(os.Stdout, "[%s] %s\n", ev.Origin, ev.Message)
		}
		c.answerReq = ""
	case domain.EventStatus:
		fmt.Fprintf(os.Stdout, "[status] mic=%v loopback=%v buffer=%d\n", deref(ev.Mic), deref(ev.Loopback), ev.Count)
	case domain.EventScreenshotAdded:
		if ev.Screenshot != nil {
			fmt.Fprintf(os.Stdout, "[screenshot] +%s (%dx%d) buffer=%d\n", ev.Screenshot.ID, ev.Screenshot.Width, ev.Screenshot.Height, ev.Count)
		}
	case domain.EventScreenshotClear:
		fmt.Fprintln(os.Stdout, "[screenshot] buffer cleared")
	case domain.EventContext:
		fmt.Fprintf(os.Stdout, "[context] %s\n", ev.Context)
	case domain.EventScroll:
		fmt.Fprintf(os.Stdout, "[scroll] %+d\n", ev.Scroll)
	case domain.EventError:
		fmt.Fprintf(os.Stderr, "[error] %s\n", ev.Message)
	case domain.EventInfo:
		fmt.Fprintf(os.Stdout, "[info] %s\n", ev.Message)
	}
}

// clearInterim затирает незакрытую interim-строку (вызывается под c.mu).
func (c *ConsoleSink) clearInterim() {
	if c.interimLen == 0 {
		return
	}
	fmt.Fprintf(os.Stdout, "\r%s\r", strings.Repeat(" ", c.interimLen))
	c.interimLen = 0
}

func deref(b *bool) bool {
	if b == nil {
		return false
	}
	return *b
}
