//go:build sag_claude || (!sag_gemini && !sag_chatgpt)

package main

// Limit okuması yalnızca bu bilgisayardaki dosyalardan yapılır; hiçbir Anthropic adresine bağlanılmaz,
// hiçbir oturum anahtarı okunmaz:
//   - Yalnızca Claude masaüstü uygulamasının kendi yazdığı plan-usage-history.json (uygulama açıkken
//     5-15 dakikada bir kendisi günceller; haftalık ve varsa 5 saatlik yüzde). Masaüstü uygulaması
//     olmayan bilgisayar (ör. yalnızca CLI) limit göndermez; limit hesabı ortak olduğu için başka
//     bilgisayarın okuması yeter.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

func claudeMasaustuDizinleri() []string {
	ev := evDizini()
	var liste []string
	gorulen := map[string]bool{}
	ekle := func(y string) {
		if y == "" || !klasorMu(y) {
			return
		}
		g := gercekYol(y)
		if gorulen[g] {
			return
		}
		gorulen[g] = true
		liste = append(liste, y)
	}
	altKlasorTara := func(kok string, derinlik int) {
		atla := map[string]bool{
			"cache": true, "code cache": true, "gpucache": true, "dawngraphitecache": true,
			"dawncache": true, "indexeddb": true, "local storage": true, "session storage": true,
			"network": true, "service worker": true, "blob_storage": true, "crashpad": true,
			"shared dictionary": true, "node_modules": true, "local-agent-mode-sessions": true,
		}
		var gez func(string, int, *int)
		gez = func(d string, kalan int, sayac *int) {
			if d == "" || *sayac >= 48 || !klasorMu(d) {
				return
			}
			ekle(d)
			if kalan <= 0 {
				return
			}
			girdiler, err := os.ReadDir(d)
			if err != nil {
				return
			}
			for _, g := range girdiler {
				if *sayac >= 48 {
					return
				}
				if !g.IsDir() {
					continue
				}
				if atla[strings.ToLower(g.Name())] {
					continue
				}
				*sayac++
				gez(filepath.Join(d, g.Name()), kalan-1, sayac)
			}
		}
		sayac := 0
		gez(kok, derinlik, &sayac)
	}
	msixTara := func(paketKok string) {
		if paketKok == "" || !klasorMu(paketKok) {
			return
		}
		girdiler, err := os.ReadDir(paketKok)
		if err != nil {
			return
		}
		for _, g := range girdiler {
			if !g.IsDir() {
				continue
			}
			adK := strings.ToLower(g.Name())
			if !strings.Contains(adK, "claude") && !strings.Contains(adK, "anthropic") {
				continue
			}
			p := filepath.Join(paketKok, g.Name())
			ekle(p)
			ekle(filepath.Join(p, "LocalCache", "Roaming", "Claude"))
			ekle(filepath.Join(p, "LocalCache", "Local", "Claude"))
			ekle(filepath.Join(p, "LocalCache", "Roaming", "AnthropicClaude"))
			ekle(filepath.Join(p, "LocalCache", "Local", "AnthropicClaude"))
			altKlasorTara(filepath.Join(p, "LocalCache", "Roaming", "Claude-Data"), 1)
			altKlasorTara(filepath.Join(p, "LocalCache", "Local", "Claude-Data"), 1)
			ekle(filepath.Join(p, "LocalState"))
			ekle(filepath.Join(p, "LocalState", "Claude"))
			ekle(filepath.Join(p, "RoamingState"))
			ekle(filepath.Join(p, "RoamingState", "Claude"))
		}
	}
	if testModu {
		ekle(dizin)
		ekle(filepath.Join(dizin, "Claude"))
	}
	if !testModu && runtime.GOOS == "windows" {
		if appdata := os.Getenv("APPDATA"); appdata != "" {
			ekle(filepath.Join(appdata, "Claude"))
			altKlasorTara(filepath.Join(appdata, "Claude-Data"), 2)
		}
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			msixTara(filepath.Join(localApp, "Packages"))
			ekle(filepath.Join(localApp, "Claude"))
			altKlasorTara(filepath.Join(localApp, "Claude-Data"), 2)
			altKlasorTara(filepath.Join(localApp, "AnthropicClaude"), 1)
		}
	}
	if ev != "" {
		ekle(filepath.Join(ev, "Library", "Application Support", "Claude"))
		ekle(filepath.Join(ev, "AppData", "Roaming", "Claude"))
		altKlasorTara(filepath.Join(ev, "AppData", "Roaming", "Claude-Data"), 2)
		msixTara(filepath.Join(ev, "AppData", "Local", "Packages"))
		ekle(filepath.Join(ev, "AppData", "Local", "Claude"))
		altKlasorTara(filepath.Join(ev, "AppData", "Local", "Claude-Data"), 2)
		altKlasorTara(filepath.Join(ev, "AppData", "Local", "AnthropicClaude"), 1)
		if !testModu {
			if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
				ekle(filepath.Join(genislet(xdg), "Claude"))
			}
		}
		ekle(filepath.Join(ev, ".config", "Claude"))
	}
	return liste
}

func claudeMasaustuLimitYollari() []string {
	var yollar []string
	gorulen := map[string]bool{}
	for _, d := range claudeMasaustuDizinleri() {
		y := filepath.Join(d, "plan-usage-history.json")
		if !yerelYolMu(y) {
			continue
		}
		g := gercekYol(y)
		if gorulen[g] {
			continue
		}
		gorulen[g] = true
		yollar = append(yollar, y)
	}
	return yollar
}

const claudeAppOncelikSn int64 = 20 * 60

type masaustuOrnek struct {
	T   int64                  `json:"t"` // ms
	Org string                 `json:"org"`
	U   map[string]json.Number `json:"u"`
	Fh  *json.Number           `json:"fh"`
	Sd  *json.Number           `json:"sd"`
}

type masaustuGecmis struct {
	Version int             `json:"version"`
	Samples []masaustuOrnek `json:"samples"`
}

func ornekHaritasi(s masaustuOrnek) map[string]json.Number {
	if len(s.U) > 0 {
		return s.U
	}
	if s.Fh == nil && s.Sd == nil {
		return nil
	}
	u := make(map[string]json.Number, 2)
	if s.Fh != nil {
		u["fh"] = *s.Fh
	}
	if s.Sd != nil {
		u["sd"] = *s.Sd
	}
	return u
}

func claudeSonOrnekBul(g masaustuGecmis, aktifOrg string) (masaustuOrnek, map[string]json.Number, bool) {
	if len(g.Samples) == 0 {
		return masaustuOrnek{}, nil, false
	}
	orgEtiketliVar := false
	for _, s := range g.Samples {
		if strings.TrimSpace(s.Org) != "" {
			orgEtiketliVar = true
			break
		}
	}
	for i := len(g.Samples) - 1; i >= 0; i-- {
		s := g.Samples[i]
		if s.T <= 0 {
			continue
		}
		u := ornekHaritasi(s)
		if len(u) == 0 {
			continue
		}
		sOrg := strings.TrimSpace(s.Org)
		if aktifOrg != "" {
			if sOrg != "" {
				if !strings.EqualFold(sOrg, aktifOrg) {
					continue
				}
			} else if orgEtiketliVar {
				continue
			}
		}
		return s, u, true
	}
	return masaustuOrnek{}, nil, false
}

type claudeSifirlamaAralik struct {
	basDk   int64
	bitDk   int64
	sifirMi bool
}

func claudeDakikaKesisim(araliklar []claudeSifirlamaAralik) (int64, bool) {
	const haftaDk = 7 * 1440
	if len(araliklar) == 0 {
		return 0, false
	}
	uyumlu := make([]bool, haftaDk)
	adet := 0
	for m := 0; m < haftaDk; m++ {
		tamam := true
		for _, a := range araliklar {
			genislik := a.bitDk - a.basDk
			fark := (int64(m) - (a.basDk % haftaDk) + haftaDk) % haftaDk
			if fark > genislik {
				tamam = false
				break
			}
		}
		if tamam {
			uyumlu[m] = true
			adet++
		}
	}
	// En fazla 6 saatlik (360 dk) daralmış bir pencere varsa güvenilir kabul edilir
	if adet == 0 || adet > 360 {
		return 0, false
	}
	bas := -1
	for m := 0; m < haftaDk; m++ {
		onceki := (m - 1 + haftaDk) % haftaDk
		if uyumlu[m] && !uyumlu[onceki] {
			bas = m
			break
		}
	}
	if bas < 0 {
		return 0, false
	}
	uzunluk := 0
	sonTamSaat := -1
	for i := 0; i < haftaDk; i++ {
		m := (bas + i) % haftaDk
		if !uyumlu[m] {
			break
		}
		uzunluk++
		if m%60 == 0 {
			sonTamSaat = m
		}
	}
	if uzunluk == 0 || uzunluk > 360 {
		return 0, false
	}
	secilen := (bas + uzunluk/2) % haftaDk
	if sonTamSaat >= 0 {
		secilen = sonTamSaat
	} else if araliklar[len(araliklar)-1].sifirMi && uzunluk <= 60 {
		secilen = (bas + uzunluk - 1) % haftaDk
	}
	return int64(secilen) * 60, true
}

func claudeGecmisSifirlamaBul(g masaustuGecmis, aktifOrg string, simdi int64) (int64, bool) {
	if len(g.Samples) == 0 {
		return 0, false
	}
	_, sonU, okSon := claudeSonOrnekBul(g, aktifOrg)
	if okSon {
		for _, k := range []string{"sdr", "sd_reset", "seven_day.resets_at", "seven_day_resets_at"} {
			if v, var_ := sonU[k]; var_ {
				if n, err := v.Int64(); err == nil && n > 1_600_000_000 {
					if n > 1_000_000_000_000 {
						n /= 1000
					}
					if r := sonrakiHaftaReset(n, simdi); r > 0 {
						return r, true
					}
				}
			}
		}
	}

	orgEtiketliVar := false
	for _, s := range g.Samples {
		if strings.TrimSpace(s.Org) != "" {
			orgEtiketliVar = true
			break
		}
	}
	type ornek struct {
		sn int64
		sd float64
	}
	var ornekler []ornek
	for _, s := range g.Samples {
		if s.T <= 0 {
			continue
		}
		sOrg := strings.TrimSpace(s.Org)
		if aktifOrg != "" {
			if sOrg != "" {
				if !strings.EqualFold(sOrg, aktifOrg) {
					continue
				}
			} else if orgEtiketliVar {
				continue
			}
		}
		u := ornekHaritasi(s)
		val, var_ := u["sd"]
		if !var_ {
			continue
		}
		f, err := val.Float64()
		if err != nil || f < 0 || f > 100 {
			continue
		}
		ornekler = append(ornekler, ornek{sn: s.T / 1000, sd: f})
	}
	if len(ornekler) < 2 {
		return 0, false
	}
	sort.Slice(ornekler, func(i, j int) bool { return ornekler[i].sn < ornekler[j].sn })

	var araliklar []claudeSifirlamaAralik
	for i := 1; i < len(ornekler); i++ {
		onceki, simdiki := ornekler[i-1], ornekler[i]
		if simdiki.sn <= onceki.sn || simdiki.sn-onceki.sn > 5*86400 {
			continue
		}
		dusus := onceki.sd - simdiki.sd
		// Gerçek haftalık sıfırlama sayacı 0%'a indirir; örnekler arası boşluk kısayken (ör. 5 dk)
		// ara havuz ayrımı nedeniyle oluşan kısmi düşüşler (ör. %91 -> %44) haftalık sıfırlama değildir.
		gecenSaat := float64(simdiki.sn-onceki.sn) / 3600.0
		azamiSonraki := 12.0 + gecenSaat*1.2
		if azamiSonraki > 50 {
			azamiSonraki = 50
		}
		if (dusus >= 10 || (onceki.sd >= 3 && simdiki.sd == 0)) && simdiki.sd <= azamiSonraki {
			araliklar = append(araliklar, claudeSifirlamaAralik{
				basDk:   onceki.sn / 60,
				bitDk:   simdiki.sn / 60,
				sifirMi: simdiki.sd == 0,
			})
		}
	}
	if len(araliklar) == 0 {
		return 0, false
	}
	if len(araliklar) > 8 {
		araliklar = araliklar[len(araliklar)-8:]
	}
	// En yeni düşüşten geriye doğru tutarlı kesişimi büyüt (abonelik günü değiştiyse eski uyumsuz düşüşte durur)
	aktif := []claudeSifirlamaAralik{araliklar[len(araliklar)-1]}
	for i := len(araliklar) - 2; i >= 0; i-- {
		aday := append([]claudeSifirlamaAralik{araliklar[i]}, aktif...)
		if _, ok := claudeDakikaKesisim(aday); ok {
			aktif = aday
		} else {
			// Tek başına son aralık 6 saatten genişse bir öncekiyle kesişip daralabilir
			const haftaDk = 7 * 1440
			herIkisiVar := false
			for m := 0; m < haftaDk; m++ {
				tumu := true
				for _, a := range aday {
					if ((int64(m)-(a.basDk%haftaDk)+haftaDk)%haftaDk) > (a.bitDk - a.basDk) {
						tumu = false
						break
					}
				}
				if tumu {
					herIkisiVar = true
					break
				}
			}
			if herIkisiVar {
				aktif = aday
			} else {
				break
			}
		}
	}
	fazSn, ok := claudeDakikaKesisim(aktif)
	if !ok {
		return 0, false
	}
	// Unix epoch 0 = Perşembe 00:00 UTC; fazSn zaten Unix saniyesi mod haftaSn'dir
	sonOrnek := ornekler[len(ornekler)-1].sn
	bazHafta := (sonOrnek / haftaSn) * haftaSn
	adayReset := bazHafta + fazSn
	if r := sonrakiHaftaReset(adayReset, simdi); r > 0 {
		return r, true
	}
	return 0, false
}

// limitDurumOku: Claude Code statusLine (durum-satiri) tarafından yazılan limit_durum.json kaydını
// aktif hesapla (Org) ve süresi dolmamış pencerelerle (resets_at > simdi) doğrulayarak okur.
func limitDurumOku(simdi int64) (limitDosyasi, bool) {
	k, ok := limitDurumKayitOku()
	if !ok {
		return limitDosyasi{}, false
	}
	if simdi > 0 && simdi-k.T > 24*3600 {
		return limitDosyasi{}, false
	}
	aktifOrg := strings.ToLower(strings.TrimSpace(claudeAktifOrgUUIDOku()))
	if aktifOrg != "" && strings.TrimSpace(k.Org) != "" && !strings.EqualFold(strings.TrimSpace(k.Org), aktifOrg) {
		return limitDosyasi{}, false
	}
	temiz := limitDurumTemizle(k.R, simdi)
	if len(temiz) == 0 {
		return limitDosyasi{}, false
	}
	temiz["kaynak_app"] = json.Number("0")
	return limitDosyasi{T: k.T, R: limitSinirla(temiz)}, true
}

func limitDurumHaftalikResetOku(simdi int64, aktifOrg string) (int64, bool) {
	k, ok := limitDurumKayitOku()
	if !ok {
		return 0, false
	}
	if simdi > 0 && simdi-k.T > 14*86400 {
		return 0, false
	}
	if aktifOrg != "" && strings.TrimSpace(k.Org) != "" && !strings.EqualFold(strings.TrimSpace(k.Org), aktifOrg) {
		return 0, false
	}
	if wr := limitResetSnOku(k.R, "seven_day.resets_at"); wr > 0 {
		if r := sonrakiHaftaReset(wr, simdi); r > 0 {
			return r, true
		}
	}
	return 0, false
}

// claudeHaftalikSifirlamaOku: önce Claude Code statusLine'ın (limit_durum.json) doğrudan API'den gelen
// kesin seven_day.resets_at zamanını, yoksa plan-usage-history.json düşüş kesişimini okur.
func claudeHaftalikSifirlamaOku(simdi int64) (int64, bool) {
	aktifOrg := strings.ToLower(strings.TrimSpace(claudeAktifOrgUUIDOku()))
	if r, ok := limitDurumHaftalikResetOku(simdi, aktifOrg); ok {
		return r, true
	}
	var enIyiT int64
	var enIyiReset int64
	for _, yol := range claudeMasaustuLimitYollari() {
		b, err := os.ReadFile(yol)
		if err != nil {
			continue
		}
		var g masaustuGecmis
		if json.Unmarshal(b, &g) != nil || len(g.Samples) == 0 {
			continue
		}
		son, _, okSon := claudeSonOrnekBul(g, aktifOrg)
		if !okSon || son.T <= 0 {
			continue
		}
		if simdi > 0 && simdi-(son.T/1000) > 14*86400 {
			continue
		}
		sonOrg := strings.TrimSpace(son.Org)
		if son.T >= enIyiT {
			if r, ok := claudeGecmisSifirlamaBul(g, sonOrg, simdi); ok && r > 0 {
				enIyiT = son.T
				enIyiReset = r
			}
		}
	}
	if enIyiReset > 0 {
		return enIyiReset, true
	}
	return 0, false
}

func limitMasaustuOku(simdi int64) (limitDosyasi, bool) {
	aktifOrg := strings.ToLower(strings.TrimSpace(claudeAktifOrgUUIDOku()))
	eslesmeler := map[string]string{
		"sd":  "seven_day.used_percentage",
		"fh":  "five_hour.used_percentage",
		"sdo": "seven_day_opus.used_percentage",
		"so":  "seven_day_opus.used_percentage",
		"oa":  "seven_day_oauth_apps.used_percentage",
		"sn":  "seven_day_sonnet.used_percentage",
		"cw":  "seven_day_cowork.used_percentage",
		"om":  "seven_day_omelette.used_percentage",
		"op":  "omelette_promotional.used_percentage",
		"xu":  "extra_usage.used_percentage",
	}
	bilinenReset, bilinenResetVar := claudeHaftalikSifirlamaOku(simdi)
	var enIyi limitDosyasi
	var bulundu bool
	for _, yol := range claudeMasaustuLimitYollari() {
		b, err := os.ReadFile(yol)
		if err != nil {
			continue
		}
		var g masaustuGecmis
		if json.Unmarshal(b, &g) != nil || len(g.Samples) == 0 {
			continue
		}
		son, sonU, okSon := claudeSonOrnekBul(g, aktifOrg)
		if !okSon || son.T <= 0 || len(sonU) == 0 {
			continue
		}
		sonOrg := strings.TrimSpace(son.Org)
		sn := son.T / 1000
		if simdi > 0 && simdi-sn > 24*3600 { // 24 saatten eskiyse atla
			continue
		}
		// Önce CLI API'den gelen kesin seven_day.resets_at'i kullan (hafta ortası manuel sıfırlamada
		// plan-usage-history düşüş tahmininin haftalık sıfırlama gününü kaydırmasını önler)
		wr, wrOk := limitDurumHaftalikResetOku(simdi, sonOrg)
		if !wrOk || wr <= 0 {
			wr, wrOk = claudeGecmisSifirlamaBul(g, sonOrg, simdi)
		}
		if (!wrOk || wr <= 0) && bilinenResetVar && bilinenReset > 0 {
			wr, wrOk = bilinenReset, true
		}
		// Haftalık sıfırlama sonrası: önceki pencereye ait (< wr - haftaSn) bayat App örneğini atla
		if wrOk && wr > haftaSn && sn < wr-haftaSn {
			continue
		}
		if bulundu && sn < enIyi.T {
			continue
		}
		cikti := map[string]json.Number{}
		for k, hedef := range eslesmeler {
			if val, var_ := sonU[k]; var_ {
				if f, err := val.Float64(); err == nil && f >= 0 && f <= 100 {
					cikti[hedef] = val
				}
			}
		}
		if len(cikti) == 0 {
			continue
		}
		if _, sdVar := cikti["seven_day.used_percentage"]; sdVar && wrOk && wr > 0 {
			cikti["seven_day.resets_at"] = json.Number(strconv.FormatInt(wr, 10))
		}
		cikti["kaynak_app"] = json.Number("1")
		enIyi = limitDosyasi{T: sn, R: limitSinirla(cikti)}
		bulundu = true
	}
	return enIyi, bulundu
}

// Gönderilecek limit: Claude masaüstü uygulaması (plan-usage-history.json, kaynak_app=1) önceliklidir;
// uygulama 20 dakikadan uzun süredir güncellememişse ya da hiç yoksa CLI statusLine/kanca (limit_durum.json,
// kaynak_app=0) yedek olarak alınır ve her durumda kesin seven_day.resets_at / aktif five_hour ile zenginleştirilir.
func limitBirlesik(simdi int64) (limitDosyasi, bool) {
	md, mdVar := limitMasaustuOku(simdi)
	ds, dsVar := limitDurumOku(simdi)
	if !mdVar && !dsVar {
		return limitDosyasi{}, false
	}
	if !mdVar {
		if ds.R == nil {
			ds.R = map[string]json.Number{}
		}
		ds.R["kaynak_app"] = json.Number("0")
		return limitDosyasi{T: ds.T, R: limitSinirla(ds.R)}, true
	}
	if !dsVar {
		if md.R == nil {
			md.R = map[string]json.Number{}
		}
		md.R["kaynak_app"] = json.Number("1")
		return limitDosyasi{T: md.T, R: limitSinirla(md.R)}, true
	}
	secilen, diger, kaynak := md, ds, "1"
	if ds.T-md.T > claudeAppOncelikSn {
		secilen, diger, kaynak = ds, md, "0"
	}
	birlesik := map[string]json.Number{}
	for k, v := range secilen.R {
		birlesik[k] = v
	}
	if wr := limitResetSnOku(ds.R, "seven_day.resets_at"); wr > 0 {
		birlesik["seven_day.resets_at"] = json.Number(strconv.FormatInt(wr, 10))
	}
	if _, var_ := birlesik["five_hour.used_percentage"]; !var_ {
		if v, ok := diger.R["five_hour.used_percentage"]; ok {
			digerFiveReset := limitResetSnOku(diger.R, "five_hour.resets_at")
			if (digerFiveReset > 0 && (simdi <= 0 || digerFiveReset > simdi)) ||
				(digerFiveReset == 0 && kaynak == "0" && (simdi <= 0 || simdi-diger.T <= 3600)) {
				birlesik["five_hour.used_percentage"] = v
				if digerFiveReset > 0 {
					birlesik["five_hour.resets_at"] = json.Number(strconv.FormatInt(digerFiveReset, 10))
				}
			}
		}
	} else if _, resVar := birlesik["five_hour.resets_at"]; !resVar {
		if digerFiveReset := limitResetSnOku(diger.R, "five_hour.resets_at"); digerFiveReset > 0 && (simdi <= 0 || digerFiveReset > simdi) {
			if kaynak == "1" && secilen.T < digerFiveReset-5*3600 {
				if v, ok := diger.R["five_hour.used_percentage"]; ok {
					birlesik["five_hour.used_percentage"] = v
					birlesik["five_hour.resets_at"] = json.Number(strconv.FormatInt(digerFiveReset, 10))
				} else {
					delete(birlesik, "five_hour.used_percentage")
				}
			} else {
				birlesik["five_hour.resets_at"] = json.Number(strconv.FormatInt(digerFiveReset, 10))
			}
		}
	}
	birlesik["kaynak_app"] = json.Number(kaynak)
	return limitDosyasi{T: secilen.T, R: limitSinirla(birlesik)}, true
}
