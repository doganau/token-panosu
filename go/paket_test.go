package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPaketVeHedefKimligiSozlesmesi(t *testing.T) {
	kod := paketKodu()
	if !paketGecerliMi(kod) {
		t.Fatalf("paketKodu() geçersiz kod döndürdü: %q", kod)
	}
	if paketGecerliMi("") || paketGecerliMi("xyz") || paketGecerliMi("mc") {
		t.Fatalf("geçersiz paket kodları reddedilmeliydi")
	}

	taban := runtime.GOOS + "-" + runtime.GOARCH
	if got := hedefAdiPaket(""); got != taban {
		t.Fatalf("boş paket taban hedef döndürmeli: got=%q want=%q", got, taban)
	}
	if got := hedefAdiPaket("cgm"); got != taban {
		t.Fatalf("cgm paketi taban hedef döndürmeli: got=%q want=%q", got, taban)
	}
	if got := hedefAdiPaket("cm"); got != taban+"-cm" {
		t.Fatalf("cm paketi sonek almalı: got=%q want=%q", got, taban+"-cm")
	}
	if got := hedefAdiPaket("m"); got != taban+"-m" {
		t.Fatalf("m paketi sonek almalı: got=%q want=%q", got, taban+"-m")
	}
	if got := hedefAdi(); got != hedefAdiPaket(kod) {
		t.Fatalf("hedefAdi() = %q, beklenen %q", got, hedefAdiPaket(kod))
	}
}

func TestAyniSurumDinamikPaketDegisimi(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("kabuk ikilisi duman testi Unix üzerinde çalışır")
	}
	eskiDizin, eskiTestModu, eskiAcikN := dizin, testModu, acikNHex
	dizin = t.TempDir()
	testModu = true
	defer func() {
		dizin = eskiDizin
		testModu = eskiTestModu
		acikNHex = eskiAcikN
	}()

	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)

	// Mevcut paket "m" ise hedefi "c" seç, değilse "m" seç ki her derleme etiketinde farklı varyant test edilsin
	hedefPaket := "m"
	if paketKodu() == "m" {
		hedefPaket = "c"
	}
	beklenenHedef := hedefAdiPaket(hedefPaket)

	ozelAnahtar, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	acikNHex = fmt.Sprintf("%x", ozelAnahtar.PublicKey.N)

	sahteYeniIkili := []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"surum\" ]; then echo %d; exit 0; fi\necho %s\n", Surum, hedefPaket))
	oz := sha256.Sum256(sahteYeniIkili)
	shaHex := hex.EncodeToString(oz[:])

	yuk := fmt.Sprintf("token-panosu-ikili-v1\n%d\n%s\n%s\n", Surum, beklenenHedef, shaHex)
	yukOz := sha256.Sum256([]byte(yuk))
	imzaBayt, err := rsa.SignPKCS1v15(rand.Reader, ozelAnahtar, crypto.SHA256, yukOz[:])
	if err != nil {
		t.Fatal(err)
	}
	imzaHex := hex.EncodeToString(imzaBayt)
	dosyaAdi := indirmeAdi(beklenenHedef)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/guncelle/manifest.json":
			m := map[string]any{
				"ikili": map[string]any{
					"surum": Surum, // Aynı sürüm (40 == 40), yalnızca paket değişti!
					"hedefler": map[string]any{
						beklenenHedef: map[string]string{
							"dosya":  dosyaAdi,
							"sha256": shaHex,
							"imza":   imzaHex,
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/indir/" + dosyaAdi:
			_, _ = w.Write(sahteYeniIkili)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_ = os.WriteFile(ikiliYolu(), []byte("#!/bin/sh\necho eski\n"), 0o755)
	if err := ayarYaz(Ayar{
		URL:        srv.URL,
		Cihaz:      strings.Repeat("b", 32),
		Etiket:     "paket-test",
		HedefPaket: hedefPaket,
	}); err != nil {
		t.Fatal(err)
	}

	oldu, err := guncelle()
	if err != nil || !oldu {
		t.Fatalf("aynı sürümde farklı hedef paket ikili değişimini tetiklemeliydi: oldu=%v err=%v", oldu, err)
	}
	yerlesen, err := os.ReadFile(ikiliYolu())
	if err != nil || string(yerlesen) != string(sahteYeniIkili) {
		t.Fatalf("yeni varyant ikilisi hedef konuma yazılmadı")
	}
}

func TestCalismaZamaniHedefPaketIzolasyonu(t *testing.T) {
	if !sagClaudeEtkin || !sagChatgptEtkin || !sagGeminiEtkin {
		t.Skip("yalnızca tüm sağlayıcıların derlendiği taban ikilide test edilir")
	}
	eskiDizin, eskiTestModu := dizin, testModu
	dizin = t.TempDir()
	testModu = false
	defer func() { dizin = eskiDizin; testModu = eskiTestModu }()

	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("GEMINI_CLI_HOME", "")

	simdi := time.Now().Unix()
	zamanISO := time.Unix(simdi-300, 0).UTC().Format("2006-01-02T15:04:05.000Z")

	// Claude verisi
	claudeKlasor := filepath.Join(ev, ".claude", "projects", "p1")
	_ = os.MkdirAll(claudeKlasor, 0o755)
	_ = os.WriteFile(filepath.Join(ev, ".claude.json"), []byte(`{"oauthAccount":{"organizationUuid":"org-c-1","emailAddress":"c@firma.com"}}`), 0o600)
	_ = os.WriteFile(filepath.Join(claudeKlasor, "s1.jsonl"), []byte(fmt.Sprintf(`{"timestamp":%q,"requestId":"r1","message":{"id":"m1","model":"claude-sonnet-4-6","usage":{"input_tokens":100,"output_tokens":50}}}`+"\n", zamanISO)), 0o600)

	// ChatGPT verisi
	codexKlasor := filepath.Join(ev, ".codex", "sessions", "2026", "11", "15")
	_ = os.MkdirAll(codexKlasor, 0o755)
	_ = os.WriteFile(filepath.Join(codexKlasor, "rollout-1.jsonl"), []byte(
		fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":"cx-1","creator_account_id":"acct-g-1"}}`+"\n", zamanISO)+
			fmt.Sprintf(`{"timestamp":%q,"type":"turn_context","payload":{"model":"gpt-5"}}`+"\n", zamanISO)+
			fmt.Sprintf(`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":300},"last_token_usage":{"input_tokens":200,"cached_input_tokens":0,"output_tokens":100,"total_tokens":300}}}}`+"\n", zamanISO),
	), 0o600)

	// Gemini verisi
	gemKlasor := filepath.Join(ev, ".gemini", "tmp", "proje1", "chats")
	_ = os.MkdirAll(gemKlasor, 0o755)
	_ = os.WriteFile(filepath.Join(ev, ".gemini", "google_accounts.json"), []byte(`{"active":"m@firma.com"}`), 0o600)
	_ = os.WriteFile(filepath.Join(gemKlasor, "session-1.json"), []byte(fmt.Sprintf(`{"sessionId":"gm-1","messages":[{"type":"gemini","timestamp":%q,"model":"gemini-2.5-pro","tokens":{"input":500,"cached":100,"output":50,"thoughts":10}}]}`, zamanISO)), 0o600)

	// HedefPaket "m" olarak daraltıldığında taban cgm ikilisi bile Claude ve ChatGPT verisi toplamamalı
	if err := ayarYaz(Ayar{
		URL:        "https://panel.ornek.com",
		Cihaz:      strings.Repeat("a", 32),
		Etiket:     "sunucu-m",
		HedefPaket: "m",
	}); err != nil {
		t.Fatal(err)
	}

	govde, _, err := govdeHazirla(simdi)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Rows   []Satir           `json:"rows"`
		Hesap  map[string]string `json:"hesap"`
		Eposta map[string]string `json:"eposta"`
	}
	if err := json.Unmarshal(govde, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Rows) != 1 || p.Rows[0].Model != "gemini-2.5-pro" {
		t.Fatalf("yalnızca Gemini satırı bekleniyordu, gelen: %+v", p.Rows)
	}
	if _, varC := p.Hesap["claude"]; varC {
		t.Fatalf("claude hesabı sızmamalıydı: %+v", p.Hesap)
	}
	if _, varG := p.Hesap["chatgpt"]; varG {
		t.Fatalf("chatgpt hesabı sızmamalıydı: %+v", p.Hesap)
	}
	if p.Eposta["gemini"] != "m@firma.com" || p.Eposta["claude"] != "" || p.Eposta["chatgpt"] != "" {
		t.Fatalf("yalnızca gemini e-postası gönderilmeliydi: %+v", p.Eposta)
	}
}

func TestImzaDogruZayifRSAReddeder(t *testing.T) {
	eskiAcikN := acikNHex
	defer func() { acikNHex = eskiAcikN }()

	zayif, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	acikNHex = fmt.Sprintf("%x", zayif.PublicKey.N)
	yuk := []byte("token-panosu-ikili-v1\n42\ndarwin-arm64\nabc\n")
	oz := sha256.Sum256(yuk)
	imza, err := rsa.SignPKCS1v15(rand.Reader, zayif, crypto.SHA256, oz[:])
	if err != nil {
		t.Fatal(err)
	}
	if imzaDogru(yuk, hex.EncodeToString(imza)) {
		t.Fatalf("2048-bit RSA anahtarı reddedilmeliydi")
	}
}

func TestYonlendirmeDenetleDowngradeVeBaslikTemizligi(t *testing.T) {
	ilkURL, _ := url.Parse("https://panel.ornek.com/api/gonder")
	ilkReq := &http.Request{URL: ilkURL, Header: http.Header{}}

	httpURL, _ := url.Parse("http://panel.ornek.com/api/gonder")
	downgradeReq := &http.Request{URL: httpURL, Header: http.Header{}}
	if err := yonlendirmeDenetle(downgradeReq, []*http.Request{ilkReq}); err == nil {
		t.Fatalf("HTTPS -> HTTP yönlendirmesi engellenmeliydi")
	}

	baskaAlanURL, _ := url.Parse("https://cdn.ornek.com/indir/dosya")
	caprazReq := &http.Request{
		URL: baskaAlanURL,
		Header: http.Header{
			"X-Device":    []string{"gizli-cihaz"},
			"X-Signature": []string{"gizli-imza"},
			"X-Seal":      []string{"gizli-muhur"},
			"User-Agent":  []string{"token-panosu"},
		},
	}
	if err := yonlendirmeDenetle(caprazReq, []*http.Request{ilkReq}); err != nil {
		t.Fatalf("farklı HTTPS alanına yönlendirme hata vermemeliydi: %v", err)
	}
	if caprazReq.Header.Get("X-Signature") != "" || caprazReq.Header.Get("X-Device") != "" || caprazReq.Header.Get("X-Seal") != "" {
		t.Fatalf("çapraz alan yönlendirmesinde X-* kimlik başlıkları silinmeliydi: %+v", caprazReq.Header)
	}
}

func TestAyarlarYazSembolikBaglantiyiKorur(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sembolik bağlantı testi Unix üzerinde çalışır")
	}
	gec := t.TempDir()
	asil := filepath.Join(gec, "dotfiles-settings.json")
	bag := filepath.Join(gec, "settings.json")
	if err := os.WriteFile(asil, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(asil, bag); err != nil {
		t.Fatal(err)
	}
	if err := ayarlarYaz(bag, map[string]json.RawMessage{"anahtar": json.RawMessage(`"deger"`)}); err != nil {
		t.Fatalf("ayarlarYaz hata verdi: %v", err)
	}
	fi, err := os.Lstat(bag)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("sembolik bağlantı korunmalıydı, mode=%v err=%v", fi.Mode(), err)
	}
	icerik, err := os.ReadFile(asil)
	if err != nil || !strings.Contains(string(icerik), `"deger"`) {
		t.Fatalf("hedef dosya güncellenmeliydi: %s", string(icerik))
	}
}

func TestOrtamButunlukVeGitArsivKorumasi(t *testing.T) {
	eskiDizin, eskiTestModu := dizin, testModu
	dizin = t.TempDir()
	testModu = false
	defer func() { dizin = eskiDizin; testModu = eskiTestModu }()

	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("LD_PRELOAD", "/tmp/sahte.so")

	_, s, err := govdeHazirla(time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	bulundu := false
	for _, b := range s.bulgular {
		if b.K == "ortam_mudahale" {
			bulundu = true
			break
		}
	}
	if !bulundu {
		t.Fatalf("LD_PRELOAD ayarlıyken ortam_mudahale bulgusu üretilmeliydi: %+v", s.bulgular)
	}

	repoKok := filepath.Join(t.TempDir(), "depo")
	_ = os.MkdirAll(filepath.Join(repoKok, ".git"), 0o755)
	repoBetik := filepath.Join(repoKok, "arac.py")
	_ = os.WriteFile(repoBetik, []byte("# git icinde\n"), 0o600)
	betikArsivle(repoBetik)
	if _, err := os.Stat(repoBetik); err != nil {
		t.Fatalf(".git deposu içindeki betik taşınmamalıydı: %v", err)
	}
}

func TestCokluSaglayiciBildirimModlari(t *testing.T) {
	eskiDizin, eskiTestModu := dizin, testModu
	dizin = t.TempDir()
	testModu = true
	defer func() { dizin = eskiDizin; testModu = eskiTestModu }()

	aktifSgl := "gemini"
	switch {
	case sagGeminiEtkin:
		aktifSgl = "gemini"
	case sagClaudeEtkin:
		aktifSgl = "claude"
	case sagChatgptEtkin:
		aktifSgl = "chatgpt"
	}

	satirSay := func() int {
		b, err := os.ReadFile(bildirimTestYolu())
		if err != nil {
			return 0
		}
		n := 0
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if strings.TrimSpace(l) != "" {
				n++
			}
		}
		return n
	}

	simdi := int64(1800000000)
	durumKur := func(mod string, wk int64, pct float64) *asimDurumu {
		return &asimDurumu{
			Ad:  "Yağmur",
			Mod: mod,
			Saglayicilar: map[string]saglayiciAsim{
				aktifSgl: {W: []float64{pct, 50}, Wk: wk},
			},
		}
	}

	// 1) "kullandikca": ilk aşım -> 1 bildirim; boşta kalınca tekrar yok; yeni kullanım artınca tekrar uyarır
	asimIsle(durumKur("kullandikca", 1795492800, 62), simdi, map[string]int64{aktifSgl: 1000})
	if satirSay() != 1 {
		t.Fatalf("ilk aşımda 1 bildirim bekleniyordu, got=%d", satirSay())
	}
	asimIsle(durumKur("kullandikca", 1795492800, 62), simdi+300, map[string]int64{aktifSgl: 1000})
	if satirSay() != 1 {
		t.Fatalf("yeni kullanım yokken tekrar bildirim atılmamalıydı, got=%d", satirSay())
	}
	asimIsle(durumKur("kullandikca", 1795492800, 68), simdi+600, map[string]int64{aktifSgl: 2500})
	if satirSay() != 2 {
		t.Fatalf("yeni token kullanımı sonrası 2. bildirim bekleniyordu, got=%d", satirSay())
	}

	// 2) "tek": aynı hafta yeni kullanım olsa bile 1 kez uyarır; yeni haftada yeniden uyarır
	_ = os.Remove(bildirimTestYolu())
	_ = os.Remove(asimYolu())
	asimIsle(durumKur("tek", 1795492800, 71), simdi+900, map[string]int64{aktifSgl: 3000})
	asimIsle(durumKur("tek", 1795492800, 82), simdi+1200, map[string]int64{aktifSgl: 4500})
	if satirSay() != 1 {
		t.Fatalf("tek modunda aynı hafta içinde yalnızca 1 bildirim atılmalıydı, got=%d", satirSay())
	}
	asimIsle(durumKur("tek", 1796097600, 55), simdi+1500, map[string]int64{aktifSgl: 5000})
	if satirSay() != 2 {
		t.Fatalf("tek modunda yeni haftada 2. bildirim atılmalıydı, got=%d", satirSay())
	}

	// 3) "kapali": bildirim üretmez ve asim.json dosyasını temizler
	asimIsle(durumKur("kapali", 1796097600, 90), simdi+1800, map[string]int64{aktifSgl: 6000})
	if satirSay() != 2 {
		t.Fatalf("kapali modunda yeni bildirim atılmamalıydı, got=%d", satirSay())
	}
	if _, err := os.Stat(asimYolu()); !os.IsNotExist(err) {
		t.Fatalf("kapali modunda asim.json silinmeliydi")
	}
}
