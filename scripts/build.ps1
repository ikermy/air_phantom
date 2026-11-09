# Сборка air_phantom.
# Обычный режим: окно с QR показывается при запуске и автоматически
# скрывается, когда телефон подключился (test_mode: false).
#   pwsh -File scripts/build.ps1
# Консольный режим (окно остаётся видимым — для отладки/test_mode):
#   pwsh -File scripts/build.ps1 -Console
param(
    [switch]$Console,
    [string]$Output = "air_phantom.exe"
)

$ErrorActionPreference = "Stop"
Push-Location (Join-Path $PSScriptRoot "..")

$version = (Get-Content "ver.txt" -ErrorAction SilentlyContinue | Select-Object -First 1)
if (-not $version) { $version = "dev" }
$buildTime = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
$gitCommit = (git rev-parse --short HEAD 2>$null)
if (-not $gitCommit) { $gitCommit = "unknown" }

$ldflags = "-X github.com/ikermy/air-common/pkg/com.Version=$version " +
           "-X github.com/ikermy/air-common/pkg/com.BuildTime=$buildTime " +
           "-X github.com/ikermy/air-common/pkg/com.GitCommit=$gitCommit"

if (-not $Console) {
    # -H=windowsgui убирает консольное окно в обычном режиме.
    $ldflags = "-H=windowsgui " + $ldflags
}

Write-Host "Сборка $Output (version=$version, console=$Console)"
go build -trimpath -ldflags $ldflags -o $Output ./cmd

Write-Host "Готово: $Output"
Pop-Location
