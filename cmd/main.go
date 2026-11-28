package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"air_phantom/internal/app"
	"air_phantom/internal/cloud"
	"air_phantom/internal/console"
	"air_phantom/internal/domain"
	"air_phantom/internal/env"

	"github.com/ikermy/air-common/v2/pkg/com"
	"github.com/ikermy/air-common/v2/pkg/mode"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// version задаётся через -ldflags "-X main.version=...".
var (
	version = "dev"
	// Build-time defaults for dev-сборок (задаются через -ldflags).
	buildAPIURL       = ""
	buildGRPCEndpoint = ""
	buildGRPCInsecure = ""
)

var errDeviceTokenInvalid = errors.New("device token is invalid")

func main() {
	// В обычном режиме (windowsgui) консоли нет — создаём её, чтобы показать
	// статус и запросить код привязки из air_front.
	console.EnsureVisible()

	configPath := flag.String("config", "", "путь к конфигурации (по умолчанию config/phantom.yml)")
	envFile := flag.String("env", ".env", "путь к файлу с секретами (.env)")
	testMode := flag.Bool("test", false, "тестовый режим: ответы в консоль, без телефона")
	diag := flag.Bool("diag", false, "диагностика модели/ключа без запуска захвата")
	enrollCode := flag.String("enroll", "", "код привязки из air_front (cloud)")
	outputMode := flag.String("mode", "", "режим вывода: overlay|web|both")
	apiURL := flag.String("api", "", "API URL orchestrator (cloud)")
	grpcEndpoint := flag.String("grpc", "", "gRPC endpoint orchestrator (cloud)")
	showVersion := flag.Bool("version", false, "показать версию и выйти")
	cleanup := flag.Bool("cleanup", false, "удалить локальные данные и отозвать устройство")
	flag.Parse()

	if *showVersion {
		fmt.Println("air_phantom", version)
		return
	}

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
		if _, err := os.Stat(path); err != nil {
			if p, copyErr := domain.EnsureUserConfig(); copyErr == nil && p != "" {
				path = p
			}
		}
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
	if *apiURL != "" {
		cfg.APIURL = *apiURL
	}
	if *grpcEndpoint != "" {
		cfg.GRPCEndpoint = *grpcEndpoint
	}
	if *testMode {
		cfg.TestMode = true
	}
	if *outputMode != "" {
		cfg.Output = *outputMode
		cfg.ApplyOutput()
	}
	// --enroll всегда означает cloud-режим (production enrollment).
	if *enrollCode != "" {
		cfg.Mode = "cloud"
		cfg.ApplyOutput()
	}
	cfg.EnsureToken()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	if *cleanup {
		cleanupLocal(ctx, cfg)
		return
	}

	// Если устройство уже привязано, последующие запуски идут в cloud без --enroll.
	if !cfg.CloudMode() {
		if sess, err := cloud.NewStore("").Load(); err == nil && sess != nil && sess.Token != "" {
			cfg.Mode = "cloud"
			if cfg.APIURL == "" {
				cfg.APIURL = sess.APIURL
			}
			if cfg.GRPCEndpoint == "" {
				cfg.GRPCEndpoint = sess.GRPCEndpoint
			}
			cfg.ApplyOutput()
		}
	}

	// В cloud без сохранённой сессии запрашиваем код привязки. Локальный QR/PWA
	// в production не используется: подключение идёт только через air_front.
	if cfg.CloudMode() && *enrollCode == "" && !hasCloudSession() {
		if code := promptEnrollmentCode(); code != "" {
			*enrollCode = code
		} else {
			logger.Info("Устройство не привязано. Откройте air_front, получите код привязки и запустите: air_phantom.exe --enroll <код>")
			return
		}
	}

	if buildGRPCInsecure == "1" {
		cloud.SetInsecure(true)
	}

	if cfg.CloudMode() {
		cfg.RemoteConfigVersion = -1
		for {
			err := initCloud(ctx, cfg, *enrollCode)
			if err == nil {
				break
			}
			if errors.Is(err, errDeviceTokenInvalid) {
				logger.Warn("Устройство отозвано или токен недействителен — нужен новый код привязки")
				*enrollCode = ""
				code := promptEnrollmentCode()
				if code == "" {
					logger.Info("Откройте air_front, получите новый код и запустите: air_phantom.exe --enroll <код>")
					return
				}
				*enrollCode = code
				continue
			}
			fatalWait("Cloud enrollment: %v", err)
		}
		loadRemoteConfig(ctx, cfg)
	}
	app.AgentVersion = version

	a := app.New(ctx, cfg)
	if *diag {
		logger.Infoln("Режим диагностики: запуск захвата пропущен")
		return
	}
	a.Run()

	<-a.ExitCh()
	if a.RestartRequested() {
		if err := restartAgent(); err != nil {
			logger.Error("Agent restart: %v", err)
		}
		return
	}
	logger.Infoln("Приложение air_phantom завершено")
}

// fatalWait логирует фатальную ошибку и, если есть консоль, ждёт Enter,
// чтобы окно не закрылось до того, как пользователь прочитает причину.
func fatalWait(format string, args ...any) {
	logger.Error(format, args...)
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
		fmt.Fprint(os.Stdout, "\nНажмите Enter, чтобы закрыть окно...")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	}
	os.Exit(1)
}

// loadRemoteConfig применяет серверные настройки устройства до запуска ядра.
func loadRemoteConfig(parent context.Context, cfg *domain.Config) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	cl := cloud.New(cfg.APIURL, cfg.DeviceToken)
	resp, err := cl.FetchConfig(ctx)
	if err != nil {
		logger.Warn("Cloud config: %v", err)
		return
	}
	cfg.RemoteConfigVersion = resp.ConfigVersion
	if len(resp.Config) == 0 {
		return
	}
	if err := cfg.ApplyRemoteJSON(resp.Config); err != nil {
		logger.Warn("Cloud config: %v", err)
		return
	}
	logger.Info("Cloud config v%d: output=%s language=%s", resp.ConfigVersion, cfg.Output, cfg.Language)
}

// restartAgent запускает новую копию агента и завершает текущий процесс.
// Сохраняем только явные оверрайды запуска; --enroll/--cleanup не переносим.
func restartAgent() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := make([]string, 0, len(os.Args))
	for i := 1; i < len(os.Args); i++ {
		arg := os.Args[i]
		switch {
		case arg == "--config" || arg == "--api" || arg == "--grpc" || arg == "--mode":
			if i+1 < len(os.Args) {
				args = append(args, arg, os.Args[i+1])
				i++
			}
		case strings.HasPrefix(arg, "--config="),
			strings.HasPrefix(arg, "--api="),
			strings.HasPrefix(arg, "--grpc="),
			strings.HasPrefix(arg, "--mode="):
			args = append(args, arg)
		}
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = append(os.Environ(), "PHANTOM_RESTARTED=1")
	// DETACHED_PROCESS: новая копия не наследует консоль завершающегося процесса.
	if runtime.GOOS == "windows" {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008}
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	logger.Info("Agent: перезапуск с новыми настройками")
	return nil
}

// hasCloudSession сообщает, сохранён ли device token (устройство привязано).
func hasCloudSession() bool {
	sess, err := cloud.NewStore("").Load()
	return err == nil && sess != nil && sess.Token != ""
}

// promptEnrollmentCode запрашивает код привязки в консоли.
// Пустая строка означает, что консоли нет или пользователь отказался.
func promptEnrollmentCode() string {
	st, err := os.Stdin.Stat()
	if err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return ""
	}
	fmt.Fprint(os.Stdout, "Код привязки из air_front (Enter — выход): ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return ""
	}
	return strings.TrimSpace(line)
}

// cleanupLocal отзывает устройство (best effort) и удаляет локальные данные.
func cleanupLocal(ctx context.Context, cfg *domain.Config) {
	if sess, err := cloud.NewStore("").Load(); err == nil && sess != nil && sess.Token != "" {
		api := sess.APIURL
		if api == "" {
			api = cfg.APIURL
		}
		if api != "" {
			if err := cloud.New(api, sess.Token).Forget(ctx); err != nil {
				logger.Warn("Cleanup: не удалось отозвать устройство: %v", err)
			}
		}
	}
	dir := cloud.DefaultDataDir()
	if err := os.RemoveAll(dir); err != nil {
		logger.Error("Cleanup: не удалось удалить %s: %v", dir, err)
		return
	}
	fmt.Println("Данные air_phantom удалены:", dir)
}

// initCloud выполняет enrollment (если задан код) или загружает сохранённую сессию.
func initCloud(ctx context.Context, cfg *domain.Config, code string) error {
	if cfg.APIURL == "" && buildAPIURL != "" {
		cfg.APIURL = buildAPIURL
	}
	if cfg.GRPCEndpoint == "" && buildGRPCEndpoint != "" {
		cfg.GRPCEndpoint = buildGRPCEndpoint
	}
	if cfg.APIURL == "" {
		cfg.APIURL = domain.DefaultAPIURL
	}
	if cfg.GRPCEndpoint == "" {
		cfg.GRPCEndpoint = domain.DefaultGRPCEndpoint
	}
	store := cloud.NewStore("")
	if code != "" {
		logger.Info("Cloud enrollment: API %s", cfg.APIURL)
		cl := cloud.New(cfg.APIURL, "")
		resp, err := cl.Enroll(ctx, code, cloud.DeviceInfo(version, cfg.ProtocolVersion))
		if err != nil {
			return err
		}
		sess := &cloud.Session{
			DeviceID:     resp.DeviceID,
			Token:        resp.Token,
			APIURL:       cfg.APIURL,
			GRPCEndpoint: cfg.GRPCEndpoint,
		}
		if sess.APIURL == "" {
			sess.APIURL = resp.Endpoints.API
		}
		if sess.GRPCEndpoint == "" {
			sess.GRPCEndpoint = resp.Endpoints.GRPC
		}
		if err := store.Save(sess); err != nil {
			return err
		}
		cfg.DeviceID = sess.DeviceID
		cfg.DeviceToken = sess.Token
		if cfg.APIURL == "" {
			cfg.APIURL = sess.APIURL
		}
		if cfg.GRPCEndpoint == "" {
			cfg.GRPCEndpoint = sess.GRPCEndpoint
		}
		logger.Info("Устройство привязано: %s", resp.DeviceID)
		return nil
	}

	sess, err := store.Load()
	if err != nil {
		return err
	}
	if sess == nil {
		return fmt.Errorf("устройство не привязано — запустите с --enroll <код>")
	}
	cfg.DeviceID = sess.DeviceID
	cfg.DeviceToken = sess.Token
	if cfg.APIURL == "" {
		cfg.APIURL = sess.APIURL
	}
	if cfg.GRPCEndpoint == "" {
		cfg.GRPCEndpoint = sess.GRPCEndpoint
	}

	// Проверяем сохранённый токен до запуска ядра: после отзыва устройства
	// (удаление сервиса, --cleanup на другом ПК, сброс БД) он недействителен,
	// и агент не должен молча работать без cloud.
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	_, checkErr := cloud.New(cfg.APIURL, cfg.DeviceToken).FetchConfig(checkCtx)
	cancel()
	if checkErr != nil {
		if cloud.IsUnauthenticated(checkErr) {
			_ = store.Delete()
			cfg.DeviceID = ""
			cfg.DeviceToken = ""
			return errDeviceTokenInvalid
		}
		logger.Warn("Cloud: не удалось проверить сессию: %v", checkErr)
	}
	return nil
}

// applyEnv применяет переменные окружения к конфигурации.
func applyEnv(cfg *domain.Config) {
	if v := env.Get("PHANTOM_MODE"); v != "" {
		cfg.Mode = v
		cfg.ApplyOutput()
	}
	if v := env.Get("PHANTOM_API_URL"); v != "" {
		cfg.APIURL = v
	}
	if v := env.Get("PHANTOM_GRPC_ENDPOINT"); v != "" {
		cfg.GRPCEndpoint = v
	}
	if v := env.Get("PHANTOM_OUTPUT"); v != "" {
		cfg.Output = v
		cfg.ApplyOutput()
	}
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
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			cfg.UID = n
		}
	}
	if v := env.Get("PHANTOM_MIC_DEVICE"); v != "" {
		cfg.Audio.MicDevice = v
	}
	if v := env.Get("PHANTOM_LOOPBACK_DEVICE"); v != "" {
		cfg.Audio.LoopbackDevice = v
	}
}
