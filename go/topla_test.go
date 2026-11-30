//go:build sag_claude || (!sag_gemini && !sag_chatgpt)

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sahte kayıt satırı: model claude-*, her mesaj 10 giriş + 5 çıkış
func sahteSatir(id string, ts time.Time) string {
	return fmt.Sprintf(`{"timestamp":%q,"requestId":"req_%s","message":{"id":"msg_%s","model":"claude-test-1","usage":{"input_tokens":10,"output_tokens":5}}}`+"\n",
		ts.UTC().Format("2006-01-02T15:04:05.000Z"), id, id)
}

func sahteDosya(t *testing.T, yol string, mt time.Time, ids ...string) {
	t.Helper()
	var s string
	for i, id := range ids {
		s += sahteSatir(id, mt.Add(time.Duration(i-len(ids))*time.Minute))
	}
	if err := os.MkdirAll(filepath.Dir(yol), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(yol, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(yol, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func sidler(s sonuc) (map[string]int64, int64) {
	m, toplam := map[string]int64{}, int64(0)
	for _, r := range s.satirlar {
		m[r.Sid] += r.Messages
		toplam += r.Messages
	}
	return m, toplam
}

func TestEtiketDevralma(t *testing.T) {
	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dizin = t.TempDir()
	kok := filepath.Join(ev, ".claude", "projects", "proje")
	simdi := time.Now().Unix()
	an := time.Unix(simdi, 0)

	a := filepath.Join(kok, "aaaa-a.jsonl")
	b := filepath.Join(kok, "bbbb-b.jsonl")
	c := filepath.Join(kok, "cccc-c.jsonl")
	d := filepath.Join(kok, "dddd-d.jsonl")
	sahteDosya(t, a, an.Add(-40*time.Minute), "a1", "a2", "a3")
	sahteDosya(t, b, an.Add(-30*time.Minute), "a2", "a3", "b1", "b2")
	sahteDosya(t, c, an.Add(-20*time.Minute), "b2", "c1")
	sahteDosya(t, d, an.Add(-10*time.Minute), "d1")

	sidA, sidB := oturumSid(a, filepath.Dir(kok)), oturumSid(b, filepath.Dir(kok))
	sidC, sidD := oturumSid(c, filepath.Dir(kok)), oturumSid(d, filepath.Dir(kok))

	s := topla(simdi)
	m, toplam := sidler(s)
	if toplam != 7 { // a1 a2 a3 b1 b2 c1 d1
		t.Fatalf("toplam mesaj %d, beklenen 7", toplam)
	}
	if m[sidA] != 6 || m[sidD] != 1 || m[sidB] != 0 || m[sidC] != 0 || len(m) != 2 {
		t.Fatalf("beklenmeyen sid dağılımı: A=%d B=%d C=%d D=%d toplam sid=%d", m[sidA], m[sidB], m[sidC], m[sidD], len(m))
	}
	// dv: yalnızca B ve C, kökü A; D ve A yok
	if len(s.devir) != 2 || s.devir[sidB] != sidA || s.devir[sidC] != sidA {
		t.Fatalf("devir eşlemesi beklenmedik: %d çift", len(s.devir))
	}
	govde, _, err := govdeHazirla(simdi)
	if err != nil || !strings.Contains(string(govde), `"dv":{`) {
		t.Fatalf("gövdede dv yok: %v", err)
	}
	for _, dl := range s.dilimler {
		if dl.Sid == sidB || dl.Sid == sidC {
			t.Fatalf("5 dk diliminde devredilmemiş sid var")
		}
	}

	// Asıl dosya silinir (önbellek durur): devam dosyaları yine A'nın sid'ini taşımalı
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	s = topla(simdi + 60)
	m, _ = sidler(s)
	if m[sidB] != 0 || m[sidC] != 0 || m[sidA] == 0 || m[sidD] != 1 {
		t.Fatalf("A silindikten sonra: A=%d B=%d C=%d D=%d", m[sidA], m[sidB], m[sidC], m[sidD])
	}
	// a1 kayboldu; a2 a3 artık B'deki kopyadan sayılır: b1 b2 c1 a2 a3 = 5
	if m[sidA] != 5 {
		t.Fatalf("A kökü altında %d mesaj, beklenen 5", m[sidA])
	}
}

func TestEskiOnbellekYuklenir(t *testing.T) {
	dizin = t.TempDir()
	o := onbellekYukle()
	if o.Devir == nil || o.Dosyalar == nil {
		t.Fatal("boş haritalar bekleniyordu")
	}
	o.Devir = nil // eski biçim: Devir alanı yok
	onbellekKaydet(o)
	if y := onbellekYukle(); y.Devir == nil {
		t.Fatal("Devir nil kaldı")
	}
}

func TestDevirSiniri(t *testing.T) {
	m := map[string]string{}
	for i := 0; i < 300; i++ {
		m[fmt.Sprintf("%016x", i)] = "ffffffffffffffff"
	}
	m["ffffffffffffffff"] = "ffffffffffffffff"
	if d := devirCifti(m); len(d) != devirSinir {
		t.Fatalf("%d çift, beklenen %d", len(d), devirSinir)
	} else if _, var_ := d["ffffffffffffffff"]; var_ {
		t.Fatal("kökün kendisi devir çiftinde olmamalı")
	}
	if len(devirCifti(map[string]string{"a": "a"})) != 0 {
		t.Fatal("boş eşleme bekleniyordu")
	}
}

// İstem eşiğini aşan mesaj "@uzun" satırına gider; aynı saatin sade satırı da (sıfır olsa bile) gönderilir.
func TestUzunIstem(t *testing.T) {
	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	dizin = t.TempDir()
	kok := filepath.Join(ev, ".claude", "projects", "proje")
	simdi := time.Now().Unix()
	an := time.Unix(simdi, 0).Add(-5 * time.Minute)
	satir := func(id string, giris, okuma int) string {
		return fmt.Sprintf(`{"timestamp":%q,"requestId":"req_%s","message":{"id":"msg_%s","model":"claude-test-1-20250101","usage":{"input_tokens":%d,"output_tokens":5,"cache_read_input_tokens":%d}}}`+"\n",
			an.UTC().Format("2006-01-02T15:04:05.000Z"), id, id, giris, okuma)
	}
	yol := filepath.Join(kok, "uzun-a.jsonl")
	_ = os.MkdirAll(kok, 0o755)
	if err := os.WriteFile(yol, []byte(satir("k1", 10, 0)+satir("u1", 10, 100)+satir("u2", 50, 60)), 0o644); err != nil {
		t.Fatal(err)
	}
	esikleriKaydet(map[string]int64{"claude-test-1": 100})
	s := topla(simdi)
	mesaj := map[string]int64{}
	for _, r := range s.satirlar {
		mesaj[r.Model] += r.Messages
	}
	if mesaj["claude-test-1-20250101"] != 1 || mesaj["claude-test-1-20250101@uzun"] != 2 {
		t.Fatalf("beklenmeyen dağılım: %v", mesaj)
	}
	// Eşik yoksa her şey sade satırda
	esikleriKaydet(map[string]int64{})
	s = topla(simdi + 1)
	for _, r := range s.satirlar {
		if strings.HasSuffix(r.Model, uzunEki) {
			t.Fatalf("eşik yokken @uzun satırı var")
		}
	}
}

func TestClaudeHaftaSifirlamaAraDusus(t *testing.T) {
	// 1) Cumartesi 09:00 TR (1794031200) gerçek sıfırlama (%100 -> %0), ardından Perşembe 03:40 TR (%91 -> %44) ara havuz düşüşü
	var g masaustuGecmis
	if err := json.Unmarshal([]byte(`{"version":1,"samples":[
		{"t":1794029580000,"org":"org1","u":{"sd":100}},
		{"t":1794031200000,"org":"org1","u":{"sd":0}},
		{"t":1794443847000,"org":"org1","u":{"sd":91}},
		{"t":1794444147000,"org":"org1","u":{"sd":44}},
		{"t":1794445947000,"org":"org1","u":{"sd":51}}
	]}`), &g); err != nil {
		t.Fatal(err)
	}
	r, ok := claudeGecmisSifirlamaBul(g, "org1", 1794446000)
	if !ok || r != 1794636000 {
		t.Fatalf("ara düşüş haftalık sıfırlamayı bozdu: ok=%v r=%d (beklenen 1794636000)", ok, r)
	}

	// 2) İki hafta üst üste bilgisayar kapalıyken kesişen boşluklarla (%58 -> %16 ve bir sonraki hafta dar aralık) gerçek sıfırlama bulunmalı
	var gKapali masaustuGecmis
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"version":1,"samples":[
		{"t":%d,"org":"org1","u":{"sd":58}},
		{"t":%d,"org":"org1","u":{"sd":16}},
		{"t":%d,"org":"org1","u":{"sd":95}},
		{"t":%d,"org":"org1","u":{"sd":4}}
	]}`, (1793426400-32*3600)*1000, (1793426400+5*3600)*1000, (1794031200-2*3600)*1000, (1794031200+2*3600)*1000)), &gKapali); err != nil {
		t.Fatal(err)
	}
	if r2, ok2 := claudeGecmisSifirlamaBul(gKapali, "org1", 1794446000); !ok2 || r2 < 1794636000-2*3600 || r2 > 1794636000+2*3600 {
		t.Fatalf("uzun boşluklu haftalık sıfırlama bulunamadı: ok=%v r=%d", ok2, r2)
	}
}

func TestClaudeSilinenSenkronAkisMtimeVeApiKontrol(t *testing.T) {
	ev := t.TempDir()
	t.Setenv("HOME", ev)
	t.Setenv("USERPROFILE", ev)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	dizin = t.TempDir()

	kok := filepath.Join(ev, ".claude", "projects", "hakan-proje")
	_ = os.MkdirAll(kok, 0o755)
	simdi := time.Now().Unix()
	an := time.Unix(simdi, 0).Add(-20 * time.Minute)
	tsStr := an.UTC().Format("2006-01-02T15:04:05.000Z")

	// 1) Aynı (message.id, requestId) ile 4 akış (streaming) satırı: gerçek toplam 150.000 (ham toplam 400.000)
	akisDosya := filepath.Join(kok, "oturum-senkron.jsonl")
	akisIcerik := fmt.Sprintf(
		`{"timestamp":%q,"requestId":"req_1","message":{"id":"msg_1","model":"claude-sonnet-4-6","usage":{"input_tokens":50000,"output_tokens":0}}}`+"\n"+
			`{"timestamp":%q,"requestId":"req_1","message":{"id":"msg_1","model":"claude-sonnet-4-6","usage":{"input_tokens":50000,"output_tokens":30000}}}`+"\n"+
			`{"timestamp":%q,"requestId":"req_1","message":{"id":"msg_1","model":"claude-sonnet-4-6","usage":{"input_tokens":50000,"output_tokens":70000}}}`+"\n"+
			`{"timestamp":%q,"requestId":"req_1","message":{"id":"msg_1","model":"claude-sonnet-4-6","usage":{"input_tokens":50000,"output_tokens":100000}}}`+"\n",
		tsStr, tsStr, tsStr, tsStr,
	)
	if err := os.WriteFile(akisDosya, []byte(akisIcerik), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(akisDosya, an, an)

	bulguBul := func(liste []Bulgu, kod string) *Bulgu {
		for i := range liste {
			if liste[i].K == kod {
				return &liste[i]
			}
		}
		return nil
	}

	s1 := topla(simdi)
	if len(s1.satirlar) != 1 || s1.satirlar[0].Input+s1.satirlar[0].Output != 150_000 {
		t.Fatalf("akış tekilleştirmesi 150.000 olmalıydı: %+v", s1.satirlar)
	}
	// Sunucuya 200 OK ile gönderildiğini işaretle (son_gonderim = simdi)
	if err := os.WriteFile(sonYolu(), []byte(fmt.Sprintf("%d", simdi)), 0o600); err != nil {
		t.Fatal(err)
	}
	// Zaten gönderilmiş oturum yerelde silinirse silinen_claude ÜRETİLMEMELİ (Hakan senaryosu)
	if err := os.Remove(akisDosya); err != nil {
		t.Fatal(err)
	}
	s2 := topla(simdi + 300)
	if b := bulguBul(s2.bulgular, "silinen_claude"); b != nil {
		t.Fatalf("zaten sunucuya gönderilmiş oturum silinince silinen_claude üretilmemeli: %+v", *b)
	}

	// 2) Çevrimdışıyken (son_gonderim ilerlemeden) oluşturulan oturum gönderilmeden silinirse:
	//    - silinen_claude tekilleştirilmiş gerçek tutarla (100 bin, 300 bin değil!) üretilmeli
	//    - Korunan mekanizması gönderilmemiş 100.000 tokenı s.satirlar içinde kurtarmalı!
	an2 := time.Unix(simdi+400, 0)
	ts2 := an2.UTC().Format("2006-01-02T15:04:05.000Z")
	cevrimdisiDosya := filepath.Join(kok, "oturum-cevrimdisi.jsonl")
	cevrimdisiIcerik := fmt.Sprintf(
		`{"timestamp":%q,"requestId":"req_2","message":{"id":"msg_2","model":"claude-sonnet-4-6","usage":{"input_tokens":40000,"output_tokens":0}}}`+"\n"+
			`{"timestamp":%q,"requestId":"req_2","message":{"id":"msg_2","model":"claude-sonnet-4-6","usage":{"input_tokens":40000,"output_tokens":20000}}}`+"\n"+
			`{"timestamp":%q,"requestId":"req_2","message":{"id":"msg_2","model":"claude-sonnet-4-6","usage":{"input_tokens":40000,"output_tokens":50000}}}`+"\n"+
			`{"timestamp":%q,"requestId":"req_2","message":{"id":"msg_2","model":"claude-sonnet-4-6","usage":{"input_tokens":40000,"output_tokens":60000}}}`+"\n",
		ts2, ts2, ts2, ts2,
	)
	_ = os.WriteFile(cevrimdisiDosya, []byte(cevrimdisiIcerik), 0o644)
	_ = os.Chtimes(cevrimdisiDosya, an2, an2)
	_ = topla(simdi + 450) // çevrimdışı tarama: son_gonderim hâlâ simdi!
	_ = os.Remove(cevrimdisiDosya)

	s3 := topla(simdi + 500)
	bSil := bulguBul(s3.bulgular, "silinen_claude")
	if bSil == nil || bSil.S != "s" || !strings.Contains(bSil.T, "100 bin token") {
		t.Fatalf("gönderilmeden silinen oturum için '100 bin token' silinen_claude bekleniyordu, gelen: %+v", bSil)
	}
	if len(s3.satirlar) != 1 || s3.satirlar[0].Input+s3.satirlar[0].Output != 100_000 {
		t.Fatalf("Korunan mekanizması gönderilmemiş 100.000 tokenı kurtarmalıydı: %+v", s3.satirlar)
	}
	// Başarılı gönderimden sonra Korunan budanmalı
	_ = os.WriteFile(sonYolu(), []byte(fmt.Sprintf("%d", simdi+500)), 0o600)
	s4 := topla(simdi + 800)
	if len(s4.satirlar) != 0 {
		t.Fatalf("başarılı gönderim sonrası Korunan budanmalıydı: %+v", s4.satirlar)
	}

	// 3) touch -d "10 days ago" ile mtime pencere dışına çekilirse tokenlar gizlenememeli ve editli_claude ("s") üretilmeli
	mtimeDosya := filepath.Join(kok, "oturum-mtime.jsonl")
	_ = os.WriteFile(mtimeDosya, []byte(akisIcerik), 0o644)
	_ = os.Chtimes(mtimeDosya, an, an)
	_ = topla(simdi + 900)
	onGunOnce := an.Add(-10 * 24 * time.Hour)
	_ = os.Chtimes(mtimeDosya, onGunOnce, onGunOnce)
	s5 := topla(simdi + 950)
	if len(s5.satirlar) != 1 || s5.satirlar[0].Input+s5.satirlar[0].Output != 150_000 {
		t.Fatalf("mtime geri alınsa bile tokenlar gizlenememeli: %+v", s5.satirlar)
	}
	if bEd := bulguBul(s5.bulgular, "editli_claude"); bEd == nil || bEd.S != "s" {
		t.Fatalf("mtime geri alma için şüpheli editli_claude ('s') bekleniyordu: %+v", s5.bulgular)
	}

	// 4) ANTHROPIC_API_KEY -> dikkat ("d", api_key_claude), sahte ANTHROPIC_BASE_URL -> şüpheli ("s", api_ortam_claude)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test-key")
	s6 := topla(simdi + 960)
	if bKey := bulguBul(s6.bulgular, "api_key_claude"); bKey == nil || bKey.S != "d" {
		t.Fatalf("ANTHROPIC_API_KEY dikkat ('d') olmalıydı: %+v", s6.bulgular)
	}
	if bulguBul(s6.bulgular, "api_ortam_claude") != nil {
		t.Fatalf("yalnızca ANTHROPIC_API_KEY varken api_ortam_claude olmamalı: %+v", s6.bulgular)
	}
	t.Setenv("ANTHROPIC_BASE_URL", "https://sahte-proxy.ornek.com")
	s7 := topla(simdi + 970)
	if bOrt := bulguBul(s7.bulgular, "api_ortam_claude"); bOrt == nil || bOrt.S != "s" {
		t.Fatalf("sahte ANTHROPIC_BASE_URL şüpheli ('s') olmalıydı: %+v", s7.bulgular)
	}
}
