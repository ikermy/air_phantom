# Генерирует self-signed code-signing сертификат для тестовой подписи MSIX/exe.
# ВНИМАНИЕ: это не заменяет публичный CA-сертификат. Чтобы предупреждение
# "publisher certificate could not be verified" не появлялось у посторонних
# пользователей, нужен сертификат доверенного УЦ (OV/EV) либо Microsoft Store.
#
#   pwsh -File scripts/new-selfsigned-cert.ps1
#
# Затем на тестовой машине (PowerShell от администратора):
#   Import-Certificate -FilePath .\air_phantom-cert.cer -CertStoreLocation Cert:\LocalMachine\Root
#   Import-Certificate -FilePath .\air_phantom-cert.cer -CertStoreLocation Cert:\LocalMachine\TrustedPeople
param(
    [string]$Subject = "CN=AirPhantom Development",
    [string]$Password = "",
    [string]$OutDir = ".",
    [int]$Years = 3
)

$ErrorActionPreference = "Stop"
if (-not $Password) {
    $alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
    $Password = -join (1..24 | ForEach-Object { $alphabet[(Get-Random -Maximum $alphabet.Length)] })
}
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

$cert = New-SelfSignedCertificate `
    -Type CodeSigningCert `
    -Subject $Subject `
    -KeyUsage DigitalSignature `
    -FriendlyName "air_phantom code signing" `
    -CertStoreLocation "Cert:\CurrentUser\My" `
    -HashAlgorithm SHA256 `
    -NotAfter (Get-Date).AddYears($Years)

$pfx = Join-Path $OutDir "air_phantom-cert.pfx"
$cer = Join-Path $OutDir "air_phantom-cert.cer"
$secure = ConvertTo-SecureString $Password -AsPlainText -Force
Export-PfxCertificate -Cert $cert -FilePath $pfx -Password $secure | Out-Null
Export-Certificate -Cert $cert -FilePath $cer | Out-Null

$b64 = [Convert]::ToBase64String([IO.File]::ReadAllBytes($pfx))
Write-Host ""
Write-Host "Subject:  $($cert.Subject)" -ForegroundColor Cyan
Write-Host "PFX:      $pfx"
Write-Host "CER:      $cer"
Write-Host "Password: $Password"
Write-Host ""
Write-Host "GitHub secret WIN_CERT_PFX_BASE64 (одна строка):" -ForegroundColor Yellow
Write-Host $b64
Write-Host ""
Write-Host "Локальный тест (PowerShell от администратора):" -ForegroundColor Yellow
Write-Host "  Import-Certificate -FilePath `"$cer`" -CertStoreLocation Cert:\LocalMachine\Root"
Write-Host "  Import-Certificate -FilePath `"$cer`" -CertStoreLocation Cert:\LocalMachine\TrustedPeople"
