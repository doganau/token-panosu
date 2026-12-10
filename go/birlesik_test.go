//go:build (sag_claude && sag_chatgpt && sag_gemini) || (!sag_claude && !sag_chatgpt && !sag_gemini)

package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCodexGeminiVeHesapOzeti(t *testing.T) {
	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("GEMINI_CLI_HOME", "")
	dizin = t.TempDir()

	simdi := time.Now().Unix()
	an := time.Unix(simdi-600, 0).UTC()
	zamanISO := an.Format("2006-01-02T15:04:05.000Z")

	// 1. Claude hesabı: .claude.json ve plan-usage-history.json aynı org UUID'sini taşır -> aynı özet
	orgUUID := "11111111-2222-3333-4444-555555555555"
	_ = os.WriteFile(filepath.Join(ev, ".claude.json"), []byte(fmt.Sprintf(`{"oauthAccount":{"organizationUuid":%q,"accountUuid":"aaaa"}}`, orgUUID)), 0o600)
	hClaude := claudeHesapOku()
	if len(hClaude) != 16 || hClaude != hesapOzeti("claude", orgUUID) {
		t.Fatalf("beklenmeyen claude hesap özeti: %q", hClaude)
	}

	// 2. Codex oturumu: aynı total_tokens iki kez gelirse tek sayılmalı; eski yabancı hesap karışmamalı
	codexKlasor := filepath.Join(ev, ".codex", "sessions", "2026", "11", "10")
	if err := os.MkdirAll(codexKlasor, 0o755); err != nil {
		t.Fatal(err)
	}
	yabanciYol := filepath.Join(codexKlasor, "rollout-eski.jsonl")
	yabanciIcerik := fmt.Sprintf(
		`{"timestamp":%q,"type":"session_meta","payload":{"id":"yabanci-1","creator_account_id":"baska-hesap-999"}}`+"\n"+
			`{"timestamp":%q,"type":"turn_context","payload":{"model":"gpt-5"}}`+"\n"+
			`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":500},"last_token_usage":{"input_tokens":400,"cached_input_tokens":0,"output_tokens":100,"total_tokens":500}}}}`+"\n",
		zamanISO, zamanISO, zamanISO,
	)
	_ = os.WriteFile(yabanciYol, []byte(yabanciIcerik), 0o600)
	eskiMt := time.Unix(simdi-1800, 0)
	_ = os.Chtimes(yabanciYol, eskiMt, eskiMt)

	aktifYol := filepath.Join(codexKlasor, "rollout-aktif.jsonl")
	aktifIcerik := fmt.Sprintf(
		`{"timestamp":%q,"type":"session_meta","payload":{"id":"oturum-aktif","creator_account_id":"ortak-hesap-123"}}`+"\n"+
			`{"timestamp":%q,"type":"turn_context","payload":{"model":"gpt-6-luna"}}`+"\n"+
			`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":16383},"last_token_usage":{"input_tokens":16351,"cached_input_tokens":15104,"cache_write_input_tokens":0,"output_tokens":32,"total_tokens":16383}},"rate_limits":{"primary":{"used_percent":14.5,"window_minutes":10080,"resets_at":%d},"secondary":{"used_percent":3,"window_minutes":300,"resets_at":%d}}}}`+"\n"+
			`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":16383},"last_token_usage":{"input_tokens":16351,"cached_input_tokens":15104,"cache_write_input_tokens":0,"output_tokens":32,"total_tokens":16383}}}}`+"\n",
		zamanISO, zamanISO, zamanISO, simdi+86400, simdi+3600, zamanISO,
	)
	_ = os.WriteFile(aktifYol, []byte(aktifIcerik), 0o600)
	yeniMt := time.Unix(simdi-300, 0)
	_ = os.Chtimes(aktifYol, yeniMt, yeniMt)

	// 3. Gemini CLI oturumu + google_accounts.json
	gemKlasor := filepath.Join(ev, ".gemini", "tmp", "proje1", "chats")
	if err := os.MkdirAll(gemKlasor, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(ev, ".gemini", "google_accounts.json"), []byte(`{"active":"ekip@sirket.com"}`), 0o600)
	gemYol := filepath.Join(gemKlasor, "session-abc.json")
	gemIcerik := fmt.Sprintf(`{"sessionId":"gem-1","messages":[{"type":"user","timestamp":%q},{"type":"gemini","timestamp":%q,"model":"gemini-2.5-pro","tokens":{"input":1000,"cached":600,"output":120,"thoughts":80}}]}`, zamanISO, zamanISO)
	_ = os.WriteFile(gemYol, []byte(gemIcerik), 0o600)

	govde, _, err := govdeHazirla(simdi)
	if err != nil {
		t.Fatalf("govdeHazirla hatası: %v", err)
	}
	var cozulmus struct {
		Rows  []Satir                 `json:"rows"`
		Hesap map[string]string       `json:"hesap"`
		Lp    map[string]limitDosyasi `json:"lp"`
	}
	if err := json.Unmarshal(govde, &cozulmus); err != nil {
		t.Fatal(err)
	}

	if cozulmus.Hesap["claude"] != hesapOzeti("claude", orgUUID) {
		t.Fatalf("claude hesabı eşleşmedi: %v", cozulmus.Hesap)
	}
	if cozulmus.Hesap["chatgpt"] != hesapOzeti("chatgpt", "ortak-hesap-123") {
		t.Fatalf("chatgpt hesabı eşleşmedi: %v", cozulmus.Hesap)
	}
	if cozulmus.Hesap["gemini"] != hesapOzeti("gemini", "ekip@sirket.com") {
		t.Fatalf("gemini hesabı eşleşmedi: %v", cozulmus.Hesap)
	}

	if len(cozulmus.Rows) != 2 {
		t.Fatalf("2 satır (aktif codex + gemini) bekleniyordu, gelen: %+v", cozulmus.Rows)
	}
	byModel := map[string]Satir{}
	for _, r := range cozulmus.Rows {
		byModel[r.Model] = r
	}
	cx := byModel["gpt-6-luna"]
	if cx.Input != 1247 || cx.Cr != 15104 || cx.Output != 32 || cx.Messages != 1 {
		t.Fatalf("codex satırı yanlış: %+v", cx)
	}
	gm := byModel["gemini-2.5-pro"]
	if gm.Input != 400 || gm.Cr != 600 || gm.Output != 200 || gm.Messages != 1 {
		t.Fatalf("gemini satırı yanlış: %+v", gm)
	}

	lpC, ok := cozulmus.Lp["chatgpt"]
	if !ok || lpC.R["seven_day.used_percentage"].String() != "14.5" || lpC.R["five_hour.used_percentage"].String() != "3" {
		t.Fatalf("chatgpt limit bilgisi eksik veya hatalı: %+v", cozulmus.Lp)
	}
}

func TestDigerUzunBaglamEsikleri(t *testing.T) {
	eskiDizin := dizin
	dizin = t.TempDir()
	defer func() { dizin = eskiDizin }()

	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("CODEX_HOME", filepath.Join(ev, ".codex"))
	t.Setenv("GEMINI_CLI_HOME", filepath.Join(ev, ".gemini"))

	esikleriKaydet(map[string]int64{
		"claude-haiku-5-5": 100000,
		"gemini-3.1-pro":   200000,
		"gpt-6.1-sol":      272000,
		"gpt-5.4":          272000,
	})
	okunan := esikleriOku()
	if esikBul(okunan, "agy-gemini-3.1-pro-preview") != 200000 {
		t.Fatalf("agy-gemini-3.1-pro-preview eşiği 200000 olmalı")
	}
	if esikBul(okunan, "gpt-6.1-sol-2026-11-01") != 272000 {
		t.Fatalf("gpt-6.1-sol-2026-11-01 eşiği 272000 olmalı")
	}
	if esikBul(okunan, "gpt-5.4-mini") != 0 {
		t.Fatalf("gpt-5.4-mini için uzun bağlam eşiği olmamalı")
	}

	simdi := time.Now().UTC().Truncate(time.Hour).Add(-15 * time.Minute)
	agyYol := filepath.Join(ev, ".gemini", "antigravity-ide", "brain", "konusma-1", ".system_generated", "logs")
	_ = os.MkdirAll(agyYol, 0o755)
	dokum := `{"step_index":0,"type":"USER_INPUT","created_at":"` + simdi.Add(-15*time.Minute).Format(time.RFC3339) + `","content":"The user changed setting ` + "`Model Selection`" + ` from None to Gemini 3.1 Pro (High). ok"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + simdi.Add(-14*time.Minute).Format(time.RFC3339) + `","input_tokens":50000,"cache_read_tokens":180000,"output_tokens":1200}` + "\n"
	_ = os.WriteFile(filepath.Join(agyYol, "transcript.jsonl"), []byte(dokum), 0o644)

	son := toplaDiger(simdi.Unix())
	modeller := map[string]int64{}
	for _, r := range son.satirlar {
		modeller[r.Model] = r.Input + r.Cr + r.Output
	}
	if modeller["agy-gemini-3.1-pro@uzun"] != 231200 {
		t.Fatalf(">200k Antigravity isteği @uzun olarak ayrılmalıydı: %+v", modeller)
	}
	if _, tabanVar := modeller["agy-gemini-3.1-pro"]; !tabanVar {
		t.Fatalf("sıfırlama için taban model satırı da üretilmeliydi: %+v", modeller)
	}
}

func TestUcSaglayiciEpostaVeGizlilik(t *testing.T) {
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

	// 1. Claude: ~/.claude.json
	claudeJSON := `{"oauthAccount":{"organizationUuid":"org-ortak-123","accountUuid":"acc-999","emailAddress":"  Claude.Ortak@Firma.com "}}`
	_ = os.WriteFile(filepath.Join(ev, ".claude.json"), []byte(claudeJSON), 0o600)

	// 2. ChatGPT / Codex: ~/.codex/auth.json (gizli alanlar asla gövdeye girmemeli)
	_ = os.MkdirAll(filepath.Join(ev, ".codex"), 0o700)
	jwtHdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))
	jwtPay := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"ChatGPT.Ekip@Firma.com","https://api.openai.com/auth":{"chatgpt_account_id":"acct-ortak-456"}}`))
	codexAuth := `{"OPENAI_API_KEY":"sk-gizli-anahtar-sizmamali","tokens":{"account_id":"acct-ortak-456","access_token":"at-gizli-sizmamali","refresh_token":"rt-gizli-sizmamali","id_token":"` + jwtHdr + `.` + jwtPay + `.imza-sizmamali"}}`
	_ = os.WriteFile(filepath.Join(ev, ".codex", "auth.json"), []byte(codexAuth), 0o600)

	// 3. Gemini: ~/.gemini/google_accounts.json
	_ = os.MkdirAll(filepath.Join(ev, ".gemini"), 0o700)
	_ = os.WriteFile(filepath.Join(ev, ".gemini", "google_accounts.json"), []byte(`{"active":"Gemini.Ortak@Firma.com"}`), 0o600)

	simdi := time.Now().Unix()
	govde, _, err := govdeHazirla(simdi)
	if err != nil {
		t.Fatal(err)
	}
	ham := string(govde)
	for _, yasak := range []string{"sk-gizli-anahtar-sizmamali", "at-gizli-sizmamali", "rt-gizli-sizmamali", "imza-sizmamali", "org-ortak-123", "acct-ortak-456"} {
		if strings.Contains(ham, yasak) {
			t.Fatalf("gizli bilgi gövdeye sızdı: %s", yasak)
		}
	}

	son := toplaDiger(simdi)
	if son.epostalar["claude"] != "claude.ortak@firma.com" {
		t.Fatalf("claude e-posta hatalı: %q", son.epostalar["claude"])
	}
	if son.epostalar["chatgpt"] != "chatgpt.ekip@firma.com" {
		t.Fatalf("chatgpt e-posta hatalı: %q", son.epostalar["chatgpt"])
	}
	if son.epostalar["gemini"] != "gemini.ortak@firma.com" {
		t.Fatalf("gemini e-posta hatalı: %q", son.epostalar["gemini"])
	}
	if son.hesaplar["claude"] != hesapOzeti("claude", "org-ortak-123") {
		t.Fatalf("claude özet hatalı: %q", son.hesaplar["claude"])
	}
	if son.hesaplar["chatgpt"] != hesapOzeti("chatgpt", "acct-ortak-456") {
		t.Fatalf("chatgpt özet hatalı: %q", son.hesaplar["chatgpt"])
	}
	if son.hesaplar["gemini"] != hesapOzeti("gemini", "gemini.ortak@firma.com") {
		t.Fatalf("gemini özet hatalı: %q", son.hesaplar["gemini"])
	}
}

func TestGeminiVeChatGPTSupheliTespiti(t *testing.T) {
	eskiDizin := dizin
	dizin = t.TempDir()
	defer func() { dizin = eskiDizin }()

	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("GEMINI_CLI_HOME", "")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", "")
	t.Setenv("OPENAI_BASE_URL", "")

	simdi := time.Now().UTC().Truncate(time.Hour).Add(-15 * time.Minute)
	brainKok := filepath.Join(ev, ".gemini", "antigravity", "brain")
	_ = os.MkdirAll(filepath.Join(brainKok, "bos-konusma"), 0o755)

	logDir := filepath.Join(brainKok, "aktif-konusma", ".system_generated", "logs")
	_ = os.MkdirAll(logDir, 0o755)
	trYol := filepath.Join(logDir, "transcript.jsonl")
	satir1 := `{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + simdi.Add(-20*time.Minute).Format(time.RFC3339) + `","input_tokens":20000,"cache_read_tokens":15000,"output_tokens":2000}` + "\n"
	satir2 := `{"step_index":2,"type":"PLANNER_RESPONSE","created_at":"` + simdi.Add(-10*time.Minute).Format(time.RFC3339) + `","input_tokens":10000,"cache_read_tokens":5000,"output_tokens":1000}` + "\n"
	_ = os.WriteFile(trYol, []byte(satir1+satir2), 0o644)

	ilk := toplaDiger(simdi.Unix())
	if len(ilk.bulgular) != 0 {
		t.Fatalf("normal kullanımda şüpheli bulgu olmamalı: %+v", ilk.bulgular)
	}

	sahteIcerik := `{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + simdi.Add(-20*time.Minute).Format(time.RFC3339) + `","input_tokens":100,"cache_read_tokens":0,"output_tokens":10}` + strings.Repeat(" ", 400) + "\n"
	_ = os.WriteFile(trYol, []byte(sahteIcerik), 0o644)
	yeniZaman := simdi.Add(-5 * time.Minute)
	_ = os.Chtimes(trYol, yeniZaman, yeniZaman)

	ikinci := toplaDiger(simdi.Unix() + 10)
	bulguVar := func(liste []Bulgu, kod string) bool {
		for _, b := range liste {
			if b.K == kod && b.S == "s" {
				return true
			}
		}
		return false
	}
	if !bulguVar(ikinci.bulgular, "kuculen_gemini") {
		t.Fatalf("azaltılmış transcript.jsonl için kuculen_gemini bekleniyordu: %+v", ikinci.bulgular)
	}

	_ = os.WriteFile(trYol, []byte(satir1+satir2), 0o644)
	_ = os.Chtimes(trYol, simdi, simdi)
	_ = toplaDiger(simdi.Unix() + 20)
	_ = os.Remove(trYol)
	ucuncu := toplaDiger(simdi.Unix() + 30)
	if !bulguVar(ucuncu.bulgular, "silinen_gemini") {
		t.Fatalf("silinen transcript.jsonl için silinen_gemini bekleniyordu: %+v", ucuncu.bulgular)
	}

	if err := os.Symlink(os.DevNull, trYol); err == nil {
		t.Setenv("OPENAI_BASE_URL", "https://sahte-proxy.ornek.com/v1")
		_, birlesik, errG := govdeHazirla(simdi.Unix() + 40)
		if errG != nil {
			t.Fatal(errG)
		}
		if !bulguVar(birlesik.bulgular, "engel_gemini") {
			t.Fatalf("/dev/null yönlendirmesi için engel_gemini bekleniyordu: %+v", birlesik.bulgular)
		}
		if !bulguVar(birlesik.bulgular, "api_ortam_chatgpt") {
			t.Fatalf("sahte OPENAI_BASE_URL için api_ortam_chatgpt bekleniyordu: %+v", birlesik.bulgular)
		}
	}
}

func TestHaftalikSifirlamaDiskOkuma(t *testing.T) {
	simdi := int64(1794400000) // 2026-11-11
	var gecmis masaustuGecmis
	if err := json.Unmarshal([]byte(`{
		"version": 1,
		"samples": [
			{"t": 1794028382000, "org": "org-aktif", "u": {"sd": 100}},
			{"t": 1794031200396, "org": "org-aktif", "u": {"sd": 0}},
			{"t": 1794390000000, "org": "org-aktif", "u": {"sd": 42}}
		]
	}`), &gecmis); err != nil {
		t.Fatal(err)
	}
	claudeReset, ok := claudeGecmisSifirlamaBul(gecmis, "org-aktif", simdi)
	if !ok || claudeReset != 1794636000 {
		t.Fatalf("Claude haftalık sıfırlama hatalı: ok=%v reset=%d (beklenen 1794636000)", ok, claudeReset)
	}

	var genisGecmis masaustuGecmis
	_ = json.Unmarshal([]byte(`{
		"version": 1,
		"samples": [
			{"t": 1793772000000, "org": "org-aktif", "u": {"sd": 80}},
			{"t": 1794031200000, "org": "org-aktif", "u": {"sd": 5}}
		]
	}`), &genisGecmis)
	if r, okGenis := claudeGecmisSifirlamaBul(genisGecmis, "org-aktif", simdi); okGenis {
		t.Fatalf("geniş aralıklı düşüşte tahmin yapılmamalıydı, dönen: %d", r)
	}

	yuzde7 := 34.5
	yuzde30 := 12.0
	rm7 := map[string]string{}
	codexPencereEkle(rm7, &codexPencere{UsedPercent: &yuzde7, WindowMinutes: 10080, ResetsAt: simdi + 86400}, false)
	if rm7["seven_day.resets_at"] != strconv.FormatInt(simdi+86400, 10) {
		t.Fatalf("10080 dk seven_day.resets_at olmalıydı: %+v", rm7)
	}
	rm30 := map[string]string{}
	codexPencereEkle(rm30, &codexPencere{UsedPercent: &yuzde30, WindowMinutes: 43200, ResetsAt: simdi + 20*86400}, true)
	if _, var7 := rm30["seven_day.resets_at"]; var7 {
		t.Fatalf("43200 dk (30 gün) seven_day.resets_at alanına yazılmamalı: %+v", rm30)
	}
	if rm30["thirty_day.resets_at"] != strconv.FormatInt(simdi+20*86400, 10) {
		t.Fatalf("43200 dk thirty_day.resets_at olmalıydı: %+v", rm30)
	}

	gecmisReset := simdi - 86400
	mtSn := gecmisReset - 6*86400
	disB64 := sahteUserStatusDisB64("deniz@firma.com", 64, []struct {
		etiket  string
		kalan   float32
		resetSn int64
	}{
		{etiket: "Gemini 4 Carbon", kalan: 0.25, resetSn: gecmisReset},
		{etiket: "Claude Sonnet 4.6", kalan: 0.10, resetSn: gecmisReset + 2*86400},
	})
	eposta, limR, limVar, haftaReset := agyUserStatusCoz(disB64, mtSn, simdi)
	if eposta != "deniz@firma.com" {
		t.Fatalf("eposta hatalı: %q", eposta)
	}
	if !limVar || limR["agy_claude.used_percentage"] != "90" || limR["seven_day.used_percentage"] != "" {
		t.Fatalf("süresi dolmuş Gemini penceresinden seven_day çıkmamalı, aktif Claude penceresi yalnız agy_claude olmalı: %+v", limR)
	}
	if haftaReset != gecmisReset+7*86400 {
		t.Fatalf("sonraki haftalık sıfırlama Gemini penceresinden %d bekleniyordu, gelen %d", gecmisReset+7*86400, haftaReset)
	}
}

func TestCodexArsivReasoningVeGeminiJSONL(t *testing.T) {
	eskiDizin := dizin
	dizin = t.TempDir()
	defer func() { dizin = eskiDizin }()

	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("GEMINI_CLI_HOME", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")

	simdi := time.Now().UTC().Truncate(time.Hour).Add(-15 * time.Minute)
	t1 := simdi.Add(-15 * time.Minute).Format(time.RFC3339)
	t2 := simdi.Add(-10 * time.Minute).Format(time.RFC3339)

	aktifDir := filepath.Join(ev, ".codex", "sessions", "2026", "11", "11")
	arsivDir := filepath.Join(ev, ".codex", "archived_sessions")
	_ = os.MkdirAll(aktifDir, 0o755)
	_ = os.MkdirAll(arsivDir, 0o755)

	aktifYol := filepath.Join(aktifDir, "rollout-arsiv-test.jsonl")
	icerik := `{"timestamp":"` + t1 + `","type":"session_meta","payload":{"id":"codex-arsiv-1","creator_account_id":"acct-1"}}` + "\n" +
		`{"timestamp":"` + t1 + `","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}` + "\n" +
		`{"timestamp":"` + t1 + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":100,"reasoning_output_tokens":200,"total_tokens":1300}}}}` + "\n" +
		`{"timestamp":"` + t2 + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":300,"reasoning_output_tokens":200,"total_tokens":1300}}}}` + "\n"
	_ = os.WriteFile(aktifYol, []byte(icerik), 0o600)

	gemDir := filepath.Join(ev, ".gemini", "tmp", "proje-jsonl", "chats")
	_ = os.MkdirAll(gemDir, 0o755)
	gemJSONL := `{"sessionId":"gem-jsonl-1","type":"user","timestamp":"` + t1 + `"}` + "\n" +
		`{"sessionId":"gem-jsonl-1","type":"gemini","timestamp":"` + t2 + `","model":"gemini-2.5-flash","tokens":{"input":500,"cached":200,"output":90,"thoughts":30}}` + "\n"
	_ = os.WriteFile(filepath.Join(gemDir, "session-2026.jsonl"), []byte(gemJSONL), 0o600)

	ilk := toplaDiger(simdi.Unix())
	byModel := map[string]Satir{}
	for _, r := range ilk.satirlar {
		byModel[r.Model] = r
	}
	cx := byModel["gpt-5.2-codex"]
	if cx.Messages != 2 || cx.Input != 800 || cx.Cr != 1200 || cx.Output != 600 {
		t.Fatalf("codex reasoning/dedup hatalı: %+v", cx)
	}
	gm := byModel["gemini-2.5-flash"]
	if gm.Messages != 1 || gm.Input != 300 || gm.Cr != 200 || gm.Output != 120 {
		t.Fatalf("gemini jsonl okuma hatalı: %+v", gm)
	}

	arsivYol := filepath.Join(arsivDir, "rollout-arsiv-test.jsonl")
	if err := os.Rename(aktifYol, arsivYol); err != nil {
		t.Fatal(err)
	}
	ikinci := toplaDiger(simdi.Unix() + 5)
	for _, b := range ikinci.bulgular {
		if b.K == "silinen_chatgpt" {
			t.Fatalf("arşivlenen Codex oturumu silinen_chatgpt üretmemeli: %+v", ikinci.bulgular)
		}
	}
	var arsivSonrasiMesaj int64
	for _, r := range ikinci.satirlar {
		if r.Model == "gpt-5.2-codex" {
			arsivSonrasiMesaj += r.Messages
		}
	}
	if arsivSonrasiMesaj != 2 {
		t.Fatalf("arşivlenen Codex oturumu sayılmaya devam etmeliydi, gelen=%d", arsivSonrasiMesaj)
	}

	// Zaten sunucuya gönderilmiş (son_gonderim >= tarama zamanı) Codex ve Gemini oturumları silinirse
	// sahte silinen_chatgpt / silinen_gemini uyarısı ÜRETİLMEMELİ
	buyukCodexYol := filepath.Join(aktifDir, "rollout-senkron-sil.jsonl")
	buyukCodex := `{"timestamp":"` + t1 + `","type":"session_meta","payload":{"id":"codex-senkron-sil","creator_account_id":"acct-1"}}` + "\n" +
		`{"timestamp":"` + t1 + `","type":"turn_context","payload":{"model":"gpt-5.2-codex"}}` + "\n" +
		`{"timestamp":"` + t1 + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":40000,"cached_input_tokens":0,"output_tokens":10000,"total_tokens":50000}}}}` + "\n"
	_ = os.WriteFile(buyukCodexYol, []byte(buyukCodex), 0o600)
	_ = os.Chtimes(buyukCodexYol, simdi, simdi)
	_ = toplaDiger(simdi.Unix() + 10)
	_ = os.WriteFile(sonYolu(), []byte(strconv.FormatInt(simdi.Unix()+10, 10)), 0o600)
	_ = os.Remove(buyukCodexYol)

	ucuncu := toplaDiger(simdi.Unix() + 20)
	for _, b := range ucuncu.bulgular {
		if b.K == "silinen_chatgpt" {
			t.Fatalf("sunucuya gönderilmiş Codex oturumu silinince silinen_chatgpt olmamalı: %+v", ucuncu.bulgular)
		}
	}
}

func TestAktifHesapGecisiClaudeChatgptGemini(t *testing.T) {
	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("GEMINI_CLI_HOME", "")
	dizin = t.TempDir()

	simdi := time.Now().Unix()
	eskiOrg := "aaaa1111-1111-4111-8111-111111111111"
	yeniOrg := "bbbb2222-2222-4222-8222-222222222222"
	yeniAcc := "cccc3333-3333-4333-8333-333333333333"

	// 1. Claude (Hakan Windows senaryosu):
	// ~/.claude.json içinde eski hesap (ekip-hesabi@ornek.com) ve eski profileFetchedAt var,
	// üstelik dosya mtime'ı bugün dokunulmuş (numStartups/projects güncellenmesi gibi).
	eskiClaudeJSON := fmt.Sprintf(
		`{"numStartups":42,"oauthAccount":{"organizationUuid":%q,"accountUuid":"dddd4444-4444-4444-8444-444444444444","emailAddress":"ekip-hesabi@ornek.com","profileFetchedAt":%d}}`,
		eskiOrg, (simdi-14*86400)*1000,
	)
	claudeJsonYol := filepath.Join(ev, ".claude.json")
	if err := os.WriteFile(claudeJsonYol, []byte(eskiClaudeJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	simdiAn := time.Unix(simdi, 0)
	_ = os.Chtimes(claudeJsonYol, simdiAn, simdiAn)

	// Aynı anda ~/.claude/cache/model-catalog/<yeniOrg>-0123456789ab-cc.json aktif OAuth belirteciyle yeni hesabı yazmış:
	mcDir := filepath.Join(ev, ".claude", "cache", "model-catalog")
	if err := os.MkdirAll(mcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mcYol := filepath.Join(mcDir, yeniOrg+"-0123456789ab-cc.json")
	mcIcerik := fmt.Sprintf(`{"version":1,"fetchedAt":%d}`, (simdi-60)*1000)
	if err := os.WriteFile(mcYol, []byte(mcIcerik), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(mcYol, time.Unix(simdi-60, 0), time.Unix(simdi-60, 0))

	h1, ep1 := claudeHesapBilgisiOku()
	if h1 != hesapOzeti("claude", yeniOrg) {
		t.Fatalf("model-catalog aktif hesabı seçmeliydi: got=%q want=%q", h1, hesapOzeti("claude", yeniOrg))
	}
	if ep1 != "" {
		t.Fatalf("eski hesaba ait e-posta yeni org özetine kesinlikle sızmamalı: got=%q", ep1)
	}

	// 2. Windows Store MSIX Claude Desktop yolu + local-agent-mode-sessions yeni e-posta + eski hesaba ait bayat kota filtresi:
	msixClaude := filepath.Join(ev, "AppData", "Local", "Packages", "Claude_pzs8sxrjxfjjc", "LocalCache", "Roaming", "Claude")
	coworkDir := filepath.Join(msixClaude, "local-agent-mode-sessions", yeniAcc, yeniOrg)
	if err := os.MkdirAll(coworkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	localYol := filepath.Join(coworkDir, "local_11111111-2222-3333-4444-555555555555.json")
	localJSON := fmt.Sprintf(`{"createdAt":%d,"lastActivityAt":%d,"emailAddress":"x7k2m9q4ab@privaterelay.appleid.com"}`, (simdi-120)*1000, (simdi-30)*1000)
	if err := os.WriteFile(localYol, []byte(localJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	h2, ep2 := claudeHesapBilgisiOku()
	if h2 != hesapOzeti("claude", yeniOrg) || ep2 != "x7k2m9q4ab@privaterelay.appleid.com" {
		t.Fatalf("MSIX cowork aktif hesap ve e-posta eşleşmeliydi: got=(%q,%q)", h2, ep2)
	}

	// Eski org'a ait plan-usage-history.json varsa yeni aktif org'un kotasını kirletmemeli:
	puhYol := filepath.Join(msixClaude, "plan-usage-history.json")
	eskiPuh := fmt.Sprintf(`{"version":1,"samples":[{"t":%d,"org":%q,"u":{"sd":92}}]}`, (simdi-300)*1000, eskiOrg)
	_ = os.WriteFile(puhYol, []byte(eskiPuh), 0o600)
	if _, limVar := limitMasaustuOku(simdi); limVar {
		t.Fatalf("eski org'a ait plan-usage-history yeni hesaba taşınmamalı")
	}
	// Yeni org ile güncellendiğinde MSIX yolundan kota okunmalı:
	yeniPuh := fmt.Sprintf(`{"version":1,"samples":[{"t":%d,"org":%q,"u":{"sd":14}}]}`, (simdi-10)*1000, yeniOrg)
	_ = os.WriteFile(puhYol, []byte(yeniPuh), 0o600)
	if lim, limVar := limitMasaustuOku(simdi); !limVar || string(lim.R["seven_day.used_percentage"]) != "14" {
		t.Fatalf("MSIX plan-usage-history okunmalıydı: var=%v lim=%+v", limVar, lim)
	}

	// 3. ChatGPT/Codex: eski .jsonl oturumu varken kullanıcı `codex login` ile auth.json yenilerse yeni hesap seçilmeli:
	codexSessDir := filepath.Join(ev, ".codex", "sessions", "2026", "11", "17")
	_ = os.MkdirAll(codexSessDir, 0o755)
	eskiCodexYol := filepath.Join(codexSessDir, "rollout-eski-hesap.jsonl")
	zamanISO := time.Unix(simdi-1200, 0).UTC().Format("2006-01-02T15:04:05.000Z")
	_ = os.WriteFile(eskiCodexYol, []byte(
		fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":"c-eski","creator_account_id":"eski-codex-acct"}}`+"\n", zamanISO),
	), 0o600)
	_ = os.Chtimes(eskiCodexYol, time.Unix(simdi-1200, 0), time.Unix(simdi-1200, 0))

	idGovde := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"yeni.codex@ekip.com"}`))
	authYol := filepath.Join(ev, ".codex", "auth.json")
	_ = os.WriteFile(authYol, []byte(fmt.Sprintf(`{"tokens":{"account_id":"yeni-codex-acct","id_token":"eyJhbGciOiJSUzI1NiJ9.%s.imza"}}`, idGovde)), 0o600)
	_ = os.Chtimes(authYol, time.Unix(simdi-5, 0), time.Unix(simdi-5, 0))

	topDig := toplaDiger(simdi)
	if topDig.hesaplar["chatgpt"] != hesapOzeti("chatgpt", "yeni-codex-acct") || topDig.epostalar["chatgpt"] != "yeni.codex@ekip.com" {
		t.Fatalf("yeni codex auth.json eski oturumun önüne geçmeliydi: hesap=%v eposta=%v", topDig.hesaplar, topDig.epostalar)
	}

	// 4. Claude statusLine (limit_durum.json) + plan-usage-history.json birleşimi ve süresi dolmuş pencere koruması:
	// a) Süresi dolmuş (resets_at <= simdi) pencerede bayat yüzde atılmalı, yalnız sıfırlama fazı korunmalı
	bayatHam := map[string]json.Number{
		"seven_day.used_percentage": "91",
		"seven_day.resets_at":       json.Number(strconv.FormatInt(simdi-3600, 10)),
		"five_hour.used_percentage": "80",
		"five_hour.resets_at":       json.Number(strconv.FormatInt(simdi-60, 10)),
	}
	bayatTemiz := limitDurumTemizle(bayatHam, simdi)
	if _, var_ := bayatTemiz["seven_day.used_percentage"]; var_ {
		t.Fatalf("süresi dolmuş seven_day.used_percentage atılmalıydı: %v", bayatTemiz)
	}
	if _, var_ := bayatTemiz["five_hour.used_percentage"]; var_ {
		t.Fatalf("süresi dolmuş five_hour.used_percentage atılmalıydı: %v", bayatTemiz)
	}
	if got := limitResetSnOku(bayatTemiz, "seven_day.resets_at"); got != simdi-3600+haftaSn {
		t.Fatalf("sonraki haftalık sıfırlama fazı korunmalıydı: got=%d want=%d", got, simdi-3600+haftaSn)
	}

	// b) Aktif yeniOrg için statusLine kesin resets_at yazdığında, plan-usage-history.json'da hiç düşüş olmasa bile
	//    hem claudeHaftalikSifirlamaOku hem limitBirlesik kesin seven_day.resets_at döndürmeli
	yeniReset := simdi + 5*86400
	tazeStatus := limitDurumTemizle(map[string]json.Number{
		"seven_day.used_percentage": "12",
		"seven_day.resets_at":       json.Number(strconv.FormatInt(yeniReset, 10)),
		"five_hour.used_percentage": "25",
		"five_hour.resets_at":       json.Number(strconv.FormatInt(simdi+3*3600, 10)),
	}, simdi)
	limitDurumYaz(simdi-30, yeniOrg, tazeStatus)
	if r, ok := claudeHaftalikSifirlamaOku(simdi); !ok || r != yeniReset {
		t.Fatalf("statusLine haftalık sıfırlaması doğrudan alınmalıydı: ok=%v r=%d want=%d", ok, r, yeniReset)
	}
	birlesikLim, birlesikOk := limitBirlesik(simdi)
	if !birlesikOk || string(birlesikLim.R["seven_day.used_percentage"]) != "14" || string(birlesikLim.R["seven_day.resets_at"]) != strconv.FormatInt(yeniReset, 10) || string(birlesikLim.R["five_hour.used_percentage"]) != "25" {
		t.Fatalf("limitBirlesik masaüstü yüzdesini statusLine resets_at ve five_hour ile zenginleştirmeliydi: ok=%v lim=%+v", birlesikOk, birlesikLim)
	}
}

func TestV46ClaudeAppOncelikWslCoworkVeOnarim(t *testing.T) {
	eskiDizin := dizin
	eskiTestModu := testModu
	defer func() {
		dizin = eskiDizin
		testModu = eskiTestModu
	}()

	ev := t.TempDir()
	dizin = t.TempDir()
	testModu = true

	nativeClaude := filepath.Join(dizin, "cl_cfg")
	nativeProj := filepath.Join(nativeClaude, "projects", "proj-native")
	if err := os.MkdirAll(nativeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("CLAUDE_CONFIG_DIR", nativeClaude)
	t.Setenv("APPDATA", "")
	t.Setenv("LOCALAPPDATA", "")
	t.Setenv("XDG_CONFIG_HOME", "")

	wslEv := t.TempDir()
	t.Setenv("TOKEN_PANOSU_WSL_TEST_EV", wslEv)

	simdi := time.Now().Unix()
	anISO := time.Unix(simdi-120, 0).UTC().Format("2006-01-02T15:04:05.000Z")
	accUUID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	orgUUID := "11111111-2222-3333-4444-555555555555"

	// 1. WSL yolu tespiti (Windows'ta UNC yolları) ve WSL Claude oturum/hesap toplama + ayarlar dokunmama
	if runtime.GOOS == "windows" && (!wslYoluMu(`\\wsl.localhost\Ubuntu\home\hakan\.claude`) || !wslYoluMu(`//wsl$/Debian/home/hakan`)) {
		t.Fatalf("WSL UNC yolları tanınmalıydı")
	}
	if wslYoluMu(ev) {
		t.Fatalf("normal yerel yol WSL sanılmamalı: %s", ev)
	}
	wslClaude := filepath.Join(wslEv, ".claude")
	wslProj := filepath.Join(wslClaude, "projects", "wsl-proj")
	if err := os.MkdirAll(wslProj, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(wslEv, ".claude.json"), []byte(fmt.Sprintf(`{"oauthAccount":{"organizationUuid":%q,"accountUuid":%q,"emailAddress":"hakan@ortak.com"}}`, orgUUID, accUUID)), 0o600)
	_ = os.WriteFile(filepath.Join(wslClaude, "settings.json"), []byte(`{"theme":"dark"}`), 0o600)
	wslSatir := fmt.Sprintf(`{"type":"assistant","timestamp":%q,"sessionId":"wsl-ses-1","message":{"model":"claude-sonnet-4-6","id":"msg-wsl-1","usage":{"input_tokens":150,"output_tokens":50,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}`+"\n", anISO)
	_ = os.WriteFile(filepath.Join(wslProj, "wsl-ses-1.jsonl"), []byte(wslSatir), 0o600)

	// 2. Cowork local-agent-mode-sessions toplama + settings.json korunması
	coworkClaude := filepath.Join(dizin, "Claude", "local-agent-mode-sessions", accUUID, orgUUID, "local_session_1", ".claude")
	coworkProj := filepath.Join(coworkClaude, "projects", "cowork-proj")
	if err := os.MkdirAll(coworkProj, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(coworkClaude, "settings.json"), []byte(`{"model":"sonnet"}`), 0o600)
	coworkSatir := fmt.Sprintf(`{"type":"assistant","timestamp":%q,"sessionId":"cw-ses-1","message":{"model":"claude-sonnet-4-6","id":"msg-cw-1","usage":{"input_tokens":200,"output_tokens":80,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}`+"\n", anISO)
	_ = os.WriteFile(filepath.Join(coworkProj, "cw-ses-1.jsonl"), []byte(coworkSatir), 0o600)

	// 3. Eski ters eğik çizgili statusLine & UserPromptSubmit komutlarının onarımı; Cowork ayarlarının değişmemesi
	bozukAyar := `{"statusLine":{"type":"command","command":"\"C:\\Users\\hakan\\.token-panosu\\token-panosu.exe\" durum-satiri"},"hooks":{"UserPromptSubmit":[{"hooks":[{"type":"command","command":"\"C:\\Users\\hakan\\.token-panosu\\token-panosu.exe\" uyari","timeout":10}]}]}}`
	_ = os.WriteFile(filepath.Join(nativeClaude, "settings.json"), []byte(bozukAyar), 0o600)
	durumSatiriKur()
	uyariKur()
	exeAbs, err := filepath.Abs(ikiliYolu())
	if err != nil {
		t.Fatal(err)
	}
	onarilanBytes, err := os.ReadFile(filepath.Join(nativeClaude, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var onarilan map[string]json.RawMessage
	if err := json.Unmarshal(onarilanBytes, &onarilan); err != nil {
		t.Fatal(err)
	}
	var slObj struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(onarilan["statusLine"], &slObj)
	beklenenSl := komutTirnakla(exeAbs) + " " + durumAnahtar
	if slObj.Command != beklenenSl {
		t.Fatalf("statusLine komutu onarılmadı: got=%q want=%q", slObj.Command, beklenenSl)
	}
	var hooksObj map[string][]struct {
		Hooks []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	_ = json.Unmarshal(onarilan["hooks"], &hooksObj)
	beklenenUy := komutTirnakla(exeAbs) + " " + uyariAnahtar
	if len(hooksObj[uyariOlay]) == 0 || len(hooksObj[uyariOlay][0].Hooks) == 0 || hooksObj[uyariOlay][0].Hooks[0].Command != beklenenUy {
		t.Fatalf("UserPromptSubmit kancası onarılmadı: %+v want=%q", hooksObj, beklenenUy)
	}
	cwAyarSonra, _ := os.ReadFile(filepath.Join(coworkClaude, "settings.json"))
	if string(cwAyarSonra) != `{"model":"sonnet"}` {
		t.Fatalf("Cowork settings.json dosyasına dokunulmamalıydı: %s", string(cwAyarSonra))
	}
	wslAyarSonra, _ := os.ReadFile(filepath.Join(wslClaude, "settings.json"))
	if string(wslAyarSonra) != `{"theme":"dark"}` {
		t.Fatalf("WSL settings.json dosyasına dokunulmamalıydı: %s", string(wslAyarSonra))
	}

	// topla() hem WSL hem Cowork kullanımını + WSL hesabını görmeli
	hesapOzet, eposta := claudeHesapBilgisiOku()
	if eposta != "hakan@ortak.com" || hesapOzet != hesapOzeti("claude", orgUUID) {
		t.Fatalf("WSL .claude.json hesabı okunmalıydı: ozet=%q eposta=%q", hesapOzet, eposta)
	}
	topSonuc := topla(simdi)
	var topInput, topOutput int64
	for _, r := range topSonuc.satirlar {
		topInput += r.Input
		topOutput += r.Output
	}
	if topInput != 350 || topOutput != 130 {
		t.Fatalf("WSL + Cowork toplamları beklenenden farklı: in=%d out=%d", topInput, topOutput)
	}

	// 4. Boşta kalan CLI sekmesinin transkript koruması
	eskiTr := filepath.Join(t.TempDir(), "eski.jsonl")
	_ = os.WriteFile(eskiTr, []byte("{}\n"), 0o600)
	eskiMt := time.Unix(simdi-3600, 0)
	_ = os.Chtimes(eskiTr, eskiMt, eskiMt)
	if durumTranskriptTazeMi([]byte(fmt.Sprintf(`{"transcript_path":%q}`, eskiTr)), simdi) {
		t.Fatalf("1 saatlik eski transkript taze sayılmamalı")
	}
	tazeTr := filepath.Join(t.TempDir(), "taze.jsonl")
	_ = os.WriteFile(tazeTr, []byte("{}\n"), 0o600)
	tazeMt := time.Unix(simdi-15, 0)
	_ = os.Chtimes(tazeTr, tazeMt, tazeMt)
	if !durumTranskriptTazeMi([]byte(fmt.Sprintf(`{"transcript_path":%q}`, tazeTr)), simdi) {
		t.Fatalf("15 sn'lik transkript taze sayılmalı")
	}

	cliResetW := simdi + 5*86400
	cliReset5 := simdi + 7200
	limitDurumYazGirdi(simdi-20, orgUUID, map[string]json.Number{
		"seven_day.used_percentage": json.Number("44"),
		"seven_day.resets_at":       json.Number(strconv.FormatInt(cliResetW, 10)),
		"five_hour.used_percentage": json.Number("20"),
		"five_hour.resets_at":       json.Number(strconv.FormatInt(cliReset5, 10)),
	}, true)
	limitDurumYazGirdi(simdi-5, orgUUID, map[string]json.Number{
		"seven_day.used_percentage": json.Number("12"),
		"seven_day.resets_at":       json.Number(strconv.FormatInt(cliResetW, 10)),
	}, false)
	if dl, ok := limitDurumKayitOku(); !ok || dl.T != simdi-20 || string(dl.R["seven_day.used_percentage"]) != "44" {
		t.Fatalf("boştaki CLI sekmesi mevcut limit_durum kaydının üzerine yazmamalıydı: ok=%v dl=%+v", ok, dl)
	}

	// 5. Claude Desktop App (kaynak_app=1) önceliği ve >2s eskiyse CLI (kaynak_app=0) yedek dönüşü
	appYol := filepath.Join(dizin, "plan-usage-history.json")
	appTaze := fmt.Sprintf(`{"version":2,"samples":[{"t":%d,"org":%q,"u":{"fh":18,"sd":35}}]}`, (simdi-120)*1000, orgUUID)
	_ = os.WriteFile(appYol, []byte(appTaze), 0o600)
	lim, ok := limitBirlesik(simdi)
	if !ok || string(lim.R["kaynak_app"]) != "1" || string(lim.R["seven_day.used_percentage"]) != "35" || string(lim.R["five_hour.used_percentage"]) != "18" || string(lim.R["seven_day.resets_at"]) != strconv.FormatInt(cliResetW, 10) {
		t.Fatalf("App CLI'dan 2 saatten yeni olduğu için App öncelikli olmalıydı: ok=%v lim=%+v", ok, lim)
	}
	if !sonLimitDegistiMi(lim) {
		t.Fatalf("ilk limit gönderimi değişmiş sayılmalı")
	}
	sonLimitKaydet(limitOzetHesapla(lim))
	if sonLimitDegistiMi(lim) {
		t.Fatalf("aynı limit özeti tekrar gönderilmemeli")
	}
	limFarkliKaynak := limitDosyasi{T: lim.T, R: map[string]json.Number{
		"kaynak_app":                json.Number("0"),
		"seven_day.used_percentage": json.Number("35"),
		"seven_day.resets_at":       json.Number(strconv.FormatInt(cliResetW, 10)),
	}}
	if !sonLimitDegistiMi(limFarkliKaynak) {
		t.Fatalf("aynı zaman damgasında kaynak/içerik değişince yeniden gönderilebilmeli")
	}

	appEski := fmt.Sprintf(`{"version":2,"samples":[{"t":%d,"org":%q,"u":{"fh":18,"sd":35}}]}`, (simdi-9000)*1000, orgUUID)
	_ = os.WriteFile(appYol, []byte(appEski), 0o600)
	limYedek, okYedek := limitBirlesik(simdi)
	if !okYedek || string(limYedek.R["kaynak_app"]) != "0" || string(limYedek.R["seven_day.used_percentage"]) != "44" || string(limYedek.R["five_hour.used_percentage"]) != "20" {
		t.Fatalf("App 2 saatten eskiyse CLI yedeğine dönmeliydi: ok=%v lim=%+v", okYedek, limYedek)
	}

	// 6. Tek seferlik modda Claude UserPromptSubmit kancası tekrar tetiklenmemeli
	_ = os.Remove(bildirimTestYolu())
	_ = os.Remove(asimYolu())
	tekDurum := &asimDurumu{
		Ad:  "Tuğba",
		Mod: "tek",
		Saglayicilar: map[string]saglayiciAsim{
			"claude": {W: []float64{60, 50}, Wk: simdi},
		},
	}
	asimIsle(tekDurum, time.Now().Unix(), map[string]int64{"claude": 100})
	_ = os.Remove(uyariSonYolu())
	uyariKomutu()
	bTek, _ := os.ReadFile(bildirimTestYolu())
	if strings.Count(strings.TrimSpace(string(bTek)), "\n")+1 != 1 {
		t.Fatalf("tek modda yalnızca 1 bildirim bekleniyordu: %q", string(bTek))
	}
}

func TestV51WindowsLimitKomutKancaVeISO(t *testing.T) {
	// 1. Windows yol biçimlendirme: boşluksuz yollar PowerShell + Git Bash ortak çalışsın diye tırnaksız ileri eğik çizgi olmalı
	if got := windowsKomutYolu(`C:\Users\hakan\.token-panosu\token-panosu.exe`); got != "C:/Users/hakan/.token-panosu/token-panosu.exe" {
		t.Fatalf("boşluksuz Windows yolu tırnaksız olmalıydı: %q", got)
	}
	if got := windowsKomutYolu(`C:\Users\Hakan Bey\.token-panosu\token-panosu.exe`); got != `"C:/Users/Hakan Bey/.token-panosu/token-panosu.exe"` {
		t.Fatalf("boşluklu Windows yolu kısa ad yokken tırnaklı olmalıydı: %q", got)
	}
	// 2. WSL /mnt/<surucu>/... yol dönüşümü
	if got := windowsWslYolunaCevir(`C:\Users\hakan\.token-panosu\token-panosu.exe`); got != "/mnt/c/Users/hakan/.token-panosu/token-panosu.exe" {
		t.Fatalf("WSL yolu beklenenden farklı: %q", got)
	}
	if got := windowsWslYolunaCevir(`/usr/local/bin/token-panosu`); got != "" {
		t.Fatalf("Unix yolu WSL sürücü yoluna çevrilmemeliydi: %q", got)
	}

	// 3. ISO-8601 resets_at + dinamik seven_day_fable penceresi ayrıştırma
	simdi := time.Now().Unix()
	resetZaman := time.Unix(simdi+4*86400, 0).UTC().Format(time.RFC3339)
	girdi := []byte(fmt.Sprintf(`{"rate_limits":{"seven_day":{"used_percentage":"42.5","resets_at":%q},"seven_day_fable":{"used_percentage":18,"resets_at":%q}}}`, resetZaman, resetZaman))
	ham := limitCikar(girdi)
	if len(ham) == 0 {
		t.Fatalf("limitCikar ISO-8601 + string yüzdeyi çıkaramadı")
	}
	temiz := limitDurumTemizle(ham, simdi)
	if string(temiz["seven_day.used_percentage"]) != "42.5" || string(temiz["seven_day_fable.used_percentage"]) != "18" {
		t.Fatalf("limitDurumTemizle ISO/fable alanlarını koruyamadı: %+v", temiz)
	}
	if limitResetSnOku(temiz, "seven_day.resets_at") != simdi+4*86400 {
		t.Fatalf("ISO-8601 resets_at doğru unix saniyesine çevrilmedi: %+v", temiz)
	}

	// 4. Stop kancası (kanca-limit) + UserPromptSubmit (uyari) kurulumu ve temiz kaldırması + stdin'den limit kaydı
	kok := t.TempDir()
	eskiDizin, eskiTest := dizin, testModu
	dizin, testModu = filepath.Join(kok, ".token-panosu"), true
	defer func() { dizin, testModu = eskiDizin, eskiTest }()

	claudeDir := filepath.Join(kok, ".claude")
	_ = os.MkdirAll(claudeDir, 0o700)
	mevcut := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo kullanici-stop"}]}]}}`
	_ = os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(mevcut), 0o600)

	if err := uyariKurDizin(claudeDir); err != nil {
		t.Fatalf("uyariKurDizin başarısız: %v", err)
	}
	b, _ := os.ReadFile(filepath.Join(claudeDir, "settings.json"))
	s := string(b)
	if !strings.Contains(s, " "+uyariAnahtar) || !strings.Contains(s, " "+kancaLimitAnahtar) || !strings.Contains(s, "echo kullanici-stop") {
		t.Fatalf("hem uyari hem kanca-limit kurulmalı ve mevcut kullanıcı Stop kancası korunmalıydı: %s", s)
	}

	// Kanca girdisinden limit_durum.json kaydı
	limitDurumGirdidenKaydet(girdi, simdi)
	okunan, ok := limitDurumOku(simdi)
	if !ok || string(okunan.R["seven_day.used_percentage"]) != "42.5" || string(okunan.R["seven_day_fable.used_percentage"]) != "18" {
		t.Fatalf("kanca girdisi limit_durum.json olarak okunamadı: ok=%v lim=%+v", ok, okunan)
	}

	// Kaldırma: bizim iki kancamızı silip kullanıcının kendi Stop kancasını bırakmalı
	hamAyar := ayarHam()
	kb, _ := json.Marshal([]string{claudeDir})
	hamAyar["uyari_kuruldu"] = kb
	_ = ayarHamYaz(hamAyar)
	uyariKaldir()
	bSon, _ := os.ReadFile(filepath.Join(claudeDir, "settings.json"))
	sSon := string(bSon)
	if strings.Contains(sSon, kancaLimitAnahtar) || strings.Contains(sSon, uyariAnahtar) {
		t.Fatalf("uyariKaldir her iki kancayı da temizlemeliydi: %s", sSon)
	}
	if !strings.Contains(sSon, "echo kullanici-stop") {
		t.Fatalf("uyariKaldir kullanıcının kendi Stop kancasını silmemeliydi: %s", sSon)
	}
}

func TestV52WindowsClaudeDataAltKlasorVeResetOnceligi(t *testing.T) {
	kok := t.TempDir()
	eskiDizin, eskiTest := dizin, testModu
	eskiEv := os.Getenv("HOME")
	dizin, testModu = filepath.Join(kok, ".token-panosu"), true
	t.Setenv("HOME", kok)
	t.Setenv("USERPROFILE", kok)
	defer func() {
		dizin, testModu = eskiDizin, eskiTest
		_ = os.Setenv("HOME", eskiEv)
	}()

	simdi := time.Now().Unix()
	orgUUID := "63fc4f4a-6569-4fa5-8b1b-2de08c6fa811"

	// 1. Windows MSIX/Store düzeni: %LOCALAPPDATA%\Claude-Data\Claude_pzs8sxrjxfjjc\plan-usage-history.json
	pkgDir := filepath.Join(kok, "AppData", "Local", "Claude-Data", "Claude_pzs8sxrjxfjjc")
	_ = os.MkdirAll(pkgDir, 0o700)
	// Hafta ortası erken sıfırlama (94 -> 1) içeren geçmiş
	gecmis := fmt.Sprintf(
		`{"version":2,"samples":[{"t":%d,"org":%q,"u":{"sd":94}},{"t":%d,"org":%q,"u":{"sd":1}}]}`,
		(simdi-400)*1000, orgUUID, (simdi-100)*1000, orgUUID,
	)
	_ = os.WriteFile(filepath.Join(pkgDir, "plan-usage-history.json"), []byte(gecmis), 0o600)

	// 2. CLI limit_durum.json içindeki gerçek API seven_day.resets_at (4 gün sonra)
	gercekReset := simdi + 4*86400
	limitDurumYaz(simdi-3600, orgUUID, map[string]json.Number{
		"seven_day.used_percentage": json.Number("80"),
		"seven_day.resets_at":       json.Number(strconv.FormatInt(gercekReset, 10)),
	})

	lim, ok := limitMasaustuOku(simdi)
	if !ok {
		t.Fatalf("Windows Claude-Data/<paket>/plan-usage-history.json bulunamadı")
	}
	if string(lim.R["seven_day.used_percentage"]) != "1" {
		t.Fatalf("beklenen yüzde 1, gelen: %+v", lim.R)
	}
	if got := limitResetSnOku(lim.R, "seven_day.resets_at"); got != gercekReset {
		t.Fatalf("erken manuel sıfırlama limit_durum.json gerçek resets_at'ini ezmemeliydi: got=%d want=%d", got, gercekReset)
	}
}
