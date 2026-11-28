# Собирает dev-версию air_phantom с зашитыми dev-адресами и кладёт её
# в public/downloads air_front. Dev-фронт отдаёт этот exe кнопкой
# "Скачать для Windows"; двойной клик по нему сразу привязывает к dev.
#   pwsh -File scripts/build-dev.ps1
param(
    [string]$APIURL = "http://localhost:18080",
    [string]$GRPCEndpoint = "localhost:50051",
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"
$root = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$frontRoot = Join-Path (Split-Path $root -Parent) "air_front"
$dest = Join-Path $frontRoot "public\downloads"
New-Item -ItemType Directory -Force -Path $dest | Out-Null

if (-not $Version) {
    $base = (Get-Content (Join-Path $root "ver.txt") -ErrorAction SilentlyContinue | Select-Object -First 1)
    if (-not $base) { $base = "0.0.0" }
    $Version = "$base-dev"
}

& (Join-Path $PSScriptRoot "build.ps1") `
    -Version $Version `
    -Output (Join-Path $dest "air_phantom-windows-amd64-dev.exe") `
    -APIURL $APIURL `
    -GRPCEndpoint $GRPCEndpoint `
    -GRPCInsecure
