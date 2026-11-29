# Builds a signed (optionally) MSIX for air_phantom.
#
#   pwsh -File scripts/build-msix.ps1 -Version 1.2.3
#   pwsh -File scripts/build-msix.ps1 -Version 1.2.3 -Publisher "CN=..." -CertPath cert.pfx -CertPassword "..."
#
# Requires Windows SDK (makeappx.exe) and, for signing, signtool.exe.
param(
    [string]$Version = "0.0.0",
    [string]$Publisher = "",
    [string]$CertPath = "",
    [string]$CertPassword = "",
    [string]$Output = "dist",
    [switch]$NoSign
)

# Publisher в манифесте обязан совпадать с Subject сертификата. Если явно не
# задан — берём из PFX, чтобы не было ошибки "publisher certificate could not
# be verified" из-за расхождения.
if ($CertPath -and -not $Publisher) {
    try {
        $x509 = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2($CertPath, $CertPassword)
        $Publisher = $x509.Subject
        Write-Host "Publisher из сертификата: $Publisher" -ForegroundColor Cyan
    } catch {
        throw "Не удалось прочитать сертификат ${CertPath}: $_"
    }
}

function Find-SdkTool([string]$name) {
    $cmd = Get-Command $name -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    $kits = @("${env:ProgramFiles(x86)}\Windows Kits\10\bin", "$env:ProgramFiles\Windows Kits\10\bin")
    foreach ($base in $kits) {
        if (-not (Test-Path $base)) { continue }
        $found = Get-ChildItem -Path $base -Recurse -Filter $name -ErrorAction SilentlyContinue |
            Where-Object { $_.FullName -match '\\x64\\' } |
            Sort-Object FullName -Descending |
            Select-Object -First 1
        if ($found) { return $found.FullName }
    }
    throw "$name не найден. Установите Windows SDK."
}

function New-Assets([string]$dir) {
    Add-Type -AssemblyName System.Drawing
    $icons = @(
        @{ Name = "StoreLogo.png"; W = 50; H = 50 },
        @{ Name = "Square44x44Logo.png"; W = 44; H = 44 },
        @{ Name = "Square150x150Logo.png"; W = 150; H = 150 },
        @{ Name = "Wide310x150Logo.png"; W = 310; H = 150 }
    )
    foreach ($i in $icons) {
        $bmp = New-Object System.Drawing.Bitmap($i.W, $i.H)
        $g = [System.Drawing.Graphics]::FromImage($bmp)
        $g.Clear([System.Drawing.Color]::Black)
        $fontSize = [Math]::Max(12, [Math]::Min($i.W, $i.H) / 4)
        $font = New-Object System.Drawing.Font("Segoe UI", $fontSize, [System.Drawing.FontStyle]::Bold)
        $fmt = New-Object System.Drawing.StringFormat
        $fmt.Alignment = [System.Drawing.StringAlignment]::Center
        $fmt.LineAlignment = [System.Drawing.StringAlignment]::Center
        $rect = New-Object System.Drawing.RectangleF(0, 0, $i.W, $i.H)
        $g.DrawString("AP", $font, [System.Drawing.Brushes]::White, $rect, $fmt)
        $g.Dispose()
        $bmp.Save((Join-Path $dir $i.Name), [System.Drawing.Imaging.ImageFormat]::Png)
        $bmp.Dispose()
    }
}

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    $goCmd = Get-Command go -ErrorAction SilentlyContinue
    if (-not $goCmd) { throw "go не найден в PATH" }
    if (-not $env:GOROOT -or -not (Test-Path (Join-Path $env:GOROOT "src"))) {
        $env:GOROOT = Split-Path (Split-Path $goCmd.Source -Parent) -Parent
    }
    $env:Path = "$env:GOROOT\bin;$env:Path"

    $msixVersion = $Version.TrimStart("v")
    $parts = $msixVersion.Split(".")
    while ($parts.Count -lt 4) { $parts += "0" }
    $msixVersion = ($parts[0..3] -join ".")

    $stage = Join-Path $Output "msix"
    if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
    New-Item -ItemType Directory -Force -Path $stage | Out-Null

    Write-Host "=== build exe ===" -ForegroundColor Cyan
    & pwsh -NoProfile -File (Join-Path $PSScriptRoot "build.ps1") -Output (Join-Path $stage "air_phantom.exe") -Version $msixVersion
    if ($LASTEXITCODE -ne 0) { throw "build.ps1 failed" }

    Copy-Item (Join-Path $root "packaging\AppxManifest.xml") (Join-Path $stage "AppxManifest.xml") -Force
    Copy-Item (Join-Path $root "config\phantom.example.yaml") (Join-Path $stage "phantom.example.yaml") -Force
    New-Item -ItemType Directory -Force -Path (Join-Path $stage "Assets") | Out-Null
    New-Assets (Join-Path $stage "Assets")

    $manifestPath = Join-Path $stage "AppxManifest.xml"
    $manifest = Get-Content -LiteralPath $manifestPath -Raw
    $manifest = [regex]::Replace($manifest, 'Version="[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+"', "Version=`"$msixVersion`"")
    if ($Publisher) {
        $manifest = [regex]::Replace($manifest, 'Publisher="[^"]*"', "Publisher=`"$Publisher`"")
    }
    Set-Content -LiteralPath $manifestPath -Value $manifest -Encoding UTF8

    $makeappx = Find-SdkTool "makeappx.exe"
    $msix = Join-Path $Output "air_phantom-windows-amd64.msix"
    Write-Host "=== pack $msix ===" -ForegroundColor Cyan
    & $makeappx pack /d $stage /p $msix /o
    if ($LASTEXITCODE -ne 0) { throw "makeappx failed" }

    if (-not $NoSign -and $CertPath) {
        $signtool = Find-SdkTool "signtool.exe"
        Write-Host "=== sign ===" -ForegroundColor Cyan
        & $signtool sign /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 /f $CertPath /p $CertPassword $msix
        if ($LASTEXITCODE -ne 0) { throw "signtool failed" }
    } elseif (-not $NoSign) {
        Write-Warning "CertPath не задан — MSIX не подписан (для установки нужен сертификат)."
    }

    $hash = (Get-FileHash -LiteralPath $msix -Algorithm SHA256).Hash.ToLower()
    Set-Content -LiteralPath (Join-Path $Output "sha256.txt") -Value $hash -Encoding ASCII
    Write-Host "Готово: $msix" -ForegroundColor Green
    Write-Host "sha256: $hash"
}
finally {
    Pop-Location
}
