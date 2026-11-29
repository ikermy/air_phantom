# План: air_phantom как управляемый сервис в air_front

Статус: проект плана (до реализации).
Затрагиваемые репозитории: `air_phantom`, `air_front`, `air_orchestrator`, инфраструктура/CI.

---

## 1. Цель

Добавить в `air_front` сервис `phantom` (отображаемое имя «air_phantom»), который пользователь активирует в дашборде и которым управляет
через фронтенд. Сервис должен работать в двух режимах:

1. **Web-viewer по QR** — ответы модели и транскрипт показываются в браузере телефона/планшета
   (PWA в `air_front`). Устройства могут быть в разных сетях: связь идёт через интернет.
   Отдельное мобильное приложение не нужно: вывод на телефон/планшет — только web/PWA.
2. **Оверлей на ПК** — ответы показываются в нативном окне `air_phantom` на компьютере пользователя,
   окно исключено из захвата OBS/Zoom.

Режимы можно совмещать (оба вывода одновременно). Совместимость с текущим LAN-режимом и старыми
пользователями не требуется: `air_phantom` до сих пор использовался только в тестовом виде.

---

## 2. Ключевые решения (TL;DR)

1. **Один агент, два транспорта вывода.** `air_phantom` всегда работает на ПК пользователя, потому что нужны
   микрофон, WASAPI-loopback, скриншоты и `SetWindowDisplayAffinity`. «Режим web» и «режим оверлея» —
   это независимые флаги вывода, а не две разные сборки.
2. **Не отдавать пользователю `phantom.yaml` с секретами.** Скачиваемый конфиг — только несекретные настройки.
   Секреты (device token, доступ к модели/STT) выдаются бэкендом после enrollment и хранятся через DPAPI.
3. **Enrollment вместо «готового конфига».** Пользователь скачивает общий подписанный агент, вводит одноразовый
   код привязки из `air_front`; агент получает per-device token и рабочую конфигурацию.
4. **Модель/STT — через облачный gateway**, а не через прямую БД/`SERVICE_KEY_FILE` на клиенте.
   Иначе придётся раздавать `DB_HOST`, сервисные ключи и мастер-ключи.
5. **Web-viewer через интернет — через облачный relay** (исходящий поток от агента) или WebRTC/TURN.
   Для MVP — reverse relay. QR кодирует облачный URL web-сессии, а не LAN-IP. Отдельное
   мобильное приложение не требуется — только браузер/PWA.
6. **Сервис в `air_front` — «внешний агент»**, а не контейнер на бэкенде: `AddService("phantom")` создаёт
   запись устройства/привязки, `DeleteService("phantom")` отзывает токен и устройство.
7. **Control-plane — REST, data-plane — gRPC.** CRUD/enroll/session/heartbeat остаются JSON REST
   (как весь текущий `air_front` ↔ orchestrator). Стриминг модели/STT и relay агент↔gateway — gRPC
   (bidirectional streaming, protobuf). Web-viewer — **gRPC-Web через Envoy**, без WSS-fallback.
8. **Конфиг на фронтенде — только несекретный.** `air_front` собирает `phantom.yaml` через
   schema-driven конструктор (JSON Schema от бэкенда), валидация — на бэкенде. Секреты в yaml не попадают.
9. **Метрики и OpenTelemetry — во всех новых компонентах**: `air_phantom`, `air_front`,
   relay/gateway orchestrator. Трассировка сквозная через `traceparent`/gRPC metadata.
10. **CI/CD на GitHub Actions**: workflow для Windows-агента; web-viewer собирается вместе с `air_front`.
    Подпись артефактов, `latest.json` (sha256+signature), публикация ссылок для скачивания.
11. **Согласованность системы проверяется постоянно**, а не только в конце: heartbeat агента,
    readiness-статусы в `/v1/air/state`, мастер подключения в `air_front` (см. §5.1).

---

## 3. Текущее состояние (что мешает)

### air_phantom
- Локальный HTTPS/WSS-сервер с self-signed TLS: `internal/delivery/http/server.go`, `tls.go`.
- QR формируется из LAN-адреса: `publicURL()` в `server.go` (`https://<LAN-IP>:<port>/?token=...`).
- Модель берётся из БД и MasterKey/RPC: `internal/app/app.go`
  (`DB_HOST`, `GRPC_CONFIG_HOST`, `SERVICE_KEY_FILE`), `air-common` model router.
- `phantom.yaml` содержит `uid`, `server.token`, промпты/контексты; секреты — в `.env`.
- Оверлей и телефон уже разделены флагами: `overlay.enabled`, `phone.enabled`
  (в новой схеме `phone` переименовывается в `web`/viewer).
- Есть `Sink`-архитектура (`internal/phantom`), оверлей `internal/overlay`, hub/WS для телефона.

### air_front
- Сервисы добавляются через `/v1/services/list|add|delete` (`src/dashboard/steps/Services/serviceUtils.ts`).
- В `CreateService.jsx` список доступных сервисов задан локально (`leadhunter`, `voice-call`).
- Авторизация запросов — `authFetch` с Bearer access token (`src/utils/easyUtils.js`).
- Нет модели «внешний агент/устройство», нет скачивания артефактов, нет статуса устройства.

### air_orchestrator
- `service.ServiceType` — значение `phantom` уже добавлено в БД; проверить, что миграции содержат все
  используемые значения (`voice-call` и др.).
- Есть auth middleware, Redis, объектное хранилище (см. `internal/infrastructure/storage`), WS-proxy патерны.
- Фронт и бэкенд работают через `/v1/*` (Envoy/nginx TLS).

---

## 4. Целевая архитектура

```text
                         ┌──────────────────────────── air_front (web) ───────────────────────────┐
                         │ dashboard → Services → phantom (air_phantom)                            │
                         │  - конструктор phantom.yaml (без секретов)                              │
                         │  - скачать агент, QR/код                                                │
                         │  - режим: overlay | web | both                                          │
                         │  - статус устройства, отзыв                                             │
                         └───────────────▲─────────────────────────────────────────────────────────┘
                                         │ HTTPS (Bearer) — REST control-plane
                                         │
┌────────────── air_orchestrator ────────┴───────────────────────────────────────────────────────────┐
│ /v1/services/*            — CRUD сервисов пользователя (service=phantom)                           │
│ /v1/air/enroll            — обмен enrollment-кода на device token (REST)                            │
│ /v1/air/device/*          — heartbeat, config, revoke (REST)                                        │
│ /v1/air/config/*          — schema/validate/export phantom.yaml (REST)                              │
│ /v1/air/session/*         — облачная сессия телефона (QR/pairing, REST)                             │
│ gRPC air.v1.AirData       — ModelStream / RealtimeStt / Relay (data-plane)                          │
│ gRPC-Web        — тот же AirData через Envoy для браузера                                 │
│ storage (S3/MinIO)        — MSIX, latest.json (sha256+signature)                                    │
└───────────────▲───────────────────────────────────────────────▲────────────────────────────────────┘
                │ gRPC (device token)                           │ gRPC-Web (session token)
                │                                               │
┌───────────────┴─────────────────┐                 ┌───────────┴──────────────────────┐
│ air_phantom (Windows, локально) │                 │ Web-viewer (PWA в air_front)     │
│  mic / loopback / screenshots   │                 │  браузер телефона/планшета       │
│  sinks:                         │                 │  ответы, транскрипт, команды     │
│    - overlay (локально)         │                 │  wake lock, reconnect            │
│    - remote relay (в облако)    │                 └──────────────────────────────────┘
│  model client → gRPC gateway    │
└─────────────────────────────────┘
```

Локальный HTTP-сервер `air_phantom` остаётся только для dev/отладки; production — облако.
LAN-режим и совместимость со старыми сборками не поддерживаются (проект был тестовым).

---

## 5. Режимы работы и проверка готовности

| Режим | `service.output` | Что нужно |
|---|---|---|
| Только оверлей | `overlay` | агент + облачный model gateway |
| Только web-viewer | `web` | агент + relay + браузер/аккаунт |
| Оба | `both` | агент + relay + gateway |

- `service.mode`: `cloud` — production (значение по умолчанию); `local` — только dev/отладка
  (без облака, LAN) и включается явно.
- `service.output` — единственный переключатель режимов вывода (см. §8.1).
- LAN-режим, self-signed TLS и совместимость со старыми сборками **не поддерживаются**:
  проект был тестовым, можно ломать формат QR/протокола.
- Локальный HTTP/WS-сервер и QR выключены по умолчанию (`phone.enabled: false`); в cloud
  они всегда отключены.
- Вывод на телефон/планшет — **только web/PWA** в `air_front`; отдельного мобильного приложения нет.

### 5.1 Проверка согласованности системы (readiness)

Согласованность проверяется **непрерывно**, а не только на финальном этапе:
агент шлёт heartbeat с фактическим состоянием, backend вычисляет производный статус,
`air_front` показывает мастер подключения и актуальные шаги.

#### Состояния готовности

```text
service_added      — сервис активирован в air_front (запись в service)
download_issued    — пользователю выдан URL артефакта (опционально; НЕ доказывает установку)
agent_started      — агент впервые запустился и отправил heartbeat/enroll
enrolled           — устройство привязано, device token активен
online             — heartbeat не старше N секунд (например, 30)
gateway_ok         — агент успешно проверил model/STT/relay gateway
capabilities_ok    — микрофон/loopback/скриншоты доступны, оверлей может быть показан
mode_configured    — output: overlay | web | both
viewer_waiting     — для web: сессия создана, ожидает сканирования/входа
viewer_connected   — для web: браузер подключён к relay
e2e_ok             — тестовый запрос прошёл: модель ответила, событие доставлено
```

Ключевое ограничение: **«скачал» ≠ «установил/запустил»**. Backend может знать только
факт выдачи ссылки (если включить трекинг download). Источник истины по установке/запуску —
первый heartbeat/enroll от агента. До этого статус — «ожидает запуска».

#### Кто что проверяет

| Проверка | Где | Как |
|---|---|---|
| Сервис активирован | orchestrator/front | `/v1/services/list|add` |
| Артефакт скачан | orchestrator (опционально) | событие download/redirect |
| Агент установлен/запущен | агент → orchestrator | первый enroll/heartbeat |
| Агент видит сервер | агент → orchestrator | online heartbeat, `last_error` |
| Модель/STT доступны | агент → gateway | self-check + периодический ping |
| Права mic/loopback/screen | агент | capability-флаги в heartbeat |
| Оверлей работает | агент | `overlay_running`, `capture_excluded` |
| Режим выбран | orchestrator → агент | config/heartbeat |
| Web-viewer подключён | relay/orchestrator | presence сессии в Redis |
| E2E ответ доставлен | агент + viewer | тестовый запрос + ack |

#### Heartbeat (пример)

```json
POST /v1/air/device/heartbeat
{
  "agent_version": "1.2.3",
  "protocol_version": 1,
  "outputs": {"overlay": true, "web": true},
  "readiness": {
    "gateway_ok": true,
    "model_ok": true,
    "stt_ok": true,
    "mic_ok": true,
    "loopback_ok": false,
    "screenshot_ok": true,
    "overlay_running": true,
    "overlay_capture_excluded": true,
    "viewer_connected": true
  },
  "last_error": "",
  "sent_at": "2026-01-01T00:00:00Z"
}
```

#### `GET /v1/air/state` (для мастера в air_front)

```json
{
  "service": "phantom",
  "device": {"id":"...","status":"active","online":true,"last_seen":"..."},
  "readiness": {
    "agent_started": true,
    "enrolled": true,
    "online": true,
    "gateway_ok": true,
    "capabilities_ok": true,
    "mode_configured": true,
    "viewer_connected": true,
    "e2e_ok": true
  },
  "next_step": "ready",
  "hints": []
}
```

#### Мастер подключения в air_front

Шаги (с live-обновлением через `/v1/ws/instant` или polling):
1. Скачайте `air_phantom` (кнопка + checksum).
2. Запустите и введите код привязки.
3. Дождитесь статуса «Устройство онлайн» (heartbeat).
4. Выберите режим: оверлей / web / оба.
5. Для web: отсканируйте QR/откройте ссылку → «Viewer подключён».
6. Проверка: «Отправить тестовый запрос» → `e2e_ok`.
7. Готово; ниже — диагностика (последняя ошибка, версия, права).

#### На каком этапе это появляется

- **MVP (этап 1):** `agent_started/enrolled/online/mode_configured` + `gateway_ok` + `last_error`;
  мастер уже показывает «скачайте → запустите → онлайн → модель доступна».
- **Этап 2 (web):** добавляются `viewer_waiting/viewer_connected` и базовый `e2e_ok`
  (тестовый запрос доставлен в viewer).
- **Этап 3 (прод):** полный `readiness` (capabilities/overlay/STT/ограничения), алерты,
  авто-диагностика, E2E-тесты на все состояния и деградации.
- Проверка согласованности входит в приёмку **каждого** этапа, а не только в финальный.
  Минимальный readiness-набор должен быть уже в MVP.

---

## 6. air_orchestrator: изменения

### 6.1 БД / миграции (`migrations/air.sql` + новая миграция)

1. Enum сервисов: значение `phantom` уже добавлено в БД (`service.ServiceType`).
   В коде/фронте использовать **строковый ключ `phantom`** (не `air-phantom`), отображаемое имя — «air_phantom».
   Проверить, что миграция содержит все используемые значения:
```sql
ALTER TABLE service
  MODIFY ServiceType ENUM('lead-haunter','voice-call','phantom') NOT NULL;
```

2. Таблицы (черновик):
```sql
CREATE TABLE IF NOT EXISTS air_device (
  DeviceId        CHAR(36)     NOT NULL PRIMARY KEY,
  UserId          BIGINT UNSIGNED NOT NULL,
  Name            VARCHAR(120) NOT NULL DEFAULT '',
  -- ОС и архитектура — сразу под Windows/Linux/macOS и будущие сборки.
  Os              ENUM('windows','linux','macos') NOT NULL,
  Arch            ENUM('amd64','arm64')           NOT NULL DEFAULT 'amd64',
  OsVersion       VARCHAR(64)  NOT NULL DEFAULT '',
  HardwareHash    CHAR(64)     NOT NULL DEFAULT '',
  TokenHash       CHAR(64)     NOT NULL,           -- SHA-256(device token)
  TokenPrefix     VARCHAR(12)  NOT NULL DEFAULT '',-- для поиска/логов
  Status          ENUM('pending','active','revoked') NOT NULL DEFAULT 'pending',
  OutputMode      ENUM('overlay','web','both')      NOT NULL DEFAULT 'both',
  AgentVersion    VARCHAR(32)  NOT NULL DEFAULT '',
  ProtocolVersion INT UNSIGNED NOT NULL DEFAULT 1,
  -- capability-флаги ОС/фич: mic, loopback, screen, overlay, wda...
  Capabilities    JSON         NULL,
  ConfigVersion   BIGINT UNSIGNED NOT NULL DEFAULT 1,
  LastSeenAt      DATETIME     NULL,
  CreatedAt       DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
  RevokedAt       DATETIME     NULL,
  KEY idx_air_device_user (UserId, Status),
  KEY idx_air_device_os (Os, Arch),
  CONSTRAINT fk_air_device_user FOREIGN KEY (UserId) REFERENCES user(UserId)
);

-- Релизы под разные ОС/архитектуры (можно генерировать позже, схема готова).
CREATE TABLE IF NOT EXISTS air_artifact (
  Platform            ENUM('windows','linux','macos') NOT NULL,
  Arch                ENUM('amd64','arm64')           NOT NULL,
  Version             VARCHAR(32)  NOT NULL,
  Url                 VARCHAR(512) NOT NULL,
  Sha256              CHAR(64)     NOT NULL,
  Signature           TEXT         NULL,
  MinSupportedVersion VARCHAR(32)  NOT NULL DEFAULT '',
  Status              ENUM('draft','active','deprecated') NOT NULL DEFAULT 'draft',
  PublishedAt         DATETIME     NULL,
  PRIMARY KEY (Platform, Arch, Version)
);

CREATE TABLE IF NOT EXISTS air_enrollment_code (
  CodeHash   CHAR(64)  NOT NULL PRIMARY KEY,
  UserId     BIGINT UNSIGNED NOT NULL,
  ExpiresAt  DATETIME  NOT NULL,
  UsedAt     DATETIME  NULL,
  DeviceId   CHAR(36)  NULL,
  KEY idx_air_enroll_user (UserId, ExpiresAt)
);

CREATE TABLE IF NOT EXISTS air_session (
  SessionId     CHAR(36) NOT NULL PRIMARY KEY,
  UserId        BIGINT UNSIGNED NOT NULL,
  DeviceId      CHAR(36) NULL,
  PairingHash   CHAR(64) NOT NULL,
  Status        ENUM('pending','active','closed','expired') NOT NULL DEFAULT 'pending',
  ExpiresAt     DATETIME NOT NULL,
  CreatedAt     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  KEY idx_air_session_user (UserId, Status)
);

CREATE TABLE IF NOT EXISTS air_device_config (
  DeviceId      CHAR(36) NOT NULL PRIMARY KEY,
  ConfigJSON    JSON NOT NULL,
  Version       BIGINT UNSIGNED NOT NULL DEFAULT 1,
  UpdatedAt     DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP
);
```

Инвариант **«1 онлайн-устройство на пользователя»**: enrolled-устройств может быть несколько, но
одновременно активно (online/стримит) только одно. При подключении нового устройства закрываем
gRPC-сессии предыдущего, но **токен не отзываем**. Чтобы устройства не «пинг-понговали» heartbeat'ами,
у вытесненного ставится `BlockedBy`; пока блокирующее устройство онлайн, его heartbeat получает
`409 device_busy` и агент остаётся в standby. Когда активное устройство уходит offline, standby-устройство
может снова стать онлайн. Обеспечиваем в транзакции (обычный UNIQUE по enum-статусу это не выражает).

3. Аудит (опционально): `air_device_event` (enroll/heartbeat/revoke/relay_open) для разбора инцидентов.

### 6.2 Транспорт: REST control-plane + gRPC data-plane

Рекомендация — **гибрид**, а не «только REST» или «только gRPC»:

- **REST (JSON/HTTPS)** — управление: enroll, config, heartbeat, revoke, сессии, download, state.
  Уже есть Gin, auth middleware, `authFetch` на фронте, проще отладка/кэш/логи.
- **gRPC (protobuf)** — данные: стриминг ответов модели, realtime STT, relay агент↔gateway.
  Даёт bidi streaming, backpressure, deadlines, typed-контракт, общий proto для Go и TypeScript.
- **gRPC-Web** — единственный транспорт web-viewer к `AirData` через Envoy.
  Без WSS-fallback: один протокол, один набор сообщений, один путь трассировки.

Почему не только REST: SSE/WebSocket-стриминг + ручные JSON-схемы хуже масштабируются и требуют
дублировать контракт в Go и TypeScript. Почему не только gRPC: CRUD/сессии/скачивание — обычные
HTTP-ручки, фронту и браузеру так проще.

#### 6.2.1 REST control-plane

```text
POST /v1/air/enroll                  (без Bearer; по enrollment-коду)
POST /v1/air/device/heartbeat        (device auth)
GET  /v1/air/device/config           (device auth)
GET  /v1/air/device/me               (device auth)
POST /v1/air/device/revoke           (web Bearer; {device_id})
POST /v1/air/device/forget           (device auth; self-revoke при удалении)
GET  /v1/air/download                (web Bearer; ?platform=windows|linux|macos&arch=amd64|arm64)
GET  /v1/air/config/schema           (web Bearer; JSON Schema для конструктора yaml)
POST /v1/air/config/validate         (web Bearer; проверка настроек)
POST /v1/air/config/export           (web Bearer; yaml + checksum/version)
POST /v1/air/session                 (web Bearer; создать облачную сессию/QR)
POST /v1/air/session/claim           (web-viewer; Bearer access token + pairing code)
POST /v1/air/session/close           (web-viewer/web)
GET  /v1/air/session/{id}            (web Bearer; статус)
GET  /v1/air/state                   (web Bearer; сервис, устройства, сессии)
```

`GET /v1/air/download` возвращает подписанные/публичные ссылки из storage, а не сам файл.

#### 6.2.2 gRPC data-plane

Один proto в `air-common` (пакет `air.v1`), генерация Go + TypeScript:

```proto
syntax = "proto3";
package air.v1;

service AirData {
  rpc ModelStream(stream ModelRequest) returns (stream ModelEvent);
  rpc RealtimeStt(stream SttRequest) returns (stream SttEvent);
  rpc Relay(stream RelayFrame) returns (stream RelayFrame); // агент, нативный bidi
  rpc Watch(WatchRequest) returns (stream RelayFrame);      // viewer, gRPC-Web server-streaming
}
```

Важно: **gRPC-Web в браузере не поддерживает bidi**. Поэтому viewer получает поток
через `Watch` (server-streaming), а не через `Relay`. Viewer — только вывод, ему не нужно
отправлять команды; `claim` идёт отдельным REST-вызовом.

- Авторизация: gRPC metadata `authorization: Device <token>` (агент) или `Bearer <session-token>` (web-viewer).
- Трассировка: `traceparent` в metadata, плюс OTel-инструментирование интерсепторов.
- Relay: bidi-стрим, фреймы = те же события/команды, что сейчас в JSON (`PhantomEvent`/`domain.Event`).
- Версионирование: `air.v1`, поле `protocol_version` в первом фрейме; breaking changes — новый пакет.
- Web-viewer: gRPC-Web через Envoy; Envoy транслирует в тот же gRPC `AirData`, переупаковки нет.

#### 6.2.3 Ответ состояния сервиса

Расширить ответ `POST /v1/services/add` (или `GET /v1/air/state`), чтобы фронт получил:
```json
{
  "service": "phantom",
  "devices": [{"id":"...","name":"PC-01","status":"active","mode":"both","last_seen":"..."}],
  "download": {"url":"https://.../air_phantom-1.2.3.msix","version":"1.2.3","sha256":"...","signature":"..."},
  "enrollment": {"code":"ABCD-1234","expires_at":"...","ttl_sec":900}
}
```

Enrollment:
```http
POST /v1/air/enroll
Content-Type: application/json

{
  "code": "ABCD-1234",
  "device_name": "DESKTOP-123",
  "os": "windows",
  "arch": "amd64",
  "os_version": "10.0.22631",
  "hardware_id": "sha256(machine-guid + volume-serial)",
  "agent_version": "1.2.3",
  "protocol_version": 1,
  "capabilities": {"mic": true, "loopback": true, "screen": true, "overlay": true}
}
```
Ответ:
```json
{
  "device_id": "uuid",
  "token": "ap_<random32>",
  "token_expires_at": null,
  "config_version": 1,
  "outputs": {"overlay": true, "web": true},
  "endpoints": {
    "api": "https://kermy.org",
    "grpc": "kermy.org:50443",
    "data_service": "air.v1.AirData"
  },
  "config": { "uid": 123, "contexts": [...], "hotkeys": {...}, "overlay": {...} }
}
```
Правила:
- код одноразовый, TTL 10–15 минут, хранится как hash;
- device token показывается один раз, хранится как SHA-256;
- привязка к `hardware_id` (хеш) для антифрода;
- **один пользователь — одно онлайн-устройство**: enrolled может быть несколько; при подключении нового
  закрываем gRPC-сессии предыдущего, токен сохраняется; в `air_front` — событие «устройство заменено»;
- отзыв — `status=revoked`, gRPC-соединения закрываются.

Сессия для web-viewer (телефон/браузер):
```json
POST /v1/air/session { "device_id": "uuid" }
→ {
  "session_id": "uuid",
  "pairing_code": "XY7K-9Q2M",
  "qr_url": "https://kermy.org/air/viewer?session=uuid&code=XY7K-9Q2M",
  "expires_at": "..."
}
```
Web-viewer после логина/refresh token вызывает `claim`, получает короткоживущий session token и идёт в relay viewer.

### 6.3 Relay (web-viewer через интернет)

- **Агент:** gRPC bidi `air.v1.AirData/Relay`, metadata `authorization: Device <token>`,
  первый фрейм `hello{device_id, protocol_version}`.
- **Web-viewer:** gRPC-Web `air.v1.AirData/Watch` (server-streaming), metadata
  `authorization: Bearer <access-token>`; `session_id`/`pairing_code` — в `WatchRequest`.
  Bidi в gRPC-Web не поддерживается, а viewer'у отправлять команды не нужно.
- Сервер связывает пару по `SessionId`/`DeviceId` и пересылает protobuf-фреймы событий;
  при подключении viewer просит агент прислать snapshot (`status` + `contexts`).
- Для нескольких инстансов orchestrator — см. §9.5 (маршрутизация, presence, resume);
- лимиты: размер фрейма, rate limit, таймауты, backpressure, закрытие при revoke/expire.

WebRTC data channel + STUN/TURN — следующий этап (меньше нагрузки/латентности, но сложнее сигналинг).

### 6.4 Model/STT gateway (gRPC)

Клиент не должен иметь доступ к БД/сервисным ключам:

- `AirData.ModelStream` (bidi): запрос с текстом/файлами/контекстом → поток дельт/финального ответа;
- `AirData.RealtimeStt` (bidi): поток PCM → промежуточные/финальные транскрипты;
- STT batch — gRPC unary (multipart HTTP — только для отладки);
- скриншоты передаются **только как вход модели** (файл в стриме); превью в web-viewer не отдаётся —
  в интерфейсе только счётчик буфера и `+N`;
- авторизация: device token → userId; проверка активного сервиса, квот, rate limit;
- секреты провайдеров остаются на бэкенде (masterkey/provider infrastructure);
- `traceparent` в metadata → сквозная трассировка agent→gateway→provider.

Варианты доставки аудио/STT и их влияние на приватность — §8.9.

### 6.5 Файлы/пакеты (ориентир)
```text
internal/delivery/http/air_devices.go      // heartbeat, config, revoke (REST)
internal/delivery/http/air_enroll.go       // enroll (REST)
internal/delivery/http/air_sessions.go     // QR/session/claim (REST)
internal/delivery/http/air_config.go       // schema/validate/export yaml (REST)
internal/delivery/http/air_download.go     // download/state (REST)
internal/delivery/grpc/air/relay.go        // Agent bidi Relay + viewer Watch
internal/delivery/grpc/air/gateway.go      // ModelStream/RealtimeStt
internal/delivery/grpc/air/auth.go         // device/session interceptors + OTel
internal/usecase/air/...                   // бизнес-логика
internal/repository/mysql/air_*.go         // БД
internal/delivery/http/server.go           // регистрация REST-маршрутов
migrations/air.sql                         // миграции
```

Proto-файл — в `air-common` (см. §10), генерация Go/TypeScript.

### 6.6 Конфиг/ENV
```text
AIR_PUBLIC_URL=https://kermy.org
AIR_API_URL=https://kermy.org
AIR_DOWNLOAD_BASE=https://kermy.org/air_phantom
AIR_ENROLL_TTL=900
AIR_SESSION_TTL=600
AIR_DEVICE_TOKEN_PREFIX=ap_
AIR_MAX_ONLINE_DEVICES=1
AIR_RELAY_ENABLED=true
AIR_RELAY_REDIS_CHANNEL=air:relay
AIR_MODEL_RATE_LIMIT=...
AIR_MODEL_MAX_STREAMS_PER_DEVICE=2
AIR_STT_MAX_STREAMS_PER_DEVICE=1
AIR_GRPC_ADDR=:50443
AIR_GRPC_TLS_CERT=...
AIR_GRPC_TLS_KEY=...
# Если svc.service_key не задан, gRPC-сервер всё равно нужен для air.v1:
AIR_GRPC_ENABLED=true
# Клиент (air_front) для gRPC-Web Watch; Envoy должен проксировать /air.v1.AirData/*
# Клиент (air_front) для gRPC-Web Watch. Envoy уже имеет listener :50443
# с grpc_web-фильтром; CORS allow_origin должен совпадать с доменом air_front.
NEXT_PUBLIC_GRPC_WEB_HOST=https://kermy.org:50443
# Платформенные ключи: используются, если у пользователя нет своего ключа.
# Данные уходят провайдеру как есть (TLS); это раскрыто в описании приложения.
AIR_PLATFORM_KEY_OPENAI=...
AIR_PLATFORM_KEY_MISTRAL=...
AIR_PLATFORM_KEY_GOOGLE=...
AIR_PLATFORM_KEY_ELEVENLABS=...
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4317
OTEL_SERVICE_NAME=air_orchestrator
```

gRPC-сервер: отдельный listener/TLS или общий Envoy HTTP/2 → orchestrator; `grpc-timeout`, keepalive,
max message size под аудио/скриншоты.

---

## 7. air_front: изменения

### 7.1 Сервис в списке
- `src/dashboard/steps/Services/CreateService.jsx`:
  - добавить `phantom` в `availableServices` (отображаемое имя — «air_phantom»);
  - в `handleServiceSelect` вызвать `AddService("phantom")`;
  - рендерить `<AirPhantomService/>` при активации;
  - удаление — `DelService("phantom")` + подтверждение (отзыв устройства).

### 7.2 Новые компоненты
```text
src/dashboard/steps/Services/AirPhantom/
├── AirPhantomService.tsx      // контейнер, табы Windows/Web, мастер подключения
├── AirPhantomWindows.tsx      // download, enrollment, mode, devices, revoke
├── AirPhantomWeb.tsx          // QR, pairing code, статус web-сессии
├── airPhantomApi.ts           // authFetch-обёртки /v1/air/*
└── QrCode.tsx                 // показ QR (PNG/SVG с бэкенда)
```

UX (Windows):
- кнопка «Скачать для Windows» (подписанный MSIX);
- блок «Код привязки»: `ABCD-1234`, таймер TTL, кнопка «Новый код»;
- инструкция: установить MSIX и ввести код в первом окне (CLI `--enroll` — для dev);
- селектор вывода: `Оверлей` / `Web` / `Оба`;
- список устройств: имя, статус (online/offline), версия, last seen, «Отозвать»;
- подсказка про OBS/Zoom: окно исключено из захвата.

UX (Web-viewer):
- кнопка «Подключить телефон/браузер» → создаёт сессию и показывает QR/ссылку;
- QR открывает web-viewer в `air_front` (PWA), авторизация через аккаунт;
- статус: ожидает сканирования / viewer подключён / истекло;
- подсказка «Добавить на главный экран» и «не гасить экран» (wake lock).

### 7.3 API-клиент и i18n
- `serviceUtils.ts` — при необходимости добавить `GetAirPhantomState(userId)` или использовать `/v1/air/state`.
- `airPhantomApi.ts` — enroll/status/revoke/session/download.
- i18n: `messages/{ru,en,es}.json` и/или `src/locales/*` — ключи `airPhantom*`.
- Уведомления через существующий `showNotification`.

### 7.4 Статус в реальном времени
- Использовать текущий `/v1/ws/instant` или polling (5–10 с) на первом этапе.
- События: `device_online`, `device_offline`, `session_claimed`, `revoked`.

### 7.5 Конструктор `phantom.yaml` на фронтенде

Первичную генерацию несекретного `phantom.yaml` делает `air_front`, но **схема и валидация — на бэкенде**,
чтобы фронт и агент не разъезжались по формату.

Интерфейс (REST):
```text
GET  /v1/air/config/schema     → JSON Schema + defaults + ui hints
POST /v1/air/config/validate   → {valid, errors[], normalized}
POST /v1/air/config/export     → {yaml, version, sha256}
```

Компоненты:
```text
src/dashboard/steps/Services/AirPhantom/
├── AirPhantomConfigForm.tsx   // schema-driven форма (antd)
├── AirPhantomConfigPreview.tsx// превью/копирование/скачивание yaml
└── airPhantomConfigApi.ts     // schema/validate/export
```

Что попадает в yaml (только несекретное):
- `service.mode`, `service.output` (`overlay|web|both`), `service.api_url`, `service.grpc_endpoint`;
- `overlay.*` (размер, шрифт, прозрачность, click-through, exclude_from_capture);
- `hotkeys`, `contexts`, промпты каналов;
- `config_version`, `protocol_version`.

Что **не** попадает:
- `uid`, device token, `DB_HOST`, `SERVICE_KEY_FILE`, мастер-ключи, `server.token`.
- Enrollment-код — отдельно, не в yaml (иначе его можно случайно передать вместе с файлом).

Флоу:
1. Пользователь заполняет форму (или оставляет defaults).
2. Фронт вызывает `validate` (inline-ошибки).
3. `export` возвращает yaml + checksum; фронт показывает превью и кнопку «Скачать».
4. Кнопка «Скачать» отдаёт MSIX: `air_phantom.exe` + шаблон `phantom.yaml` + `README.txt`.
5. Агент при первом запуске: `--enroll <code>` → получает device token/секреты → мержит с локальным yaml.
6. При изменении настроек в UI — повторный export + инструкция заменить yaml; либо серверный config sync
   (агент подтягивает `config_version` при heartbeat).

Альтернатива (если не хочется конструктора на фронте): отдавать только generic `phantom.yaml`-шаблон и
настраивать всё в агентском UI при первом запуске. Но при требовании «генерация на фронтенде» —
schema-driven вариант безопаснее и без дублирования формата.

---

## 8. air_phantom: изменения (агент)

### 8.1 Разделение конфигурации

`phantom.yaml` (не секретный, может скачиваться/редактироваться):
```yaml
service:
  mode: "cloud"                # local | cloud
  api_url: "https://kermy.org"
  grpc_endpoint: "kermy.org:50443"
  protocol_version: 1
  output: "both"               # overlay | web | both (единственный источник истины)

overlay:
  # ... существующие параметры (enabled вычисляется из service.output)

hotkeys: { ... }
contexts: [ ... ]
```

`service.output` — **единственный** переключатель режимов; отдельные `overlay.enabled`/`web.enabled`
в yaml не задаются (вычисляются из `output`), чтобы не было двух источников истины.

Секретный слой (вне yaml):
- `device.token` — DPAPI-защищённый файл в `LocalCacheFolder\device.bin`
  (`%LOCALAPPDATA%\Packages\<PFN>\LocalCache\device.bin`);
- доступ к модели/STT — только через device token, без `DB_HOST`/`SERVICE_KEY_FILE` в cloud-режиме;
- `uid` и рабочая конфигурация — из ответа enroll/config.

Приоритет: `device token`/server config > `phantom.yaml` (пользовательские hotkeys/contexts/overlay не затираются).

### 8.2 Enrollment и хранение секретов

Новый пакет:
```text
internal/cloud/
├── enroll.go                 // обмен кода, сохранение device token
├── secure_store_windows.go   // DPAPI (CryptProtectData/CryptUnprotectData)
├── secure_store_other.go     // stub
├── config_sync.go            // получение/мерж конфигурации с сервером
├── model_client.go           // реализация phantom.Model через gRPC gateway
├── relay_client.go           // gRPC bidi Relay
├── grpc_client.go            // dial/keepalive/interceptors/traceparent
└── protocol.go               // обёртки над сгенерированными типами air-common
```

CLI:
```text
air_phantom.exe --enroll ABCD-1234
air_phantom.exe --mode overlay|web|both
air_phantom.exe --config path\to\phantom.yaml
air_phantom.exe --version
```
Если токена нет и `--enroll` не задан — агент запрашивает код привязки в консоли
(при первом запуске из `air_front`). Локальный QR/LAN-сервер по умолчанию выключен
(`phone.enabled: false`); пустой `mode` трактуется как `cloud`.

### 8.3 Модель

- Ввести выбор реализации `phantom.Model`:
  - `local` — текущий DB/Router (для разработки/внутреннего использования);
  - `cloud` — `cloud.Model` через gRPC `AirData.ModelStream` / `AirData.RealtimeStt`.
- `internal/app/app.go`: не инициализировать БД/RPC в cloud-режиме; не требовать `DB_HOST`.
- Секреты провайдеров не попадают на клиент.
- Клиент использует `air-common` proto (Go-генерация), `grpc.WithTransportCredentials(TLS)`,
  keepalive, retry/backoff, metadata `authorization` + `traceparent`.

### 8.4 Транспорты вывода

- `overlay` — существующий `internal/overlay` без изменений (только конфиг).
- `remote` — новый `cloud.RemoteSink`:
  - gRPC bidi `AirData.Relay`: отправляет `domain.Event`/protobuf-фреймы;
  - принимает команды (`ask`, `toggle_mic`, `scroll`, `set_context`, `shutdown`) и вызывает `phantom.HandleCommand`;
  - reconnect/backoff, очередь, heartbeat, обработка `Unauthenticated`/`revoked`;
  - один транспорт — gRPC; отдельного WSS-моста нет.
- Локальный `hub`/HTTP-сервер:
  - в `service.mode=local` — только для dev/отладки;
  - в `service.mode=cloud` — выключен; production-связь только через облачный relay.

### 8.5 QR

В cloud-режиме QR не строится из локального IP:
- агент/бэкенд создаёт сессию `/v1/air/session`;
- агент печатает/показывает `qr_url` (или PNG с бэкенда);
- телефон открывает `https://kermy.org/air/viewer?session=...&code=...` и после авторизации
  подключается к relay (web-viewer/PWA).

### 8.6 Логи, метрики, OpenTelemetry, обновления

Логи:
- `LocalCacheFolder\logs`, ротация; токены/enrollment-коды маскируются; никаких записей вне пакета.

OpenTelemetry (по аналогии с другими сервисами):
```text
internal/telemetry/
├── telemetry.go        // инициализация OTel SDK (resource, OTLP exporter)
├── metrics.go          // счётчики/гистограммы
├── tracing.go          // tracer + propagate traceparent
└── grpc_interceptors.go// client/server interceptors
```
- Resource: `service.name=air_phantom`, `service.version`, `deployment.environment`,
  `device.id` (не userId в открытом виде).
- Traces: `air.enroll`, `air.config.sync`, `air.model.stream`, `air.stt.realtime`,
  `air.relay.connect`, `air.screenshot`, `overlay.render` (sample rate ниже для рендера).
- Metrics: активные сессии, reconnect count, model/STT latency и ошибки, размер очереди relay,
  overlay events/drops, heartbeat.
- Экспорт: OTLP/gRPC (`OTEL_EXPORTER_OTLP_ENDPOINT`), плюс существующий Prometheus `/metrics`.
- Контекст: `traceparent` передаётся в gRPC metadata (agent и gRPC-Web viewer).
- ENV: `OTEL_SERVICE_NAME`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_INSECURE`,
  `OTEL_TRACES_SAMPLER_ARG`.

Обновления:
- Автообновление (этап 2): проверка `latest.json` (version, sha256, signature), скачивание, замена exe, перезапуск.
- Автозапуск/tray (этап 2): только MSIX StartupTask; сторонние записи в реестр не создаём. Не обязателен для MVP.

### 8.7 Кроссплатформенный задел (не реализуем сейчас)

- БД/API/manifest уже поддерживают `windows|linux|macos` и `amd64|arm64` — см. `air_device`/`air_artifact`.
- Текущий код агента Windows-specific:
  - WASAPI loopback/mic, Win32 overlay, `SetWindowDisplayAffinity`, GDI/EDIT;
  - hotkeys через `RegisterHotKey`.
- Для будущих ОС понадобятся отдельные реализации (не в MVP):
  - Linux: PipeWire/PulseAudio + X11/Wayland; overlay через layer-shell/X11; hotkeys через X11/evdev;
  - macOS: ScreenCaptureKit/CoreAudio + Accessibility permissions; overlay NSWindow; исключение из захвата
    ограничено возможностями ОС;
  - feature-флаги (`capabilities`) в `air_device`: что доступно на конкретной ОС;
  - CI-матрица и отдельные артефакты (`phantom-<os>-<arch>`).
- Web-viewer от ОС не зависит и работает одинаково.
- Сейчас меняем только контракты/схему/манифест, чтобы потом не ломать API.

### 8.8 Контекст запуска агента и ограничения ОС

Агент обязан работать **в интерактивной сессии пользователя**, а не как Windows-служба/SYSTEM:

- WASAPI loopback захватывает endpoint **текущей** пользовательской сессии; в session 0 звука нет;
- оверлей — обычное Win32-окно на рабочем столе пользователя; `RegisterHotKey` работает только в его сессии;
- DPAPI `CryptProtectData` со scope CurrentUser доступен только тому же пользователю;
- захват экрана и `SetWindowDisplayAffinity` бессмысленны вне интерактивного desktop (session 0 isolation).

Следствия:
- автозапуск — MSIX **StartupTask** на пользователя, «при входе»; после logoff агент
  останавливается — headless-режима нет и он не нужен;
- device token — DPAPI CurrentUser + entropy (app id + machine GUID), файл в
  `LocalCacheFolder\device.bin` (`%LOCALAPPDATA%\Packages\<PFN>\LocalCache\device.bin`), не roaming;
  при переносе профиля на другую машину DPAPI не расшифрует — ожидаемый re-enroll;
- один процесс на пользовательскую сессию (named mutex); identity устройства = machine-id + Windows SID;
- серверный лимит **1 онлайн-устройство на аккаунт**: enrolled может быть несколько, но при подключении
  нового сессии предыдущего закрываются (токены сохраняются);
- RDP/fast user switching: audio endpoint может исчезнуть — нужен re-init WASAPI и пауза стрима;
  оверлей показывается только в активной сессии;
- UAC: elevation не запрашиваем; захват защищённых/elevated-окон может быть чёрным — это документированное
  ограничение, а не баг;
- MSIX: package identity, StartupTask extension, обновления через App Installer; службу не ставим.

### 8.9 STT и аудио в cloud-режиме

Сейчас STT работает на агенте через `air-common` Router и ключи пользователя из БД/MasterKey.
В cloud-режиме STT всегда идёт через gateway — **без выбора режима**:

- PCM по `AirData.RealtimeStt` → orchestrator → provider;
- ключей провайдера на клиенте нет; квоты/аудит/лимиты централизованы; один протокол;
- сырое аудио проходит через нашу инфраструктуру → политика «не хранить»;
- on-device STT и ephemeral-токены не используются: это снимает вопросы по моделям, лицензиям,
  CPU/GPU, нескольким контурам обновлений и anti-abuse.

**Ключи провайдера:**
- если у пользователя есть ключ — gateway использует его (расшифровка MasterKey на сервере);
- если ключа нет — используется **платформенный ключ**, данные уходят провайдеру как есть
  (application-level шифрования нет, только TLS). Это поведение описывается в карточке приложения
  и в описании сервиса; пользователь видит, что запросы идут через платформу.

Про шифрование/«обфускацию»:
- **TLS 1.3 + gRPC metadata** обязательны; gRPC-Web для viewer — только HTTPS.
- **MasterKey/UserKey не подходят для транспорта аудио**: MasterKey разворачивается паролем пользователя
  и живёт только в orchestrator; серверу всё равно нужно расшифровать аудио, чтобы отдать провайдеру.
  Выигрыша в конфиденциальности относительно TLS нет, зато появляются проблемы с доступностью ключа,
  ротацией и задержкой. Это ключи **at-rest** (API-ключи, диалоги, конфиги), не для стрима.
- Если нужна defense-in-depth: per-session AES-GCM ключ по TLS exporter/ECDH agent↔gateway — защищает
  от случайных логов/дампов, но не от оператора. Для MVP не требуется.
- At-rest: по умолчанию **не хранить** ни аудио, ни транскрипты; только метрики.
- Провайдер неизбежно видит аудио; выбираем провайдера/регион и фиксируем DPA/retention.
- Лимиты: 1 активный STT-стрим на устройство, ограничение минут аудио, backpressure, VAD для экономии.

---

## 9. Web-viewer (единственный канал вывода на телефон/планшет)

### 9.1 Что делает web-viewer

- Отдельный маршрут в `air_front`: `/air/viewer?session=...&code=...` (PWA, можно «на главный экран»).
- Авторизация — существующие access/refresh token аккаунта; после `claim` — короткоживущий session token.
- Подключение — gRPC-Web `AirData.Watch` через Envoy; reconnect/resume по `last_sequence`.
- Отображение: дельты ответов, статус, STT, индикаторы каналов. Web-viewer — **только вывод**;
  управление (ask, mic, screenshot, loopback, scroll, nav, context) идёт с ПК (оверлей/хоткеи).
- **Захват микрофона/экрана не нужен**: всё делает агент на той ОС, где он запущен
  (Windows/Linux/macOS — по мере поддержки). Браузеру native permissions не нужны,
  и веб-клиент не «борется» с ограничениями мобильных ОС за доступ к железу.

**Где живёт интерфейс:**
- production — **в `air_front`** (PWA, `/air/viewer`), с общей дизайн-системой и авторизацией;
- локальный `internal/delivery/http/web/index.html` — прототип/fallback для dev и проверки гипотезы;
  его UI повторяет production-макет web-viewer.

**Состав интерфейса web-viewer** (реализовано в локальном web-клиенте, переносится в `air_front`):
- тёмная тема (чёрный фон), моноширинные ответы, новые ответы сверху;
- overlay живой транскрипции до 4 строк с затуханием;
- вкладки каналов `mic/lop/src/txt` с ✨ у непрочитанных;
- нижний статус: связь, ✨ нового ответа, hearing, mic + «запись», буфер кадров, `+N`;
- диалог размера шрифта, подтверждение закрытия, горячие клавиши Ctrl+Shift+±;
- wake lock (см. §9.2), reconnect/resume.

### 9.2 Wake lock и «не гасить экран»

- Основной механизм — **Screen Wake Lock API**: `navigator.wakeLock.request('screen')`.
  Требует HTTPS и user gesture (кнопка «Подключиться»); нужно перезапрашивать по `visibilitychange`,
  отпускать на `pagehide`.
- Поддержка: современные Chrome/Edge/Android — да; Safari 16.4+ (iOS/iPadOS) — есть, но поведение
  зависит от версии и режима PWA; **обязательно проверить на целевых iPhone/Android**.
- Fallback: короткое зацикленное беззвучное видео (подход NoSleep.js) — работает не везде,
  может блокироваться в Low Power Mode/энергосбережении.
- Ограничения, которые нельзя обойти из web:
  - wake lock не мешает пользователю вручную погасить экран;
  - в фоне/при погашенном экране браузер может троттлить JS и рвать соединение;
  - iOS Low Power Mode может игнорировать wake lock.
- Вывод: для сценария «телефон/планшет лежит рядом, экран включён, идёт ответ» web-viewer достаточно.
  Гарантированный keep-screen-on/работу в фоне web дать не может; это принимается как ограничение
  сценария (устройство используется как второй экран, а не как фоновый клиент).

### 9.3 Функциональность web-viewer

| Функция | Web-viewer | Комментарий |
|---|---|---|
| Ответы/транскрипт | Да | основной сценарий |
| Управление с ПК (hotkeys/overlay) | Да | команды идут от агента, web только отображает |
| Reconnect/resume | Да | по sequence; без истории |
| История ответов | Нет | только текущая сессия; ring только для доигрывания |
| Wake lock | Да* | API + fallback; проверить iOS |
| Работа при погашенном экране/в фоне | Частично | ограничение браузера; принимается |
| Вибрация | Android Chrome | Vibration API |
| Push-уведомления | Частично | Web Push; iOS 16.4+ PWA с ограничениями |
| Автообновление | Да | всегда актуальная версия |
| Офлайн | Частично | shell кэшируется, данные — нет |
| Разрешения mic/camera/screen | Не нужны | захват на ПК |

Итог: web закрывает весь функционал отображения и управления, отдельное мобильное приложение не нужно.

### 9.4 Реализация в air_front

```text
src/air/viewer/
├── AirViewerPage.tsx       // маршрут /air/viewer
├── useWatch.ts             // gRPC-Web Watch (server-streaming)
├── useWakeLock.ts          // Screen Wake Lock + fallback
├── useResume.ts            // last_sequence, reconnect/backoff
└── AirViewer.css
```
- PWA manifest/service worker — в существующем Next-приложении (`display: standalone`).
- OTel web SDK: spans `viewer.connect`, `relay.recv`, `relay.send`; `traceparent` в metadata.
- QR из backend ведёт на `/air/viewer?session=...&code=...`; после логина — claim и подключение.
- Для iOS/Android-браузеров — подсказка «Добавить на главный экран» и кнопка «Не гасить экран».

### 9.5 Relay: маршрутизация, масштабирование, resume

**Модель.** Комната = `session_id`; участники — агент (`device_id`) и viewer (`user_id`).
Агент — gRPC bidi `Relay`; viewer — gRPC-Web server-streaming `Watch` (bidi в браузере недоступен).
Relay связывает их и пересылает фреймы.

**Маршрутизация между инстансами.** Варианты:
- **sticky по `session_id`** на LB (hash/consistent): агент и viewer попадают на один инстанс.
  Просто, но рестарт/ребаланс рвёт сессию; подходит для MVP.
- **Redis Pub/Sub** `air:room:{session_id}`: инстансы подписываются на комнату, публикуют фреймы.
  Межпроцессно, но нет гарантий доставки/порядка — нужен `sequence` + ack.
- **Redis Streams** `air:room:{session_id}` (XADD/XREAD, consumer group): durable, ordered, resume по
  `last_sequence`, `MAXLEN ~ N`; лучше для reconnect, дороже по памяти.
- **Consistent hashing + mesh** между relay-нодами: самый масштабируемый, больше ops.

Рекомендация: **MVP — sticky по `session_id` + in-memory ring buffer** (например, 512–2048 событий,
TTL 2–5 мин) для resume. При выходе за один инстанс — перейти на Redis Streams, не меняя proto.

**Resume.** `sequence` монотонно растёт в рамках сессии; viewer хранит `last_sequence`.
На reconnect relay отдаёт пропущенное из ring (короткий буфер только для доигрывания);
если разрыв больше буфера — `resync`: `status` + **текущий** ответ, без истории.
История ответов не хранится. `answer_done`/`status` не теряем, `answer_delta` можно коалесцировать.

**Presence.** Redis `air:session:{id}:presence` с TTL (heartbeat 10–15 с); `viewer_connected`
вычисляется из presence. Device offline/revoke закрывает комнату.

**Backpressure.** Ограниченная очередь на сессию; при переполнении — коалесцировать дельты,
не терять `answer_done`/`status`; при отставании viewer — `resync`. gRPC flow control + лимит
размера фрейма; таймауты стрима и keepalive.

**Лимиты и жизненный цикл.** 1 **онлайн**-устройство на пользователя (enrolled — несколько);
одновременно смотреть можно **только с одного телефона/планшета** — 1 активная viewer-сессия
(новая закрывает старую); TTL сессии 10–15 мин idle; revoke/expire закрывает стримы;
авторизация комнаты — только по session token (agent — по device token), `session_id` сам по себе
не доверяем.

---

## 10. air-common / air-logger / инфраструктура

### air-common
Протокол агент↔gateway **общий для Go-агента, orchestrator и web-viewer** — выносим в `air-common`:
```text
air-common/proto/air/v1/air.proto     // ModelStream, RealtimeStt, Relay, общие сообщения
air-common/gen/go/air/v1/...          // Go-генерация (air_phantom, orchestrator)
air-common/gen/ts/air/v1/...          // gRPC-Web TS (ts-protoc-gen) для air_front
```
- Версионирование пакета `air.v1`; breaking changes → `air.v2`.
- Единые enum типов событий/команд (совместимы с текущими `domain.Event`).
- Генерация в CI (buf/protoc), артефакты версионируются вместе с сервисами.
- Общие константы ошибок/кодов (auth, revoked, session_expired).
- Web использует gRPC-Web через Envoy; отдельного WSS-моста нет.
- **Нужен новый релиз `air-common`** (следующий `v2.x`): добавить `proto/air/v1/air.proto`,
  сгенерировать Go и TypeScript, поднять версию и обновить `go.mod` в `air_phantom` и `air_orchestrator`;
  `air_front` подключает сгенерированный TS-клиент. Без этого релиза этап 0 не начинается.

### air_front (web-viewer)
- OTel web SDK + OTLP/HTTP exporter (см. §9), resource `service.name=air_phantom_web`.
- Токены/содержимое ответов не писать в атрибуты спанов.
- PWA/service worker, wake lock; никаких native permissions.

### air-logger
- Убедиться, что токены/enrollment-коды не логируются (маскирование).
- Единый формат `trace_id`/`span_id` в логах (как в остальных сервисах).

### Envoy/nginx
- REST: `/v1/air/*`; gRPC: HTTP/2-маршруты для `air.v1.AirData`, `grpc-timeout`, keepalive.
- **gRPC-Web filter** для `/air.v1.AirData/*` (viewer); длинные таймауты для стрима, без буферизации.
- Лимиты тела для скриншотов/аудио, rate limiting по device token.
- TLS-сертификаты для `api.` и `app.`; HSTS.

### Хранилище / CI
- S3/MinIO bucket для `air_phantom` артефактов.
- CI workflow: сборка Windows exe → MSIX → подпись → `latest.json` (sha256 + signature) → публикация.
- Code signing (EV) для MSIX, иначе SmartScreen.
- Версионирование протокола `agent↔gateway`.

### Мониторинг
- Метрики: enroll success/fail, active devices, relay sessions, model gateway latency/errors.
- Алерты на рост 401/403, отказы relay, ошибки подписи.

---

## 11. Безопасность и приватность

- Enrollment-код: одноразовый, TTL 10–15 мин, hash в БД, лимит попыток.
- Device token: случайный 32+ байта, hash в БД, передача только по TLS, хранение на клиенте через DPAPI.
- Отзыв: `status=revoked`, закрытие relay, инвалидирование config.
- Привязка к `hardware_id` (хеш) и лимит устройств.
- Web-viewer: существующие access/refresh token, проверка владельца `device_id`/`session_id`.
- Relay: строгая изоляция сессий (нельзя подключиться к чужому device), лимиты сообщений.
- Model gateway: квоты по пользователю/устройству, защита от злоупотреблений.
- Приватность: аудио/экран не хранить на сервере дольше необходимого; для relay — не логировать содержимое.
- Overlay: WDA не защищает от камеры/HDMI — зафиксировать в документации.

---

## 12. Дистрибуция, CI/CD и обновления

### 12.1 MVP
- **GitHub Releases — основной канал раздачи** (публичный, без авторизации):
  `air_phantom-windows-amd64.exe`, `.zip` (exe + шаблон yaml), `.msix`, `*.sha256`, `latest.json`.
- Portable `air_phantom.exe` — публичный артефакт для быстрого запуска; MSIX — рекомендуемый
  per-user вариант. Пока нет сертификата, exe/MSIX не подписаны (SmartScreen предупредит).
- Страница в `air_front`: кнопка «Скачать» → `GET /v1/air/download`, который по умолчанию отдаёт
  **MSIX** последнего GitHub Release; exe/zip доступны прямыми ссылками. В dev отдаётся локальная
  сборка `air_phantom-windows-amd64-dev.exe` через `AIR_ARTIFACT_URL`.
- Без секретов в скачиваемом yaml; шаблон копируется в `LocalCacheFolder` при первом запуске
  (внутри MSIX-контейнера писать нельзя).
- Пример: `https://github.com/ikermy/air_phantom/releases/latest/download/air_phantom-windows-amd64.msix`
- **Важно:** если репозиторий private, GitHub Releases доступны только участникам. Для публичной
  раздачи нужен один из вариантов:
  (a) отдельный **public releases-only** репозиторий и PAT (`RELEASE_TOKEN`) для публикации;
  (b) S3/MinIO + публичный `/v1/air/download` (без GitHub-доступа);
  (c) сделать сам репозиторий public (только после аудита истории на секреты).
  История и текущее дерево `air_phantom` уже проверены (приватных ключей/PAT/токенов не найдено);
  видимость будет переключена владельцем перед полноценным релизом.
- Web-viewer не требует скачивания: открывается по QR/ссылке из `air_front` (PWA).

#### Подпись MSIX (убрать «publisher certificate could not be verified»)
1. Нужен **code-signing сертификат**, Subject которого совпадает с Publisher манифеста.
   Для всех пользователей — сертификат публичного УЦ (OV/EV); self-signed подходит только
   для тестов, и его root нужно установить на каждой машине.
2. GitHub → Settings → Secrets and variables → Actions:
   - secret `WIN_CERT_PFX_BASE64` — PFX в base64 (одна строка);
   - secret `WIN_CERT_PASSWORD` — пароль PFX;
   - variable `WIN_CERT_PUBLISHER` — можно не задавать: `scripts/build-msix.ps1`
     берёт Subject из PFX и подставляет его в `AppxManifest.xml`.
3. Пересобрать тег: workflow подпишет exe и MSIX (`signtool /fd SHA256 /tr ...`).
4. Проверка: `signtool verify /pa /v air_phantom-windows-amd64.msix`.
5. Self-signed для локального теста:
   `pwsh -File scripts/new-selfsigned-cert.ps1`, затем от администратора импортировать
   `.cer` в `LocalMachine\Root` и `LocalMachine\TrustedPeople`.
6. Подпись exe не отменяет SmartScreen-репутацию: OV-сертификату нужно время, EV —
   предпочтительнее. Для MSIX достаточно доверенной цепочки сертификата.

### 12.2 Production
- **MSIX** (per-user) + Authenticode-подпись; StartupTask для автозапуска.
- Автообновление через App Installer/`.appinstaller`; `latest.json` — для backend-проверки версии.
- Опционально winget.
- Tray, «запускать свёрнутым».
- CDN перед storage для скачивания, стабильные короткие URL через `air_orchestrator`.

### 12.3 CI/CD на GitHub Actions

Релиз по тегу `phantom-vX.Y.Z`: Windows-агент + web-viewer (в составе `air_front`).

**Windows MSIX (`air_phantom/.github/workflows/phantom-windows.yml`)**
```yaml
name: phantom-windows
on:
  push:
    tags: ["phantom-v*"]
jobs:
  build:
    runs-on: windows-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with: { go-version: "1.26.x" }
      - run: go test ./...
      - run: |
          go build -trimpath -ldflags "-s -w -H windowsgui -X main.version=${{ github.ref_name }}" -o dist/pkg/air_phantom.exe ./cmd
      - name: Stage MSIX
        run: |
          Copy-Item packaging/AppxManifest.xml dist/pkg/
          Copy-Item packaging/Assets dist/pkg/Assets -Recurse
          Copy-Item config/phantom.example.yaml dist/pkg/phantom.example.yaml
      - name: Pack MSIX
        run: makeappx pack /d dist/pkg /p dist/air_phantom-windows-amd64.msix
      - name: Sign MSIX
        run: signtool sign /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 /f cert.pfx /p "${{ secrets.WIN_CERT_PASSWORD }}" dist/air_phantom-windows-amd64.msix
      - name: Checksum
        run: |
          (Get-FileHash dist/air_phantom-windows-amd64.msix -Algorithm SHA256).Hash > dist/sha256.txt
      - uses: softprops/action-gh-release@v2
        with:
          files: |
            dist/air_phantom-windows-amd64.msix
            dist/sha256.txt
```
Секреты: `WIN_CERT_PFX_BASE64`, `WIN_CERT_PASSWORD` (декодировать pfx перед подписью),
`S3_*` (если публикуем в storage). MSIX требует совпадения publisher identity в `AppxManifest.xml`
и сертификата; при ротации сертификата publisher (subject) должен оставаться тем же.

Для будущих ОС: тот же workflow расширяется `strategy.matrix` (`os: linux, macos`, `arch: amd64, arm64`)
и build tags; схема `latest.json`/БД уже готова, отдельные job’ы добавляются позже.

**Release-манифест (`latest.json`)**
Отдельный job после сборки Windows. Схема сразу под все ОС:
```json
{
  "version": "1.2.3",
  "released_at": "2026-01-01T00:00:00Z",
  "protocol_version": 1,
  "platforms": {
    "windows-amd64": {
      "url": "https://kermy.org/air_phantom/1.2.3/air_phantom-windows-amd64.msix",
      "sha256": "...",
      "signature": "...",
      "min_supported_version": "1.0.0"
    },
    "linux-amd64": null,
    "linux-arm64": null,
    "macos-amd64": null,
    "macos-arm64": null
  }
}
```
Манифест подписывается (или хранится в защищённом bucket) и читается backend-endpoint’ом `/v1/air/download`.
Для будущих ОС достаточно заполнить `platforms["linux-*"]`/`platforms["macos-*"]` и артефакты,
без изменения API.

### 12.4 Ссылки для пользователей

- `air_front` не хардкодит версии: кнопка «Скачать» вызывает `GET /v1/air/download?platform=windows`.
- Backend возвращает стабильный URL из CDN/storage + `sha256`/`signature` + `version`
  (для MVP допустим GitHub Release URL).
- Windows — кнопка скачивания; web-viewer — QR/ссылка на `/air/viewer` (ничего скачивать не нужно).
- Не отдавать прямые ссылки на приватные секреты/бакеты; только публичные/CDN или presigned URL с TTL.

### 12.5 Версионирование и обновления

- `version` агента и `protocol_version` — обязательные атрибуты enroll/heartbeat.
- `min_supported_version` в манифесте: при breaking change старые агенты получают «требуется обновление».
- Windows: проверка подписи Authenticode + sha256 перед заменой; MSIX-обновление через App Installer;
  анти-rollback по `min_supported_version`.
- Web-viewer обновляется вместе с `air_front` (версия протокола проверяется при connect).
- GitHub Actions дополнительно публикуют checksums, SBOM и release notes.
- Rollback: откат тега/манифеста на предыдущую версию без изменения кода.

### 12.6 TLS, CA и доверие к агенту

**Транспорт (api/gRPC/gRPC-Web):**
- Только публичный CA (Let's Encrypt/коммерческий) и TLS ≥1.2 (лучше 1.3); self-signed в prod запрещён.
- Агент использует системный root store Windows; **без отключения проверки сертификата**.
- Certificate pinning — опционально: SPKI pin с backup-пином и коротким TTL; иначе ротация сертификатов
  ломает клиентов. Для MVP — стандартный PKI без pinning.
- Endpoint (`api_url`, `grpc_endpoint`) приходит из enroll/config; агент проверяет, что host входит
  в allowlist домена (защита от подмены конфига/SSRF), и не принимает `http://`/`grpc://` в prod.
- gRPC-Web viewer — только HTTPS; Envoy терминирует TLS и проксирует HTTP/2 к orchestrator.

**Доверие к агентскому бинарнику и обновлениям:**
- MSIX подписан Authenticode (EV/OV) + timestamp; publisher identity в манифесте совпадает с сертификатом.
- Первый запуск: MSIX уже проверен установщиком; агент дополнительно проверяет свою подпись (WinVerifyTrust).
- `latest.json` подписывается **отдельным Ed25519-ключом**; публичный ключ вшит в агент (pin).
  Так компрометация CDN не позволяет подсунуть обновление.
- Порядок обновления: скачать MSIX → проверить sha256 из подписанного манифеста → проверить Authenticode
  и publisher (совпадает с текущим) → версия > текущей и ≥ `min_supported_version` → установка через
  App Installer/`Add-AppxPackage` → откат при ошибке (оставить предыдущую версию).
- Enrollment-код: одноразовый, TTL 10–15 мин, rate-limit, hash в БД, привязка к пользователю;
  device token — 256-bit random, SHA-256 в БД, DPAPI на клиенте.
- Устойчивость к подмене времени: проверки `exp`/TTL с допуском на skew; время берём с сервера.

### 12.7 Удаление без следов

Требование: после удаления приложения в системе не остаётся данных air_phantom.

- **Всё изменяемое** хранится только в MSIX `LocalCacheFolder`
  (`%LOCALAPPDATA%\Packages\<PFN>\LocalCache\`): токен, конфиг, state оверлея, логи.
  Никаких записей в реестр, `%APPDATA%`, `ProgramData`, `%TEMP%`, планировщик.
- Автозапуск — только декларативный MSIX **StartupTask** из манифеста; удаляется вместе с пакетом.
- Шаблон `phantom.yaml` копируется в `LocalCacheFolder` при первом запуске (внутри пакета писать нельзя).
- Встроенная команда «Удалить данные и выйти» (`air_phantom.exe --cleanup`):
  1) закрыть gRPC-стримы; 2) best-effort `revoke` устройства на сервере;
  3) удалить токен/конфиг/state/логи; 4) снять StartupTask; 5) предложить удалить пакет.
- Обычное удаление MSIX удаляет `LocalCacheFolder` вместе с пакетом; отдельного «uninstall script»
  в MSIX нет, поэтому полагаемся только на package-managed пути.
- Тест приёмки: после uninstall не остаётся ни файлов, ни записей автозапуска, ни процессов.
- Серверная запись устройства — не «след в системе»; её можно отозвать из `air_front`.
  Опционально: авто-revoke после N дней offline (политика).

---

## 13. Этапы внедрения

### Этап 0. Спайк (1–2 недели)
- **Релиз `air-common`**: `air.proto` + генерация Go/TypeScript, bump версии, обновление `go.mod`.
- Прототип enroll + device token + gRPC `ModelStream` на тестовом стенде.
- Проверить, что `air_phantom` в cloud-режиме работает без БД.
- Проверить WDA оверлея и gRPC/gRPC-Web end-to-end на разных NAT (без WSS-моста).

### Этап 1. MVP оверлея (2–3 недели)
- air_orchestrator: миграции, REST enroll/device/config/revoke/download/state, gRPC gateway, OTel.
- air_phantom: enrollment, DPAPI, cloud model client (gRPC), режим overlay, отключение БД, OTel.
- air_front: карточка сервиса, конструктор yaml (schema/validate/export), скачивание, код привязки,
  статус, выбор режима, мастер readiness (скачал → запустил → онлайн → режим).
- CI: GitHub Actions сборка/подпись MSIX, `latest.json`, ссылки для скачивания.

### Этап 2. Web-viewer через интернет (2–3 недели)
- gRPC relay агента + gRPC-Web Watch для viewer через Envoy, сессии/QR/pairing, claim, комнаты/presence.
- `air_front`: маршрут `/air/viewer`, PWA, wake lock, reconnect, OTel web.
- QR/ссылка на web-сессию, статус viewer, отзыв/переподключение, лимиты.

### Этап 3. Прод (2–4 недели)
- Подписанный MSIX + автообновление через App Installer/манифест.
- Мониторинг/алерты/аудит, квоты/биллинг, OTel-дашборды.
- Нагрузочное тестирование relay/model gateway.
- CDN/storage, стабильные download-URL, документация и поддержка (OBS/Zoom, firewall, SmartScreen).

---

## 14. Тестирование

### Unit
- enrollment: TTL, одноразовость, hash, лимит попыток, 1 онлайн-устройство (enrolled — несколько);
- device token: проверка/отзыв;
- merge конфигов (yaml vs server), приоритеты;
- DPAPI store (Windows);
- proto encode/decode, версия, обратная совместимость;
- config schema/validate/export: отсутствие секретов в yaml, стабильный checksum.

### Integration
- enroll → config → heartbeat → revoke;
- второе устройство онлайн вытесняет сессии первого, токен прежнего сохраняется;
- agent ↔ gRPC gateway (`ModelStream`, `RealtimeStt`): streaming, ошибки, таймауты, keepalive;
- STT всегда через gateway; локального/ephemeral STT нет, аудио не хранится;
- relay: gRPC bidi + gRPC-Web через Envoy, reconnect/resume, backpressure, чужой session;
- air_front ↔ orchestrator (auth/refresh), download/state, config builder;
- readiness: агрегация heartbeat → `/v1/air/state`; переходы `enrolled → online → offline`,
  `viewer_waiting → viewer_connected`, протухание heartbeat;
- OTel: traceparent доходит agent → gateway → provider; метрики экспортируются.

### E2E
- Windows overlay: OBS Display/Window Capture, Zoom Share, Alt+Tab, DPI, multi-monitor;
- Web-viewer через интернет: разные NAT, слабая сеть, reconnect/resume, wake lock на iOS/Android, PWA;
- wake lock: экран не гаснет на Android Chrome / iOS Safari (целевые версии), fallback при отказе;
- сценарии готовности:
  - пользователь скачал, но не запустил → «ожидает запуска»;
  - агент запущен, но сервер недоступен (firewall/proxy) → ошибка + подсказка;
  - enrolled, но offline → «устройство offline»;
  - режим web выбран, viewer не подключён → «ожидает viewer»;
  - модель/STT недоступны → `gateway_ok=false`;
  - нет прав mic/loopback/screen → `capabilities_ok=false`;
  - «Отправить тестовый запрос» → `e2e_ok`;
- оба режима одновременно;
- в cloud-режиме web-viewer не получает превью скриншотов — только счётчик буфера и `+N`;
- MSIX: установка per-user, StartupTask, обновление через App Installer, откат;
- удаление MSIX не оставляет файлов/автозапуска/процессов (см. §12.7);
- история ответов не хранится; после resync — только status + текущий ответ;
- второе устройство онлайн вытесняет первое (закрывает сессии), токены сохраняются;
- отозванное устройство/истёкший код;
- отсутствие интернета: понятные ошибки/поведение.

### Безопасность
- перебор enrollment-кодов, replay;
- доступ к чужому device/session;
- утечка токенов в логи/трейсы (не писать текст/аудио в атрибуты);
- подмена обновления (Authenticode signature + sha256);
- проверка подписи `latest.json` и откат на предыдущую версию.

---

## 15. Риски и открытые вопросы

| Риск / вопрос | Решение / статус |
|---|---|
| Раздача секретов в yaml | Не раздавать; enrollment + gateway. |
| air_phantom сейчас требует БД | Ввести cloud-режим, убрать зависимость от БД на клиенте. |
| Relay через интернет | Агент: gRPC bidi; viewer: gRPC-Web `Watch` (server-streaming). Далее WebRTC/TURN при необходимости. |
| gRPC-Web через прокси | Envoy gRPC-Web filter; проверить буферизацию/таймауты/HTTP/2 на стенде. |
| Расхождение yaml фронт ↔ агент | Схема и валидация на бэкенде; `config_version` в yaml. |
| Секреты подписи в CI | GitHub Secrets / vault; не логировать; отдельные окружения. |
| Много инстансов orchestrator | MVP: sticky по `session_id` + ring buffer; далее Redis Streams (см. §9.5). |
| SmartScreen/антивирус | MSIX + Authenticode, репутация. |
| Приватность аудио/экрана | STT только через gateway; без хранения аудио/транскриптов (см. §8.9); раскрытие — в описании приложения. |
| Ключ провайдера отсутствует | Используется платформенный ключ; данные уходят провайдеру как есть (только TLS). |
| Один пользователь — одно онлайн-устройство | enrolled — несколько; новое онлайн закрывает сессии старого, токены сохраняются. |
| Квоты/биллинг | Определить лимиты устройств/запросов до прода. |
| Wake lock / фон в web | Screen Wake Lock + fallback; в фоне браузер может троттлить — принимается как ограничение. |
| iOS Safari wake lock | Проверить на целевых версиях; заложить fallback; гарантий из web нет. |
| «Скачал» ≠ «запустил» | Backend видит только выдачу ссылки; статус установки/запуска — по первому heartbeat. |
| Поддержка ОС | Windows-only агент (WASAPI/WDA); web-viewer — любой современный браузер. |
| Обновления и совместимость | Версия протокола + подписанный manifest + forced update при breaking change. |

---

## 16. Приложения

### 16.1 Пример `phantom.yaml` (не секретный)
```yaml
service:
  mode: "cloud"
  api_url: "https://kermy.org"
  grpc_endpoint: "kermy.org:50443"
  protocol_version: 1
  output: "both"

overlay:
  x: -1
  y: -1
  width: 720
  height: 420
  min_width: 320
  min_height: 160
  font_size: 18
  opacity: 235
  always_on_top: true
  click_through: true
  exclude_from_capture: true
  show_stt: true
  state_path: "config/overlay.state.json"
  persist: true

hotkeys:
  toggle_mic: "ctrl+m"
  # ...

contexts:
  - name: "Общий"
    prompt: "..."
```

### 16.2 Пример enroll-запроса/ответа
См. раздел 6.2.

### 16.3 Чек-лист приёмки
- [ ] В `air_front` сервис `phantom` добавляется/удаляется (отображается как air_phantom).
- [ ] Скачивается подписанный MSIX, секретов в файле нет, установка per-user без admin.
- [ ] Enrollment-код одноразовый, истекает, отзывается.
- [ ] Устройство видно в статусе (online/offline), можно отозвать; второе устройство онлайн вытесняет первое.
- [ ] Режим `overlay` работает без БД и без web-viewer.
- [ ] Режим `web` работает через интернет (gRPC-Web) в браузере телефона; wake lock проверен на iOS/Android.
- [ ] Режим `both` работает одновременно.
- [ ] Модель/STT идут через gateway с device auth и квотами; аудио не хранится.
- [ ] Локального/ephemeral STT нет; аудио идёт только через gateway и не хранится.
- [ ] Превью скриншотов в cloud не передаётся — только счётчик и `+N`.
- [ ] Оверлей не виден в OBS/Zoom, но виден на мониторе.
- [ ] Control-plane REST и data-plane gRPC/gRPC-Web работают end-to-end.
- [ ] Общий proto `air.v1` лежит в `air-common`, генерация Go/TypeScript используется агентом и web.
- [ ] Конструктор на фронте экспортирует `phantom.yaml` без секретов; схема/валидация на бэкенде.
- [ ] Мастер подключения показывает readiness: скачал → запустил → онлайн → режим → viewer → e2e.
- [ ] OTel-трейсы и метрики есть у агента, web-viewer и gateway; `traceparent` сквозной.
- [ ] GitHub Actions собирают/подписывают Windows MSIX и публикуют ссылки.
- [ ] Обновление агента проверяет подпись/хеш.
- [ ] Удаление MSIX не оставляет файлов, автозапуска и процессов.
- [ ] История ответов не хранится; после resync — только status + текущий ответ.
- [ ] Токены не попадают в логи/трейсы; есть аудит enroll/revoke.
