// Package cloud implements enrollment, secure token storage and the gRPC/HTTP
// clients used by air_phantom in cloud mode.
package cloud

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Session — сохранённые данные привязки устройства.
type Session struct {
	DeviceID     string `json:"device_id"`
	Token        string `json:"token"`
	APIURL       string `json:"api_url,omitempty"`
	GRPCEndpoint string `json:"grpc_endpoint,omitempty"`
}

// Store хранит сессию в DPAPI-защищённом файле.
type Store struct {
	Path string
}

// DefaultDataDir возвращает каталог данных. В MSIX сюда передаётся
// LocalCacheFolder через PHANTOM_DATA_DIR; иначе используется %LOCALAPPDATA%.
func DefaultDataDir() string {
	if v := strings.TrimSpace(os.Getenv("PHANTOM_DATA_DIR")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); v != "" {
		return filepath.Join(v, "air_phantom")
	}
	if v := strings.TrimSpace(os.Getenv("APPDATA")); v != "" {
		return filepath.Join(v, "air_phantom")
	}
	return filepath.Join(".", "air_phantom-data")
}

// NewStore создаёт хранилище в указанном каталоге ("" — DefaultDataDir).
func NewStore(dir string) *Store {
	if dir == "" {
		dir = DefaultDataDir()
	}
	return &Store{Path: filepath.Join(dir, "session.bin")}
}

// Load читает и расшифровывает сессию. Если файла нет — возвращает nil, nil.
func (s *Store) Load() (*Session, error) {
	raw, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("cloud store read: %w", err)
	}
	plain, err := unprotect(raw)
	if err != nil {
		return nil, fmt.Errorf("cloud store unprotect: %w", err)
	}
	var out Session
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, fmt.Errorf("cloud store decode: %w", err)
	}
	return &out, nil
}

// Save шифрует и атомарно сохраняет сессию.
func (s *Store) Save(session *Session) error {
	if session == nil || session.Token == "" {
		return fmt.Errorf("cloud store: empty session")
	}
	plain, err := json.Marshal(session)
	if err != nil {
		return fmt.Errorf("cloud store encode: %w", err)
	}
	enc, err := protect(plain)
	if err != nil {
		return fmt.Errorf("cloud store protect: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return fmt.Errorf("cloud store mkdir: %w", err)
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, enc, 0o600); err != nil {
		return fmt.Errorf("cloud store write: %w", err)
	}
	if err := os.Rename(tmp, s.Path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("cloud store rename: %w", err)
	}
	return nil
}

// Delete удаляет локальную сессию (команда «Удалить данные»).
func (s *Store) Delete() error {
	if err := os.Remove(s.Path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("cloud store delete: %w", err)
	}
	return nil
}

// Entropy — дополнительная энтропия DPAPI, привязанная к приложению.
func storeEntropy() []byte {
	return []byte("air_phantom/device/v1")
}
