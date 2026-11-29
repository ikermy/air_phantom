# air_phantom
![air_phantom](logo.png)


![Go version](https://img.shields.io/badge/Go-1.26.0-00ADD8?logo=go)
![Platform](https://img.shields.io/badge/platform-Windows%2010%2B-0078D6?logo=windows)
[![Telegram](https://img.shields.io/badge/Telegram-Join%20Chat-blue?logo=telegram)](https://t.me/marusia_dev)

[Русская версия](README.ru.md)

`air_phantom` is a Windows desktop agent and a real-time AI helper for the AiR platform. It listens to your microphone and the call audio (WASAPI loopback), can read the screen, and sends short AI answers to a native desktop overlay and/or a phone/tablet web viewer.

## Why air_phantom

`air_phantom` covers the core scenario of paid live-assistant services — Final Round AI, LockedIn AI, Interview Pilot, Sensei AI, Interviews Chat, Verve AI, ParakeetAI, Interview Sidekick, Beyz AI, ShadeCoder — but keeps capture, prompts and the overlay on your own PC.

| | air_phantom |
|---|---|
| Live answers | microphone + system loopback + screenshots |
| App compatibility | any app: Zoom, Teams, Google Meet, browser, IDE — no meeting bot or extension |
| Second screen | phone/tablet web viewer via QR, no mobile app |
| Overlay | native, click-through, excluded from OBS/Zoom capture |
| Models | any model configured in `air_orchestrator` (OpenAI, Mistral, Google, DeepSeek) |
| Privacy | capture and overlay stay on the PC; device token in Windows DPAPI |
| Cost | your AiR account and model keys — no per-hour copilot subscription |

It is a helper for a live conversation, not a training or preparation platform: Yoodli, Pramp, Huru, Interviewing.io and Exponent focus on practice beforehand, while `air_phantom` helps in the moment.

## Features

- native Windows overlay: always on top, draggable, click-through, adjustable opacity and font, position persisted;
- overlay excluded from OBS/Zoom/Meet capture (`SetWindowDisplayAffinity`);
- phone/tablet web viewer as a PWA in `air_front` via QR/pairing code, no mobile app, reconnects automatically;
- microphone and WASAPI loopback capture with VAD segmentation and speech recognition;
- screenshots of the active window or monitor, sent to the model with a vision prompt;
- multiple LLMs through the `air_orchestrator` gateway;
- fully configurable hotkeys for mic, loopback, screenshot, scroll, navigation, tabs and context reset;
- quick contexts and separate prompts for microphone, loopback, screenshots and text requests;
- output modes: `overlay`, `web`, `both`;
- cloud enrollment with a one-time pairing code and a per-device token stored in Windows DPAPI;
- remote settings from `air_front` (mode, hotkeys, language, debug) applied with an automatic restart;
- remote restart/stop of the running agent from `air_front`;
- signed portable EXE, ZIP and MSIX (with StartupTask), published by CI.

## Architecture

```text
air_phantom (Windows PC)
├── capture
│   ├── microphone
│   ├── WASAPI loopback (the other party's voice)
│   └── screenshots (active window/monitor)
├── core
│   ├── VAD + speech recognition
│   ├── prompts, contexts, hotkeys
│   └── model via air_orchestrator gateway
└── output sinks
    ├── overlay (native Win32 window)
    ├── cloud relay → air_front /air/viewer (phone/tablet PWA)
    └── console/metrics
```

The control plane is REST (`/v1/air/*`), the data plane is gRPC (`air.v1.AirData`). The phone viewer uses gRPC-Web through Envoy, so a separate mobile application is not required.

## Requirements

- Windows 10 version 1809 or newer, x64;
- a microphone; a loopback (default communications) device for the other party's audio;
- an AiR account with the Phantom service enabled in `air_front`;
- network access to `https://kermy.org` and `kermy.org:50443`;
- for building: Go 1.26+, PowerShell 7+; Windows 10 SDK for MSIX.

## Installation

1. Download the agent from `air_front` (Phantom card → **Download for Windows**) or from [GitHub Releases](https://github.com/ikermy/air_phantom/releases).
2. Install the MSIX and trust the self-signed certificate `CN=kermy` if Windows asks, or unpack the ZIP and run `air_phantom.exe`.
3. Open Phantom in `air_front`, copy the pairing code, start `air_phantom` and enter the code when prompted.
4. Choose the output mode (`overlay`, `web` or `both`) in the Phantom settings. Changes are applied within one heartbeat; the agent restarts automatically.
5. The MSIX package does not launch the app after installation. The StartupTask starts it at the next Windows sign-in.

Portable EXE with an enrollment code:

```powershell
.\air_phantom.exe --enroll ABC123
```

## Configuration

The agent reads `config/phantom.yaml` (see `config/phantom.example.yaml`); secrets come from `.env` or environment variables and must never be committed.

| Option | Purpose |
|---|---|
| `mode` | `cloud` (default) or `local` for development |
| `api_url`, `grpc_endpoint` | `air_orchestrator` endpoints |
| `output` | `overlay`, `web` or `both` |
| `overlay.enabled` | native answers window |
| `overlay.click_through` | mouse passes through the overlay |
| `overlay.exclude_from_capture` | hide the overlay from screen sharing/recording |
| `audio.mic_device`, `audio.loopback_device` | capture devices |
| `image.capture_mode`, `image.max_buffer` | window/monitor screenshots and buffer size |
| `hotkeys.*` | any key combinations, no conflicts with IDE or calls |
| `contexts` | quick system-prompt presets |

In cloud mode the agent needs no database: model and speech recognition are provided through the gateway, and the device token is stored in Windows DPAPI. Local mode (`DB_HOST`, `.env`) is only for development. For LAN development, `phone.enabled` exposes a local HTTPS/WS viewer on `:8090`; production uses `air_front`.

## Hotkeys

| Action | Default |
|---|---|
| Microphone (hold) | `ctrl+m` |
| Incoming audio (loopback) | `ctrl+alt+a` |
| Screenshot to clipboard | `ctrl+alt+s` |
| Send screenshots | `ctrl+alt+enter` |
| Clear screenshot buffer | `ctrl+alt+c` |
| Scroll up / down | `ctrl+alt+up` / `ctrl+alt+down` |
| Previous / next answer | `ctrl+alt+left` / `ctrl+alt+right` |
| Previous / next channel tab | `ctrl+shift+,` / `ctrl+shift+.` |
| Reset context | `ctrl+alt+r` |
| Send selected text | `ctrl+alt+q` |

All combinations are configurable in `phantom.yaml` and from `air_front`.

## CLI

| Flag | Purpose |
|---|---|
| `--enroll <code>` | bind the device with a pairing code |
| `--mode overlay\|web\|both` | override the output mode |
| `--api`, `--grpc` | override the cloud endpoints |
| `--config`, `--env` | alternative config and secrets paths |
| `--test` | console output only, no overlay or viewer |
| `--diag` | check the model/API key without starting capture |
| `--cleanup` | revoke the device and delete local data |
| `--version` | print the version and exit |

## Building

```powershell
# Windows GUI build
pwsh -File scripts/build.ps1

# Console build for debugging
pwsh -File scripts/build.ps1 -Console

# Dev build with custom endpoints
pwsh -File scripts/build-dev.ps1 -Version 0.1.11-dev

# MSIX package
pwsh -File scripts/build-msix.ps1 -Version 0.1.11
```

Pushing a `phantom-v*` tag runs the GitHub Actions workflow: tests, signed EXE/MSIX, checksums and `latest.json` are attached to the release.

## Development

```powershell
gofmt -w ./cmd ./internal
go test ./...
```

For local development without the cloud gateway, set `mode: "local"` and configure `DB_HOST`, `DB_NAME`, `DB_USER`, `DB_PASSWORD` in `.env`. Hotkeys, screenshots and the console work even when the database or model is unavailable.

## Related Projects

- [air_orchestrator](https://github.com/ikermy/air_orchestrator) — enrollment, sessions, relay and model/STT gateway;
- [air-common](https://github.com/ikermy/air-common) — shared models, realtime providers and infrastructure;
- [air-logger](https://github.com/ikermy/air-logger) — logging;
- [air_front](https://github.com/ikermy/air_front) — the platform UI and the phone/tablet web viewer.

## Contacts

[![Telegram](https://img.shields.io/badge/Telegram-Contact-blue?logo=telegram)](https://t.me/ikermy)
