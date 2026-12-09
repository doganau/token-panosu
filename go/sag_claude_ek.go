//go:build sag_claude || (!sag_gemini && !sag_chatgpt)

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	sagClaudeEtkin = true
	sagClaudeAd    = "claude"
)

type claudeEpostaZaman struct {
	eposta  string
	zamanMs int64
}

type claudeOrgZaman struct {
	org     string
	zamanMs int64
}

type claudeHesapAday struct {
	org           string
	acc           string
	eposta        string
	zamanMs       int64
	dogrudanAktif bool
	oncelik       int
}

func claudeUuidMi(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}
	return true
}

func claudeZamanMsNorm(n, tavanMs int64) int64 {
	if n <= 0 {
		return 0
	}
	var ms int64
	switch {
	case n >= 1_600_000_000_000 && n <= 10_000_000_000_000:
		ms = n
	case n >= 1_600_000_000 && n < 10_000_000_000:
		ms = n * 1000
	default:
		return 0
	}
	if tavanMs > 0 && ms > tavanMs {
		ms = tavanMs
	}
	return ms
}

func claudeDosyaMs(yol string, tavanMs int64) (os.FileInfo, int64, bool) {
	if yol == "" || !yerelYolMu(yol) {
		return nil, 0, false
	}
	st, err := os.Stat(yol)
	if err != nil || !st.Mode().IsRegular() {
		return nil, 0, false
	}
	ms := st.ModTime().UnixMilli()
	if tavanMs > 0 && ms > tavanMs {
		ms = tavanMs
	}
	return st, ms, true
}

func claudeKonfigDizinleri() []string {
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
	if testModu {
		ekle(dizin)
	}
	if cfg := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); cfg != "" {
		ekle(genislet(cfg))
	}
	if ev != "" {
		ekle(filepath.Join(ev, ".claude"))
		ekle(filepath.Join(ev, ".config", "claude"))
		if yerelYolMu(ev) {
			for _, desen := range []string{".claude*", ".config/claude*", ".local/share/claude*"} {
				esler, _ := filepath.Glob(filepath.Join(ev, filepath.FromSlash(desen)))
				for _, d := range esler {
					ekle(d)
				}
			}
		}
	}
	for _, we := range wslEvDizinleri() {
		ekle(filepath.Join(we, ".claude"))
		ekle(filepath.Join(we, ".config", "claude"))
	}
	return liste
}

func claudeJsonYollari(konfigDizinleri []string) []string {
	ev := evDizini()
	var liste []string
	gorulen := map[string]bool{}
	ekle := func(y string) {
		if y == "" || !yerelYolMu(y) {
			return
		}
		g := gercekYol(y)
		if gorulen[g] {
			return
		}
		gorulen[g] = true
		liste = append(liste, y)
	}
	if testModu {
		ekle(filepath.Join(dizin, "claude.json"))
	}
	if cfg := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); cfg != "" {
		ekle(filepath.Join(genislet(cfg), ".claude.json"))
	}
	if ev != "" {
		ekle(filepath.Join(ev, ".claude.json"))
	}
	for _, we := range wslEvDizinleri() {
		ekle(filepath.Join(we, ".claude.json"))
	}
	for _, kd := range konfigDizinleri {
		ekle(filepath.Join(kd, ".claude.json"))
	}
	return liste
}

func claudeAdayDahaIyiMi(yeni, mevcut claudeHesapAday) bool {
	yeniKimlik := yeni.org != ""
	mevcutKimlik := mevcut.org != ""
	if yeniKimlik != mevcutKimlik {
		return yeniKimlik
	}
	// Gerçek oturum/API zaman damgası taşıyan kaynaklar (model-catalog, plan-usage-history,
	// claude-code-sessions, profileFetchedAt vb.), profileFetchedAt alanı olmayan ve yalnızca
	// uygulama başlangıcıyla mtime'ı dokunulmuş olabilecek eski .claude.json dosyalarına üstün gelir.
	const otuzGunMs int64 = 30 * 86400 * 1000
	if yeni.dogrudanAktif != mevcut.dogrudanAktif {
		if yeni.dogrudanAktif {
			return yeni.zamanMs > 0 && mevcut.zamanMs-yeni.zamanMs <= otuzGunMs
		}
		return mevcut.zamanMs <= 0 || yeni.zamanMs-mevcut.zamanMs > otuzGunMs
	}
	if yeni.zamanMs != mevcut.zamanMs {
		return yeni.zamanMs > mevcut.zamanMs
	}
	return yeni.oncelik > mevcut.oncelik
}

// claudeAktifHesapCoz: statik .claude.json profili eski kalmış olsa bile (Windows kilitlenmesi, VS Code eklentisi,
// Claude Desktop Code/Cowork kullanımı veya çoklu yapılandırma klasörü), diskteki aktif model-catalog, masaüstü
// kullanım geçmişi, aktif oturum dizinleri ve .claude.json profileFetchedAt kayıtlarını zaman damgalarıyla
// karşılaştırarak gerçekte aktif kullanılan (organizationUuid, accountUuid, emailAddress) üçlüsünü salt okunur çözer.
func claudeAktifHesapCoz() (string, string, string) {
	tavanMs := time.Now().UnixMilli() + 5*60*1000
	orgEposta := map[string]claudeEpostaZaman{}
	accEposta := map[string]claudeEpostaZaman{}
	accSonOrg := map[string]claudeOrgZaman{}
	var enYeniSadeceEposta claudeEpostaZaman
	var adaylar []claudeHesapAday

	epostaKaydet := func(org, acc, ep string, zamanMs int64) {
		ep = epostaTemizle(ep)
		if ep == "" {
			return
		}
		if orgK := strings.ToLower(strings.TrimSpace(org)); orgK != "" {
			if eski, var_ := orgEposta[orgK]; !var_ || zamanMs >= eski.zamanMs {
				orgEposta[orgK] = claudeEpostaZaman{eposta: ep, zamanMs: zamanMs}
			}
		}
		if accK := strings.ToLower(strings.TrimSpace(acc)); accK != "" {
			if eski, var_ := accEposta[accK]; !var_ || zamanMs >= eski.zamanMs {
				accEposta[accK] = claudeEpostaZaman{eposta: ep, zamanMs: zamanMs}
			}
		}
		if strings.TrimSpace(org) == "" && strings.TrimSpace(acc) == "" && zamanMs >= enYeniSadeceEposta.zamanMs {
			enYeniSadeceEposta = claudeEpostaZaman{eposta: ep, zamanMs: zamanMs}
		}
	}

	accOrgKaydet := func(acc, org string, zamanMs int64) {
		accK := strings.ToLower(strings.TrimSpace(acc))
		orgTemiz := strings.TrimSpace(org)
		if accK == "" || orgTemiz == "" {
			return
		}
		if eski, var_ := accSonOrg[accK]; !var_ || zamanMs >= eski.zamanMs {
			accSonOrg[accK] = claudeOrgZaman{org: orgTemiz, zamanMs: zamanMs}
		}
	}

	adayEkle := func(org, acc, ep string, zamanMs int64, dogrudan bool, oncelik int) {
		org = strings.TrimSpace(org)
		acc = strings.TrimSpace(acc)
		ep = epostaTemizle(ep)
		epostaKaydet(org, acc, ep, zamanMs)
		accOrgKaydet(acc, org, zamanMs)
		if org == "" && acc == "" {
			return
		}
		adaylar = append(adaylar, claudeHesapAday{
			org:           org,
			acc:           acc,
			eposta:        ep,
			zamanMs:       zamanMs,
			dogrudanAktif: dogrudan,
			oncelik:       oncelik,
		})
	}

	claudeJsonOku := func(yol string, yedekMi bool) {
		st, mtMs, ok := claudeDosyaMs(yol, tavanMs)
		if !ok || st.Size() <= 2 || st.Size() > 8<<20 {
			return
		}
		b, err := os.ReadFile(yol)
		if err != nil {
			return
		}
		var yapi struct {
			OAuth *struct {
				OrgUUID          string `json:"organizationUuid"`
				AccountUUID      string `json:"accountUuid"`
				EmailAddress     string `json:"emailAddress"`
				ProfileFetchedAt int64  `json:"profileFetchedAt"`
			} `json:"oauthAccount"`
		}
		if json.Unmarshal(b, &yapi) != nil || yapi.OAuth == nil {
			return
		}
		pfMs := claudeZamanMsNorm(yapi.OAuth.ProfileFetchedAt, tavanMs)
		zamanMs := mtMs
		dogrudan := false
		oncelik := 1
		if pfMs > 0 {
			zamanMs = pfMs
			dogrudan = !yedekMi
			if !yedekMi {
				oncelik = 4
			}
		}
		if yedekMi {
			epostaKaydet(yapi.OAuth.OrgUUID, yapi.OAuth.AccountUUID, yapi.OAuth.EmailAddress, zamanMs)
			accOrgKaydet(yapi.OAuth.AccountUUID, yapi.OAuth.OrgUUID, zamanMs)
			return
		}
		adayEkle(yapi.OAuth.OrgUUID, yapi.OAuth.AccountUUID, yapi.OAuth.EmailAddress, zamanMs, dogrudan, oncelik)
	}

	konfigDizinleri := claudeKonfigDizinleri()
	for _, yol := range claudeJsonYollari(konfigDizinleri) {
		claudeJsonOku(yol, false)
	}

	// 1. CLI / IDE / Desktop ortak model-catalog önbelleği:
	// Aktif OAuth belirteci her oturumda API'den model kataloğunu çeker ve <orgUuid>-<hash>-cc[d].json
	// (veya eski tok-*.json) olarak yazar; .claude.json eski kalsa bile gerçek aktif hesabı kesin verir.
	for _, kd := range konfigDizinleri {
		 yedekKlasor := filepath.Join(kd, "backups")
		if klasorMu(yedekKlasor) {
			if girdiler, err := os.ReadDir(yedekKlasor); err == nil {
				type yedekDosya struct {
					yol string
					mt  int64
				}
				var yedekler []yedekDosya
				for _, g := range girdiler {
					if g.IsDir() || !strings.HasPrefix(g.Name(), ".claude.json.backup.") {
						continue
					}
					if fi, errI := g.Info(); errI == nil && fi.Mode().IsRegular() {
						yedekler = append(yedekler, yedekDosya{filepath.Join(yedekKlasor, g.Name()), fi.ModTime().UnixMilli()})
					}
				}
				sort.Slice(yedekler, func(i, j int) bool { return yedekler[i].mt > yedekler[j].mt })
				for i := 0; i < len(yedekler) && i < 4; i++ {
					claudeJsonOku(yedekler[i].yol, true)
				}
			}
		}

		mcKlasor := filepath.Join(kd, "cache", "model-catalog")
		if klasorMu(mcKlasor) {
			if girdiler, err := os.ReadDir(mcKlasor); err == nil {
				type mcDosya struct {
					ad  string
					yol string
					mt  int64
					sz  int64
				}
				enYeniUuidDosya := map[string]mcDosya{}
				var tokDosyalar []mcDosya
				for _, g := range girdiler {
					ad := g.Name()
					if g.IsDir() || !strings.HasSuffix(ad, ".json") || strings.Contains(ad, "failed") {
						continue
					}
					fi, errI := g.Info()
					if errI != nil || !fi.Mode().IsRegular() || fi.Size() <= 2 || fi.Size() > 2<<20 {
						continue
					}
					mt := fi.ModTime().UnixMilli()
					if mt > tavanMs {
						mt = tavanMs
					}
					yol := filepath.Join(mcKlasor, ad)
					if len(ad) > 37 && ad[36] == '-' && claudeUuidMi(ad[:36]) {
						orgK := strings.ToLower(ad[:36])
						if mevcut, var_ := enYeniUuidDosya[orgK]; !var_ || mt > mevcut.mt {
							enYeniUuidDosya[orgK] = mcDosya{ad: ad[:36], yol: yol, mt: mt, sz: fi.Size()}
						}
					} else if strings.HasPrefix(ad, "tok-") {
						tokDosyalar = append(tokDosyalar, mcDosya{ad: ad, yol: yol, mt: mt, sz: fi.Size()})
					}
				}
				mcOku := func(m mcDosya, dosyaOrg string) {
					zamanMs := m.mt
					org := dosyaOrg
					if b, errR := os.ReadFile(m.yol); errR == nil {
						var mc struct {
							FetchedAt int64  `json:"fetchedAt"`
							OrgUUID   string `json:"organizationUuid"`
						}
						if json.Unmarshal(b, &mc) == nil {
							if fMs := claudeZamanMsNorm(mc.FetchedAt, tavanMs); fMs > zamanMs {
								zamanMs = fMs
							}
							if strings.TrimSpace(mc.OrgUUID) != "" {
								org = strings.TrimSpace(mc.OrgUUID)
							}
						}
					}
					if org != "" {
						adayEkle(org, "", "", zamanMs, true, 5)
					}
				}
				for _, m := range enYeniUuidDosya {
					mcOku(m, m.ad)
				}
				sort.Slice(tokDosyalar, func(i, j int) bool { return tokDosyalar[i].mt > tokDosyalar[j].mt })
				for i := 0; i < len(tokDosyalar) && i < 6; i++ {
					mcOku(tokDosyalar[i], "")
				}
			}
		}

		// policy-limits.json.signature-iat.json: {"aud": "<orgUuid>", "sub": "<accountUuid>", "iat": <sn>}
		iatYol := filepath.Join(kd, "policy-limits.json.signature-iat.json")
		if st, mtMs, ok := claudeDosyaMs(iatYol, tavanMs); ok && st.Size() > 2 && st.Size() <= 64*1024 {
			if b, errR := os.ReadFile(iatYol); errR == nil {
				var p struct {
					Aud string `json:"aud"`
					Sub string `json:"sub"`
					Iat int64  `json:"iat"`
				}
				if json.Unmarshal(b, &p) == nil && strings.TrimSpace(p.Aud) != "" {
					z := claudeZamanMsNorm(p.Iat, tavanMs)
					if z <= 0 {
						z = mtMs
					}
					adayEkle(p.Aud, p.Sub, "", z, true, 3)
				}
			}
		}
	}

	// 2. Claude Desktop (standart AppData/Application Support + Windows Store MSIX paketleri):
	for _, md := range claudeMasaustuDizinleri() {
		// 2a. plan-usage-history.json
		puhYol := filepath.Join(md, "plan-usage-history.json")
		if st, mtMs, ok := claudeDosyaMs(puhYol, tavanMs); ok && st.Size() > 2 && st.Size() <= 8<<20 {
			if b, errR := os.ReadFile(puhYol); errR == nil {
				var g masaustuGecmis
				if json.Unmarshal(b, &g) == nil && len(g.Samples) > 0 {
					for i := len(g.Samples) - 1; i >= 0; i-- {
						org := strings.TrimSpace(g.Samples[i].Org)
						if org != "" {
							z := claudeZamanMsNorm(g.Samples[i].T, tavanMs)
							if z <= 0 {
								z = mtMs
							}
							adayEkle(org, "", "", z, true, 5)
							break
						}
					}
				}
			}
		}

		// 2b. claude-code-sessions/<accountUuid>/<orgUuid>/local_*.json
		// ve local-agent-mode-sessions/<accountUuid>/<orgUuid>/local_*.json (+ iç .claude/.claude.json)
		oturumAgaciTara := func(ustAd string, coworkMu bool) {
			ustYol := filepath.Join(md, ustAd)
			if !klasorMu(ustYol) {
				return
			}
			accGirdiler, err := os.ReadDir(ustYol)
			if err != nil {
				return
			}
			for _, ag := range accGirdiler {
				if !ag.IsDir() {
					continue
				}
				accAd := ag.Name()
				if coworkMu && accAd == "skills-plugin" {
					// skills-plugin/<orgUuid>/<accountUuid>/manifest.json
					spYol := filepath.Join(ustYol, accAd)
					orgG, _ := os.ReadDir(spYol)
					for _, og := range orgG {
						if !og.IsDir() || !claudeUuidMi(og.Name()) {
							continue
						}
						altAccG, _ := os.ReadDir(filepath.Join(spYol, og.Name()))
						for _, aag := range altAccG {
							if !aag.IsDir() || !claudeUuidMi(aag.Name()) {
								continue
							}
							manYol := filepath.Join(spYol, og.Name(), aag.Name(), "manifest.json")
							if _, mtMs, ok := claudeDosyaMs(manYol, tavanMs); ok {
								adayEkle(og.Name(), aag.Name(), "", mtMs, true, 3)
							}
						}
					}
					continue
				}
				if !claudeUuidMi(accAd) {
					continue
				}
				accYol := filepath.Join(ustYol, accAd)
				orgGirdiler, errO := os.ReadDir(accYol)
				if errO != nil {
					continue
				}
				for _, og := range orgGirdiler {
					if !og.IsDir() || !claudeUuidMi(og.Name()) {
						continue
					}
					orgAd := og.Name()
					orgYol := filepath.Join(accYol, orgAd)
					dosyalar, errD := os.ReadDir(orgYol)
					if errD != nil {
						continue
					}
					var enYeniLocalYol string
					var enYeniLocalMt int64
					var enYeniLocalSz int64
					for _, dg := range dosyalar {
						ad := dg.Name()
						if dg.IsDir() {
							if coworkMu && (strings.HasPrefix(ad, "local_") || ad == "agent") {
								icClaude := filepath.Join(orgYol, ad, ".claude", ".claude.json")
								claudeJsonOku(icClaude, true)
								if ad == "agent" {
									if agAlt, errAA := os.ReadDir(filepath.Join(orgYol, ad)); errAA == nil {
										for _, x := range agAlt {
											if x.IsDir() {
												claudeJsonOku(filepath.Join(orgYol, ad, x.Name(), ".claude", ".claude.json"), true)
											}
										}
									}
								}
							}
							continue
						}
						if !strings.HasPrefix(ad, "local_") || !strings.HasSuffix(ad, ".json") {
							continue
						}
						fi, errI := dg.Info()
						if errI != nil || !fi.Mode().IsRegular() {
							continue
						}
						mt := fi.ModTime().UnixMilli()
						if mt > tavanMs {
							mt = tavanMs
						}
						if mt >= enYeniLocalMt {
							enYeniLocalMt = mt
							enYeniLocalYol = filepath.Join(orgYol, ad)
							enYeniLocalSz = fi.Size()
						}
					}
					if enYeniLocalYol != "" {
						zamanMs := enYeniLocalMt
						var ep string
						if enYeniLocalSz > 2 && enYeniLocalSz <= 4<<20 {
							if b, errR := os.ReadFile(enYeniLocalYol); errR == nil {
								var lm struct {
									CreatedAt      int64  `json:"createdAt"`
									LastActivityAt int64  `json:"lastActivityAt"`
									LastFocusedAt  int64  `json:"lastFocusedAt"`
									EmailAddress   string `json:"emailAddress"`
								}
								if json.Unmarshal(b, &lm) == nil {
									for _, tAday := range []int64{lm.LastActivityAt, lm.LastFocusedAt, lm.CreatedAt} {
										if nMs := claudeZamanMsNorm(tAday, tavanMs); nMs > zamanMs {
											zamanMs = nMs
										}
									}
									ep = lm.EmailAddress
								}
							}
						}
						adayEkle(orgAd, accAd, ep, zamanMs, true, 4)
					}
				}
			}
		}
		oturumAgaciTara("claude-code-sessions", false)
		oturumAgaciTara("local-agent-mode-sessions", true)

		// 2c. plugin-list/<accountUuid>/<orgUuid>/plugins.json
		plKok := filepath.Join(md, "plugin-list")
		if klasorMu(plKok) {
			if accG, err := os.ReadDir(plKok); err == nil {
				for _, ag := range accG {
					if !ag.IsDir() || !claudeUuidMi(ag.Name()) {
						continue
					}
					if orgG, errO := os.ReadDir(filepath.Join(plKok, ag.Name())); errO == nil {
						for _, og := range orgG {
							if !og.IsDir() || !claudeUuidMi(og.Name()) {
								continue
							}
							if _, mtMs, ok := claudeDosyaMs(filepath.Join(plKok, ag.Name(), og.Name(), "plugins.json"), tavanMs); ok {
								adayEkle(og.Name(), ag.Name(), "", mtMs, true, 3)
							}
						}
					}
				}
			}
		}

		// 2d. sentry/dump-organizations.json: ["<orgUuid>"]
		dumpYol := filepath.Join(md, "sentry", "dump-organizations.json")
		if st, mtMs, ok := claudeDosyaMs(dumpYol, tavanMs); ok && st.Size() > 2 && st.Size() <= 64*1024 {
			if b, errR := os.ReadFile(dumpYol); errR == nil {
				var orgList []string
				if json.Unmarshal(b, &orgList) == nil && len(orgList) == 1 && claudeUuidMi(strings.TrimSpace(orgList[0])) {
					adayEkle(strings.TrimSpace(orgList[0]), "", "", mtMs, true, 3)
				}
			}
		}

		// 2e. bridge-state.json: {"<orgUuid>:<accountUuid>": {...}}
		brYol := filepath.Join(md, "bridge-state.json")
		if st, mtMs, ok := claudeDosyaMs(brYol, tavanMs); ok && st.Size() > 2 && st.Size() <= 512*1024 {
			if b, errR := os.ReadFile(brYol); errR == nil {
				var m map[string]json.RawMessage
				if json.Unmarshal(b, &m) == nil {
					for k := range m {
						parca := strings.Split(k, ":")
						if len(parca) == 2 && claudeUuidMi(parca[0]) && claudeUuidMi(parca[1]) {
							accOrgKaydet(parca[1], parca[0], mtMs)
							if len(m) == 1 {
								adayEkle(parca[0], parca[1], "", mtMs, true, 3)
							}
						}
					}
				}
			}
		}

		// 2f. config.json: dxt:allowlistLastUpdated:<orgUuid>, sshTransportFlagLastAnswer, lastKnownAccountUuid
		cfgYol := filepath.Join(md, "config.json")
		if st, mtMs, ok := claudeDosyaMs(cfgYol, tavanMs); ok && st.Size() > 2 && st.Size() <= 2<<20 {
			if b, errR := os.ReadFile(cfgYol); errR == nil {
				var ham map[string]json.RawMessage
				if json.Unmarshal(b, &ham) == nil {
					const dxtOnek = "dxt:allowlistLastUpdated:"
					for k, v := range ham {
						if strings.HasPrefix(k, dxtOnek) {
							orgAday := strings.TrimSpace(strings.TrimPrefix(k, dxtOnek))
							if claudeUuidMi(orgAday) {
								var tsStr string
								if json.Unmarshal(v, &tsStr) == nil {
									if t, errT := time.Parse(time.RFC3339Nano, strings.TrimSpace(tsStr)); errT == nil {
										if z := claudeZamanMsNorm(t.UnixMilli(), tavanMs); z > 0 {
											adayEkle(orgAday, "", "", z, true, 3)
										}
									}
								}
							}
						}
					}
					if sshHam, var_ := ham["sshTransportFlagLastAnswer"]; var_ {
						var ssh struct {
							AccountUUID string `json:"accountUuid"`
							OrgUUID     string `json:"orgUuid"`
						}
						if json.Unmarshal(sshHam, &ssh) == nil && claudeUuidMi(strings.TrimSpace(ssh.OrgUUID)) {
							accOrgKaydet(ssh.AccountUUID, ssh.OrgUUID, mtMs)
						}
					}
					if lkHam, var_ := ham["lastKnownAccountUuid"]; var_ {
						var lkAcc string
						if json.Unmarshal(lkHam, &lkAcc) == nil && claudeUuidMi(strings.TrimSpace(lkAcc)) {
							adayEkle("", strings.TrimSpace(lkAcc), "", mtMs, true, 2)
						}
					}
				}
			}
		}
	}

	if len(adaylar) == 0 {
		return "", "", enYeniSadeceEposta.eposta
	}

	// Yalnızca accountUuid taşıyan adayları aynı hesaba ait bilinen en güncel orgUuid ile tamamla
	for i := range adaylar {
		if adaylar[i].org == "" && adaylar[i].acc != "" {
			if bil, var_ := accSonOrg[strings.ToLower(adaylar[i].acc)]; var_ {
				adaylar[i].org = bil.org
			}
		}
	}

	secilen := adaylar[0]
	for i := 1; i < len(adaylar); i++ {
		if claudeAdayDahaIyiMi(adaylar[i], secilen) {
			secilen = adaylar[i]
		}
	}

	ep := secilen.eposta
	if ep == "" && secilen.acc != "" {
		if bil, var_ := accEposta[strings.ToLower(secilen.acc)]; var_ {
			ep = bil.eposta
		}
	}
	if ep == "" && secilen.org != "" {
		if bil, var_ := orgEposta[strings.ToLower(secilen.org)]; var_ {
			ep = bil.eposta
		}
	}
	return secilen.org, secilen.acc, ep
}

func claudeAktifOrgUUIDOku() string {
	org, _, _ := claudeAktifHesapCoz()
	return org
}

// claudeHesapBilgisiOku: ortak aboneliklerde tüm ekip üyelerinde aynı olan aktif organizationUuid özetini ve
// aktif hesapla eşleşen e-posta adresini yerel dosyalardan salt okunur biçimde okur.
func claudeHesapBilgisiOku() (string, string) {
	org, acc, ep := claudeAktifHesapCoz()
	if org != "" {
		return hesapOzeti(sagClaudeAd, org), ep
	}
	if acc != "" {
		return hesapOzeti(sagClaudeAd, acc), ep
	}
	return "", ep
}

func claudeHesapOku() string {
	h, _ := claudeHesapBilgisiOku()
	return h
}

func claudeEkBilgi() (eposta, hesapAnahtar, taramaUyarisi string) {
	hesapAnahtar, eposta = claudeHesapBilgisiOku()
	return eposta, hesapAnahtar, ""
}

func claudeHaftaSifirlamaEkle(simdi int64, m map[string]int64) {
	if claudeReset, ok := claudeHaftalikSifirlamaOku(simdi); ok && claudeReset > 0 {
		m[sagClaudeAd] = claudeReset
	}
}

func claudeOzelAltKomut(arg string) bool {
	switch arg {
	case durumAnahtar:
		durumSatiri()
		return true
	case kancaLimitAnahtar:
		kancaLimitKomutu()
		return true
	case uyariAnahtar:
		uyariKomutu()
		return true
	}
	return false
}

func claudeEsikAnahtarMi(k string) bool {
	return strings.HasPrefix(k, "claude-")
}

func claudeEsikAday(s string) string {
	if strings.HasPrefix(s, "claude-") && strings.Contains(s, ".") {
		return strings.ReplaceAll(s, ".", "-")
	}
	return ""
}
