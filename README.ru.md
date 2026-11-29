# air_phantom
![air_phantom](logo.png)

![Go version](https://img.shields.io/badge/Go-1.26.0-00ADD8?logo=go)
![Platform](https://img.shields.io/badge/platform-Windows%2010%2B-0078D6?logo=windows)
[![Telegram](https://img.shields.io/badge/Telegram-Join%20Chat-blue?logo=telegram)](https://t.me/marusia_dev)

[English version](README.md)

`air_phantom` — Windows-агент и AI-помощник реального времени для платформы AiR. Он слушает микрофон и звук звонка (WASAPI loopback), при необходимости читает экран и выводит короткие ответы ИИ в нативное окно поверх рабочего стола и/или в web-viewer на телефоне/планшете.

## Зачем air_phantom

`air_phantom` закрывает основной сценарий платных сервисов-помощников реального времени — Final Round AI, LockedIn AI, Interview Pilot, Sensei AI, Interviews Chat, Verve AI, ParakeetAI, Interview Sidekick, Beyz AI, ShadeCoder — но захват, промпты и оверлей остаются на вашем ПК.

| | air_phantom |
|---|---|
| Ответы в реальном времени | микрофон + system loopback + скриншоты |
| Совместимость | любое приложение: Zoom, Teams, Google Meet, браузер, IDE — без бота в звонке и расширений |
| Второй экран | web-viewer на телефоне/планшете по QR, без мобильного приложения |
| Оверлей | нативный, клики насквозь, исключён из захвата OBS/Zoom |
| Модели | любая модель, настроенная в `air_orchestrator` (OpenAI, Mistral, Google, DeepSeek) |
| Приватность | захват и оверлей остаются на ПК; токен устройства в Windows DPAPI |
| Стоимость | ваш аккаунт AiR и ключи моделей — без почасовой подписки на помощника |

Это помощник для живого разговора, а не платформа обучения или подготовки: Yoodli, Pramp, Huru, Interviewing.io и Exponent ориентированы на тренировку заранее, а `air_phantom` помогает в моменте.

## Возможности

- нативный оверлей Windows: всегда сверху, перетаскивается, клики насквозь, регулировка прозрачности и шрифта, позиция сохраняется;
- оверлей исключён из захвата OBS/Zoom/Meet (`SetWindowDisplayAffinity`);
- web-viewer на телефоне/планшете как PWA в `air_front` по QR/коду привязки, без мобильного приложения, автоматически переподключается;
- захват микрофона и WASAPI loopback с VAD-сегментацией и распознаванием речи;
- скриншоты активного окна или монитора, отправляются модели с vision-промптом;
- несколько LLM через шлюз `air_orchestrator`;
- полностью настраиваемые хоткеи: микрофон, loopback, скриншот, прокрутка, навигация, вкладки, сброс контекста;
- быстрые контексты и отдельные промпты для микрофона, loopback, скриншотов и текстовых запросов;
- режимы вывода: `overlay`, `web`, `both`;
- облачная привязка по одноразовому коду и токен устройства в Windows DPAPI;
- удалённые настройки из `air_front` (режим, хоткеи, язык, отладка) с автоматическим перезапуском;
- удалённый перезапуск/остановка агента из `air_front`;
- подписанные portable EXE, ZIP и MSIX (со StartupTask), публикуются через CI.

## Архитектура

```text
air_phantom (Windows PC)
├── захват
│   ├── микрофон
│   ├── WASAPI loopback (голос другой стороны)
│   └── скриншоты (активное окно/монитор)
├── ядро
│   ├── VAD + распознавание речи
│   ├── промпты, контексты, хоткеи
│   └── модель через шлюз air_orchestrator
└── каналы вывода
    ├── оверлей (нативное окно Win32)
    ├── облачный relay → air_front /air/viewer (PWA на телефоне/планшете)
    └── консоль/метрики
```

Управляющий канал — REST (`/v1/air/*`), канал данных — gRPC (`air.v1.AirData`). Viewer на телефоне использует gRPC-Web через Envoy, поэтому отдельное мобильное приложение не нужно.

## Требования

- Windows 10 версии 1809 или новее, x64;
- микрофон; loopback-устройство (устройство связи по умолчанию) для звука другой стороны;
- аккаунт AiR с включённым сервисом Phantom в `air_front`;
- сетевой доступ к `https://kermy.org` и `kermy.org:50443`;
- для сборки: Go 1.26+, PowerShell 7+; Windows 10 SDK для MSIX.

## Установка

1. Скачайте агент из `air_front` (карточка Phantom → **Скачать для Windows**) или из [GitHub Releases](https://github.com/ikermy/air_phantom/releases).
2. Установите MSIX и доверьтесь самоподписанному сертификату `CN=kermy`, если Windows спросит, либо распакуйте ZIP и запустите `air_phantom.exe`.
3. Откройте Phantom в `air_front`, скопируйте код привязки, запустите `air_phantom` и введите код в консоли.
4. Выберите режим вывода (`overlay`, `web` или `both`) в настройках Phantom. Изменения применяются в течение одного heartbeat; агент перезапускается автоматически.
5. MSIX-пакет не запускает приложение после установки. StartupTask запустит его при следующем входе в Windows.

Portable EXE с кодом привязки:

```powershell
.\air_phantom.exe --enroll ABC123
```

## Конфигурация

Агент читает `config/phantom.yaml` (см. `config/phantom.example.yaml`); секреты берутся из `.env` или переменных окружения и не должны попадать в репозиторий.

| Параметр | Назначение |
|---|---|
| `mode` | `cloud` (по умолчанию) или `local` для разработки |
| `api_url`, `grpc_endpoint` | адреса `air_orchestrator` |
| `output` | `overlay`, `web` или `both` |
| `overlay.enabled` | нативное окно ответов |
| `overlay.click_through` | мышь проходит сквозь оверлей |
| `overlay.exclude_from_capture` | скрыть оверлей при демонстрации экрана/записи |
| `audio.mic_device`, `audio.loopback_device` | устройства захвата |
| `image.capture_mode`, `image.max_buffer` | скриншоты окна/монитора и размер буфера |
| `hotkeys.*` | любые комбинации без конфликтов с IDE и звонками |
| `contexts` | быстрые пресеты системного промпта |

В cloud-режиме агенту не нужна база данных: модель и распознавание речи приходят через шлюз, а токен устройства хранится в Windows DPAPI. Локальный режим (`DB_HOST`, `.env`) — только для разработки. Для LAN-разработки `phone.enabled` поднимает локальный HTTPS/WS-viewer на `:8090`; в production используется `air_front`.

## Горячие клавиши

| Действие | По умолчанию |
|---|---|
| Микрофон (удержание) | `ctrl+m` |
| Входящий звук (loopback) | `ctrl+alt+a` |
| Скриншот в буфер | `ctrl+alt+s` |
| Отправить скриншоты | `ctrl+alt+enter` |
| Очистить буфер скриншотов | `ctrl+alt+c` |
| Прокрутить вверх / вниз | `ctrl+alt+up` / `ctrl+alt+down` |
| Предыдущий / следующий ответ | `ctrl+alt+left` / `ctrl+alt+right` |
| Предыдущая / следующая вкладка канала | `ctrl+shift+,` / `ctrl+shift+.` |
| Сбросить контекст | `ctrl+alt+r` |
| Отправить выделенное | `ctrl+alt+q` |

Все комбинации настраиваются в `phantom.yaml` и из `air_front`.

## CLI

| Флаг | Назначение |
|---|---|
| `--enroll <код>` | привязать устройство по коду |
| `--mode overlay\|web\|both` | переопределить режим вывода |
| `--api`, `--grpc` | переопределить облачные адреса |
| `--config`, `--env` | альтернативные пути к конфигу и секретам |
| `--test` | только вывод в консоль, без оверлея и viewer |
| `--diag` | проверить модель/API-ключ без запуска захвата |
| `--cleanup` | отозвать устройство и удалить локальные данные |
| `--version` | показать версию и выйти |

## Сборка

```powershell
# GUI-сборка Windows
pwsh -File scripts/build.ps1

# Консольная сборка для отладки
pwsh -File scripts/build.ps1 -Console

# Dev-сборка с другими адресами
pwsh -File scripts/build-dev.ps1 -Version 0.1.11-dev

# MSIX-пакет
pwsh -File scripts/build-msix.ps1 -Version 0.1.11
```

Пуш тега `phantom-v*` запускает GitHub Actions: тесты, подписанные EXE/MSIX, контрольные суммы и `latest.json` прикрепляются к релизу.

## Разработка

```powershell
gofmt -w ./cmd ./internal
go test ./...
```

Для локальной разработки без облачного шлюза установите `mode: "local"` и задайте `DB_HOST`, `DB_NAME`, `DB_USER`, `DB_PASSWORD` в `.env`. Хоткеи, скриншоты и консоль работают, даже если база данных или модель недоступны.

## Связанные проекты

- [air_orchestrator](https://github.com/ikermy/air_orchestrator) — привязка, сессии, relay и шлюз моделей/STT;
- [air-common](https://github.com/ikermy/air-common) — общие модели, realtime-провайдеры и инфраструктура;
- [air-logger](https://github.com/ikermy/air-logger) — логирование;
- [air_front](https://github.com/ikermy/air_front) — интерфейс платформы и web-viewer для телефона/планшета.

## Контакты

[![Telegram](https://img.shields.io/badge/Telegram-Contact-blue?logo=telegram)](https://t.me/ikermy)
