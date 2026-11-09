package db

import (
	"context"
	"sync"

	_ "github.com/go-sql-driver/mysql"
	"github.com/ikermy/air-common/v2/pkg/comdb"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// DB — обёртка над comdb.DB с lifecycle-каналами (по образцу air_whatsbot).
type DB struct {
	*comdb.DB

	done   sync.Once
	DoneCh chan struct{}
	Exit   chan struct{}
}

// New создаёт подключение к БД.
func New(parent context.Context) (*DB, error) {
	base, err := comdb.New(parent)
	if err != nil {
		return nil, err
	}
	return &DB{
		DB:     base,
		DoneCh: make(chan struct{}),
		Exit:   make(chan struct{}),
	}, nil
}

// HandlerClose дожидается завершения операций и закрывает БД.
func (d *DB) HandlerClose() {
	go func() {
		<-d.MainCTX().Done()
		logger.Info("DB: контекст отменён, ожидаю завершения операций...")
		<-d.DoneCh
		if err := d.Close(); err != nil {
			logger.Error("DB: ошибка закрытия: %v", err)
		}
		close(d.Exit)
	}()
}

// CloseDoneCh сигнализирует о завершении работы с БД.
func (d *DB) CloseDoneCh() {
	d.done.Do(func() { close(d.DoneCh) })
}

// GetExitCh возвращает канал завершения приложения.
func (d *DB) GetExitCh() <-chan struct{} { return d.Exit }
