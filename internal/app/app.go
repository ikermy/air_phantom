package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"air_phantom/internal/cloud"
	"air_phantom/internal/console"
	"air_phantom/internal/db"
	httpd "air_phantom/internal/delivery/http"
	"air_phantom/internal/domain"
	"air_phantom/internal/env"
	"air_phantom/internal/metrics"
	"air_phantom/internal/overlay"
	"air_phantom/internal/phantom"

	"github.com/ikermy/air-common/v2/pkg/comdb"
	"github.com/ikermy/air-common/v2/pkg/crypto"
	"github.com/ikermy/air-common/v2/pkg/model"
	"github.com/ikermy/air-common/v2/pkg/model/google"
	"github.com/ikermy/air-common/v2/pkg/model/mistral"
	"github.com/ikermy/air-common/v2/pkg/model/openai"
	"github.com/ikermy/air-common/v2/pkg/rpc"
	"github.com/ikermy/air-logger/v2/pkg/logger"
)

// App — корневой контейнер приложения.
type App struct {
	ctx    context.Context
	cancel context.CancelFunc
	cfg    *domain.Config

	DB      *db.DB
	Phantom *phantom.Phantom
	Hub     *phantom.Hub
	Server  *httpd.Server
	cloud   *cloud.GRPC

	baseLogingDone chan struct{} // Разрешает отображать QR код после всех базовых логов
	exit           chan struct{}
	restart        atomic.Bool
}

// AgentVersion заполняется из cmd/main.go (ldflags).
var AgentVersion = "dev"

// New собирает зависимости приложения.
func New(parent context.Context, cfg *domain.Config) *App {
	ctx, cancel := context.WithCancel(parent)
	metrics.Register()

	a := &App{
		ctx:            ctx,
		cancel:         cancel,
		cfg:            cfg,
		baseLogingDone: make(chan struct{}),
		exit:           make(chan struct{}),
	}

	sinks := []phantom.Sink{}
	if cfg.TestMode {
		sinks = append(sinks, phantom.NewConsoleSink())
	}
	if cfg.Overlay.Enabled {
		ov := overlay.New(ctx, cfg.Overlay)
		if !cfg.PhoneEnabled() && !cfg.WebOutput() {
			// Оверлей — единственный канал вывода: крестик завершает приложение.
			// Если включён web/оба режима, телефон продолжает работать без оверлея.
			ov.SetOnClose(cancel)
		}
		sinks = append(sinks, ov)
	}

	var engines phantom.Model
	if cfg.CloudMode() {
		logger.Info("Cloud mode: api=%s grpc=%s device=%s", cfg.APIURL, cfg.GRPCEndpoint, cfg.DeviceID)
		logger.Info("Cloud mode: БД/Router не используются, модель и STT — через gateway")
		if cfg.GRPCEndpoint == "" {
			logger.Error("Cloud mode: grpc_endpoint не задан — модель/STT/relay недоступны")
		} else if g, err := cloud.Dial(cfg.GRPCEndpoint, cfg.DeviceToken); err != nil {
			logger.Error("Cloud mode: gRPC dial: %v", err)
		} else {
			a.cloud = g
			engines = cloud.NewModel(ctx, g)
		}
	} else if dbHost := env.Get("DB_HOST"); dbHost != "" {
		d, err := db.New(ctx)
		if err != nil {
			logger.Fatal("Ошибка инициализации БД: %v", err)
		}
		a.DB = d

		if err := pingDB(ctx, d); err != nil {
			logger.Error("БД недоступна (%s): %v", dbHost, err)
			logger.Error("Подсказка: из нативного приложения укажите опубликованный адрес БД, " +
				"например DB_HOST=127.0.0.1:3306 (имя docker-контейнера air_db из хоста не резолвится). " +
				"Vision/STT отключены, работают хоткеи, скриншоты и консоль.")
		} else {
			// Диалоги НЕ сохраняем в БД: каждая сессия не должна знать о прошлых.
			opts := []model.RouterOption{}

			var mkProvider model.MasterKeyProvider
			if env.Get("GRPC_CONFIG_HOST") != "" && env.Get("SERVICE_KEY_FILE") != "" {
				rpcClient, err := rpc.New()
				if err != nil {
					logger.Error("RPC оркестратора недоступен, продолжаю без MasterKey: %v", err)
				} else {
					cached := newCachedMasterKeyClient(rpcClient)
					mkProvider = cached
					opts = append(opts, model.WithMasterKeyProvider(cached))
				}
			}
			opts = append(opts,
				openai.NewAsRouterOption(),
				mistral.NewAsRouterOption(),
				google.NewAsRouterOption(),
			)
			r := model.NewModelRouter(ctx, d, opts...)
			engines = &routerEngine{router: r, db: d}
			if !verifyModel(ctx, d, cfg.UID, mkProvider) {
				logger.Warn("Vision/STT отключены: API-ключ недоступен (см. сообщение выше)")
				engines = nil
			}
		}
	} else {
		logger.Warn("DB_HOST не задан: vision/STT недоступны, работают хоткеи, скриншоты и консоль")
	}

	ph := phantom.New(ctx, cfg, engines, a.baseLogingDone, sinks...)

	// Cloud relay: события phantom → orchestrator, команды обратно.
	if a.cloud != nil {
		sink := cloud.NewRemoteSink(ctx, a.cloud, cfg.DeviceID, AgentVersion, strconv.Itoa(cfg.ProtocolVersion),
			func(ev domain.Event) {
				if ev.Command == "resync" {
					ph.Snapshot()
					return
				}
				ph.HandleCommand(ev)
			})
		ph.AddSink(sink)
		sink.Run()
	}

	// Phone mode (Android/PWA): HTTP/WS-сервер, QR и телефонный hub.
	// Выключается через phone.enabled=false — тогда работает только оверлей.
	var hub *phantom.Hub
	if cfg.PhoneEnabled() {
		hub = phantom.NewHub(ph, cfg.Server.Token)
		ph.AddSink(hub)
		// В обычном режиме окно с QR скрывается, как только телефон подключился,
		// и возвращается при отключении (чтобы можно было отсканировать заново).
		// В тестовом режиме консоль остаётся видимой — в неё идут ответы модели.
		if !cfg.TestMode {
			var (
				cmu       sync.Mutex
				showTimer *time.Timer
			)
			hub.SetOnConnChange(func(n int) {
				cmu.Lock()
				defer cmu.Unlock()
				if showTimer != nil {
					showTimer.Stop()
					showTimer = nil
				}
				if n > 0 {
					console.Hide()
					return
				}
				showTimer = time.AfterFunc(2*time.Second, console.Show)
			})
		}
	} else {
		logger.Info("Режим телефона/PWA отключён (phone.enabled=false)")
	}
	// Завершение приложения-клиента (X → подтверждение) гасит и сервер.
	ph.SetOnShutdown(cancel)

	logger.Info("Режимы вывода: overlay=%v phone=%v", cfg.Overlay.Enabled, cfg.PhoneEnabled())
	if !cfg.Overlay.Enabled && !cfg.PhoneEnabled() && !cfg.WebOutput() {
		logger.Warn("Все режимы вывода отключены: overlay.enabled=false, phone.enabled=false — ответы видны только в консоли (test_mode)")
	}

	a.Phantom = ph
	a.Hub = hub
	if hub != nil {
		a.Server = httpd.NewServer(cfg, ph, hub)
	}

	if cfg.CloudMode() {
		go a.cloudHeartbeat()
	}

	return a
}

// cloudHeartbeat держит устройство онлайн и сообщает capabilities в orchestrator.
func (a *App) cloudHeartbeat() {
	cl := cloud.New(a.cfg.APIURL, a.cfg.DeviceToken)
	req := cloud.HeartbeatRequest{
		AgentVersion:    AgentVersion,
		ProtocolVersion: a.cfg.ProtocolVersion,
		LanIP:           cloud.LocalIPv4(),
		Capabilities: map[string]bool{
			"mic":        true,
			"loopback":   true,
			"screenshot": true,
			"overlay":    a.cfg.Overlay.Enabled,
			"stt_local":  false,
		},
	}
	req.Outputs.Overlay = a.cfg.Overlay.Enabled
	req.Outputs.Web = a.cfg.WebOutput()

	busyLogged := false
	send := func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		resp, err := cl.Heartbeat(ctx, req)
		if err != nil {
			if cloud.IsUnauthenticated(err) {
				logger.Error("Cloud: устройство отозвано или токен недействителен — требуется повторная привязка")
				a.cancel()
				return
			}
			var apiErr *cloud.APIError
			if errors.As(err, &apiErr) && apiErr.Code == "device_busy" {
				if !busyLogged {
					logger.Warn("Cloud heartbeat: другое устройство онлайн — этот агент в режиме ожидания")
					busyLogged = true
				}
				return
			}
			logger.Warn("Cloud heartbeat: %v", err)
			return
		}
		busyLogged = false
		switch resp.Command {
		case "stop":
			logger.Info("Cloud: получена команда остановки — завершение работы агента")
			a.cancel()
			return
		case "restart":
			logger.Info("Cloud: получена команда перезапуска — перезапуск агента")
			a.restart.Store(true)
			a.cancel()
			return
		}
		if a.cfg.RemoteConfigVersion >= 0 && resp.ConfigVersion > a.cfg.RemoteConfigVersion {
			logger.Info("Cloud config: новая версия %d (применена %d) — перезапуск агента",
				resp.ConfigVersion, a.cfg.RemoteConfigVersion)
			a.restart.Store(true)
			a.cancel()
			return
		}
		logger.Debug("Cloud heartbeat: ok")
	}

	send()
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
			send()
		}
	}
}

// routerEngine адаптирует air-common Router к phantom.Model и умеет
// инициализировать диалог/респондента перед запросом.
type routerEngine struct {
	router *model.Router
	db     *db.DB
}

func (e *routerEngine) RequestStreaming(userID uint64, dialogID uint64, text string, onDelta func(delta string, done bool) error, files ...model.FileUpload) error {
	return e.router.RequestStreaming(userID, dialogID, text, onDelta, files...)
}

func (e *routerEngine) TranscribeAudio(userID uint64, audioData []byte, fileName string) (string, error) {
	return e.router.TranscribeAudio(userID, audioData, fileName)
}

// StartRealtimeTranscription запускает realtime-сессию «только распознавание».
// Если провайдер не поддерживает такой режим — возвращает ошибку (откат на batch).
func (e *routerEngine) StartRealtimeTranscription(userID uint64, dialogID, respId uint64) error {
	return e.router.StartRealtimeTranscription(userID, dialogID, respId)
}

func (e *routerEngine) SendRealtimeAudio(userID uint64, respId uint64, pcm16 []byte) error {
	rp, ok := e.router.GetRealtimeProvider(userID)
	if !ok {
		return fmt.Errorf("realtime-провайдер недоступен для userID=%d", userID)
	}
	return rp.SendRealtimeAudio(respId, pcm16)
}

func (e *routerEngine) SubscribeRealtimeEvents(userID uint64, respId uint64) (<-chan model.RealtimeEvent, error) {
	rp, ok := e.router.GetRealtimeProvider(userID)
	if !ok {
		return nil, fmt.Errorf("realtime-провайдер недоступен для userID=%d", userID)
	}
	return rp.SubscribeEvents(respId)
}

func (e *routerEngine) UnsubscribeRealtimeEvents(userID uint64, respId uint64, sub <-chan model.RealtimeEvent) {
	if rp, ok := e.router.GetRealtimeProvider(userID); ok {
		rp.UnsubscribeEvents(respId, sub)
	}
}

func (e *routerEngine) CloseRealtimeSession(respId uint64) {
	e.router.DisconnectRealtimeSession(respId)
}

// EnsureDialog регистрирует респондента air-common для dialogID, чтобы
// RequestStreaming мог определить провайдера диалога.
func (e *routerEngine) EnsureDialog(userID uint64, dialogID uint64) error {
	rec, err := e.db.GetActiveModel(userID)
	if err != nil {
		return err
	}
	if rec == nil {
		return fmt.Errorf("активная модель не найдена для uid=%d", userID)
	}
	_, err = e.router.GetOrSetRespGPT(model.Assistant{
		UserID:   userID,
		Provider: rec.Provider,
		AssistId: rec.AssistId,
	}, dialogID, dialogID, rec.AssistId)
	return err
}

// verifyModel логирует активную модель и состояние API-ключа (без раскрытия секрета).
// Читает ключ через ту же обёртку MasterKey, что и роутер. Возвращает true, если ключ пригоден.
func verifyModel(ctx context.Context, d *db.DB, uid uint64, mkProvider model.MasterKeyProvider) bool {
	m, err := d.GetActiveModel(uid)
	if err != nil {
		logger.Error("Проверка модели: %v", err)
		return false
	}
	if m == nil {
		logger.Error("Активная модель для uid=%d не найдена (user_models)", uid)
		return false
	}
	logger.Info("Активная модель: provider=%s model_id=%d", m.Provider, m.ModelId)

	var dbx comdb.Exterior = d
	if mkProvider != nil {
		dbx = model.WrapDBWithMasterKeyDecryption(ctx, d, mkProvider)
	}

	key, err := dbx.GetUserAPIKey(uid, m.Provider)
	if err != nil {
		if errors.Is(err, model.ErrMasterKeyUnavailable) {
			logger.Error("MasterKey пользователя недоступен: войдите в Landing (air_front), "+
				"чтобы ключ попал в кэш оркестратора: %v", err)
		} else {
			logger.Error("API-ключ для %s недоступен: %v", m.Provider, err)
		}
		return false
	}
	switch {
	case key == "":
		logger.Error("API-ключ для %s не найден для uid=%d (user_api_keys)", m.Provider, uid)
		return false
	case crypto.IsEncryptedWithMasterKey(key):
		logger.Error("API-ключ зашифрован MasterKey ($mk$), но MasterKeyProvider не настроен. " +
			"Задайте GRPC_CONFIG_HOST (gRPC airorc) и SERVICE_KEY_FILE")
		return false
	case crypto.IsEncryptedWithAppKey(key):
		logger.Error("API-ключ зашифрован $app$, но APP_ENCRYPTION_KEY не задан или неверен")
		return false
	default:
		logger.Info("API-ключ для %s: настроен и расшифрован", m.Provider)
		return true
	}
}

// pingDB проверяет доступность БД с коротким таймаутом.
func pingDB(ctx context.Context, d *db.DB) error {
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return d.Conn().PingContext(pingCtx)
}

// ExitCh возвращает канал завершения.
func (a *App) ExitCh() <-chan struct{} { return a.exit }

// Run запускает приложение.
func (a *App) Run() {
	if a.DB != nil {
		go a.DB.HandlerClose()
	}

	if err := a.Phantom.Start(); err != nil {
		logger.Fatal("Phantom: ошибка запуска: %v", err)
	}
	if a.cfg.CloudMode() && !a.cfg.Debug {
		// Рабочее окно агента не нужно: оверлей остаётся, консоль скрывается.
		console.Hide()
	}

	if a.Server != nil {
		logger.Info("HTTP: сервер слушает %s", a.cfg.Server.Addr)
		go func() {
			if err := a.Server.ListenAndServe(a.ctx); err != nil && a.ctx.Err() == nil {
				logger.Error("HTTP-сервер остановлен: %v", err)
			}
		}()

		go func() {
			// Вывод всех логов завершён печатаем QR код
			<-a.baseLogingDone
			// При повторном создании консоли (после отключения телефона) заново
			// печатаем QR, чтобы можно было отсканировать ссылку снова.
			console.SetOnShow(a.Server.WriteQRToConsole)
			// QR печатаем последним и синхронно, чтобы он не «уезжал» вверх логами.
			a.Server.WriteQRToConsole()
		}()
	}

	go func() {
		<-a.ctx.Done()
		logger.Info("App: завершение работы...")
		a.Phantom.Stop()
		if a.cloud != nil {
			_ = a.cloud.Close()
		}
		if a.DB != nil {
			a.DB.CloseDoneCh()
		}

		select {
		case <-a.exit:
		default:
			close(a.exit)
		}
	}()
}

// RestartRequested сообщает, что агент завершился для применения нового конфига.
func (a *App) RestartRequested() bool { return a.restart.Load() }

// Shutdown инициирует завершение.
func (a *App) Shutdown() {
	a.cancel()
	select {
	case <-a.exit:
	case <-time.After(5 * time.Second):
	}
}
