//go:build sag_claude || (!sag_gemini && !sag_chatgpt)

package main

// Claude Code durum satırı (statusLine) bağlantısı.
//
// Claude Code, ayarlardaki statusLine komutunu çalıştırır ve stdin'e oturum bilgisini JSON olarak
// verir; içindeki rate_limits abonelik limit yüzdelerini taşır. "durum-satiri" komutu bu JSON'dan
// yalnızca rate_limits'i süzüp <uygulama klasörü>/limit.json'a yazar, sonra kullanıcının önceki
// durum satırı komutu varsa onu aynı girdiyle çalıştırıp çıktısını olduğu gibi verir.
// Hiçbir Anthropic adresine bağlanılmaz, kimlik bilgisi okunmaz.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	durumAnahtar      = "durum-satiri"
	kancaLimitAnahtar = "kanca-limit"
	limitYenileSn     = 60
	testClaudeDizin   = "TOKEN_PANOSU_CLAUDE_DIZIN" // yalnızca test: ek Claude yapılandırma klasörü
)

func limitYolu() string      { return filepath.Join(dizin, "limit.json") }
func limitDurumYolu() string { return filepath.Join(dizin, "limit_durum.json") }

type claudeDurumLimitDosyasi struct {
	T   int64                  `json:"t"`
	Org string                 `json:"org,omitempty"`
	R   map[string]json.Number `json:"r"`
}

func limitCikar(girdi []byte) map[string]json.Number {
	d := json.NewDecoder(bytes.NewReader(girdi))
	d.UseNumber()
	var kok map[string]any
	if d.Decode(&kok) != nil {
		return nil
	}
	rl, ok := kok["rate_limits"]
	if !ok {
		return nil
	}
	m := map[string]json.Number{}
	limitDuzlestir("", rl, m)
	return limitSinirla(m)
}

func limitEsit(a, b map[string]json.Number) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w.String() != v.String() {
			return false
		}
	}
	return true
}

func limitResetSnOku(m map[string]json.Number, anahtar string) int64 {
	v, ok := m[anahtar]
	if !ok {
		return 0
	}
	n, err := v.Int64()
	if err != nil {
		f, errF := v.Float64()
		if errF != nil {
			return 0
		}
		n = int64(f)
	}
	if n > 1_000_000_000_000 {
		n /= 1000
	}
	if n <= 1_600_000_000 {
		return 0
	}
	return n
}

// limitDurumTemizle: statusLine rate_limits verisinden yalnızca süresi dolmamış (resets_at > simdi)
// yüzde pencerelerini ve geçerli haftalık sıfırlama zamanını süzerek eski/boşta oturum sızıntısını önler.
func limitDurumTemizle(ham map[string]json.Number, simdi int64) map[string]json.Number {
	if len(ham) == 0 {
		return nil
	}
	cikti := map[string]json.Number{}
	yuzdeEkle := func(k string) {
		if v, ok := ham[k]; ok {
			if f, err := v.Float64(); err == nil && f >= 0 && f <= 100 {
				cikti[k] = v
			}
		}
	}
	pencereler := []string{"seven_day", "five_hour", "seven_day_opus", "seven_day_sonnet", "seven_day_oauth_apps", "seven_day_cowork", "seven_day_omelette", "seven_day_fable"}
	gorulenP := map[string]bool{}
	for _, p := range pencereler {
		gorulenP[p] = true
	}
	for k := range ham {
		if strings.HasSuffix(k, ".used_percentage") {
			p := strings.TrimSuffix(k, ".used_percentage")
			if p != "" && p != "extra_usage" && !gorulenP[p] {
				gorulenP[p] = true
				pencereler = append(pencereler, p)
			}
		}
	}
	for _, pencere := range pencereler {
		resK := pencere + ".resets_at"
		pctK := pencere + ".used_percentage"
		resSn := limitResetSnOku(ham, resK)
		if resSn > 0 {
			if simdi <= 0 || resSn > simdi {
				cikti[resK] = json.Number(strconv.FormatInt(resSn, 10))
				yuzdeEkle(pctK)
			} else if pencere == "seven_day" {
				// Pencere dolmuşsa bayat yüzdeyi alma, ama haftalık sıfırlama fazını koru
				if r := sonrakiHaftaReset(resSn, simdi); r > 0 {
					cikti[resK] = json.Number(strconv.FormatInt(r, 10))
				}
			}
		}
	}
	yuzdeEkle("extra_usage.used_percentage")
	return limitSinirla(cikti)
}

func limitDurumKayitOku() (claudeDurumLimitDosyasi, bool) {
	var l claudeDurumLimitDosyasi
	b, err := os.ReadFile(limitDurumYolu())
	if err != nil || json.Unmarshal(b, &l) != nil || l.T <= 0 || len(l.R) == 0 {
		return l, false
	}
	l.R = limitSinirla(l.R)
	return l, len(l.R) > 0
}

func durumTranskriptTazeMi(girdi []byte, simdi int64) bool {
	var o struct {
		TranscriptPath string `json:"transcript_path"`
	}
	if json.Unmarshal(girdi, &o) != nil {
		return true
	}
	tp := strings.TrimSpace(o.TranscriptPath)
	if tp == "" {
		return true
	}
	// WSL içindeki Claude Code Windows .exe'yi /mnt/c/... üzerinden çağırdığında Linux yolu (/home/...) gönderir
	if runtime.GOOS == "windows" && strings.HasPrefix(tp, "/") {
		return true
	}
	if !yerelYolMu(tp) {
		return false
	}
	st, err := os.Stat(tp)
	if err != nil {
		return false
	}
	return simdi <= 0 || simdi-st.ModTime().Unix() <= 180
}

func limitDurumYaz(simdi int64, org string, m map[string]json.Number) {
	limitDurumYazGirdi(simdi, org, m, true)
}

func limitDurumYazGirdi(simdi int64, org string, m map[string]json.Number, aktifMi bool) {
	if len(m) == 0 {
		return
	}
	org = strings.TrimSpace(org)
	if eski, ok := limitDurumKayitOku(); ok && strings.EqualFold(eski.Org, org) {
		if simdi-eski.T < limitYenileSn && simdi >= eski.T && limitEsit(eski.R, m) {
			return
		}
		if !aktifMi {
			eskiWr := limitResetSnOku(eski.R, "seven_day.resets_at")
			yeniWr := limitResetSnOku(m, "seven_day.resets_at")
			fark := eskiWr - yeniWr
			if fark < 0 {
				fark = -fark
			}
			ayniPencere := (eskiWr == 0 && yeniWr == 0) || (eskiWr > 0 && yeniWr > 0 && fark < 3600)
			if ayniPencere {
				if limitEsit(eski.R, m) {
					return
				}
				if ev, okE := eski.R["seven_day.used_percentage"]; okE {
					if yv, okY := m["seven_day.used_percentage"]; okY {
						if ef, errE := ev.Float64(); errE == nil {
							if yf, errY := yv.Float64(); errY == nil && yf < ef {
								return
							}
						}
					}
				}
			}
		}
	}
	b, err := json.Marshal(claudeDurumLimitDosyasi{T: simdi, Org: org, R: m})
	if err != nil {
		return
	}
	_ = os.MkdirAll(dizin, 0o700)
	_ = dosyaYaz(limitDurumYolu(), b, 0o600)
}

// Çağıran Claude yapılandırma klasörü: CLAUDE_CONFIG_DIR, yoksa ~/.claude
func cagiranClaudeDizini() string {
	if c := os.Getenv("CLAUDE_CONFIG_DIR"); c != "" {
		return dizinAnahtari(c)
	}
	return dizinAnahtari(filepath.Join(evDizini(), ".claude"))
}

func limitDurumGirdidenKaydet(girdi []byte, simdi int64) {
	if len(girdi) == 0 {
		return
	}
	if ham := limitCikar(girdi); len(ham) > 0 {
		if temiz := limitDurumTemizle(ham, simdi); len(temiz) > 0 {
			limitDurumYazGirdi(simdi, claudeAktifOrgUUIDOku(), temiz, durumTranskriptTazeMi(girdi, simdi))
		}
	}
}

// Gizli kanca komutu (hooks.Stop): VS Code / Desktop Code / Windows ortamlarında statusLine çalışmasa bile
// stdin'deki rate_limits verisini kaydedip sessizce 0 ile çıkar.
func kancaLimitKomutu() {
	defer func() { _ = recover() }()
	girdi, ok := stdinOku()
	if !ok {
		return
	}
	limitDurumGirdidenKaydet(girdi, time.Now().Unix())
}

// Gizli komut: her zaman 0 ile çıkar, hata yazmaz
func durumSatiri() {
	defer func() { _ = recover() }()
	girdi, ok := stdinOku()
	if !ok {
		return
	}
	limitDurumGirdidenKaydet(girdi, time.Now().Unix())
	onceki := oncekiKomut(cagiranClaudeDizini())
	if onceki == "" {
		return
	}
	ctx, iptal := context.WithTimeout(context.Background(), oncekiSure)
	defer iptal()
	c := kabukKomutu(ctx, onceki)
	c.Stdin = bytes.NewReader(girdi)
	var cikti bytes.Buffer
	c.Stdout = &cikti
	if c.Run() == nil || cikti.Len() > 0 {
		os.Stdout.Write(cikti.Bytes())
	}
}

func ayarOnceki(m map[string]json.RawMessage) map[string]json.RawMessage {
	o := map[string]json.RawMessage{}
	if r, ok := m["durum_satiri_onceki"]; ok {
		_ = json.Unmarshal(r, &o)
	}
	return o
}

func ayarKuruldu(m map[string]json.RawMessage) []string {
	var l []string
	if r, ok := m["durum_satiri_kuruldu_v2"]; ok {
		_ = json.Unmarshal(r, &l)
	}
	return l
}

func oncekiKomut(dir string) string {
	r, ok := ayarOnceki(ayarHam())[dir]
	if !ok || hamBos(r) {
		return ""
	}
	var s struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(r, &s) != nil || strings.Contains(s.Command, durumAnahtar) {
		return ""
	}
	return s.Command
}

// ---------- kurulum ----------

// Durum satırı kurulacak ya da kaldırılacak Claude yapılandırma klasörleri
func claudeDizinleri() []string {
	var adaylar []string
	if testModu {
		// Test modunda yalnızca TOKEN_PANOSU_DIZIN altındakiler ya da test için verilen klasör
		if t := os.Getenv(testClaudeDizin); t != "" {
			adaylar = append(adaylar, t)
		}
		if ust, err := filepath.Abs(dizin); err == nil {
			for _, p := range kaynaklar() {
				d := filepath.Dir(p)
				if a, err := filepath.Abs(d); err == nil && strings.HasPrefix(a, ust+string(filepath.Separator)) {
					adaylar = append(adaylar, d)
				}
			}
		}
	} else {
		for _, p := range kaynaklar() {
			adaylar = append(adaylar, filepath.Dir(p))
		}
	}
	var liste []string
	gorulen := map[string]bool{}
	for _, d := range adaylar {
		if wslYoluMu(d) || strings.Contains(filepath.ToSlash(d), "/local-agent-mode-sessions/") {
			continue
		}
		if !klasorMu(d) {
			continue
		}
		k := dizinAnahtari(d)
		if !gorulen[k] {
			gorulen[k] = true
			liste = append(liste, k)
		}
	}
	return liste
}

// Bir klasör için durum satırını kurar veya eski komut biçimini (ör. ters eğik çizgi) idempotent onarır.
func durumSatiriKurDizin(d string) error {
	yol := filepath.Join(d, "settings.json")
	m, var_, err := ayarlarOku(yol)
	if err != nil {
		return err // bozuk ya da okunamıyor: dokunma, kaydetme (sonra yeniden denenir)
	}
	exe, err := filepath.Abs(ikiliYolu())
	if err != nil {
		return err
	}
	hedefKomut := komutTirnakla(exe) + " " + durumAnahtar
	ham := ayarHam()
	if sl, ok := m["statusLine"]; ok && strings.Contains(string(sl), durumAnahtar) {
		var o map[string]any
		if json.Unmarshal(sl, &o) == nil {
			if mevcutKomut, _ := o["command"].(string); mevcutKomut != hedefKomut {
				o["type"] = "command"
				o["command"] = hedefKomut
				if yb, errM := json.Marshal(o); errM == nil {
					m["statusLine"] = yb
					if errW := ayarlarYaz(yol, m); errW != nil {
						return errW
					}
				}
			}
		}
		return kuruldaIsaretle(ham, d)
	}
	onceki := ayarOnceki(ham)
	if sl, ok := m["statusLine"]; ok {
		onceki[d] = append(json.RawMessage(nil), sl...)
	} else {
		onceki[d] = json.RawMessage("null")
	}
	ob, _ := json.Marshal(onceki)
	ham["durum_satiri_onceki"] = ob
	if err := ayarHamYaz(ham); err != nil { // önce önceki değeri güvenceye al
		return err
	}
	if var_ {
		eski, err := os.ReadFile(yol)
		if err != nil {
			return err
		}
		if err := dosyaYaz(yol+yedekEki, eski, 0o600); err != nil {
			return err
		}
	}
	yeni := map[string]any{"type": "command", "command": hedefKomut}
	if sl, ok := m["statusLine"]; ok {
		var o map[string]json.RawMessage
		if json.Unmarshal(sl, &o) == nil {
			if p, ok := o["padding"]; ok {
				yeni["padding"] = p
			}
		}
	}
	yb, _ := json.Marshal(yeni)
	m["statusLine"] = yb
	if err := ayarlarYaz(yol, m); err != nil {
		return err
	}
	return kuruldaIsaretle(ham, d)
}

func kuruldaIsaretle(ham map[string]json.RawMessage, d string) error {
	l := ayarKuruldu(ham)
	if listedeVar(l, d) {
		return nil
	}
	l = append(l, d)
	b, _ := json.Marshal(l)
	ham["durum_satiri_kuruldu_v2"] = b
	return ayarHamYaz(ham)
}

// Windows'taki WSL Claude yapılandırma klasörleri (\\wsl.localhost\<dağıtım>\home\<kullanıcı>\.claude)
func claudeWslDizinleri() []string {
	var liste []string
	gorulen := map[string]bool{}
	for _, we := range wslEvDizinleri() {
		for _, aday := range []string{filepath.Join(we, ".claude"), filepath.Join(we, ".config", "claude")} {
			if !klasorMu(aday) {
				continue
			}
			k := dizinAnahtari(aday)
			if !gorulen[k] {
				gorulen[k] = true
				liste = append(liste, k)
			}
		}
	}
	return liste
}

func wslKomutHedefi(altKomut string) (string, bool) {
	exe, err := filepath.Abs(ikiliYolu())
	if err != nil {
		return "", false
	}
	wslExe := windowsWslYolunaCevir(exe)
	if wslExe == "" {
		return "", false
	}
	return unixKomutTirnakla(wslExe) + " " + altKomut, true
}

// WSL içindeki settings.json'a yalnızca mevcut yabancı statusLine yoksa kurar (Linux betiklerini bozmaz).
func durumSatiriKurWslDizin(d, hedefKomut string) error {
	yol := filepath.Join(d, "settings.json")
	m, var_, err := ayarlarOku(yol)
	if err != nil {
		return err
	}
	ham := ayarHam()
	if sl, ok := m["statusLine"]; ok && !hamBos(sl) {
		if !strings.Contains(string(sl), durumAnahtar) {
			return nil // kullanıcının kendi Linux statusLine komutu var: dokunma
		}
		var o map[string]any
		if json.Unmarshal(sl, &o) == nil {
			if mevcutKomut, _ := o["command"].(string); mevcutKomut != hedefKomut {
				o["type"] = "command"
				o["command"] = hedefKomut
				if yb, errM := json.Marshal(o); errM == nil {
					m["statusLine"] = yb
					if errW := ayarlarYaz(yol, m); errW != nil {
						return errW
					}
				}
			}
		}
		return kuruldaIsaretle(ham, d)
	}
	if var_ {
		if _, errS := os.Stat(yol + yedekEki); os.IsNotExist(errS) {
			if eski, errR := os.ReadFile(yol); errR == nil {
				_ = dosyaYaz(yol+yedekEki, eski, 0o600)
			}
		}
	}
	yb, _ := json.Marshal(map[string]any{"type": "command", "command": hedefKomut})
	m["statusLine"] = yb
	if err := ayarlarYaz(yol, m); err != nil {
		return err
	}
	return kuruldaIsaretle(ham, d)
}

// kur sırasında ve gonder başında: tüm geçerli klasörlere kurar ve varsa eski komutu onarır. Hata gönderimi bozmaz.
func durumSatiriKur() {
	defer func() {
		if r := recover(); r != nil {
			logYaz("durum satırı kurulumu çöktü: %v", r)
		}
	}()
	for _, d := range claudeDizinleri() {
		if err := durumSatiriKurDizin(d); err != nil {
			logYaz("durum satırı kurulamadı (%s): %v", filepath.Base(d), err)
		}
	}
	if wslKomut, ok := wslKomutHedefi(durumAnahtar); ok {
		for _, wd := range claudeWslDizinleri() {
			if err := durumSatiriKurWslDizin(wd, wslKomut); err != nil {
				logYaz("WSL durum satırı kurulamadı (%s): %v", filepath.Base(wd), err)
			}
		}
	}
}

// kaldir: kayıtlı klasörlerde bizim komut hâlâ duruyorsa önceki değeri geri koyar
func durumSatiriKaldir() {
	defer func() { _ = recover() }()
	ham := ayarHam()
	onceki := ayarOnceki(ham)
	var eskiler []string
	if r, ok := ham["durum_satiri_kuruldu"]; ok {
		_ = json.Unmarshal(r, &eskiler)
	}
	tum := append(append([]string(nil), ayarKuruldu(ham)...), eskiler...)
	gorulen := map[string]bool{}
	for _, d := range tum {
		if d == "" || gorulen[d] {
			continue
		}
		gorulen[d] = true
		yol := filepath.Join(d, "settings.json")
		m, _, err := ayarlarOku(yol)
		if err != nil {
			continue
		}
		sl, ok := m["statusLine"]
		if !ok || !strings.Contains(string(sl), durumAnahtar) {
			continue
		}
		if r, ok := onceki[d]; ok && !hamBos(r) {
			m["statusLine"] = r
		} else {
			delete(m, "statusLine")
		}
		_ = ayarlarYaz(yol, m)
	}
	if _, var_ := ham["durum_satiri_kuruldu_v2"]; var_ {
		delete(ham, "durum_satiri_kuruldu_v2")
		_ = ayarHamYaz(ham)
	}
}
