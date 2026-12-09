package phantom

import "air_phantom/internal/domain"

// Sink — приёмник событий ядра (телефонный hub, оверлей, cloud relay).
type Sink interface {
	Emit(ev domain.Event)
}
