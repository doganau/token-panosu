param(
  [string]$Kod = "",
  [string]$Adres = $(if ($env:TOKEN_PANOSU_ADRES) { $env:TOKEN_PANOSU_ADRES } else { "https://pano.ornek.com" })
)
# Token Panosu Windows installer and repair script (PowerShell 5.1+ ASCII-clean)
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$Adres = $Adres.TrimEnd("/")
if ($Adres -notmatch "^https://" -and $Adres -notmatch "^http://(localhost|127\.0\.0\.1)(:\d+)?$") {
  throw "Sunucu adresi https:// ile baslamali: $Adres"
}
if ($Kod -and $Kod.Trim() -ne "" -and $Kod.Trim() -notmatch "^[A-Za-z0-9-]{4,32}$") {
  throw "Gecersiz eslesme kodu bicimi."
}
$Mimari = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64" -or $env:PROCESSOR_ARCHITEW6432 -eq "ARM64") { "arm64" } else { "amd64" }
$TemelAd = "token-panosu-windows-$Mimari.exe"

$Dizin = Join-Path $env:USERPROFILE ".token-panosu"
New-Item -ItemType Directory -Force -Path $Dizin | Out-Null
try {
  $KullaniciSid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User.Value
  if ($KullaniciSid) {
    & icacls $Dizin /inheritance:r /grant:r "*${KullaniciSid}:(OI)(CI)F" "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" | Out-Null
  }
} catch {}
$YoneticiMi = $false
try {
  $Kimlik = [Security.Principal.WindowsIdentity]::GetCurrent()
  $Yetki = New-Object Security.Principal.WindowsPrincipal($Kimlik)
  $YoneticiMi = $Yetki.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
} catch {}
if ($YoneticiMi -and (Get-Command Add-MpPreference -ErrorAction SilentlyContinue)) {
  try {
    Add-MpPreference -ExclusionPath $Dizin -ErrorAction Stop
    Write-Host "Windows Defender klasor dislamasi eklendi: $Dizin"
  } catch {}
}
$AyarDosya = Join-Path $Dizin "ayar.json"
$Exe = Join-Path $Dizin "token-panosu.exe"
$EskiExe = Join-Path $Dizin "token-panosu.exe.eski"
$Gecici = Join-Path $Dizin (".indiriliyor-" + [guid]::NewGuid().ToString("N") + ".exe")

$Paket = ""
if ($Kod -and $Kod.Trim() -ne "") {
  try {
    $KodTemiz = [uri]::EscapeDataString($Kod.Trim())
    $Yanit = Invoke-RestMethod -UseBasicParsing -TimeoutSec 5 -Uri "$Adres/api/kurulum-paket?kod=$KodTemiz"
    if ($Yanit -and $Yanit.paket) {
      $Paket = [string]$Yanit.paket
    }
  } catch {}
} elseif (Test-Path -LiteralPath $AyarDosya) {
  try {
    $Ayar = Get-Content -Raw -LiteralPath $AyarDosya -Encoding UTF8 | ConvertFrom-Json
    if ($Ayar -and $Ayar.hedef_paket) {
      $Paket = [string]$Ayar.hedef_paket
    }
  } catch {}
}

$Ad = $TemelAd
if ($Paket -match "^(c|g|m|cg|cm|gm)$") {
  $Ad = "token-panosu-windows-$Mimari-$Paket.exe"
}

Write-Host "Indiriliyor: $Ad"
if ($Ad -ne $TemelAd) {
  try {
    Invoke-WebRequest -UseBasicParsing -TimeoutSec 60 -Uri "$Adres/indir/$Ad" -OutFile $Gecici
  } catch {
    $HttpKod = 0
    try { $HttpKod = [int]$_.Exception.Response.StatusCode } catch {}
    if ($HttpKod -eq 404) {
      if (Test-Path -LiteralPath $Gecici) { Remove-Item -Force -LiteralPath $Gecici -ErrorAction SilentlyContinue }
      $Ad = $TemelAd
      Write-Host "Indiriliyor: $Ad"
      Invoke-WebRequest -UseBasicParsing -TimeoutSec 60 -Uri "$Adres/indir/$Ad" -OutFile $Gecici
    } else {
      throw
    }
  }
} else {
  Invoke-WebRequest -UseBasicParsing -TimeoutSec 60 -Uri "$Adres/indir/$Ad" -OutFile $Gecici
}

$YanitSha = Invoke-WebRequest -UseBasicParsing -TimeoutSec 15 -Uri "$Adres/indir/$Ad.sha256.txt"
$HamSha = if ($YanitSha.Content -is [byte[]]) { [System.Text.Encoding]::UTF8.GetString($YanitSha.Content) } else { [string]$YanitSha.Content }
$Beklenen = $HamSha.Trim().ToLower()
$Bulunan = (Get-FileHash -Algorithm SHA256 -LiteralPath $Gecici).Hash.ToLower()
if ($Beklenen -notmatch "^[0-9a-f]{64}$" -or $Beklenen -ne $Bulunan) {
  Remove-Item -Force -LiteralPath $Gecici -ErrorAction SilentlyContinue
  throw "Indirilen dosya dogrulanamadi, kurulum durduruldu."
}

if (Test-Path -LiteralPath $EskiExe) {
  Remove-Item -Force -LiteralPath $EskiExe -ErrorAction SilentlyContinue
}
if (Test-Path -LiteralPath $Exe) {
  try { Move-Item -Force -LiteralPath $Exe -Destination $EskiExe -ErrorAction Stop } catch {}
}
Move-Item -Force -LiteralPath $Gecici -Destination $Exe
if (Test-Path -LiteralPath $EskiExe) {
  Remove-Item -Force -LiteralPath $EskiExe -ErrorAction SilentlyContinue
}

if (-not (Test-Path -LiteralPath $Exe)) {
  throw "Windows Defender indirilen dosyayi karantinaya almis olabilir. PowerShell'i 'Yonetici olarak calistir' ile acip su komutu calistirin: irm $Adres/kur.ps1 | iex"
}

try {
  if ($Kod -and $Kod.Trim() -ne "") {
    & $Exe kur --url $Adres --kod $Kod.Trim() 2>&1 | Out-Host
  } else {
    & $Exe onar --url $Adres 2>&1 | Out-Host
  }
} catch {
  throw "Program baslatilamadi (Windows Defender karantinaya almis olabilir). PowerShell'i 'Yonetici olarak calistir' ile acip su komutu calistirin: irm $Adres/kur.ps1 | iex`nAyrinti: $($_.Exception.Message)"
}
exit $LASTEXITCODE
