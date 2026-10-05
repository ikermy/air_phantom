package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"air_phantom/internal/app"
	"air_phantom/internal/console"
	"air_phantom/internal/domain"
	"air_phantom/internal/env"

	"github.com/ikermy/air-common/pkg/com"
	"github.com/ikermy/air-common/pkg/mode"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

func main() {
	// В обычном режиме (windowsgui) консоли нет — создаём её, чтобы показать QR.
	console.EnsureVisible()

	configPath := flag.String("config", "", "путь к конфигурации (по умолчанию config/phantom.yml)")
	envFile := flag.String("env", ".env", "путь к файлу с секретами (.env)")
	testMode := flag.Bool("test", false, "тестовый режим: ответы в консоль, без телефона")
	diag := flag.Bool("diag", false, "диагностика модели/ключа без запуска захвата")
	flag.Parse()

	// Загружаем секреты из .env до инициализации (comdb/crypto тоже читают окружение).
	envFiles := []string{*envFile, ".env.local"}
	if v := os.Getenv("PHANTOM_ENV_FILE"); v != "" {
		envFiles = append([]string{v}, envFiles...)
	}
	if err := env.Load(envFiles...); err != nil {
		logger.Fatal("Ошибка загрузки .env: %v", err)
	}

	mode.InitFromEnv(logger.Fatalf)
	mode.SetTextMode(true)
	mode.SetAudioMode(true)

	logSetup := logger.StdOut()
	logSetup.WithLogLevel(logSetup.FromString(mode.GetLogLevel()))
	logSetup.Apply()

	logger.Debug(com.GetVersionInfo())

	path := *configPath
	if path == "" {
		path = domain.FindConfig()
	}
	cfg, err := domain.Load(path)
	if err != nil {
		logger.Fatal("Ошибка загрузки конфигурации: %v", err)
	}
	if cfg.Source == "" {
		logger.Warn("Конфигурация %q не найдена — используются значения по умолчанию", path)
	} else {
		logger.Info("Конфигурация загружена: %s", cfg.Source)
	}
	applyEnv(cfg)
	if *testMode {
		cfg.TestMode = true
	}
	cfg.EnsureToken()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	a := app.New(ctx, cfg)
	if *diag {
		logger.Infoln("Режим диагностики: запуск захвата пропущен")
		return
	}
	a.Run()

	<-a.ExitCh()
	logger.Infoln("Приложение air_phantom завершено")
}

// applyEnv применяет переменные окружения к конфигурации.
func applyEnv(cfg *domain.Config) {
	if v := env.Get("PHANTOM_TEST_MODE"); v == "1" || v == "true" {
		cfg.TestMode = true
	}
	if v := env.Get("PHANTOM_HTTP_ADDR"); v != "" {
		cfg.Server.Addr = v
	}
	if v := env.Get("PHANTOM_TLS"); v != "" {
		cfg.Server.TLS = v == "1" || v == "true"
	}
	if v := env.Get("PHANTOM_TOKEN"); v != "" {
		cfg.Server.Token = v
	}
	if v := env.Get("PHANTOM_UID"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil {
			cfg.UID = uint32(n)
		}
	}
	if v := env.Get("PHANTOM_MIC_DEVICE"); v != "" {
		cfg.Audio.MicDevice = v
	}
	if v := env.Get("PHANTOM_LOOPBACK_DEVICE"); v != "" {
		cfg.Audio.LoopbackDevice = v
	}
}
