//go:build sag_claude || (!sag_gemini && !sag_chatgpt)

package main

// Kayıt dosyalarını okuyup saat/model/oturum bazında toplar.
//
// Hafiflik: her dosyanın okunmuş kısmı önbellekte tutulur. Değişmeyen dosya hiç açılmaz,
// büyüyen dosyanın yalnızca yeni eklenen kısmı okunur. Dosya başka biçimde değişmişse
// (kısalmış ya da okunmuş kısmı farklılaşmışsa) baştan okunur. Sonuç, her seferinde her
// şeyi baştan okumakla birebir aynıdır.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

var bulgular []Bulgu

func bulgu(kod, seviye, metin string) {
	for _, b := range bulgular {
		if b.K == kod {
			return
		}
	}
	if r := []rune(metin); len(r) > 140 {
		metin = string(r[:140])
	}
	bulgular = append(bulgular, Bulgu{K: kod, S: seviye, T: metin})
}

// ---------- önbellek ----------

const onbellekBicimi = 1

type kayit struct {
	T       int64
	Model   uint16
	Anahtar uint64 // (message.id, requestId) özeti; 0 = tekilleştirme yok
	In      int64
	Out     int64
	W5      int64
	W1      int64
	Cr      int64
	Buyuk   bool
}

type dosyaKaydi struct {
	Boyut    int64
	Mtime    int64 // nanosaniye
	Goruldu  int64 // bu sürümün okunduğu an (unix sn)
	Sid      string
	Ofset    int64 // buraya kadar okundu (tam satır sınırı)
	Bas      uint64
	Kuyruk   uint64
	Kayitlar []kayit
}

type korunanDosya struct {
	Sid      string
	Mtime    int64
	Goruldu  int64
	Kayitlar []kayit
}

// devirKaydi: bir oturum kimliğinin (sid) hangi sohbet köküne bağlandığı. Devam ettirilen ya da
// çatallanan sohbet yeni dosya/sid açar; kök kalıcı tutulur ki asıl dosya pencere dışına düşse
// ya da silinse bile devam dosyası aynı kök altında raporlansın.
type devirKaydi struct {
	Kok string
	Ilk int64 // ilk kaydedildiği an (unix); birden çok kök birleşirse en eskisi kazanır
	Son int64 // en son görüldüğü an (unix); devirBudamaSn kadar görülmeyen budanır
}

const devirBudamaSn = 60 * 86400

// Biçim numarası artırılmadı: gob eksik alanları (Devir, Korunan) boş bırakır, eski önbellek olduğu gibi yüklenir.
type onbellek struct {
	Bicim    int
	Modeller []string
	Dosyalar map[string]*dosyaKaydi
	Devir    map[string]devirKaydi
	Korunan  []korunanDosya
}

func onbellekYukleDurumlu() (*onbellek, bool) {
	o := &onbellek{Bicim: onbellekBicimi, Dosyalar: map[string]*dosyaKaydi{}, Devir: map[string]devirKaydi{}}
	f, err := os.Open(onbellekYolu())
	if err != nil {
		return o, true
	}
	defer f.Close()
	var y onbellek
	if gob.NewDecoder(bufio.NewReader(f)).Decode(&y) != nil || y.Bicim != onbellekBicimi || y.Dosyalar == nil {
		return o, true
	}
	for _, d := range y.Dosyalar {
		if d == nil {
			continue
		}
		for _, k := range d.Kayitlar {
			if int(k.Model) >= len(y.Modeller) {
				return o, true // tutarsız önbellek: baştan kur
			}
		}
	}
	for _, kd := range y.Korunan {
		for _, k := range kd.Kayitlar {
			if int(k.Model) >= len(y.Modeller) {
				return o, true
			}
		}
	}
	if y.Devir == nil {
		y.Devir = map[string]devirKaydi{}
	}
	return &y, false
}

func onbellekYukle() *onbellek {
	o, _ := onbellekYukleDurumlu()
	return o
}

func onbellekKaydet(o *onbellek) {
	// Kullanılmayan model adlarını at, indeksleri yeniden numarala
	yeni, eslem := []string{}, map[uint16]uint16{}
	yenidenIndeksle := func(kayitlar []kayit) {
		for i := range kayitlar {
			m := kayitlar[i].Model
			n, ok := eslem[m]
			if !ok {
				n = uint16(len(yeni))
				eslem[m] = n
				yeni = append(yeni, o.Modeller[m])
			}
			kayitlar[i].Model = n
		}
	}
	for _, d := range o.Dosyalar {
		if d != nil {
			yenidenIndeksle(d.Kayitlar)
		}
	}
	for i := range o.Korunan {
		yenidenIndeksle(o.Korunan[i].Kayitlar)
	}
	o.Modeller = yeni
	var buf bytes.Buffer
	_ = os.MkdirAll(dizin, 0o700)
	if gob.NewEncoder(&buf).Encode(o) == nil {
		_ = dosyaYaz(onbellekYolu(), buf.Bytes(), 0o600)
	}
}

// ---------- kaynak klasörleri ve kontroller ----------

var apiAnahtarOrtam = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"}

func claudeCoworkProjeKaynaklari() []string {
	aktifOrg := strings.ToLower(strings.TrimSpace(claudeAktifOrgUUIDOku()))
	var sonuclar []string
	gorulen := map[string]bool{}
	ekleProje := func(y string) {
		if !klasorMu(y) || !yerelYolMu(y) {
			return
		}
		g := gercekYol(y)
		if gorulen[g] {
			return
		}
		gorulen[g] = true
		sonuclar = append(sonuclar, y)
	}
	for _, md := range claudeMasaustuDizinleri() {
		kok := filepath.Join(md, "local-agent-mode-sessions")
		if !klasorMu(kok) {
			continue
		}
		accGirdiler, err := os.ReadDir(kok)
		if err != nil {
			continue
		}
		for _, ag := range accGirdiler {
			if !ag.IsDir() || !claudeUuidMi(ag.Name()) {
				continue
			}
			accYol := filepath.Join(kok, ag.Name())
			orgGirdiler, errO := os.ReadDir(accYol)
			if errO != nil {
				continue
			}
			for _, og := range orgGirdiler {
				if !og.IsDir() || !claudeUuidMi(og.Name()) {
					continue
				}
				if aktifOrg != "" && !strings.EqualFold(og.Name(), aktifOrg) {
					continue
				}
				orgYol := filepath.Join(accYol, og.Name())
				altGirdiler, errA := os.ReadDir(orgYol)
				if errA != nil {
					continue
				}
				for _, dg := range altGirdiler {
					if !dg.IsDir() {
						continue
					}
					ad := dg.Name()
					if strings.HasPrefix(ad, "local_") {
						ekleProje(filepath.Join(orgYol, ad, ".claude", "projects"))
					} else if ad == "agent" {
						if agentAlt, errAA := os.ReadDir(filepath.Join(orgYol, ad)); errAA == nil {
							for _, x := range agentAlt {
								if x.IsDir() {
									ekleProje(filepath.Join(orgYol, ad, x.Name(), ".claude", "projects"))
								}
							}
						}
					}
				}
			}
		}
	}
	return sonuclar
}

func kaynaklar() []string {
	ev := evDizini()
	var liste []string
	gorulen := map[string]bool{}
	ekle := func(y string) bool {
		if y == "" || !yerelYolMu(y) {
			return false
		}
		g := gercekYol(y)
		if gorulen[g] {
			return false
		}
		gorulen[g] = true
		liste = append(liste, y)
		return true
	}
	ekle(filepath.Join(ev, ".claude", "projects"))
	ekle(filepath.Join(ev, ".config", "claude", "projects"))
	if !testModu && runtime.GOOS == "windows" {
		if ap := strings.TrimSpace(os.Getenv("APPDATA")); ap != "" {
			pr := filepath.Join(ap, "claude", "projects")
			if klasorMu(pr) {
				ekle(pr)
			}
		}
		if la := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); la != "" {
			pr := filepath.Join(la, "claude", "projects")
			if klasorMu(pr) {
				ekle(pr)
			}
		}
	}
	if cfg := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); cfg != "" {
		cfgGen := genislet(cfg)
		ekle(filepath.Join(cfgGen, "projects"))
		if !yolEsitMi(cfgGen, filepath.Join(ev, ".claude")) && !yolEsitMi(cfgGen, filepath.Join(ev, ".config", "claude")) {
			bulgu("config_dir_claude", "d", "CLAUDE_CONFIG_DIR ayarlı: kayıtlar farklı bir klasörde (o da sayılıyor)")
		}
	}
	if yerelYolMu(ev) {
		for _, desen := range []string{".claude*", ".config/claude*", ".local/share/claude*"} {
			esler, _ := filepath.Glob(filepath.Join(ev, filepath.FromSlash(desen)))
			for _, d := range esler {
				if !yerelYolMu(d) {
					continue
				}
				pr := filepath.Join(d, "projects")
				if klasorMu(pr) && ekle(pr) {
					bulgu("ek_klasor_claude", "d", fmt.Sprintf("Ek Claude klasörü var: %s (o da sayılıyor)", filepath.Base(d)))
				}
			}
		}
	}
	for _, we := range wslEvDizinleri() {
		for _, pr := range []string{filepath.Join(we, ".claude", "projects"), filepath.Join(we, ".config", "claude", "projects")} {
			if klasorMu(pr) {
				ekle(pr)
			}
		}
	}
	for _, cp := range claudeCoworkProjeKaynaklari() {
		ekle(cp)
	}
	return liste
}

func apiAyari(ad string, deger any) bool {
	if !dolu(deger) {
		return false
	}
	if ad == "ANTHROPIC_BASE_URL" {
		s := strings.ToLower(strings.TrimRight(strings.TrimSpace(fmt.Sprint(deger)), "/"))
		return s != "" && !strings.HasPrefix(s, "https://api.anthropic.com")
	}
	if s, ok := deger.(string); ok {
		return strings.TrimSpace(s) != ""
	}
	return true
}

// Python'daki "doğruluk" kuralı: boş/sıfır/yok değerler yanlış sayılır
func dolu(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, err := x.Float64()
		return err != nil || f != 0
	case float64:
		return x != 0
	case map[string]any:
		return len(x) > 0
	case []any:
		return len(x) > 0
	}
	return true
}

func ortamKontrol(klasorler []string) {
	ev := evDizini()
	for _, p := range append([]string{filepath.Join(ev, ".claude")}, klasorler...) {
		if yolEngelMi(p) {
			bulgu("engel_claude", "s", "Claude kayıt klasörü okunamıyor ya da yönlendirilmiş: kullanım gizleniyor olabilir")
			break
		}
	}
	if v := os.Getenv("ANTHROPIC_BASE_URL"); apiAyari("ANTHROPIC_BASE_URL", v) {
		bulgu("api_ortam_claude", "s", "ANTHROPIC_BASE_URL ayarlı: kullanım farklı bir API adresine yönlendirilmiş olabilir")
	}
	for _, ad := range apiAnahtarOrtam {
		if v := os.Getenv(ad); apiAyari(ad, v) {
			bulgu("api_key_claude", "d", ad+" tanımlı: Claude Code abonelik yerine API anahtarı kullanıyor olabilir")
			break
		}
	}
	ayarlar := map[string]bool{}
	for _, pr := range klasorler {
		kok := filepath.Dir(pr)
		ayarlar[filepath.Join(kok, "settings.json")] = true
		ayarlar[filepath.Join(kok, "settings.local.json")] = true
	}
	yollar := make([]string, 0, len(ayarlar))
	for y := range ayarlar {
		yollar = append(yollar, y)
	}
	sort.Strings(yollar)
	for _, yol := range yollar {
		if !yerelYolMu(yol) {
			continue
		}
		b, err := os.ReadFile(yol)
		if err != nil {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var a map[string]any
		if dec.Decode(&a) != nil || a == nil {
			continue
		}
		if dolu(a["apiKeyHelper"]) {
			bulgu("api_key_claude", "d", "apiKeyHelper ayarlı: Claude Code abonelik yerine API anahtarı kullanıyor olabilir")
		}
		if env, ok := a["env"].(map[string]any); ok {
			if apiAyari("ANTHROPIC_BASE_URL", env["ANTHROPIC_BASE_URL"]) {
				bulgu("api_ortam_claude", "s", "ANTHROPIC_BASE_URL ayarlı: kullanım farklı bir API adresine yönlendirilmiş olabilir")
			}
			for _, ad := range apiAnahtarOrtam {
				if apiAyari(ad, env[ad]) {
					bulgu("api_key_claude", "d", ad+" tanımlı: Claude Code abonelik yerine API anahtarı kullanıyor olabilir")
					break
				}
			}
		}
		if n, ok := a["cleanupPeriodDays"].(json.Number); ok && !strings.ContainsAny(n.String(), ".eE") {
			if gun, err := n.Int64(); err == nil && gun >= 0 && gun < saatPenceresi/24 {
				sev := "d"
				if gun <= 1 {
					sev = "s"
				}
				bulgu("temizlik_claude", sev, fmt.Sprintf("Kayıtlar %d gün sonra siliniyor: kullanımın bir kısmı kaçabilir", gun))
			}
		}
	}
	if b := dosyaIzniBulgusu(); b != nil {
		bulgu(b.K, b.S, b.T)
	}
}

// Oturum etiketi: proje klasöründen sonraki ilk bileşenin uzantısız hali.
// Ana dosya ve alt ajanları aynı etiketi alır. Sunucu aynı formülü kullanır.
func oturumSid(yol, kok string) string {
	rel, err := filepath.Rel(kok, yol)
	if err != nil {
		rel = yol
	}
	parca := strings.Split(filepath.ToSlash(rel), "/")
	ad := parca[0]
	if len(parca) > 1 {
		ad = parca[1]
	}
	ad = strings.TrimSuffix(ad, ".jsonl")
	h := sha256.Sum256([]byte("token-panosu-sid|" + ad))
	return hex.EncodeToString(h[:])[:16]
}

// ---------- satır ayrıştırma ----------

type kullanimJSON struct {
	Input         float64 `json:"input_tokens"`
	Output        float64 `json:"output_tokens"`
	CacheCreation float64 `json:"cache_creation_input_tokens"`
	CacheRead     float64 `json:"cache_read_input_tokens"`
	Ayrinti       *struct {
		W5 float64 `json:"ephemeral_5m_input_tokens"`
		W1 float64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

type satirJSON struct {
	Timestamp string  `json:"timestamp"`
	RequestID *string `json:"requestId"`
	Message   *struct {
		ID    *string       `json:"id"`
		Model string        `json:"model"`
		Usage *kullanimJSON `json:"usage"`
	} `json:"message"`
}

var (
	usageIsareti = []byte(`"usage"`)
	tsIsareti    = []byte(`"timestamp":"`)
)

func rakam(b byte) bool { return b >= '0' && b <= '9' }

// `"timestamp":"YYYY-MM-DDTHH:MM:SS..."` değerini JSON çözmeden bulur (eski satırları ucuzca atlamak için)
func tsOnSuzgec(satir []byte) string {
	i := 0
	for {
		j := bytes.Index(satir[i:], tsIsareti)
		if j < 0 {
			return ""
		}
		bas := i + j + len(tsIsareti)
		i = bas
		v := satir[bas:]
		if len(v) < 19 {
			continue
		}
		ok := true
		for k, c := range v[:19] {
			switch k {
			case 4, 7:
				ok = ok && c == '-'
			case 10:
				ok = ok && c == 'T'
			case 13, 16:
				ok = ok && c == ':'
			default:
				ok = ok && rakam(c)
			}
		}
		if !ok {
			continue
		}
		son := bytes.IndexByte(v, '"')
		if son < 19 {
			continue
		}
		return string(v[:son])
	}
}

func anahtarOzeti(id, istek *string) uint64 {
	if id == nil && istek == nil {
		return 0
	}
	h := fnv.New64a()
	for _, s := range []*string{id, istek} {
		if s == nil {
			h.Write([]byte{0})
		} else {
			h.Write([]byte{1})
			h.Write([]byte(*s))
		}
		h.Write([]byte{0xff})
	}
	if v := h.Sum64(); v != 0 {
		return v
	}
	return 1
}

type okuyucu struct {
	sinir    int64
	sinirISO string
	modeller *[]string
	modelNo  map[string]uint16
}

func (r *okuyucu) model(ad string) uint16 {
	if n, ok := r.modelNo[ad]; ok {
		return n
	}
	n := uint16(len(*r.modeller))
	*r.modeller = append(*r.modeller, ad)
	r.modelNo[ad] = n
	return n
}

func (r *okuyucu) satir(b []byte) (kayit, bool) {
	var k kayit
	if !bytes.Contains(b, usageIsareti) {
		return k, false
	}
	if ts := tsOnSuzgec(b); ts != "" && strings.HasSuffix(ts, "Z") && ts[:19] < r.sinirISO {
		return k, false
	}
	var o satirJSON
	if json.Unmarshal(b, &o) != nil || o.Message == nil || o.Message.Usage == nil || o.Timestamp == "" {
		return k, false
	}
	model := o.Message.Model
	if !strings.HasPrefix(model, "claude-") {
		return k, false
	}
	t, err := time.Parse(time.RFC3339Nano, o.Timestamp)
	if err != nil {
		return k, false
	}
	k.T = t.Unix()
	if k.T < r.sinir {
		return k, false
	}
	if len(model) > 64 {
		model = model[:64]
	}
	u := o.Message.Usage
	var w5, w1 int64
	if u.Ayrinti != nil {
		w5, w1 = int64(u.Ayrinti.W5), int64(u.Ayrinti.W1)
	}
	toplamYazma := int64(u.CacheCreation)
	if w5+w1 < toplamYazma { // ayrıntı yoksa 5 dk say
		w5 += toplamYazma - (w5 + w1)
	}
	k.Model = r.model(model)
	k.Anahtar = anahtarOzeti(o.Message.ID, o.RequestID)
	k.In, k.Out, k.W5, k.W1, k.Cr = int64(u.Input), int64(u.Output), w5, w1, int64(u.CacheRead)
	k.Buyuk = k.Out > 500_000 || k.In+k.Cr+toplamYazma > 10_000_000
	return k, true
}

// Dosyayı (gerekiyorsa) okur ve önbellek kaydını günceller. nil: dosya açılamadı.
func (r *okuyucu) dosya(yol string, st fs.FileInfo, eski *dosyaKaydi) (*dosyaKaydi, bool) {
	boyut, mt := st.Size(), st.ModTime().UnixNano()
	if eski != nil && eski.Boyut == boyut && eski.Mtime == mt {
		return eski, false
	}
	f, err := os.Open(yol)
	if err != nil {
		return nil, false
	}
	defer f.Close()

	d := eski
	basla := int64(0)
	// Yalnızca büyümüşse kaldığı yerden devam et; aynı boyutta değişmiş ya da kısalmış dosya baştan okunur
	if d != nil && d.Ofset > 0 && boyut > d.Boyut && boyut >= d.Ofset &&
		basOzeti(f, d.Ofset) == d.Bas && kuyrukOzeti(f, d.Ofset) == d.Kuyruk {
		basla = d.Ofset // yalnızca ekleme yapılmış: kaldığı yerden devam
	} else {
		d = &dosyaKaydi{}
	}
	if _, err := f.Seek(basla, io.SeekStart); err != nil {
		return nil, false
	}
	br := bufio.NewReaderSize(f, 256*1024)
	const enUzunJsonlSatiri = 32 << 20
	poz := basla
	for {
		b, err := br.ReadSlice('\n')
		satirUzunluk := int64(len(b))
		asim := false
		if err == bufio.ErrBufferFull { // çok uzun satır: bellek sınırını aşmadan topla
			uzun := append([]byte(nil), b...)
			for err == bufio.ErrBufferFull {
				b, err = br.ReadSlice('\n')
				satirUzunluk += int64(len(b))
				if !asim {
					if len(uzun)+len(b) > enUzunJsonlSatiri {
						asim = true
						uzun = nil
					} else {
						uzun = append(uzun, b...)
					}
				}
			}
			b = uzun
		}
		if asim {
			poz += satirUzunluk
			if err != nil {
				break
			}
			continue
		}
		if len(b) > 0 && b[len(b)-1] == '\n' {
			if k, ok := r.satir(b); ok {
				d.Kayitlar = append(d.Kayitlar, k)
			}
			poz += satirUzunluk
		} else if len(b) > 0 {
			// Sonunda satır sonu olmayan parça: tam bir JSON ise işle, değilse (yazılıyor) sonraya bırak
			if json.Valid(bytes.TrimSpace(b)) {
				if k, ok := r.satir(b); ok {
					d.Kayitlar = append(d.Kayitlar, k)
				}
				poz += satirUzunluk
			}
		}
		if err != nil {
			break
		}
	}
	d.Boyut, d.Mtime, d.Ofset = boyut, mt, poz
	d.Bas, d.Kuyruk = basOzeti(f, poz), kuyrukOzeti(f, poz)
	return d, true
}

// ---------- toplama ----------

func (s *sayac) ekle(k *kayit) {
	s.in += k.In
	s.out += k.Out
	s.w5 += k.W5
	s.w1 += k.W1
	s.cr += k.Cr
	s.msg++
}

// sidBirlesim: sid'ler üzerinde union-find
type sidBirlesim map[string]string

func (u sidBirlesim) bul(x string) string {
	if _, ok := u[x]; !ok {
		u[x] = x
		return x
	}
	for u[x] != x {
		u[x] = u[u[x]]
		x = u[x]
	}
	return x
}

func (u sidBirlesim) birlestir(a, b string) {
	ra, rb := u.bul(a), u.bul(b)
	if ra == rb {
		return
	}
	if rb < ra { // deterministik temsilci
		ra, rb = rb, ra
	}
	u[rb] = ra
}

func eskiDosyaSidCoz(yol string, eskiD *dosyaKaydi, klasorler []string) string {
	if eskiD != nil && eskiD.Sid != "" {
		return eskiD.Sid
	}
	ayrac := string(filepath.Separator)
	for _, kok := range klasorler {
		temizKok := filepath.Clean(kok)
		if strings.HasPrefix(filepath.Clean(yol), temizKok+ayrac) {
			return oturumSid(yol, temizKok)
		}
	}
	egik := filepath.ToSlash(yol)
	if idx := strings.LastIndex(egik, "/projects/"); idx >= 0 {
		return oturumSid(egik, egik[:idx+len("/projects")])
	}
	return oturumSid(yol, filepath.Dir(filepath.Dir(yol)))
}

func topla(simdi int64) sonuc {
	if !etkinPaketteVar('c') {
		s := sonuc{satirlar: []Satir{}, dilimler: []Dilim{}, bulgular: []Bulgu{}}
		if b := dosyaIzniBulgusu(); b != nil {
			s.bulgular = append(s.bulgular, *b)
		}
		return s
	}
	bas := time.Now()
	bulgular = nil
	sinir := (simdi/3600)*3600 - (saatPenceresi-1)*3600
	r := &okuyucu{sinir: sinir, sinirISO: time.Unix(sinir, 0).UTC().Format("2006-01-02T15:04:05")}

	klasorler := kaynaklar()
	ortamKontrol(klasorler)

	sonGonderim := sonBasari()
	onb, onbYeni := onbellekYukleDurumlu()
	onbellekYenilendi := onbYeni && sonGonderim > 0
	r.modeller = &onb.Modeller
	r.modelNo = map[string]uint16{}
	for i, m := range onb.Modeller {
		r.modelNo[m] = uint16(i)
	}

	type dosyaIsi struct {
		d         *dosyaKaydi
		sid       string
		mt        float64
		korunanMi bool
	}
	var isler []dosyaIsi
	yeni := map[string]*dosyaKaydi{}
	okunan := 0
	kuculen := false
	geriAlinan := false
	for _, kok := range klasorler {
		if !yerelYolMu(kok) {
			continue
		}
		_ = filepath.WalkDir(kok, func(yol string, e fs.DirEntry, err error) error {
			if !yerelYolMu(yol) {
				if e != nil && e.IsDir() && yol != kok {
					return fs.SkipDir
				}
				return nil
			}
			if err != nil {
				if errors.Is(err, fs.ErrPermission) {
					bulgu("engel_claude", "s", "Claude kayıt klasörü veya alt dizini okunamıyor: kullanım gizleniyor olabilir")
				}
				if e != nil && e.IsDir() && yol != kok {
					return fs.SkipDir
				}
				return nil
			}
			if yol != kok && strings.HasPrefix(e.Name(), ".") {
				if e.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				return nil
			}
			if dosyaEngelMi(yol) {
				bulgu("engel_claude", "s", "Claude oturum kayıt dosyası okunamıyor ya da /dev/null vb. hedefe yönlendirilmiş")
				return nil
			}
			st, err := os.Stat(yol) // bağlantıları izle
			if err != nil || !st.Mode().IsRegular() {
				return nil
			}
			if _, var_ := yeni[yol]; var_ {
				return nil
			}
			mtNano := st.ModTime().UnixNano()
			mt := float64(mtNano) / 1e9
			eskiKayit := onb.Dosyalar[yol]
			var eskiTok int64
			if eskiKayit != nil {
				for _, k := range eskiKayit.Kayitlar {
					if k.T >= sinir {
						eskiTok += k.In + k.Out + k.W5 + k.W1 + k.Cr
					}
				}
			}
			if mt < float64(sinir) {
				if eskiKayit == nil || eskiTok == 0 {
					return nil
				}
				if mtNano < eskiKayit.Mtime-60*1e9 {
					geriAlinan = true
				}
			}
			d, okundu := r.dosya(yol, st, eskiKayit)
			if d == nil {
				return nil
			}
			if okundu {
				d.Goruldu = simdi
				okunan++
			}
			sid := oturumSid(yol, kok)
			d.Sid = sid
			// Pencere dışına düşen kayıtları buda
			var yeniTok int64
			kalan := d.Kayitlar[:0]
			for _, k := range d.Kayitlar {
				if k.T >= sinir {
					kalan = append(kalan, k)
					yeniTok += k.In + k.Out + k.W5 + k.W1 + k.Cr
				}
			}
			d.Kayitlar = kalan
			if eskiTok-yeniTok >= 25_000 {
				kuculen = true
			}
			yeni[yol] = d
			isler = append(isler, dosyaIsi{d: d, sid: sid, mt: mt})
			return nil
		})
	}
	eskiDosyalar := onb.Dosyalar
	onb.Dosyalar = yeni

	canliAnahtar := map[uint64]bool{}
	for _, is := range isler {
		for _, k := range is.d.Kayitlar {
			if k.Anahtar != 0 {
				canliAnahtar[k.Anahtar] = true
			}
		}
	}

	var yeniKorunan []korunanDosya
	if sonGonderim > 0 {
		for _, kd := range onb.Korunan {
			if kd.Sid == "" || dosyaGonderildiMi(kd.Goruldu, kd.Mtime, sonGonderim) {
				continue
			}
			var kalanK []kayit
			for _, k := range kd.Kayitlar {
				if k.T >= sinir {
					kalanK = append(kalanK, k)
				}
			}
			if len(kalanK) > 0 {
				guncelKd := korunanDosya{Sid: kd.Sid, Mtime: kd.Mtime, Goruldu: simdi, Kayitlar: kalanK}
				yeniKorunan = append(yeniKorunan, guncelKd)
				isler = append(isler, dosyaIsi{
					d:         &dosyaKaydi{Mtime: kd.Mtime, Goruldu: simdi, Sid: kd.Sid, Kayitlar: kalanK},
					sid:       kd.Sid,
					mt:        float64(kd.Mtime) / 1e9,
					korunanMi: true,
				})
			}
		}
	}

	yediGunOnce := simdi - 7*86400
	silinenAsil := map[uint64]int64{}
	var silinenAnahtarsiz int64
	for yol, eskiD := range eskiDosyalar {
		if _, var_ := yeni[yol]; var_ || eskiD == nil || !yerelYolMu(yol) {
			continue
		}
		if _, err := os.Stat(yol); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		// Sunucuya zaten gönderilmiş bir oturumun yerelde silinmesi kota gizlemez (usage_h tüm sid satırlarını korur).
		if dosyaGonderildiMi(eskiD.Goruldu, eskiD.Mtime, sonGonderim) {
			continue
		}
		var kurtarilan []kayit
		for _, k := range eskiD.Kayitlar {
			if k.T >= sinir {
				kurtarilan = append(kurtarilan, k)
			}
			if k.T >= yediGunOnce && (sonGonderim <= 0 || k.T > sonGonderim) {
				tok := k.In + k.Out + k.W5 + k.W1 + k.Cr
				if k.Anahtar != 0 {
					if canliAnahtar[k.Anahtar] {
						continue
					}
					if tok > silinenAsil[k.Anahtar] {
						silinenAsil[k.Anahtar] = tok
					}
				} else {
					silinenAnahtarsiz += tok
				}
			}
		}
		if sonGonderim > 0 && len(kurtarilan) > 0 {
			sid := eskiDosyaSidCoz(yol, eskiD, klasorler)
			yeniKorunan = append(yeniKorunan, korunanDosya{Sid: sid, Mtime: eskiD.Mtime, Goruldu: simdi, Kayitlar: kurtarilan})
			isler = append(isler, dosyaIsi{
				d:         &dosyaKaydi{Mtime: eskiD.Mtime, Goruldu: simdi, Sid: sid, Kayitlar: kurtarilan},
				sid:       sid,
				mt:        float64(eskiD.Mtime) / 1e9,
				korunanMi: true,
			})
		}
	}
	onb.Korunan = yeniKorunan
	silinenTok := silinenAnahtarsiz
	for _, tok := range silinenAsil {
		silinenTok += tok
	}

	// Aynı mesaj (message.id + requestId) birden çok dosyada olabilir: devam ettirilen ya da çatallanan
	// oturumlar ve alt ajanlar geçmişi kopyalar, kopyalarda kullanım sıfır ya da eksik olabilir.
	// Her mesaj bir kez sayılır: kullanımı en büyük olan kopya (eşitlikte canlı ve en eski dosya) asıl kabul edilir.
	sort.SliceStable(isler, func(i, j int) bool {
		if isler[i].mt != isler[j].mt {
			return isler[i].mt < isler[j].mt
		}
		return !isler[i].korunanMi && isler[j].korunanMi
	})
	type konum struct {
		dosya, sira int
		toplam      int64
	}
	asil := map[uint64]konum{}
	// Etiket devralma: ortak mesaj taşıyan dosyalar aynı sohbetin parçasıdır, sid'leri birleştirilir.
	birlesim := sidBirlesim{}
	ilkSid := map[uint64]string{}
	for _, is := range isler {
		birlesim.bul(is.sid)
	}
	for sid, e := range onb.Devir { // kalıcı bağlar (asıl dosya artık görünmese de)
		if e.Son < simdi-devirBudamaSn {
			delete(onb.Devir, sid)
			continue
		}
		if _, var_ := birlesim[sid]; var_ {
			birlesim.birlestir(sid, e.Kok)
		}
	}
	for di, is := range isler {
		for ki := range is.d.Kayitlar {
			k := &is.d.Kayitlar[ki]
			if k.Anahtar == 0 {
				continue
			}
			if !is.korunanMi {
				if ilk, var_ := ilkSid[k.Anahtar]; var_ {
					if ilk != is.sid {
						birlesim.birlestir(ilk, is.sid)
					}
				} else {
					ilkSid[k.Anahtar] = is.sid
				}
			}
			t := k.In + k.Out + k.W5 + k.W1 + k.Cr
			if e, var_ := asil[k.Anahtar]; !var_ || t > e.toplam || (t == e.toplam && isler[e.dosya].korunanMi && !is.korunanMi) {
				asil[k.Anahtar] = konum{di, ki, t}
			}
		}
	}

	var canliSidler []sidMt
	for _, is := range isler {
		if !is.korunanMi {
			canliSidler = append(canliSidler, sidMt{is.sid, is.mt})
		}
	}
	kokOf := kokleriSec(birlesim, onb.Devir, canliSidler, simdi)
	for _, is := range isler {
		if is.korunanMi && kokOf[is.sid] == "" {
			if e, var_ := onb.Devir[is.sid]; var_ && e.Kok != "" {
				kokOf[is.sid] = e.Kok
			} else {
				kokOf[is.sid] = is.sid
			}
		}
	}

	saatlik := map[grupAnahtari]*sayac{}
	besDk := map[grupAnahtari]*sayac{}
	esikler := esikleriOku()
	var gelecekSupheli, gelecekDikkat, editli, buyuk int
	for di, is := range isler {
		for ki := range is.d.Kayitlar {
			k := &is.d.Kayitlar[ki]
			if !is.korunanMi {
				if k.T > simdi+3600 {
					gelecekSupheli++
				} else if k.T > simdi+300 {
					gelecekDikkat++
				}
				if float64(k.T) > is.mt+3600 {
					editli++
				}
			}
			if k.T > simdi+3600 {
				continue
			}
			if k.Anahtar != 0 {
				if e := asil[k.Anahtar]; e.dosya != di || e.sira != ki {
					continue
				}
			}
			if !is.korunanMi && k.Buyuk {
				buyuk++
			}
			model := onb.Modeller[k.Model]
			sid := kokOf[is.sid]
			if e := esikBul(esikler, model); e > 0 && k.In+k.Cr+k.W5+k.W1 > e {
				// Sade satır da (sıfır olsa bile) gönderilir: daha önce gönderilmiş değeri sunucuda güncellensin
				taban := grupAnahtari{k.T / 3600 * 3600, model, sid}
				if saatlik[taban] == nil {
					saatlik[taban] = &sayac{}
				}
				if simdi-3*3600 <= k.T && k.T <= simdi+300 {
					t5 := grupAnahtari{k.T / 300 * 300, model, sid}
					if besDk[t5] == nil {
						besDk[t5] = &sayac{}
					}
				}
				model += uzunEki
			}
			ga := grupAnahtari{k.T / 3600 * 3600, model, sid}
			s := saatlik[ga]
			if s == nil {
				s = &sayac{}
				saatlik[ga] = s
			}
			s.ekle(k)
			if simdi-3*3600 <= k.T && k.T <= simdi+300 {
				ga5 := grupAnahtari{k.T / 300 * 300, model, sid}
				s5 := besDk[ga5]
				if s5 == nil {
					s5 = &sayac{}
					besDk[ga5] = s5
				}
				s5.ekle(k)
			}
		}
	}
	if kuculen {
		bulgu("kuculen_claude", "s", "Claude oturum kayıt dosyasındaki geçmiş token kayıtları azaltılmış ya da kırpılmış")
	}
	if silinenTok >= 25_000 {
		bulgu("silinen_claude", "s", fmt.Sprintf("Son 7 güne ait henüz gönderilmeden silinmiş Claude oturumlarında %d bin token tespit edildi", silinenTok/1000))
	}
	if gelecekSupheli > 0 {
		bulgu("gelecek_claude", "s", fmt.Sprintf("%d kayıt 1 saatten fazla gelecek tarihli: bilgisayar saati ya da kayıt dosyası oynanmış olabilir", gelecekSupheli))
	} else if gelecekDikkat > 0 {
		bulgu("gelecek_claude", "d", fmt.Sprintf("%d kayıt birkaç dakika ileri tarihli (sistem saati farkı olabilir)", gelecekDikkat))
	}
	if geriAlinan {
		bulgu("editli_claude", "s", "Claude oturum dosyasının değişim zamanı geri alınmış: kullanım gizleniyor olabilir")
	} else if editli > 0 {
		bulgu("editli_claude", "d", fmt.Sprintf("%d kaydın tarihi dosyanın değişme zamanından sonra", editli))
	}
	if buyuk > 0 {
		bulgu("buyuk_claude", "s", fmt.Sprintf("%d kayıtta imkânsız derecede büyük token değeri var", buyuk))
	}

	onbellekKaydet(onb)

	s := sonuc{
		satirlar:     []Satir{},
		dilimler:     []Dilim{},
		bulgular:     bulgular,
		okunan:       okunan,
		onbellekYeni: onbellekYenilendi,
		devir:        devirCifti(liveDevirHarita(kokOf, canliSidler)),
	}
	if s.bulgular == nil {
		s.bulgular = []Bulgu{}
	}
	for ga, v := range saatlik {
		s.satirlar = append(s.satirlar, Satir{ga.zaman, ga.model, ga.sid, v.in, v.out, v.w5, v.w1, v.cr, v.msg})
	}
	for ga, v := range besDk {
		s.dilimler = append(s.dilimler, Dilim{ga.zaman, ga.model, ga.sid, v.in, v.out, v.w5, v.w1, v.cr, v.msg})
	}
	sort.Slice(s.satirlar, func(i, j int) bool {
		a, b := s.satirlar[i], s.satirlar[j]
		if a.H != b.H {
			return a.H < b.H
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.Sid < b.Sid
	})
	sort.Slice(s.dilimler, func(i, j int) bool {
		a, b := s.dilimler[i], s.dilimler[j]
		if a.T != b.T {
			return a.T < b.T
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.Sid < b.Sid
	})
	s.sure = time.Since(bas)
	return s
}

type sidMt struct {
	sid string
	mt  float64
}

// kokleriSec: her sid için sohbet kökünü seçer ve kalıcı devir kaydını günceller.
// Kök: gruptaki kalıcı kayıtların en eskisinin (Ilk) kökü; yoksa en eski mtime'lı dosyanın sid'i.
// Birden çok farklı kalıcı kök birleşirse hepsi en eskisine bağlanır.
// isler mtime'a göre artan sıralı olmalı.
func kokleriSec(u sidBirlesim, devir map[string]devirKaydi, isler []sidMt, simdi int64) map[string]string {
	// Bileşen başına en eski kalıcı kayıt
	type aday struct {
		ilk int64
		kok string
	}
	adaylar := map[string]aday{}
	for sid, e := range devir {
		var bilesen string
		if _, var_ := u[sid]; var_ {
			bilesen = u.bul(sid)
		} else if _, var_ := u[e.Kok]; var_ {
			bilesen = u.bul(e.Kok)
		} else {
			continue
		}
		a, var_ := adaylar[bilesen]
		if !var_ || e.Ilk < a.ilk || (e.Ilk == a.ilk && e.Kok < a.kok) {
			adaylar[bilesen] = aday{e.Ilk, e.Kok}
		}
	}
	kok := map[string]string{} // bileşen temsilcisi -> kök sid
	uyeler := map[string]int{} // bileşen -> görünen sid sayısı
	sidKok := make(map[string]string, len(isler))
	for _, is := range isler {
		b := u.bul(is.sid)
		if _, var_ := sidKok[is.sid]; !var_ {
			uyeler[b]++
			sidKok[is.sid] = ""
		}
		if _, var_ := kok[b]; !var_ {
			if a, var_ := adaylar[b]; var_ {
				kok[b] = a.kok
			} else {
				kok[b] = is.sid // en eski mtime'lı dosya (isler sıralı)
			}
		}
	}
	for sid := range sidKok {
		sidKok[sid] = kok[u.bul(sid)]
	}
	// Kalıcı kaydı güncelle: bileşende birden çok sid ya da zaten kayıt varsa
	yaz := func(sid, k string) {
		e, var_ := devir[sid]
		if !var_ {
			e.Ilk = simdi
		}
		e.Kok, e.Son = k, simdi
		devir[sid] = e
	}
	for sid, k := range sidKok {
		b := u.bul(sid)
		_, kayitli := devir[sid]
		_, kokKayitli := adaylar[b]
		if uyeler[b] > 1 || kayitli || kokKayitli {
			yaz(sid, k)
			if _, var_ := devir[k]; !var_ || devir[k].Kok != k {
				yaz(k, k) // kökün kendisi de kalıcı olsun
			}
		}
	}
	// Görünmeyen sid'lerin kayıtları da yeni köke yönlensin
	for sid, e := range devir {
		if _, var_ := u[e.Kok]; var_ {
			if k, ok := kok[u.bul(e.Kok)]; ok && e.Kok != k {
				e.Kok = k
				devir[sid] = e
			}
		}
	}
	return sidKok
}

// devirCifti: gönderilecek devir eşlemesi; yalnızca kökü kendisinden farklı sid'ler, en çok devirSinir çift (sıralı, kararlı)
const devirSinir = 200

func liveDevirHarita(kokOf map[string]string, canli []sidMt) map[string]string {
	m := make(map[string]string, len(canli))
	for _, sm := range canli {
		if k, ok := kokOf[sm.sid]; ok {
			m[sm.sid] = k
		}
	}
	return m
}

func devirCifti(sidKok map[string]string) map[string]string {
	anahtarlar := make([]string, 0, len(sidKok))
	for sid, k := range sidKok {
		if sid != k {
			anahtarlar = append(anahtarlar, sid)
		}
	}
	sort.Strings(anahtarlar)
	if len(anahtarlar) > devirSinir {
		anahtarlar = anahtarlar[:devirSinir]
	}
	m := make(map[string]string, len(anahtarlar))
	for _, a := range anahtarlar {
		m[a] = sidKok[a]
	}
	return m
}
