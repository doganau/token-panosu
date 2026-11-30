//go:build sag_claude || (!sag_gemini && !sag_chatgpt)

package main

// Claude Code UserPromptSubmit kanca yönetimi (sürüm 17+).
// Limit aşımı değerlendirmesi, tek/kullandikca/kapali modları ve masaüstü bildirimi uyari_genel.go içindedir.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	uyariAnahtar  = "uyari"
	uyariYedekEki = ".token-panosu-uyari-yedek"
	uyariOlay     = "UserPromptSubmit"
)

// Claude Code kancası: her zaman hemen ve 0 ile çıkar, çıktı vermez
func uyariKomutu() {
	defer func() { _ = recover() }()
	_, _ = stdinOku() // kancanın girdisi okunup atılır
	a, ok := asimOku()
	simdi := time.Now().Unix()
	if !ok || a.Mod == "kapali" || a.Mod == "tek" || simdi-a.T > uyariEskime || a.T > simdi+300 {
		return
	}
	if _, clVar := a.Saglayicilar["claude"]; !clVar {
		return
	}
	if b, err := os.ReadFile(uyariSonYolu()); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && simdi-n >= 0 && simdi-n < uyariAralik {
			return
		}
	}
	_ = os.WriteFile(uyariSonYolu(), []byte(strconv.FormatInt(simdi, 10)), 0o600)
	exe, err := os.Executable()
	if err != nil {
		return
	}
	c := exec.Command(exe, uyariGosterAnahtar, "claude")
	c.Stdin, c.Stdout, c.Stderr = nil, nil, nil
	if c.Start() == nil {
		_ = c.Process.Release() // beklenmez: Claude isteği hemen devam eder
	}
}

// ---------- kancanın kurulumu (settings.json içindeki hooks.UserPromptSubmit) ----------

func bizimKancaMi(komut string) bool {
	k := strings.TrimSpace(komut)
	return strings.Contains(k, "token-panosu") && strings.HasSuffix(k, " "+uyariAnahtar)
}

// hooks.UserPromptSubmit listesinde bizim kancamız var mı; varsa çıkarılmış listeyi de döndürür
func kancaAyikla(liste []any) (bulundu bool, kalan []any) {
	for _, e := range liste {
		grup, ok := e.(map[string]any)
		if !ok {
			kalan = append(kalan, e)
			continue
		}
		ic, _ := grup["hooks"].([]any)
		var yeniIc []any
		for _, h := range ic {
			if hm, ok := h.(map[string]any); ok {
				if k, _ := hm["command"].(string); bizimKancaMi(k) {
					bulundu = true
					continue
				}
			}
			yeniIc = append(yeniIc, h)
		}
		if len(ic) > 0 && len(yeniIc) == 0 {
			continue // grupta yalnızca bizim kancamız vardı
		}
		if len(yeniIc) != len(ic) {
			grup["hooks"] = yeniIc
		}
		kalan = append(kalan, grup)
	}
	return
}

func kancaKomutOnar(liste []any, hedefKomut string) (bulundu bool, degisti bool) {
	for _, e := range liste {
		grup, ok := e.(map[string]any)
		if !ok {
			continue
		}
		ic, _ := grup["hooks"].([]any)
		for _, h := range ic {
			hm, ok := h.(map[string]any)
			if !ok {
				continue
			}
			k, _ := hm["command"].(string)
			if !bizimKancaMi(k) {
				continue
			}
			bulundu = true
			if k != hedefKomut {
				hm["command"] = hedefKomut
				degisti = true
			}
		}
	}
	return
}

func uyariKurDizin(d string) error {
	yol := filepath.Join(d, "settings.json")
	m, var_, err := ayarlarOku(yol)
	if err != nil {
		return err // bozuk ya da okunamıyor: dokunma
	}
	hooks := map[string]any{}
	if r, ok := m["hooks"]; ok && !hamBos(r) {
		if json.Unmarshal(r, &hooks) != nil || hooks == nil {
			return os.ErrInvalid // beklenmeyen biçim: dokunma
		}
	}
	var liste []any
	if r, ok := hooks[uyariOlay]; ok && r != nil {
		l, ok := r.([]any)
		if !ok {
			return os.ErrInvalid
		}
		liste = l
	}
	exe, err := filepath.Abs(ikiliYolu())
	if err != nil {
		return err
	}
	hedefKomut := komutTirnakla(exe) + " " + uyariAnahtar
	if bulundu, degisti := kancaKomutOnar(liste, hedefKomut); bulundu {
		if !degisti {
			return nil
		}
		hooks[uyariOlay] = liste
		hb, err := json.Marshal(hooks)
		if err != nil {
			return err
		}
		m["hooks"] = hb
		return ayarlarYaz(yol, m)
	}
	if var_ {
		if _, err := os.Stat(yol + uyariYedekEki); os.IsNotExist(err) {
			eski, err := os.ReadFile(yol)
			if err != nil {
				return err
			}
			if err := dosyaYaz(yol+uyariYedekEki, eski, 0o600); err != nil {
				return err
			}
		}
	}
	liste = append(liste, map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": hedefKomut, "timeout": 10}},
	})
	hooks[uyariOlay] = liste
	hb, err := json.Marshal(hooks)
	if err != nil {
		return err
	}
	m["hooks"] = hb
	return ayarlarYaz(yol, m)
}

func uyariKayitli() []string {
	var l []string
	if r, ok := ayarHam()["uyari_kuruldu"]; ok {
		_ = json.Unmarshal(r, &l)
	}
	return l
}

// kur sırasında ve gonder başında: Claude klasörlerine kancayı kurar ve eski komutu onarır. Hata gönderimi bozmaz.
func uyariKur() {
	defer func() {
		if r := recover(); r != nil {
			logYaz("limit uyarısı kancası kurulumu çöktü: %v", r)
		}
	}()
	kayitli := uyariKayitli()
	degisti := false
	for _, d := range claudeDizinleri() {
		if err := uyariKurDizin(d); err != nil {
			logYaz("limit uyarısı kancası kurulamadı (%s): %v", filepath.Base(d), err)
			continue
		}
		if !listedeVar(kayitli, d) {
			logYaz("limit uyarısı kancası kuruldu: %s", filepath.Base(d))
			kayitli = append(kayitli, d)
			degisti = true
		}
	}
	if degisti {
		ham := ayarHam()
		b, _ := json.Marshal(kayitli)
		ham["uyari_kuruldu"] = b
		_ = ayarHamYaz(ham)
	}
}

// kaldir: kayıtlı klasörlerden bizim kancayı çıkarır, başka kancalara dokunmaz
func uyariKaldir() {
	defer func() { _ = recover() }()
	for _, d := range uyariKayitli() {
		yol := filepath.Join(d, "settings.json")
		m, _, err := ayarlarOku(yol)
		if err != nil {
			continue
		}
		r, ok := m["hooks"]
		if !ok {
			continue
		}
		hooks := map[string]any{}
		if json.Unmarshal(r, &hooks) != nil {
			continue
		}
		l, _ := hooks[uyariOlay].([]any)
		bulundu, kalan := kancaAyikla(l)
		if !bulundu {
			continue
		}
		if len(kalan) == 0 {
			delete(hooks, uyariOlay)
		} else {
			hooks[uyariOlay] = kalan
		}
		if len(hooks) == 0 {
			delete(m, "hooks")
		} else if hb, err := json.Marshal(hooks); err == nil {
			m["hooks"] = hb
		}
		_ = ayarlarYaz(yol, m)
	}
	_ = os.Remove(asimYolu())
}
