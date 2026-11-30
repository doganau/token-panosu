package main

// Sağlayıcıdan bağımsız limit payı aşımı bildirimi (v47+: Claude, Gemini ve ChatGPT).
//
// Bildirim modları (bilgisayar başına sunucudan gelir):
//   - "kullandikca" (varsayılan): pay dolduğunda bir kez uyarır; kullanıcı o sağlayıcıda yeni kullanım
//     yaptıkça her gönderimde (ve Claude Code'da her istekte) yeniden uyarır.
//   - "tek": aynı haftalık pencere içinde her sağlayıcı/havuz için en fazla bir kez uyarır.
//   - "kapali": bu bilgisayara limit aşımı bildirimi göstermez ve yerel aşım önbelleğini temizler.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	uyariGosterAnahtar = "_uyari-goster"
	uyariEskime        = 30 * 60 // asim.json bundan eskiyse kanca tetiklenmez
	uyariAralik        = 10      // Claude kancası art arda en fazla 10 sn'de bir gösterir
	uyariGonderAralik  = 60      // "kullandikca" modunda gönderim döngüsü ile kanca çakışmasını önler
)

func asimYolu() string          { return filepath.Join(dizin, "asim.json") }
func uyariSonYolu() string      { return filepath.Join(dizin, "uyari_son") }
func uyariTekYolu() string      { return filepath.Join(dizin, "uyari_tek.json") }
func uyariKullanimYolu() string { return filepath.Join(dizin, "uyari_kullanim.json") }

var uyariSaglayiciSirasi = []string{"claude", "gemini", "chatgpt"}

func asimModTemizle(mod string) string {
	switch strings.ToLower(strings.TrimSpace(mod)) {
	case "tek":
		return "tek"
	case "kapali":
		return "kapali"
	default:
		return "kullandikca"
	}
}

func asimSaglayiciAcik(sgl string) bool {
	switch sgl {
	case "claude":
		return etkinPaketteVar('c')
	case "chatgpt":
		return etkinPaketteVar('g')
	case "gemini":
		return etkinPaketteVar('m')
	default:
		return false
	}
}

func asimCiftGecerli(x []float64) bool {
	return len(x) == 2 && x[0] >= 0 && x[0] <= 1000 && x[1] >= 0 && x[1] <= 100
}

func asimGecerli(a *asimDurumu) bool {
	if a == nil {
		return false
	}
	a.Mod = asimModTemizle(a.Mod)
	if a.Mod == "kapali" {
		return false
	}
	a.Ad = bildirimTemizle(a.Ad, 40)
	if !asimCiftGecerli(a.W) {
		a.W = nil
	}
	if !asimCiftGecerli(a.F) {
		a.F = nil
	}
	temiz := map[string]saglayiciAsim{}
	for sgl, sv := range a.Saglayicilar {
		if !asimSaglayiciAcik(sgl) {
			continue
		}
		var out saglayiciAsim
		if asimCiftGecerli(sv.W) {
			out.W = sv.W
		}
		if asimCiftGecerli(sv.F) {
			out.F = sv.F
		}
		if sv.Wk > 0 {
			out.Wk = sv.Wk
		}
		if out.W != nil || out.F != nil {
			temiz[sgl] = out
		}
	}
	if len(temiz) == 0 && (a.W != nil || a.F != nil) && asimSaglayiciAcik("claude") {
		temiz["claude"] = saglayiciAsim{W: a.W, F: a.F, Wk: a.Wk}
	}
	a.Saglayicilar = temiz
	if cl, ok := temiz["claude"]; ok {
		a.W, a.F, a.Wk = cl.W, cl.F, cl.Wk
	} else {
		a.W, a.F, a.Wk = nil, nil, 0
	}
	return len(a.Saglayicilar) > 0
}

func asimOku() (*asimDurumu, bool) {
	b, err := os.ReadFile(asimYolu())
	if err != nil {
		return nil, false
	}
	var a asimDurumu
	if json.Unmarshal(b, &a) != nil || !asimGecerli(&a) {
		return nil, false
	}
	return &a, true
}

func uyariSonZamanOku() int64 {
	b, err := os.ReadFile(uyariSonYolu())
	if err != nil {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func tekKayitOku() map[string]int64 {
	m := map[string]int64{}
	if b, err := os.ReadFile(uyariTekYolu()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func tekKayitYaz(m map[string]int64, simdi int64) {
	temiz := make(map[string]int64, len(m))
	for k, t := range m {
		if simdi <= 0 || simdi-t <= 14*86400 {
			temiz[k] = t
		}
	}
	b, err := json.Marshal(temiz)
	if err != nil {
		return
	}
	_ = dosyaYaz(uyariTekYolu(), b, 0o600)
}

func kullanimKayitOku() map[string]int64 {
	m := map[string]int64{}
	if b, err := os.ReadFile(uyariKullanimYolu()); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func kullanimKayitYaz(m map[string]int64) {
	if len(m) == 0 {
		return
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	_ = dosyaYaz(uyariKullanimYolu(), b, 0o600)
}

func uyariHavuzAnahtarlari(sgl string, sv saglayiciAsim, simdi int64) []string {
	wk := sv.Wk
	if wk <= 0 {
		wk = simdi / (7 * 86400)
	}
	var keys []string
	if sv.W != nil {
		keys = append(keys, fmt.Sprintf("%s:w:%d", sgl, wk))
	}
	if sv.F != nil {
		keys = append(keys, fmt.Sprintf("%s:f:%d", sgl, wk))
	}
	return keys
}

func saglayiciGorunenAd(sgl string) string {
	switch sgl {
	case "gemini":
		return "Gemini"
	case "chatgpt":
		return "ChatGPT"
	default:
		return "Claude"
	}
}

func uyariMetniSaglayici(ad, mod, sgl string, s saglayiciAsim) (string, string) {
	sAd := saglayiciGorunenAd(sgl)
	baslik := sAd + " limit payın doldu"
	if ad != "" {
		baslik = ad + ": " + baslik
	}
	var parca []string
	f := func(x float64) string { return strconv.FormatFloat(x, 'f', 1, 64) }
	if s.W != nil {
		parca = append(parca, fmt.Sprintf("Haftalık: %%%s kullandın, hakkın %%%s.", f(s.W[0]), f(s.W[1])))
	}
	if s.F != nil {
		parca = append(parca, fmt.Sprintf("Fable: %%%s kullandın, hakkın %%%s.", f(s.F[0]), f(s.F[1])))
	}
	if asimModTemizle(mod) == "tek" {
		parca = append(parca, "Bu hafta için tek seferlik uyarıdır.")
	} else {
		parca = append(parca, "Kullanmaya devam ettikçe bu uyarı tekrar gelir.")
	}
	return baslik, strings.Join(parca, " ")
}

func uyariMetni(a *asimDurumu) (string, string) {
	if a == nil {
		return "", ""
	}
	mod := asimModTemizle(a.Mod)
	if cl, ok := a.Saglayicilar["claude"]; ok {
		return uyariMetniSaglayici(a.Ad, mod, "claude", cl)
	}
	for _, sgl := range uyariSaglayiciSirasi {
		if sv, ok := a.Saglayicilar[sgl]; ok {
			return uyariMetniSaglayici(a.Ad, mod, sgl, sv)
		}
	}
	return uyariMetniSaglayici(a.Ad, mod, "claude", saglayiciAsim{W: a.W, F: a.F, Wk: a.Wk})
}

func uyariBildirSaglayici(a *asimDurumu, sgl string) {
	sv, ok := a.Saglayicilar[sgl]
	if !ok {
		return
	}
	baslik, metin := uyariMetniSaglayici(a.Ad, a.Mod, sgl, sv)
	if testModu {
		_ = bildirimTestYaz(0, baslik, metin)
		return
	}
	if err := bildirimGoster(baslik, metin); err != nil {
		logYaz("limit uyarısı gösterilemedi (%s): %v", sgl, err)
	}
}

// Gönderim cevabını işler: pay doluysa ayarlı bildirim moduna göre uyarır (kullandikca / tek / kapali).
func asimIsle(a *asimDurumu, simdi int64, kullanim map[string]int64) {
	onceKullanim := kullanimKayitOku()
	if len(kullanim) > 0 {
		kullanimKayitYaz(kullanim)
	}
	once, onceVardi := asimOku()
	if !asimGecerli(a) {
		if onceVardi {
			logYaz("limit payı uyarısı kalktı")
		}
		_ = os.Remove(asimYolu())
		return
	}
	a.T = simdi
	b, err := json.Marshal(a)
	if err != nil {
		return
	}
	_ = dosyaYaz(asimYolu(), b, 0o600)

	tekHarita := tekKayitOku()
	tekDegisti := false
	sonUyar := uyariSonZamanOku()
	bildirilen := false

	for _, sgl := range uyariSaglayiciSirasi {
		sv, var_ := a.Saglayicilar[sgl]
		if !var_ {
			continue
		}
		if a.Mod == "tek" {
			anahtarlar := uyariHavuzAnahtarlari(sgl, sv, simdi)
			yeniVar := false
			for _, k := range anahtarlar {
				if tekHarita[k] == 0 {
					yeniVar = true
					break
				}
			}
			if !yeniVar {
				continue
			}
			for _, k := range anahtarlar {
				tekHarita[k] = simdi
			}
			tekDegisti = true
			logYaz("limit payı doldu (%s, tek seferlik): uyarı gösterildi", sgl)
			uyariBildirSaglayici(a, sgl)
			bildirilen = true
			continue
		}

		// "kullandikca": ilk geçişte hemen uyar; devamında yalnızca bu sağlayıcıda yeni kullanım olduğunda uyar
		var onceSv saglayiciAsim
		onceSaglayiciVar := false
		if onceVardi {
			onceSv, onceSaglayiciVar = once.Saglayicilar[sgl]
		}
		yeniAsim := !onceSaglayiciVar || (sv.W != nil && onceSv.W == nil) || (sv.F != nil && onceSv.F == nil)
		yeniKullanim := kullanim != nil && kullanim[sgl] > onceKullanim[sgl]
		sogudu := sonUyar <= 0 || simdi < sonUyar || simdi-sonUyar >= uyariGonderAralik
		if yeniAsim || (yeniKullanim && sogudu) {
			logYaz("limit payı uyarısı (%s): %s", sgl, a.Mod)
			uyariBildirSaglayici(a, sgl)
			bildirilen = true
		}
	}
	if tekDegisti {
		tekKayitYaz(tekHarita, simdi)
	}
	if bildirilen {
		_ = dosyaYaz(uyariSonYolu(), []byte(strconv.FormatInt(simdi, 10)), 0o600)
	}
}

// Bildirimi gösterir (Claude Code UserPromptSubmit kancasından ayrı süreçte çağrılır).
func uyariGoster(hedefSgl ...string) {
	defer func() { _ = recover() }()
	a, ok := asimOku()
	if !ok {
		return
	}
	if len(hedefSgl) > 0 && hedefSgl[0] != "" {
		uyariBildirSaglayici(a, hedefSgl[0])
		return
	}
	if _, clVar := a.Saglayicilar["claude"]; clVar {
		uyariBildirSaglayici(a, "claude")
		return
	}
	for _, sgl := range uyariSaglayiciSirasi {
		if _, var_ := a.Saglayicilar[sgl]; var_ {
			uyariBildirSaglayici(a, sgl)
			return
		}
	}
}
