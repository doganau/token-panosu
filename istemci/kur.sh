#!/bin/sh
# Token Panosu kurulumu ve onarımı (macOS ve Linux)
#   Yeni kurulum: curl -fsSL https://pano.ornek.com/kur.sh | sh -s -- --kod XXXXX-XXXXX
#   Onarım/güncelleme (kod gerekmez): curl -fsSL https://pano.ornek.com/kur.sh | sh
# Bu bilgisayara uygun tek dosyalık programı indirir, özetini doğrular, ~/.token-panosu içine koyar
# ve eşleştirmeyi yapar. Python ya da başka bir şey kurmaz.
set -eu

ADRES="${TOKEN_PANOSU_ADRES:-https://pano.ornek.com}"

kod_var=0
kod_deger=""
onceki=""
for arg in "$@"; do
  if [ "$onceki" = "--kod" ]; then
    kod_deger="$arg"
    onceki=""
    continue
  fi
  if [ "$onceki" = "--url" ]; then
    ADRES="$arg"
    onceki=""
    continue
  fi
  case "$arg" in
    --kod)
      kod_var=1
      onceki="--kod"
      ;;
    --kod=*)
      kod_var=1
      kod_deger="${arg#--kod=}"
      ;;
    --url)
      onceki="--url"
      ;;
    --url=*)
      ADRES="${arg#--url=}"
      ;;
  esac
done
ADRES="${ADRES%/}"
case "$ADRES" in
  https://*)
    curl_tls="--proto =https --tlsv1.2"
    ;;
  http://localhost|http://localhost:*|http://127.0.0.1|http://127.0.0.1:*)
    curl_tls=""
    ;;
  *)
    echo "Sunucu adresi https:// ile başlamalı: $ADRES" >&2
    exit 1
    ;;
esac

if [ -n "$kod_deger" ]; then
  if ! printf '%s' "$kod_deger" | grep -Eq '^[A-Za-z0-9-]{4,32}$'; then
    echo "Geçersiz eşleşme kodu biçimi." >&2
    exit 1
  fi
fi

case "$(uname -s)" in
  Darwin) sistem=darwin ;;
  Linux) sistem=linux ;;
  *) echo "Bu sistem desteklenmiyor: $(uname -s)" >&2; exit 1 ;;
esac
case "$(uname -m)" in
  arm64 | aarch64) mimari=arm64 ;;
  x86_64 | amd64) mimari=amd64 ;;
  *) echo "Bu işlemci desteklenmiyor: $(uname -m)" >&2; exit 1 ;;
esac

dizin="$HOME/.token-panosu"
mkdir -p "$dizin"
chmod 700 "$dizin"

paket=""
if [ -n "$kod_deger" ]; then
  # shellcheck disable=SC2086
  paket_ham="$(curl -fsSL --globoff --max-time 5 $curl_tls "$ADRES/api/kurulum-paket?kod=$kod_deger" 2>/dev/null || true)"
  if [ -n "$paket_ham" ]; then
    paket="$(printf '%s' "$paket_ham" | tr '\r\n' '  ' | sed -n 's/.*"paket"[[:space:]]*:[[:space:]]*"\([cgm]*\)".*/\1/p' | head -n 1)"
  fi
elif [ -f "$dizin/ayar.json" ]; then
  paket="$(tr '\r\n' '  ' < "$dizin/ayar.json" 2>/dev/null | sed -n 's/.*"hedef_paket"[[:space:]]*:[[:space:]]*"\([cgm]*\)".*/\1/p' | head -n 1 || true)"
fi

temel_ad="token-panosu-$sistem-$mimari"
case "$paket" in
  c|g|m|cg|cm|gm) ad="$temel_ad-$paket" ;;
  *) ad="$temel_ad" ;;
esac

gecici="$(mktemp "$dizin/.indiriliyor.XXXXXX" 2>/dev/null || echo "$dizin/.indiriliyor.$$")"
trap 'rm -f "$gecici"' EXIT INT TERM

echo "İndiriliyor: $ad"
if [ "$ad" != "$temel_ad" ]; then
  # shellcheck disable=SC2086
  http_kod="$(curl -sSL --globoff --max-time 60 $curl_tls -w '%{http_code}' "$ADRES/indir/$ad" -o "$gecici" || echo "000")"
  if [ "$http_kod" = "404" ]; then
    rm -f "$gecici"
    ad="$temel_ad"
    echo "İndiriliyor: $ad"
    # shellcheck disable=SC2086
    curl -fsSL --globoff --max-time 60 $curl_tls "$ADRES/indir/$ad" -o "$gecici"
  elif [ "$http_kod" != "200" ]; then
    echo "İndirme başarısız oldu (HTTP $http_kod)." >&2
    exit 1
  fi
else
  # shellcheck disable=SC2086
  curl -fsSL --globoff --max-time 60 $curl_tls "$ADRES/indir/$ad" -o "$gecici"
fi

# shellcheck disable=SC2086
beklenen="$(curl -fsSL --globoff --max-time 15 $curl_tls "$ADRES/indir/$ad.sha256.txt" | tr -d ' \r\n' | tr '[:upper:]' '[:lower:]')"
if command -v shasum >/dev/null 2>&1; then
  bulunan="$(shasum -a 256 "$gecici" | cut -d' ' -f1 | tr '[:upper:]' '[:lower:]')"
else
  bulunan="$(sha256sum "$gecici" | cut -d' ' -f1 | tr '[:upper:]' '[:lower:]')"
fi
if ! printf '%s' "$beklenen" | grep -Eq '^[0-9a-f]{64}$' || [ "$beklenen" != "$bulunan" ]; then
  echo "İndirilen dosya doğrulanamadı, kurulum durduruldu." >&2
  exit 1
fi
chmod 755 "$gecici"
mv -f "$gecici" "$dizin/token-panosu"
trap - EXIT INT TERM

if [ "$kod_var" = "1" ]; then
  "$dizin/token-panosu" kur --url "$ADRES" "$@"
else
  "$dizin/token-panosu" onar --url "$ADRES" "$@"
fi
