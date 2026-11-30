package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Güncellemeleri doğrulayan açık anahtar (RSA-3072, e=65537). Özel anahtar yalnızca
// geliştiricinin anahtar deposundadır; sunucu ele geçirilse bile bu anahtarla
// doğrulanamayan program bilgisayarlara kurulmaz.
// Kendi kurulumunuzda -ldflags "-X main.acikNHex=..." ile gömülür (araclar/derle.sh otomatik okur).
var acikNHex = "devre-disi"

func agTasima() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
}

func yonlendirmeDenetle(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("çok fazla yönlendirme")
	}
	if len(via) > 0 {
		ilk := via[0].URL
		if ilk.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("güvensiz HTTP yönlendirmesi engellendi")
		}
		if !strings.EqualFold(ilk.Host, req.URL.Host) {
			for k := range req.Header {
				if strings.HasPrefix(strings.ToLower(k), "x-") {
					req.Header.Del(k)
				}
			}
		}
	}
	return nil
}

var (
	httpIstemci  = &http.Client{Timeout: 20 * time.Second, Transport: agTasima(), CheckRedirect: yonlendirmeDenetle}
	indirIstemci = &http.Client{Timeout: 120 * time.Second, Transport: agTasima(), CheckRedirect: yonlendirmeDenetle}
)

func kullaniciAjani() string { return fmt.Sprintf("token-panosu/%d (%s)", Surum, runtime.GOOS) }

func postJSON(adres string, govde []byte, basliklar map[string]string) (int, []byte, error) {
	req, err := http.NewRequest("POST", adres, bytes.NewReader(govde))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("user-agent", kullaniciAjani())
	for k, v := range basliklar {
		req.Header.Set(k, v)
	}
	res, err := httpIstemci.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, b, nil
}

func al(adres string, sinir int64) ([]byte, error) {
	req, err := http.NewRequest("GET", adres, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("user-agent", kullaniciAjani())
	istemci := httpIstemci
	if sinir > 1<<20 {
		istemci = indirIstemci
	}
	res, err := istemci.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", adres, res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, sinir+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > sinir {
		return nil, errors.New("yanıt çok büyük")
	}
	return b, nil
}

// İmza: HMAC-SHA256(gizli, "v1\n<cihaz>\n<zaman>\n<sha256(gövde)>")
func imzaMetniSha256(b []byte) string {
	oz := sha256.Sum256(b)
	return hex.EncodeToString(oz[:])
}

func imzaHMAC(gizliHex, cihaz, ts string, govde []byte) string {
	anahtar, err := hex.DecodeString(strings.TrimSpace(gizliHex))
	if err != nil || len(anahtar) != 32 {
		return ""
	}
	m := hmac.New(sha256.New, anahtar)
	fmt.Fprintf(m, "v1\n%s\n%s\n%s", cihaz, ts, imzaMetniSha256(govde))
	return hex.EncodeToString(m.Sum(nil))
}

func imzaDogru(yuk []byte, imzaHex string) bool {
	n, ok := new(big.Int).SetString(acikNHex, 16)
	if !ok || n.BitLen() < 3072 || n.Bit(0) == 0 {
		return false
	}
	imza, err := hex.DecodeString(imzaHex)
	if err != nil {
		return false
	}
	oz := sha256.Sum256(yuk)
	return rsa.VerifyPKCS1v15(&rsa.PublicKey{N: n, E: 65537}, crypto.SHA256, oz[:], imza) == nil
}

func hedefAdi() string { return hedefAdiPaket(paketKodu()) }

func indirmeAdi(hedef string) string {
	if strings.HasPrefix(hedef, "windows-") {
		// token-panosu-windows-amd64-cm.exe biçimi için uzantı en sona eklenir
		return "token-panosu-" + hedef + ".exe"
	}
	return "token-panosu-" + hedef
}

type manifestGirdi struct {
	Dosya  string `json:"dosya"`
	Sha256 string `json:"sha256"`
	Imza   string `json:"imza"`
}

type manifest struct {
	Ikili *struct {
		Surum    int                      `json:"surum"`
		Dosyalar map[string]manifestGirdi `json:"dosyalar"`
		Hedefler map[string]manifestGirdi `json:"hedefler"`
	} `json:"ikili"`
}

// Sunucudaki imzalı sürüm daha yeniyse veya sunucunun bildirdiği sağlayıcı paketi mevcut
// ikiliden farklıysa ilgili izole varyantı indirir, RSA-3072 + SHA-256 + "surum" denetiminden
// geçirir, kaldırılan sağlayıcının kancalarını temizler ve programı atomik olarak değiştirir.
func guncelle() (bool, error) {
	if acikNHex == "" || acikNHex == "devre-disi" {
		return false, nil
	}
	a, err := ayarOku()
	if err != nil {
		return false, err
	}
	b, err := al(a.URL+"/guncelle/manifest.json", 256<<10)
	if err != nil {
		return false, err
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return false, errors.New("manifest biçimi geçersiz")
	}
	if m.Ikili == nil {
		return false, nil
	}
	mevcutHedef := hedefAdi()
	istenenPaket := paketKodu()
	if hp := paketTemizle(a.HedefPaket); hp != "" {
		istenenPaket = hp
	}
	istenenHedef := hedefAdiPaket(istenenPaket)
	ayniSurumPaketDegisimi := m.Ikili.Surum == Surum && istenenHedef != mevcutHedef
	if m.Ikili.Surum < Surum || (m.Ikili.Surum == Surum && !ayniSurumPaketDegisimi) {
		return false, nil
	}

	harita := make(map[string]manifestGirdi, len(m.Ikili.Dosyalar)+len(m.Ikili.Hedefler))
	for k, v := range m.Ikili.Dosyalar {
		harita[k] = v
	}
	for k, v := range m.Ikili.Hedefler {
		harita[k] = v
	}

	secilenHedef := istenenHedef
	g, ok := harita[secilenHedef]
	if !ok || g.Sha256 == "" || g.Imza == "" {
		return false, fmt.Errorf("%s için yeni sürüm yok", istenenHedef)
	}
	yuk := fmt.Sprintf("token-panosu-ikili-v1\n%d\n%s\n%s\n", m.Ikili.Surum, secilenHedef, g.Sha256)
	if !imzaDogru([]byte(yuk), g.Imza) {
		return false, errors.New("güncelleme imzası geçersiz, reddedildi")
	}
	dosyaAdi := strings.TrimSpace(g.Dosya)
	if dosyaAdi == "" || strings.ContainsAny(dosyaAdi, `/\`) || strings.Contains(dosyaAdi, "..") {
		dosyaAdi = indirmeAdi(secilenHedef)
	}
	ikili, err := al(a.URL+"/indir/"+dosyaAdi, 40<<20)
	if err != nil {
		return false, err
	}
	oz := sha256.Sum256(ikili)
	if hex.EncodeToString(oz[:]) != g.Sha256 {
		return false, errors.New("indirilen dosyanın özeti imzalı özetle uyuşmuyor, reddedildi")
	}
	hedefYol := ikiliYolu()
	ustDizin := filepath.Dir(hedefYol)
	if err := os.MkdirAll(ustDizin, 0o700); err != nil {
		return false, err
	}
	gecDesen := ".gecici-ikili-*"
	if runtime.GOOS == "windows" {
		gecDesen = ".gecici-ikili-*.exe"
	}
	gecDosya, err := os.CreateTemp(ustDizin, gecDesen)
	if err != nil {
		return false, err
	}
	gec := gecDosya.Name()
	if _, err := gecDosya.Write(ikili); err != nil {
		_ = gecDosya.Close()
		_ = os.Remove(gec)
		return false, err
	}
	if runtime.GOOS != "windows" {
		if err := gecDosya.Chmod(0o755); err != nil {
			_ = gecDosya.Close()
			_ = os.Remove(gec)
			return false, err
		}
	}
	if err := gecDosya.Close(); err != nil {
		_ = os.Remove(gec)
		return false, err
	}
	// Yeni program gerçekten çalışıyor, duyurulan sürümü ve beklenen paketi bildiriyor mu?
	ctx, iptal := context.WithTimeout(context.Background(), 15*time.Second)
	defer iptal()
	cikti, err := komut(ctx, gec, "surum").Output()
	if err != nil || strings.TrimSpace(string(cikti)) != strconv.Itoa(m.Ikili.Surum) {
		os.Remove(gec)
		return false, errors.New("yeni sürüm denetimden geçmedi, reddedildi")
	}
	paketCikti, errP := komut(ctx, gec, "paket").Output()
	if errP != nil || paketTemizle(string(paketCikti)) != paketTemizle(istenenPaket) {
		os.Remove(gec)
		return false, errors.New("yeni ikili paket denetiminden geçmedi, reddedildi")
	}
	// Bir sağlayıcı devre dışı bırakılıyorsa, yeni izole ikiliye geçmeden önce kancalarını ve önbelleğini temizle
	if sagClaudeEtkin && !strings.Contains(istenenPaket, "c") {
		durumSatiriKaldir()
		uyariKaldir()
		_ = os.Remove(onbellekYolu())
		_ = os.Remove(sonLimitYolu())
	}
	if sagGeminiEtkin && !strings.Contains(istenenPaket, "m") {
		geminiKancaKaldir()
	}
	if err := yerineKoy(gec, hedefYol); err != nil {
		os.Remove(gec)
		return false, err
	}
	if !testModu {
		if errZ := zamanlayiciYenile(hedefYol); errZ != nil {
			logYaz("zamanlayıcı yenilenemedi: %v", errZ)
		}
	}
	logYaz("güncellendi: sürüm %d (%s) -> %d (%s)", Surum, mevcutHedef, m.Ikili.Surum, secilenHedef)
	return true, nil
}

// Pencere açmadan alt süreç (Windows'ta gizli)
func komut(ctx context.Context, ad string, arg ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, ad, arg...)
	gizliPencere(c)
	return c
}

func eskiyiTemizle() { _ = os.Remove(ikiliYolu() + ".eski") }
