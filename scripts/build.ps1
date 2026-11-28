# Сборка air_phantom.
# Обычный режим: окно с QR показывается при запуске и автоматически
# скрывается, когда телефон подключился (test_mode: false).
#   pwsh -File scripts/build.ps1
# Консольный режим (окно остаётся видимым — для отладки/test_mode):
#   pwsh -File scripts/build.ps1 -Console
param(
    [switch]$Console,
    [string]$Output = "air_phantom.exe",
    [string]$Version = "",
    # Build-time defaults для dev-сборки (пусто = production-значения).
    [string]$APIURL = "",
    [string]$GRPCEndpoint = "",
    [switch]$GRPCInsecure
)

$ErrorActionPreference = "Stop"
Push-Location (Join-Path $PSScriptRoot "..")

try {
    # go должен быть в PATH.
    $goCmd = Get-Command go -ErrorAction SilentlyContinue
    if (-not $goCmd) {
        throw "go не найден в PATH. Установите Go и добавьте его в PATH."
    }

    # GOROOT в окружении может быть задан неверно (указан не на SDK) — тогда
    # go не находит стандартную библиотеку. Определяем настоящий GOROOT по
    # расположению go.exe (<GOROOT>\bin\go.exe) и правим, если текущий невалиден.
    $sdkRoot = Split-Path (Split-Path $goCmd.Source -Parent) -Parent
    $gorootValid = $env:GOROOT -and (Test-Path (Join-Path $env:GOROOT "src"))
    if (-not $gorootValid) {
        if (Test-Path (Join-Path $sdkRoot "src")) {
            $env:GOROOT = $sdkRoot
        } else {
            throw "Не удалось найти каталог Go SDK (GOROOT). Убедитесь, что Go установлен корректно."
        }
    }

    $version = $Version
    if (-not $version) {
        $version = (Get-Content "ver.txt" -ErrorAction SilentlyContinue | Select-Object -First 1)
    }
    if (-not $version) { $version = "dev" }
    $buildTime = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    $gitCommit = (git rev-parse --short HEAD 2>$null)
    if (-not $gitCommit) { $gitCommit = "unknown" }

    $ldflags = "-X main.version=$version " +
               "-X github.com/ikermy/air-common/v2/pkg/com.Version=$version " +
               "-X github.com/ikermy/air-common/v2/pkg/com.BuildTime=$buildTime " +
               "-X github.com/ikermy/air-common/v2/pkg/com.GitCommit=$gitCommit"

    if ($APIURL) { $ldflags += " -X main.buildAPIURL=$APIURL" }
    if ($GRPCEndpoint) { $ldflags += " -X main.buildGRPCEndpoint=$GRPCEndpoint" }
    if ($GRPCInsecure) { $ldflags += " -X main.buildGRPCInsecure=1" }

    if (-not $Console) {
        # -H=windowsgui убирает консольное окно в обычном режиме.
        $ldflags = "-H=windowsgui " + $ldflags
    }

    Write-Host "Сборка $Output (version=$version, console=$Console)"
    go build -trimpath -ldflags $ldflags -o $Output ./cmd
    if ($LASTEXITCODE -ne 0) {
        throw "go build завершился с кодом $LASTEXITCODE"
    }

    Write-Host "Готово: $Output"
}
finally {
    Pop-Location
}
