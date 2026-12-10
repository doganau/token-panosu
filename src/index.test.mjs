import { test } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import { registerHooks } from "node:module";
import { fileURLToPath } from "node:url";
import { DatabaseSync } from "node:sqlite";

// Cloudflare Wrangler metin/JSON varlık içe aktarmalarını Node test ortamında doğal olarak çöz:
registerHooks({
  load(url, context, nextLoad) {
    if (url.endsWith(".html") || url.endsWith(".sh") || url.endsWith(".ps1")) {
      const src = fs.readFileSync(fileURLToPath(url), "utf8");
      return {
        format: "module",
        shortCircuit: true,
        source: `export default ${JSON.stringify(src)};`,
      };
    }
    if (url.endsWith("/manifest.json")) {
      const src = fs.readFileSync(fileURLToPath(url), "utf8");
      return {
        format: "module",
        shortCircuit: true,
        source: `const m = ${src};\nexport default m;\n`,
      };
    }
    return nextLoad(url, context);
  },
});

const manifestMod = await import("../istemci/manifest.json");
const MANIFEST = manifestMod.default;
const workerMod = await import("./index.js");
const worker = workerMod.default;
const { paketNormalize, pakettenSaglayicilar, cihazEtkinPaket, hedeftenPaketCikar } = workerMod;
const { dilimBirlestir, kotaPaylastir, etkinHafta, fableSerisiOlustur, fableKotaPaylastir, CLAUDE_FABLE_KOTA_CARPANI } = await import("./limit.mjs");

const enc = new TextEncoder();
const hexToBytes = (h) => {
  const b = new Uint8Array(h.length / 2);
  for (let i = 0; i < b.length; i++) b[i] = parseInt(h.slice(i * 2, i * 2 + 2), 16);
  return b;
};
const toHex = (buf) => [...new Uint8Array(buf)].map((x) => x.toString(16).padStart(2, "0")).join("");

async function sha256Hex(bytes) {
  return toHex(await crypto.subtle.digest("SHA-256", bytes));
}

async function hmacHex(keyBytes, message) {
  const k = await crypto.subtle.importKey("raw", keyBytes, { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  return toHex(await crypto.subtle.sign("HMAC", k, enc.encode(message)));
}

function createMockD1() {
  const sqlite = new DatabaseSync(":memory:");
  const sorgular = [];
  class BoundStmt {
    constructor(sql, params = []) {
      this.sql = sql;
      this.params = params;
    }
    bind(...vals) {
      return new BoundStmt(this.sql, vals.map((v) => (v === undefined ? null : v)));
    }
    async first(col) {
      sorgular.push(this.sql);
      const stmt = sqlite.prepare(this.sql);
      const row = stmt.get(...this.params);
      if (!row) return null;
      const obj = { ...row };
      return col ? obj[col] : obj;
    }
    async all() {
      sorgular.push(this.sql);
      const stmt = sqlite.prepare(this.sql);
      const rows = stmt.all(...this.params).map((r) => ({ ...r }));
      return { success: true, results: rows, meta: {} };
    }
    async run() {
      sorgular.push(this.sql);
      const stmt = sqlite.prepare(this.sql);
      const info = stmt.run(...this.params);
      return {
        success: true,
        results: [],
        meta: { changes: Number(info.changes || 0), last_row_id: Number(info.lastInsertRowid || 0) },
      };
    }
  }
  return {
    sqlite,
    sorgular,
    prepare(sql) {
      return new BoundStmt(sql);
    },
    async batch(stmts) {
      const out = [];
      sqlite.exec("BEGIN");
      try {
        for (const s of stmts) {
          const trim = s.sql.trim().toUpperCase();
          if (trim.startsWith("SELECT")) out.push(await s.all());
          else out.push(await s.run());
        }
        sqlite.exec("COMMIT");
      } catch (e) {
        sqlite.exec("ROLLBACK");
        throw e;
      }
      return out;
    },
  };
}

const TEST_ORIGIN = "https://pano.test";
const TEST_VIEW_KEY = "super-gizli-kurulum-anahtari-12345";
const TEST_ADMIN_KEY = "yonetici-gizli-anahtar-0123456789abcdef";
const TEST_MUHUR_ANAHTAR = "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90";

function yeniOrtam() {
  const DB = createMockD1();
  // Fiyat indirme zaman damgasını taze işaretle ki testler ağa çıkmasın
  DB.sqlite.exec("CREATE TABLE IF NOT EXISTS fiyat_meta (id INTEGER PRIMARY KEY, updated_at INTEGER NOT NULL)");
  DB.sqlite.prepare("INSERT INTO fiyat_meta (id, updated_at) VALUES (1, ?)").run(Math.floor(Date.now() / 1000));
  return {
    DB,
    VIEW_KEY: TEST_VIEW_KEY,
    ADMIN_KEY: TEST_ADMIN_KEY,
    MUHUR_ANAHTAR: TEST_MUHUR_ANAHTAR,
    GITHUB_REPO: "doganau/token-panosu",
  };
}

const bosCtx = { waitUntil() {} };

async function kurVeGirisYap(env) {
  const r1 = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/kurulum`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN },
      body: JSON.stringify({
        anahtar: TEST_VIEW_KEY,
        kullanici_adi: "admin",
        ad: "Deniz Yönetici",
        sifre: "CokGucluSifre123!",
      }),
    }),
    env,
    bosCtx
  );
  assert.equal(r1.status, 200);
  const setCookie = r1.headers.get("set-cookie") || "";
  const cerez = setCookie.split(";")[0];
  assert.ok(cerez.startsWith("oturum="));
  return cerez;
}

async function gonderIstegiOlustur({ device, secret, ts, bodyObj, clientVer, target, exeSha, muhurAnahtar = TEST_MUHUR_ANAHTAR, sahteMuhur = "" }) {
  const bodyStr = JSON.stringify(bodyObj);
  const rawBytes = enc.encode(bodyStr);
  const rawSha = await sha256Hex(rawBytes);
  const sig = await hmacHex(hexToBytes(secret), `v1\n${device}\n${ts}\n${rawSha}`);
  const headers = {
    "content-type": "application/json",
    "x-device": device,
    "x-timestamp": String(ts),
    "x-signature": sig,
  };
  if (target && exeSha) {
    const hedefOs = target.split("-")[0];
    headers["x-target"] = target;
    headers["x-exe-hash"] = exeSha;
    headers["user-agent"] = `token-panosu/${clientVer} (${hedefOs})`;
    headers["accept-encoding"] = "gzip";
    if (sahteMuhur) {
      headers["x-seal"] = sahteMuhur;
    } else {
      const kHedefHex = await hmacHex(hexToBytes(muhurAnahtar), `tp-muhur-k1|${clientVer}|${target}`);
      const sealPayload = `muhur-v1\n${device}\n${ts}\n${clientVer}\n${target}\n${exeSha}\n${rawSha}\n${secret.slice(0, 16).toLowerCase()}`;
      headers["x-seal"] = await hmacHex(hexToBytes(kHedefHex), sealPayload);
    }
  }
  return new Request(`${TEST_ORIGIN}/api/gonder`, { method: "POST", headers, body: bodyStr });
}

test("kanonik sağlayıcı paket yardımcıları (paketNormalize, pakettenSaglayicilar, cihazEtkinPaket, hedeftenPaketCikar)", () => {
  assert.equal(paketNormalize("mc"), "cm");
  assert.equal(paketNormalize("claude,gemini"), "cm");
  assert.equal(paketNormalize(["gemini", "claude"]), "cm");
  assert.equal(paketNormalize(["chatgpt"]), "g");
  assert.equal(paketNormalize("cgm"), "cgm");
  assert.equal(paketNormalize(""), "");
  assert.equal(paketNormalize("bilinmeyen"), "");
  assert.equal(paketNormalize(["claude", "yanlis"]), "");

  assert.deepEqual(pakettenSaglayicilar("cm"), ["claude", "gemini"]);
  assert.deepEqual(pakettenSaglayicilar("g"), ["chatgpt"]);
  assert.deepEqual(pakettenSaglayicilar(""), ["claude", "chatgpt", "gemini"]);

  assert.equal(cihazEtkinPaket("mc"), "cm");
  assert.equal(cihazEtkinPaket(""), "cgm");

  assert.equal(hedeftenPaketCikar("darwin-arm64-cm"), "cm");
  assert.equal(hedeftenPaketCikar("windows-amd64-m"), "m");
  assert.equal(hedeftenPaketCikar("linux-amd64"), "cgm");
  assert.equal(hedeftenPaketCikar("darwin-arm64-xyz"), "");
});

test("kurulum-paket, eşleştirme (kurulum + onarım) ve cihaz izin güncellemesi akışı", async () => {
  const env = yeniOrtam();
  const cerez = await kurVeGirisYap(env);

  // 1) Yönetici sadece Claude + Gemini ("cm") izinli eşleşme kodu üretir
  const kodRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/kod`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ label: "Deniz MacBook", izinli_saglayici: ["claude", "gemini"] }),
    }),
    env,
    bosCtx
  );
  assert.equal(kodRes.status, 200);
  const kodJson = await kodRes.json();
  assert.equal(kodJson.izinli_saglayici, "cm");
  assert.match(kodJson.code, /^[A-Z0-9]{5}-[A-Z0-9]{5}$/);

  // 2) kur.sh / kur.ps1 tek komut kurulumda ilk bayttan önce paketi sorgular
  const kpRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/kurulum-paket?kod=${kodJson.code}`, {
      headers: { "cf-connecting-ip": "203.0.113.10" },
    }),
    env,
    bosCtx
  );
  assert.equal(kpRes.status, 200);
  assert.deepEqual(await kpRes.json(), { ok: true, paket: "cm" });

  // Geçersiz kod için ok:false, paket:"cgm"
  const kpYok = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/kurulum-paket?kod=AAAAA-BBBBB`, {
      headers: { "cf-connecting-ip": "203.0.113.10" },
    }),
    env,
    bosCtx
  );
  assert.deepEqual(await kpYok.json(), { ok: false, paket: "cgm" });

  // 3) Eşleştirme (/api/eslestir) cihazı "cm" izniyle kaydeder ve paket:"cm" döndürür
  const secret1 = "11".repeat(32);
  const esRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/eslestir`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ code: kodJson.code, secret: secret1 }),
    }),
    env,
    bosCtx
  );
  assert.equal(esRes.status, 200);
  const esJson = await esRes.json();
  assert.equal(esJson.paket, "cm");
  assert.equal(esJson.izinli_saglayici, "cm");

  // Kullanılmış kod için kurulum-paket artık ok:false dönmeli
  const kpKullanilmis = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/kurulum-paket?kod=${kodJson.code}`, {
      headers: { "cf-connecting-ip": "203.0.113.10" },
    }),
    env,
    bosCtx
  );
  assert.deepEqual(await kpKullanilmis.json(), { ok: false, paket: "cgm" });

  // 4) Onarım kipi (kod olmadan mevcut device_id + secret ile): mevcut "cm" iznini korur!
  const onarRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/eslestir`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ device_id: esJson.device_id, secret: secret1 }),
    }),
    env,
    bosCtx
  );
  assert.equal(onarRes.status, 200);
  const onarJson = await onarRes.json();
  assert.equal(onarJson.paket, "cm");

  // 5) Cihaz üzerinde ChatGPT'den kalma bayrak/hesap varken izin "m" (sadece Gemini) yapılınca temizlenir
  env.DB.sqlite
    .prepare("UPDATE devices SET srv_flags = ?, flags = ?, hesaplar = ?, hesap_eposta = ? WHERE id = ?")
    .run(
      JSON.stringify([
        { k: "farkli_hesap_claude", s: "w", at: 1000, t: "Ayrı Claude hesabı" },
        { k: "farkli_hesap_gemini", s: "w", at: 1000, t: "Ayrı Gemini hesabı" },
      ]),
      JSON.stringify([{ k: "azalan_claude", s: "s", at: 1000, t: "Azalan" }]),
      JSON.stringify({ claude: "aaaaaaaaaaaaaaaa", gemini: "bbbbbbbbbbbbbbbb" }),
      JSON.stringify({ claude: "c@ornek.com", gemini: "g@ornek.com" }),
      esJson.device_id
    );

  const izinRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/hesap/cihaz-izin`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ device_id: esJson.device_id, izinli_saglayici: "m" }),
    }),
    env,
    bosCtx
  );
  assert.equal(izinRes.status, 200);
  const izinJson = await izinRes.json();
  assert.equal(izinJson.ok, true);
  assert.equal(izinJson.device_id, esJson.device_id);
  assert.equal(izinJson.izinli_saglayici, "m");

  const guncelCihaz = env.DB.sqlite
    .prepare("SELECT izinli_saglayici, srv_flags, flags, hesaplar, hesap_eposta FROM devices WHERE id = ?")
    .get(esJson.device_id);
  assert.equal(guncelCihaz.izinli_saglayici, "m");
  assert.deepEqual(JSON.parse(guncelCihaz.hesaplar), { gemini: "bbbbbbbbbbbbbbbb" });
  assert.deepEqual(JSON.parse(guncelCihaz.hesap_eposta), { gemini: "g@ornek.com" });
  assert.deepEqual(
    JSON.parse(guncelCihaz.srv_flags).map((f) => f.k),
    ["farkli_hesap_gemini"]
  );
  assert.deepEqual(JSON.parse(guncelCihaz.flags), []);

  // 6) kurulum-paket oran sınırı (60 saniyede 30 istekten fazlası 429)
  let sonDurum = 200;
  for (let i = 0; i < 32; i++) {
    const r = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/kurulum-paket?kod=XXXXX-YYYYY`, {
        headers: { "cf-connecting-ip": "198.51.100.77" },
      }),
      env,
      bosCtx
    );
    sonDurum = r.status;
  }
  assert.equal(sonDurum, 429);
});

test("handleIngest: izinli_saglayici filtreleme, v31->v40 Carbon çift sayım önleme ve mühür geçiş güvenliği", async () => {
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  const shaV31Base = "31".repeat(32);
  const shaV40Base = "40".repeat(32);
  const shaV40Cm = "4c".repeat(32);

  MANIFEST.gecmis = {
    ...(eskiGecmis || {}),
    "31": { "darwin-arm64": shaV31Base },
  };
  MANIFEST.ikili = {
    surum: 40,
    dosyalar: {
      "darwin-arm64": { ad: "token-panosu-darwin-arm64", sha256: shaV40Base, boyut: 1000 },
      "darwin-arm64-cm": { ad: "token-panosu-darwin-arm64-cm", sha256: shaV40Cm, boyut: 900 },
    },
  };

  try {
    const env = yeniOrtam();
    const cerez = await kurVeGirisYap(env);
    const now = Math.floor(Date.now() / 1000);
    const saat = Math.floor(now / 3600) * 3600 - 3600;
    const dilim = Math.floor(now / 300) * 300 - 300;

    const devA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
    const secA = "aa".repeat(32);
    const devMert = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";
    const secMert = "bb".repeat(32);

    // A cihazı "cm" (yalnızca Claude + Gemini), B cihazı (Mert) henüz v20'de
    env.DB.sqlite
      .prepare(
        "INSERT INTO devices (id, label, secret, created_at, client_ver, izinli_saglayici) VALUES (?,?,?,?,?,?), (?,?,?,?,?,?)"
      )
      .run(devA, "Ece Mac", secA, now - 1000, 31, "cm", devMert, "Mert Mac", secMert, now - 1000, 20, "cgm");

    // ChatGPT için farklı bir ortak hesap kilidi tanımlayalım: A cihazında ChatGPT izinsiz olduğundan
    // A cihazından yanlışlıkla ChatGPT hesabı gelse bile kilit uyuşmazlığı tetiklememeli ve satırı düşürmeli!
    env.DB.sqlite
      .prepare("INSERT INTO hesap_kilit (saglayici, hesap_ozet, eposta, etiket, kilitlendi_at, cihaz_id) VALUES (?,?,?,?,?,?)")
      .run("chatgpt", "ffffffffffffffff", "ortak-gpt@ornek.com", "Ortak", now - 500, devMert);

    // 1) Mert'in v20 mühürsüz betiği geçiş aşamasında (enDusuk < 40 iken) kabul edilmeli!
    const mertRes1 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devMert,
        secret: secMert,
        ts: now - 30,
        clientVer: 20,
        bodyObj: {
          v: 2,
          s: 20,
          o: "Darwin",
          rows: [{ h: saat, model: "claude-sonnet-4-6", sid: "0000000000000001", input: 1000, output: 500, cw5m: 0, cw1h: 0, cr: 0, messages: 1 }],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(mertRes1.status, 200);

    // 2) A cihazı önce v31 (geçerli gecmis["31"] mührüyle) "agy-gemini" + izinsiz "gpt-5" satırı yollar:
    //    - v31 kabul edilmeli
    //    - "gpt-5" satırı ve ChatGPT hesabı sessizce düşürülmeli ("cm" izni gereği)
    //    - Yanıt paket: "cm" dönmeli!
    const sidOrtak = "00000000000000a1";
    const resV31 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devA,
        secret: secA,
        ts: now - 20,
        clientVer: 31,
        target: "darwin-arm64",
        exeSha: shaV31Base,
        bodyObj: {
          v: 2,
          s: 31,
          o: "Darwin",
          hesap: { claude: "1111111111111111", chatgpt: "2222222222222222", gemini: "3333333333333333" },
          eposta: { claude: "ekip@ornek.com", chatgpt: "kisisel@baska.com", gemini: "ekip@ornek.com" },
          rows: [
            { h: saat, model: "agy-gemini", sid: sidOrtak, input: 100_000, output: 20_000, cw5m: 0, cw1h: 0, cr: 50_000, messages: 4 },
            { h: saat, model: "gpt-5", sid: "0000000000000099", input: 99_000, output: 10_000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 },
          ],
          m: [
            { t: dilim, model: "agy-gemini", sid: sidOrtak, input: 100_000, output: 20_000, cw5m: 0, cw1h: 0, cr: 50_000, messages: 4 },
            { t: dilim, model: "gpt-5", sid: "0000000000000099", input: 99_000, output: 10_000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(resV31.status, 200);
    const v31Json = await resV31.json();
    assert.equal(v31Json.paket, "cm");

    // ChatGPT verisi yazılmamış olmalı:
    const gptSayi = env.DB.sqlite.prepare("SELECT COUNT(*) AS c FROM usage_h WHERE device_id = ? AND model = 'gpt-5'").get(devA).c;
    assert.equal(gptSayi, 0);

    // 3) Sahte mühürle v40 taklidi yapan istek anında 403 ile reddedilmeli!
    const sahteRes = await worker.fetch(
      await gonderIstegiOlustur({
        device: devA,
        secret: secA,
        ts: now - 15,
        clientVer: 40,
        target: "darwin-arm64-cm",
        exeSha: shaV40Cm,
        sahteMuhur: "ff".repeat(32),
        bodyObj: { v: 2, s: 40, o: "Darwin", rows: [] },
      }),
      env,
      bosCtx
    );
    assert.equal(sahteRes.status, 403);

    // 4) A cihazı v40 izole ikilisine ("darwin-arm64-cm") yükseltildiğinde aynı sid için artık gerçek modelleri
    //    ("agy-gemini-4-carbon" + "agy-claude-opus-5-5") yollar:
    //    - Eski "agy-gemini" satırı usage_h ve usage_5m'den SİLİNMELİ (çift sayım olmamalı!)
    //    - Sahte "azalan_gemini" bayrağı OLUŞMAMALI!
    //    - calisan_paket = "cm" kaydedilmeli!
    const resV40 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devA,
        secret: secA,
        ts: now - 10,
        clientVer: 40,
        target: "darwin-arm64-cm",
        exeSha: shaV40Cm,
        bodyObj: {
          v: 2,
          s: 40,
          o: "Darwin",
          rows: [
            { h: saat, model: "agy-gemini-4-carbon", sid: sidOrtak, input: 60_000, output: 12_000, cw5m: 0, cw1h: 0, cr: 30_000, messages: 2 },
            { h: saat, model: "agy-claude-opus-5-5", sid: sidOrtak, input: 40_000, output: 8_000, cw5m: 0, cw1h: 0, cr: 20_000, messages: 2 },
          ],
          m: [
            { t: dilim, model: "agy-gemini-4-carbon", sid: sidOrtak, input: 60_000, output: 12_000, cw5m: 0, cw1h: 0, cr: 30_000, messages: 2 },
            { t: dilim, model: "agy-claude-opus-5-5", sid: sidOrtak, input: 40_000, output: 8_000, cw5m: 0, cw1h: 0, cr: 20_000, messages: 2 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(resV40.status, 200);
    const v40Json = await resV40.json();
    assert.equal(v40Json.paket, "cm");

    const kalanSatirlar = env.DB.sqlite
      .prepare("SELECT model, input, output FROM usage_h WHERE device_id = ? ORDER BY model")
      .all(devA)
      .map((r) => ({ ...r }));
    assert.deepEqual(kalanSatirlar, [
      { model: "agy-claude-opus-5-5", input: 40_000, output: 8_000 },
      { model: "agy-gemini-4-carbon", input: 60_000, output: 12_000 },
    ]);

    const kalanDilimler = env.DB.sqlite
      .prepare("SELECT model FROM usage_5m WHERE device_id = ? ORDER BY model")
      .all(devA)
      .map((r) => r.model);
    assert.deepEqual(kalanDilimler, ["agy-claude-opus-5-5", "agy-gemini-4-carbon"]);

    const devADurum = env.DB.sqlite.prepare("SELECT calisan_paket, srv_flags FROM devices WHERE id = ?").get(devA);
    assert.equal(devADurum.calisan_paket, "cm");
    const srvFlagsA = JSON.parse(devADurum.srv_flags);
    assert.equal(
      srvFlagsA.some((f) => f.k && f.k.startsWith("azalan")),
      false,
      `Sahte azalan bayrağı oluşmamalı: ${devADurum.srv_flags}`
    );
    assert.equal(
      srvFlagsA.some((f) => f.k === "farkli_hesap_chatgpt"),
      false,
      "İzinsiz sağlayıcı için hesap kilidi uyarısı oluşmamalı"
    );

    // Mert hâlâ v20'de olduğu için muhurZorunlu henüz devreye girmemiş olmalı:
    const haftaRes1 = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/hafta?saglayici=gemini`, { headers: { cookie: cerez } }),
      env,
      bosCtx
    );
    assert.equal(haftaRes1.status, 200);
    const haftaJson1 = await haftaRes1.json();
    assert.equal(haftaJson1.muhurDurum.zorunlu, false);
    const devAOut = haftaJson1.devices.find((d) => d.id === devA);
    assert.equal(devAOut.izinli_saglayici, "cm");
    assert.equal(devAOut.calisan_paket, "cm");

    // 5) Şimdi Mert da v40'a yükseltilir -> TÜM cihazlar >=40 olduğu anda muhurZorunlu = true ve zorunluMinSurum = 40 kilitlenir!
    const mertV40Res = await worker.fetch(
      await gonderIstegiOlustur({
        device: devMert,
        secret: secMert,
        ts: now - 5,
        clientVer: 40,
        target: "darwin-arm64",
        exeSha: shaV40Base,
        bodyObj: { v: 2, s: 40, o: "Darwin", rows: [] },
      }),
      env,
      bosCtx
    );
    assert.equal(mertV40Res.status, 200);

    // Artık v20 de, eski v31 de kesin olarak 403 ile reddedilmeli!
    const eskiV20Red = await worker.fetch(
      await gonderIstegiOlustur({
        device: devMert,
        secret: secMert,
        ts: now - 3,
        clientVer: 20,
        bodyObj: { v: 2, s: 20, o: "Darwin", rows: [] },
      }),
      env,
      bosCtx
    );
    assert.equal(eskiV20Red.status, 403);

    const eskiV31Red = await worker.fetch(
      await gonderIstegiOlustur({
        device: devA,
        secret: secA,
        ts: now - 2,
        clientVer: 31,
        target: "darwin-arm64",
        exeSha: shaV31Base,
        bodyObj: { v: 2, s: 31, o: "Darwin", rows: [] },
      }),
      env,
      bosCtx
    );
    assert.equal(eskiV31Red.status, 403);
  } finally {
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
  }
});

test("GET /api/sistem-guncelleme GitHub sürüm kontrolünü önbellekler ve çevrimdışıyken sessizce açık kalır", async () => {
  const env = yeniOrtam();
  const cerez = await kurVeGirisYap(env);
  const orijinalFetch = globalThis.fetch;
  let disCagriSayisi = 0;

  globalThis.fetch = async (url) => {
    disCagriSayisi++;
    assert.match(String(url), /api\.github\.com\/repos\/doganau\/token-panosu\/releases\/latest/);
    return new Response(
      JSON.stringify({
        tag_name: "v99",
        html_url: "https://github.com/doganau/token-panosu/releases/tag/v99",
      }),
      { status: 200, headers: { "content-type": "application/json" } }
    );
  };

  try {
    const r1 = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/sistem-guncelleme`, { headers: { cookie: cerez } }),
      env,
      bosCtx
    );
    assert.equal(r1.status, 200);
    const j1 = await r1.json();
    assert.equal(j1.son_surum, 99);
    assert.equal(j1.guncel, false);
    assert.equal(j1.indir_url, "https://github.com/doganau/token-panosu/releases/tag/v99");
    assert.equal(disCagriSayisi, 1);

    // İkinci çağrı 6 saatlik sistem_ayar önbelleğinden dönmeli (ağ isteği atmamalı)
    const r2 = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/sistem-guncelleme`, { headers: { cookie: cerez } }),
      env,
      bosCtx
    );
    assert.equal(r2.status, 200);
    const j2 = await r2.json();
    assert.equal(j2.son_surum, 99);
    assert.equal(disCagriSayisi, 1);

    // Çevrimdışı durumda zorla=1 çağrılırsa hata fırlatmadan güvenli yanıt dönmeli
    globalThis.fetch = async () => {
      throw new Error("network unreachable");
    };
    const r3 = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/sistem-guncelleme?zorla=1`, { headers: { cookie: cerez } }),
      env,
      bosCtx
    );
    assert.equal(r3.status, 200);
    const j3 = await r3.json();
    assert.equal(typeof j3.mevcut_surum, "number");
  } finally {
    globalThis.fetch = orijinalFetch;
  }
});

test("Gemini ve Claude & GPT haftalık kota havuzları /api/gonder, /api/hafta ve /api/limit-analiz uçlarında tam yalıtılır", async () => {
  const gercekDateNow = Date.now;
  Date.now = () => Date.parse("2026-11-25T12:00:00Z");
  const env = yeniOrtam();
  const cerez = await kurVeGirisYap(env);
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;

  const shaV40Cm = "4".repeat(64);
  const shaV41Cm = "5".repeat(64);
  MANIFEST.ikili = {
    surum: 41,
    dosyalar: {
      "darwin-arm64-cm": { sha256: shaV41Cm, boy: 2048 },
    },
  };
  MANIFEST.gecmis = {
    "40": { "darwin-arm64-cm": shaV40Cm },
  };

  try {
    const uyeMertRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/uye`, {
        method: "POST",
        headers: { "content-type": "application/json", cookie: cerez, origin: TEST_ORIGIN },
        body: JSON.stringify({ ad: "Mert" }),
      }),
      env,
      bosCtx
    );
    const uyeMert = (await uyeMertRes.json()).id;

    const uyeTugbaRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/uye`, {
        method: "POST",
        headers: { "content-type": "application/json", cookie: cerez, origin: TEST_ORIGIN },
        body: JSON.stringify({ ad: "Tuğba" }),
      }),
      env,
      bosCtx
    );
    const uyeTugba = (await uyeTugbaRes.json()).id;

    async function cihazEkle(label, uyeId) {
      const kodRes = await worker.fetch(
        new Request(`${TEST_ORIGIN}/api/yonetim/kod`, {
          method: "POST",
          headers: { "content-type": "application/json", cookie: cerez, origin: TEST_ORIGIN },
          body: JSON.stringify({ label, uye_id: uyeId, izinli_saglayici: ["claude", "gemini"] }),
        }),
        env,
        bosCtx
      );
      const { code } = await kodRes.json();
      const sec = toHex(crypto.getRandomValues(new Uint8Array(32)));
      const esRes = await worker.fetch(
        new Request(`${TEST_ORIGIN}/api/eslestir`, {
          method: "POST",
          headers: { "content-type": "application/json" },
          body: JSON.stringify({ code, secret: sec }),
        }),
        env,
        bosCtx
      );
      const { device_id } = await esRes.json();
      return { id: device_id, sec };
    }

    const cMert = await cihazEkle("mert", uyeMert);
    const cMac = await cihazEkle("MacBook Pro", uyeTugba);

    const now = Math.floor(Date.now() / 1000);
    const saatBasi = Math.floor(now / 3600) * 3600 - 3600;
    const cumartesiReset = now + 2 * 86400; // 2 gün sonra (Gemini 7 günlük sıfırlama)
    const saliReset = now + 5 * 86400; // 5 gün sonra (Claude & GPT 7 günlük sıfırlama)
    const besSaatReset = now + 4 * 3600; // 4 saat sonra (5 saatlik pencere)

    // 1) Mert (v41) gerçek Gemini haftalık kotasını (%71.4, Cumartesi sıfırlama) ve eski "agy-gemini" + "agy-gemini-4-carbon" satırlarını gönderir:
    const rMert = await worker.fetch(
      await gonderIstegiOlustur({
        device: cMert.id,
        secret: cMert.sec,
        ts: now - 30,
        clientVer: 41,
        target: "darwin-arm64-cm",
        exeSha: shaV41Cm,
        bodyObj: {
          v: 2,
          s: 41,
          o: "Darwin",
          hesap: { gemini: "a1b2c3d4e5f60718" },
          eposta: { gemini: "ortak@ornek.com" },
          hr: { gemini: cumartesiReset },
          lp: {
            gemini: {
              t: now - 30,
              r: {
                "seven_day.used_percentage": 71.4,
                "seven_day.resets_at": cumartesiReset,
                "agy_gemini.used_percentage": 71.4,
                "agy_gemini.resets_at": cumartesiReset,
              },
            },
          },
          rows: [
            { h: saatBasi, model: "agy-gemini", sid: "1111111111111111", input: 100_000, output: 10_000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 },
            { h: saatBasi, model: "agy-gemini-4-carbon", sid: "2222222222222222", input: 500_000, output: 50_000, cw5m: 0, cw1h: 0, cr: 0, messages: 5 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rMert.status, 200);

    // "agy-gemini" veritabanına asla ham yazılmamalı, "agy-gemini-4-argon" olarak birleştirilmeli:
    const mertModeller = env.DB.sqlite.prepare("SELECT model FROM usage_h WHERE device_id = ? ORDER BY model").all(cMert.id).map((x) => x.model);
    assert.deepEqual(mertModeller, ["agy-gemini-4-argon", "agy-gemini-4-carbon"]);

    // 2) MacBook Pro (henüz v40) 5 saatlik Gemini (%2.3) + 7 günlük Claude & GPT (%97.7, Salı sıfırlama) sızıntılı yükünü gönderir:
    const rMac = await worker.fetch(
      await gonderIstegiOlustur({
        device: cMac.id,
        secret: cMac.sec,
        ts: now - 10,
        clientVer: 40,
        target: "darwin-arm64-cm",
        exeSha: shaV40Cm,
        bodyObj: {
          v: 2,
          s: 40,
          o: "Darwin",
          hesap: { gemini: "a1b2c3d4e5f60718" },
          eposta: { gemini: "ortak@ornek.com" },
          hr: { gemini: saliReset },
          lp: {
            gemini: {
              t: now - 10,
              r: {
                "five_hour.used_percentage": 2.3,
                "five_hour.resets_at": besSaatReset,
                "seven_day.used_percentage": 97.7,
                "seven_day.resets_at": saliReset,
                "agy_gemini.used_percentage": 2.3,
                "agy_gemini.resets_at": besSaatReset,
                "agy_gemini_5h.used_percentage": 2.3,
                "agy_gemini_5h.resets_at": besSaatReset,
                "agy_claude.used_percentage": 97.7,
                "agy_claude.resets_at": saliReset,
              },
            },
          },
          rows: [
            { h: saatBasi, model: "agy-claude-opus-5-5", sid: "3333333333333333", input: 1_000_000, output: 100_000, cw5m: 0, cw1h: 0, cr: 0, messages: 8 },
            { h: saatBasi, model: "agy-gpt-oss-120b", sid: "4444444444444444", input: 200_000, output: 50_000, cw5m: 0, cw1h: 0, cr: 0, messages: 3 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rMac.status, 200);

    // oto_hafta_sifirlama.gemini Salı'ya (saliReset) kaymamalı, Mert'in Cumartesi sıfırlamasında kalmalı!
    const otoRow = env.DB.sqlite.prepare("SELECT reset_at FROM oto_hafta_sifirlama WHERE saglayici = 'gemini'").get();
    assert.ok(Math.abs(otoRow.reset_at - cumartesiReset) < 60, `Gemini sıfırlaması Salı'ya kaydı: ${otoRow.reset_at} vs ${cumartesiReset}`);

    // /api/hafta?saglayici=gemini yanıtında ana Gemini yüzdesi %71.4, 5 saatlik %2.3 ve ayrı Claude & GPT yüzdesi %97.7 olmalı!
    const haftaRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/hafta?saglayici=gemini`, { headers: { cookie: cerez } }),
      env,
      bosCtx
    );
    assert.equal(haftaRes.status, 200);
    const hafta = await haftaRes.json();
    assert.equal(hafta.limit.pct, 71.4);
    assert.equal(hafta.limit.h, 2.3);
    assert.equal(hafta.limit.cpct, 97.7);
    assert.ok(hafta.limit.agy3pPencere);
    assert.ok(hafta.limit.agy3pPencere.byDeviceUsd[cMac.id] > 5.9, "MacBook Pro Claude & GPT harcaması 3P penceresinde görünmeli");
    assert.equal(hafta.limit.agy3pPencere.byDeviceUsd[cMert.id] || 0, 0, "Mert'in Gemini modelleri 3P penceresine girmemeli");

    // /api/limit-analiz?saglayici=gemini saatlik toplamlarında usd_fablesiz yalnızca Gemini modellerini içermeli (Claude & GPT hariç):
    const analizRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/limit-analiz?saglayici=gemini`, { headers: { cookie: cerez } }),
      env,
      bosCtx
    );
    assert.equal(analizRes.status, 200);
    const analiz = await analizRes.json();
    assert.equal(analiz.etkin.pct, 71.4);
    assert.equal(analiz.saatlik.length, 1);
    const s0 = analiz.saatlik[0];
    // Mert Gemini modelleri: 0.6M input * $2 + 0.06M output * $10 = $1.2 + $0.6 = $1.80
    // MacBook Pro Claude Opus 5.5 (1M * $4 + 0.1M * $20 = $6.00) + GPT-OSS 120B (0.2M * $0.15 + 0.05M * $0.60 = $0.06) = $6.06
    assert.ok(Math.abs(s0.usd_fablesiz - 1.8) < 1e-6, `Gemini modelleri USD 1.80 bekleniyordu, gelen: ${s0.usd_fablesiz}`);
    assert.ok(Math.abs(s0.usd - 7.86) < 1e-6, `Toplam USD 7.86 bekleniyordu, gelen: ${s0.usd}`);
    assert.equal(s0.tok_ana, 660_000);
    assert.equal(s0.tok, 2_010_000);
  } finally {
    Date.now = gercekDateNow;
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
  }
});

test("D1 okuma optimizasyonu: semaHazirla tek seferlik çalışır, RAM + Edge önbellek, skip-scan ilkSaat ve nokta atışı dv silme", async () => {
  const eskiIkili = MANIFEST.ikili;
  const eskiCachesDesc = Object.getOwnPropertyDescriptor(globalThis, "caches");
  const shaV41All = "6".repeat(64);
  const shaV41Gem = "7".repeat(64);
  MANIFEST.ikili = {
    surum: 41,
    dosyalar: {
      "darwin-arm64": { sha256: shaV41All, boyut: 2048 },
      "darwin-arm64-m": { sha256: shaV41Gem, boyut: 1024 },
    },
  };

  // Basit bellek içi Edge Cache API taklidi
  const edgeStore = new Map();
  const sahteCache = {
    async match(req) {
      const hit = edgeStore.get(typeof req === "string" ? req : req.url);
      return hit ? hit.clone() : undefined;
    },
    async put(req, res) {
      edgeStore.set(typeof req === "string" ? req : req.url, res.clone());
    },
    async delete(req) {
      return edgeStore.delete(typeof req === "string" ? req : req.url);
    },
  };
  Object.defineProperty(globalThis, "caches", { configurable: true, writable: true, value: { default: sahteCache } });

  try {
    const env = yeniOrtam();
    const cerez = await kurVeGirisYap(env);
    const now = Math.floor(Date.now() / 1000);
    const saatBasi = Math.floor(now / 3600) * 3600 - 3600;
    const ikiHaftaOnce = Math.floor((now - 14 * 86400) / 3600) * 3600;
    const ucHaftaOnce = Math.floor((now - 21 * 86400) / 3600) * 3600;

    // İki üye + iki cihaz (biri Claude+Gemini+ChatGPT, biri yalnızca Gemini "m")
    const uye1Res = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/uye`, {
        method: "POST",
        headers: { "content-type": "application/json", cookie: cerez, origin: TEST_ORIGIN },
        body: JSON.stringify({ ad: "Ali" }),
      }),
      env,
      bosCtx
    );
    const uye1 = (await uye1Res.json()).id;
    const uye2Res = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/uye`, {
        method: "POST",
        headers: { "content-type": "application/json", cookie: cerez, origin: TEST_ORIGIN },
        body: JSON.stringify({ ad: "Bora" }),
      }),
      env,
      bosCtx
    );
    const uye2 = (await uye2Res.json()).id;
    const uye3Res = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/uye`, {
        method: "POST",
        headers: { "content-type": "application/json", cookie: cerez, origin: TEST_ORIGIN },
        body: JSON.stringify({ ad: "Cem" }),
      }),
      env,
      bosCtx
    );
    const uye3 = (await uye3Res.json()).id;

    const devCla = "cccccccccccccccccccccccccccccccc";
    const secCla = "cc".repeat(32);
    const devGem = "dddddddddddddddddddddddddddddddd";
    const secGem = "dd".repeat(32);
    const devCem = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee";
    const secCem = "ee".repeat(32);
    env.DB.sqlite
      .prepare("INSERT INTO devices (id, label, secret, created_at, uye_id, client_ver, izinli_saglayici) VALUES (?,?,?,?,?,?,?), (?,?,?,?,?,?,?), (?,?,?,?,?,?,?)")
      .run(devCla, "Ali Mac", secCla, now - 1000, uye1, 41, "cgm", devGem, "Bora Linux", secGem, now - 1000, uye2, 41, "m", devCem, "Cem Mac", secCem, now - 1000, uye3, 41, "c");

    // Farklı baz değerleri için oto_hafta_sifirlama kayıtları (railGecmisOnbellek çoklu anahtar doğrulaması)
    env.DB.sqlite
      .prepare("INSERT INTO oto_hafta_sifirlama (saglayici, reset_at, okundu_at, cihaz_id) VALUES (?,?,?,?), (?,?,?,?)")
      .run("claude", now + 3 * 86400, now, devCla, "gemini", now + 5 * 86400, now, devGem);

    // Claude kullanıcısı başlangıçta yüklü kullanım + limit gönderir ki asimTablosu çalışsın + ilkSaat haric testi için iki oturum eklenir
    const sidHaric = "1010101010101010";
    const sidNormal = "2020202020202020";
    const sidEski = "3030303030303030";
    const sidKok = "4040404040404040";
    env.DB.sqlite
      .prepare("INSERT INTO haric (device_id, sid, added_at, note) VALUES (?,?,?,?)")
      .run(devCla, sidHaric, now - 100, "hariç deneme");

    // 3 hafta öncesinde sadece hariç tutulmuş satır, 2 hafta öncesinde ise gerçek en erken Claude satırı
    env.DB.sqlite
      .prepare("INSERT INTO usage_h (device_id, hour, model, sid, input, output, cw5m, cw1h, cr, messages, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?)")
      .run(
        devCla, ucHaftaOnce, "claude-sonnet-4-6", sidHaric, 50000, 5000, 0, 0, 0, 1, now,
        devCla, ikiHaftaOnce, "claude-sonnet-4-6", sidNormal, 80000, 8000, 0, 0, 0, 2, now,
        devCla, saatBasi, "claude-sonnet-4-6", sidEski, 100000, 10000, 0, 0, 0, 3, now
      );
    // Ayrıca 5dk diliminde de eski sid bulunsun
    const dilimBasi = Math.floor(now / 300) * 300 - 300;
    env.DB.sqlite
      .prepare("INSERT INTO usage_5m (device_id, bucket, model, sid, input, output, cw5m, cw1h, cr, messages) VALUES (?,?,?,?,?,?,?,?,?,?)")
      .run(devCla, dilimBasi, "claude-sonnet-4-6", sidEski, 100000, 10000, 0, 0, 0, 3);

    // 1) EXPLAIN QUERY PLAN doğrulaması: ilkSaatleriGetir sorgusu usage_h_model_hour indeksini kullanmalı
    const planSatirlari = env.DB.sqlite
      .prepare(
        `EXPLAIN QUERY PLAN
         WITH RECURSIVE m(model) AS (
           SELECT MIN(model) FROM usage_h
           UNION ALL
           SELECT (SELECT MIN(u.model) FROM usage_h u WHERE u.model > m.model)
             FROM m WHERE m.model IS NOT NULL
         )
         SELECT m.model AS model,
                (SELECT u.hour FROM usage_h u
                  WHERE u.model = m.model
                    AND NOT EXISTS (SELECT 1 FROM haric x WHERE x.device_id = u.device_id AND x.sid = u.sid)
                  ORDER BY u.hour ASC LIMIT 1) AS h
           FROM m WHERE m.model IS NOT NULL`
      )
      .all()
      .map((r) => String(r.detail || ""))
      .join("\n");
    assert.match(planSatirlari, /usage_h_model_hour/);

    // 2) Sırayla /api/hafta?saglayici=claude, gemini, claude -> 2. claude çağrısı 0 usage_v sorgusu atmalı, CREATE TABLE bir daha çalışmamalı
    env.DB.sorgular.length = 0;
    const h1 = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(h1.status, 200);
    const h1Json = await h1.json();
    // Hariç tutulan 3 hafta önceki satır atlanıp 2 hafta önceki satır firstData olarak gelmeli!
    assert.ok(h1Json.firstData > ucHaftaOnce - 7 * 86400 && h1Json.firstData <= ikiHaftaOnce);

    const h2 = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=gemini`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(h2.status, 200);

    env.DB.sorgular.length = 0;
    const h3 = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(h3.status, 200);
    assert.equal(env.DB.sorgular.some((s) => /CREATE TABLE|ALTER TABLE/i.test(s)), false, "semaHazirla yinelenmemeli");
    assert.equal(env.DB.sorgular.some((s) => /FROM usage_v/i.test(s)), false, "ikinci claude çağrısı RAM önbelleğinden dönmeli");

    // 3) Farklı Worker isolate simülasyonu (__testKimlik değişir -> RAM silinir ama caches.default korunur!)
    env.DB.__testKimlik = Symbol("yeni-isolate-1");
    env.DB.sorgular.length = 0;
    const hEdge = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(hEdge.status, 200);
    assert.equal(env.DB.sorgular.some((s) => /FROM usage_v/i.test(s)), false, "Edge Cache yeni isolate içinde usage_v sorgusunu önlemeli");
    assert.equal(env.DB.sorgular.some((s) => /CREATE TABLE|ALTER TABLE/i.test(s)), false, "sqlite_master index check DDL'i atlamalı");

    // Yönetici yüzde değiştirince ayarSurum artmalı ve yeni istek güncel değeri hemen göstermeli
    const yuzdeRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/claude-yuzde`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ pct: 65 }),
      }),
      env,
      bosCtx
    );
    assert.equal(yuzdeRes.status, 200);
    const hGuncel = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    const hGuncelJson = await hGuncel.json();
    assert.equal(hGuncelJson.limit.pct, 65);

    // 4) Gemini-only ("m") cihazın /api/gonder isteği asimTablosu çalıştırmaz; değişmeyen 2. kalp atışı UPDATE/DELETE atmaz ve /api/hafta önbelleğini bozmaz
    const gemBody = {
      v: 2,
      s: 41,
      o: "Darwin",
      rows: [{ h: saatBasi, model: "agy-gemini-4-carbon", sid: "5050505050505050", input: 10000, output: 1000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 }],
    };
    env.DB.sorgular.length = 0;
    const g1 = await worker.fetch(
      await gonderIstegiOlustur({ device: devGem, secret: secGem, ts: now - 40, clientVer: 41, target: "darwin-arm64-m", exeSha: shaV41Gem, bodyObj: gemBody }),
      env,
      bosCtx
    );
    assert.equal(g1.status, 200);
    assert.equal(env.DB.sorgular.some((s) => /SELECT pct FROM limit_log/i.test(s)), false, "Gemini-only cihaz asimTablosu çalıştırmamalı");

    // Claude haftalık önbelleğini ısıt, sonra aynı Gemini kalp atışını yolla -> 0 UPDATE devices, 0 DELETE, önbellek korunmalı!
    await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    env.DB.sorgular.length = 0;
    const g2 = await worker.fetch(
      await gonderIstegiOlustur({ device: devGem, secret: secGem, ts: now - 30, clientVer: 41, target: "darwin-arm64-m", exeSha: shaV41Gem, bodyObj: gemBody }),
      env,
      bosCtx
    );
    assert.equal(g2.status, 200);
    assert.equal(env.DB.sorgular.some((s) => /UPDATE devices SET client_ver/i.test(s)), false, "Meta değişmeyince UPDATE devices çalışmamalı");
    assert.equal(env.DB.sorgular.some((s) => /DELETE FROM usage_h/i.test(s)), false, "Kalp atışında DELETE usage_h olmamalı");

    env.DB.sorgular.length = 0;
    const hKorundu = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(hKorundu.status, 200);
    assert.equal(env.DB.sorgular.some((s) => /FROM usage_v/i.test(s)), false, "Değişmeyen kalp atışı /api/hafta önbelleğini bozmamalı");

    // 5) asimTablosu Map serileştirmesi + Edge Cache doğrulaması ve body.dv nokta atışı PK silme
    const claudeDevBody = {
      v: 2,
      s: 41,
      o: "Darwin",
      dv: { [sidEski]: sidKok },
      rows: [
        { h: ikiHaftaOnce, model: "claude-sonnet-4-6", sid: sidNormal, input: 80000, output: 8000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 },
        { h: saatBasi, model: "claude-sonnet-4-6", sid: sidKok, input: 100000, output: 10000, cw5m: 0, cw1h: 0, cr: 0, messages: 3 },
      ],
    };
    env.DB.sorgular.length = 0;
    const c1 = await worker.fetch(
      await gonderIstegiOlustur({ device: devCla, secret: secCla, ts: now - 20, clientVer: 41, target: "darwin-arm64", exeSha: shaV41All, bodyObj: claudeDevBody }),
      env,
      bosCtx
    );
    assert.equal(c1.status, 200);
    const c1Json = await c1.json();
    assert.ok(c1Json.asim && c1Json.asim.w, "Aşım uyarısı ilk hesaplamada dönmeli");
    // Bora ("m", yalnızca Gemini) Claude kota paydasına katılmamalı: yalnızca Ali + Cem (2 Claude üyesi -> %50 hak)
    assert.equal(c1Json.asim.w[1], 50, "Gemini-only üye (Bora) Claude kota paydasını sulandırmamalı");
    // Eski sid IN (...) yerine nokta atışı PK ile silme yapılmalı
    assert.equal(env.DB.sorgular.some((s) => /sid IN \(/i.test(s)), false, "Körlemesine sid IN (...) silmesi yapılmamalı");
    assert.equal(env.DB.sqlite.prepare("SELECT COUNT(*) AS c FROM usage_h WHERE device_id = ? AND sid = ?").get(devCla, sidEski).c, 0);

    // Yeni isolate'te Edge Cache üzerinden aynı aşım uyarısı usage_v sorgusu olmadan dönmeli; 2. kez aynı dv için 0 DELETE!
    env.DB.__testKimlik = Symbol("yeni-isolate-2");
    env.DB.sorgular.length = 0;
    const c2 = await worker.fetch(
      await gonderIstegiOlustur({ device: devCla, secret: secCla, ts: now - 10, clientVer: 41, target: "darwin-arm64", exeSha: shaV41All, bodyObj: claudeDevBody }),
      env,
      bosCtx
    );
    assert.equal(c2.status, 200);
    const c2Json = await c2.json();
    assert.deepEqual(c2Json.asim, c1Json.asim, "Edge Cache asim Map verisini eksiksiz geri döndürmeli");
    assert.equal(env.DB.sorgular.some((s) => /DELETE FROM usage_h/i.test(s)), false, "Aynı dv 2. gönderimde DELETE çalıştırmamalı");
    assert.equal(env.DB.sorgular.some((s) => /FROM usage_v/i.test(s)), false, "Yeni isolate asim Tablosunu Edge Cache'ten okumalı");
  } finally {
    MANIFEST.ikili = eskiIkili;
    if (eskiCachesDesc) Object.defineProperty(globalThis, "caches", eskiCachesDesc);
    else delete globalThis.caches;
  }
});

test("ofis bazlı bilgisayar yalıtımı, Gemini cpct + havuz=3p, RBAC gizlilik süzmesi, CSRF, CSV kaçışı ve CSP özetleri", async () => {
  const env = yeniOrtam();
  const adminCerez = await kurVeGirisYap(env);
  const now = Math.floor(Date.now() / 1000);

  // 1) Tuğba üyesi ve 2 bilgisayarı: biri cgm (MacBook), biri m (tugba sunucu - yalnızca Gemini)
  const uyeTugbaRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/uye`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: adminCerez },
      body: JSON.stringify({ ad: "Tuğba" }),
    }),
    env,
    bosCtx
  );
  assert.equal(uyeTugbaRes.status, 200);
  const uyeTugbaId = (await uyeTugbaRes.json()).id;

  const devMac = "12121212121212121212121212121212";
  const devSunucu = "0a0b0c0d0e0f10111213141516171819";
  const devBaska = "98989898989898989898989898989898";
  env.DB.sqlite
    .prepare(
      "INSERT INTO devices (id, label, secret, created_at, uye_id, client_ver, izinli_saglayici, hesap_eposta) VALUES (?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?)"
    )
    .run(
      devMac, "tuğba", "11".repeat(32), now - 500, uyeTugbaId, 42, "cgm", JSON.stringify({ claude: "tugba@firma.com", gemini: "tugba@firma.com" }),
      devSunucu, "tugba sunucu", "22".repeat(32), now - 400, uyeTugbaId, 42, "m", JSON.stringify({ gemini: "tugba@firma.com" }),
      devBaska, "=CMD|' /C calc'!A0", "33".repeat(32), now - 300, "", 42, "m", JSON.stringify({ gemini: "gizli-baska@firma.com" })
    );

  // 2) kayitliOfisler: tugba sunucu yalnızca ["gemini"] olmalı, Claude ofisine sızmamalı!
  const claudeHaftaRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: adminCerez } }),
    env,
    bosCtx
  );
  assert.equal(claudeHaftaRes.status, 200);
  const claudeHafta = await claudeHaftaRes.json();
  const dMac = claudeHafta.devices.find((d) => d.id === devMac);
  const dSunucu = claudeHafta.devices.find((d) => d.id === devSunucu);
  assert.deepEqual(dMac.kayitliOfisler, ["claude", "chatgpt", "gemini"]);
  assert.deepEqual(dSunucu.kayitliOfisler, ["gemini"]);

  // 3) Manuel kullanım ekleme: yalnızca Gemini ("m") bilgisayarına Claude modeli eklenmek istenirse 400 dönmeli!
  const saatBasi = Math.floor(now / 3600) * 3600 - 3600;
  const yanlisManuel = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/manuel-kullanim`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: adminCerez },
      body: JSON.stringify({
        device_id: devSunucu,
        hour: saatBasi,
        model: "claude-sonnet-4-6",
        usd: 5,
      }),
    }),
    env,
    bosCtx
  );
  assert.equal(yanlisManuel.status, 400);

  const dogruManuel = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/manuel-kullanim`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: adminCerez },
      body: JSON.stringify({
        device_id: devSunucu,
        hour: saatBasi,
        model: "agy-claude-opus-5-5",
        usd: 4.5,
      }),
    }),
    env,
    bosCtx
  );
  assert.equal(dogruManuel.status, 200);

  // 4) Gemini manuel ana kota (pct) + Claude & GPT özel kota (cpct) ve /api/limit-analiz?havuz=3p
  const gemYuzdeRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/saglayici-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: adminCerez },
      body: JSON.stringify({ saglayici: "gemini", pct: 48.5, cpct: 83.2 }),
    }),
    env,
    bosCtx
  );
  assert.equal(gemYuzdeRes.status, 200);

  const gemHafta = await (
    await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=gemini`, { headers: { cookie: adminCerez } }), env, bosCtx)
  ).json();
  assert.equal(gemHafta.limit.pct, 48.5);
  assert.equal(gemHafta.limit.cpct, 83.2);

  const analizAna = await (
    await worker.fetch(new Request(`${TEST_ORIGIN}/api/limit-analiz?saglayici=gemini`, { headers: { cookie: adminCerez } }), env, bosCtx)
  ).json();
  assert.equal(analizAna.havuz, "ana");
  assert.equal(analizAna.etkin.pct, 48.5);

  const analiz3p = await (
    await worker.fetch(new Request(`${TEST_ORIGIN}/api/limit-analiz?saglayici=gemini&havuz=3p`, { headers: { cookie: adminCerez } }), env, bosCtx)
  ).json();
  assert.equal(analiz3p.havuz, "3p");
  assert.equal(analiz3p.etkin.pct, 83.2);

  // 5) Sıkı CSRF: Origin eksik, yabancı Origin veya cross-site Sec-Fetch-Site olan POST isteği 403 ile reddedilmeli
  const csrfEksik = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/ayarlar`, {
      method: "POST",
      headers: { "content-type": "application/json", cookie: adminCerez },
      body: JSON.stringify({ panoBaslik: "Korsan Başlık" }),
    }),
    env,
    bosCtx
  );
  assert.equal(csrfEksik.status, 403);

  const csrfYabanci = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/ayarlar`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: "https://saldirgan.ornek", cookie: adminCerez },
      body: JSON.stringify({ panoBaslik: "Korsan Başlık" }),
    }),
    env,
    bosCtx
  );
  assert.equal(csrfYabanci.status, 403);

  const csrfCrossSite = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/ayarlar`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, "sec-fetch-site": "cross-site", cookie: adminCerez },
      body: JSON.stringify({ panoBaslik: "Korsan Başlık" }),
    }),
    env,
    bosCtx
  );
  assert.equal(csrfCrossSite.status, 403);

  // 6) RBAC: standart Gemini kullanıcısı Claude ofisine giremez, diğer üyelerin e-postalarını ve dışa aktarımı göremez
  const kulEkleRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/kullanici`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: adminCerez },
      body: JSON.stringify({
        kullanici_adi: "tugba_uye",
        ad: "Tuğba Üye",
        rol: "uye",
        ofisler: { gemini: "uye" },
        uye_id: uyeTugbaId,
      }),
    }),
    env,
    bosCtx
  );
  assert.equal(kulEkleRes.status, 200);
  const kulEkleJson = await kulEkleRes.json();
  const davetToken = new URL(kulEkleJson.baglanti.link).searchParams.get("t");

  const sifreBelRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/sifre-belirle`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, "cf-connecting-ip": "198.51.100.55" },
      body: JSON.stringify({ t: davetToken, sifre: "GuvenliUye123!" }),
    }),
    env,
    bosCtx
  );
  assert.equal(sifreBelRes.status, 200);
  const uyeCerez = (sifreBelRes.headers.get("set-cookie") || "").split(";")[0];

  const kilitliClaude = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: uyeCerez } }),
    env,
    bosCtx
  );
  assert.equal(kilitliClaude.status, 403);

  const uyeGemRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/hafta?saglayici=gemini`, { headers: { cookie: uyeCerez } }),
    env,
    bosCtx
  );
  assert.equal(uyeGemRes.status, 200);
  const uyeGem = await uyeGemRes.json();
  assert.deepEqual(Object.keys(uyeGem.saglayiciOzeti), ["gemini"], "Yetkisiz ofislerin özetleri standart kullanıcıya sızmamalı");
  const baskaGorunum = uyeGem.devices.find((d) => d.id === devBaska);
  const kendiGorunum = uyeGem.devices.find((d) => d.id === devSunucu);
  assert.deepEqual(baskaGorunum.hesapEposta, {}, "Başka üyenin ham e-posta adresi standart kullanıcıya sızmamalı");
  assert.equal(kendiGorunum.hesapEposta.gemini, "tugba@firma.com", "Kullanıcı kendi bilgisayarının e-postasını görebilmeli");

  const uyeExport = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/disa-aktar?bicim=csv`, { headers: { cookie: uyeCerez } }),
    env,
    bosCtx
  );
  assert.equal(uyeExport.status, 403);

  // 7) CSV formül enjeksiyonu etkisizleştirme (yönetici dışa aktarımında '=CMD...' tek tırnakla kaçırılmalı)
  // Dışa aktarım usage_v üzerinden okuduğu için devBaska adına bir satır ekleyelim
  env.DB.sqlite
    .prepare("INSERT INTO usage_h (device_id, hour, model, sid, input, output, cw5m, cw1h, cr, messages, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)")
    .run(devBaska, saatBasi, "agy-gemini-4-carbon", "7777777777777777", 1000, 200, 0, 0, 0, 1, now);

  const adminCsvRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/disa-aktar?bicim=csv`, { headers: { cookie: adminCerez } }),
    env,
    bosCtx
  );
  assert.equal(adminCsvRes.status, 200);
  const csvMetin = await adminCsvRes.text();
  assert.match(csvMetin, /,'=CMD\|' \/C calc'!A0,/, "CSV formül enjeksiyonu baştaki tek tırnakla etkisizleştirilmeli");

  // 8) Dinamik SHA-256 CSP özetleri ve sert güvenlik başlıkları
  const panoHtmlRes = await worker.fetch(new Request(`${TEST_ORIGIN}/pano`, { headers: { cookie: adminCerez } }), env, bosCtx);
  assert.equal(panoHtmlRes.status, 200);
  const csp = panoHtmlRes.headers.get("content-security-policy") || "";
  assert.match(csp, /script-src 'sha256-[A-Za-z0-9+/=]+' 'sha256-[A-Za-z0-9+/=]+'/);
  assert.equal(/script-src[^;]*'unsafe-inline'/.test(csp), false, "script-src içinde 'unsafe-inline' bulunmamalı");
  assert.equal(panoHtmlRes.headers.get("x-content-type-options"), "nosniff");
  assert.equal(panoHtmlRes.headers.get("x-frame-options"), "DENY");
  assert.match(panoHtmlRes.headers.get("strict-transport-security") || "", /max-age=31536000/);
});

test("v43 anomali doğruluğu: tamamlanıp silinen oturumda sıfır sahte şüpheli (Hakan senaryosu), v41 geçiş süzmesi ve önbellek sıfırlamalı kırpma koruması", async () => {
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  const shaV41C = "41".repeat(32);
  const shaV43C = "43".repeat(32);
  MANIFEST.gecmis = {
    ...(eskiGecmis || {}),
    "41": { "darwin-arm64-c": shaV41C },
  };
  MANIFEST.ikili = {
    surum: 43,
    dosyalar: {
      "darwin-arm64-c": { ad: "token-panosu-darwin-arm64-c", sha256: shaV43C, boyut: 1024 },
    },
  };

  try {
    const env = yeniOrtam();
    const adminCerez = await kurVeGirisYap(env);
    const now = Math.floor(Date.now() / 1000);
    const saat = Math.floor(now / 3600) * 3600 - 2 * 3600;

    const uyeRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/uye`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: adminCerez },
        body: JSON.stringify({ ad: "Hakan" }),
      }),
      env,
      bosCtx
    );
    const uyeHakanId = (await uyeRes.json()).id;

    const devHakan = "1a1b1c1d1e1f20212223242526272829";
    const secHakan = "aa".repeat(32);
    env.DB.sqlite
      .prepare("INSERT INTO devices (id, label, secret, created_at, uye_id, client_ver, izinli_saglayici) VALUES (?,?,?,?,?,?,?)")
      .run(devHakan, "hakan", secHakan, now - 3600, uyeHakanId, 41, "c");

    const sidKalici = "1111111111111111";
    const sidTamamlanan = "0f1e2d3c4b5a6978";

    // 1) İlk gönderim (v41 -> henüz güncelleme öncesi): iki oturum birlikte sunucuya yazılır
    const r1 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devHakan,
        secret: secHakan,
        ts: now - 60,
        clientVer: 41,
        target: "darwin-arm64-c",
        exeSha: shaV41C,
        bodyObj: {
          v: 2,
          s: 41,
          o: "Darwin",
          hesap: { claude: "cccccccccccccccc" },
          eposta: { claude: "ekip-hesabi@ornek.com" },
          rows: [
            { h: saat, model: "claude-sonnet-4-6", sid: sidKalici, input: 700_000, output: 100_000, cw5m: 0, cw1h: 0, cr: 0, messages: 12 },
            { h: saat, model: "claude-sonnet-4-6", sid: sidTamamlanan, input: 3_534_715, output: 1_198_281, cw5m: 0, cw1h: 0, cr: 0, messages: 24 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(r1.status, 200);

    // 2) v41 istemci v43'e geçmeden önceki son turda tamamlanan oturumu yerelde siler:
    //    - Eski v41 istemci c içinde silinen_claude ("s") gönderse bile sunucu bunu dikkat ("d") seviyesine indirmeli ve yapışkan tutmamalı
    //    - Gönderimden düşen sidTamamlanan için sahte azalan_claude ÜRETİLMEMELİ ve usage_h satırı SİLİNMEMELİ!
    const r2 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devHakan,
        secret: secHakan,
        ts: now - 45,
        clientVer: 41,
        target: "darwin-arm64-c",
        exeSha: shaV41C,
        bodyObj: {
          v: 2,
          s: 41,
          o: "Darwin",
          hesap: { claude: "cccccccccccccccc" },
          eposta: { claude: "ekip-hesabi@ornek.com" },
          c: [{ k: "silinen_claude", s: "s", t: "Son 7 güne ait silinmiş Claude oturum dosyalarında 19545 bin token tespit edildi" }],
          rows: [
            { h: saat, model: "claude-sonnet-4-6", sid: sidKalici, input: 750_000, output: 100_000, cw5m: 0, cw1h: 0, cr: 0, messages: 13 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(r2.status, 200);
    const devR2 = env.DB.sqlite.prepare("SELECT flags, srv_flags FROM devices WHERE id = ?").get(devHakan);
    assert.deepEqual(JSON.parse(devR2.srv_flags), [], "Tamamlanıp silinen oturum için srv_flags içinde azalan_claude veya yapışkan silinen_claude olmamalı");
    assert.equal(JSON.parse(devR2.flags)[0].s, "d", "v41 istemciden gelen eski silinen_claude 'd' seviyesine indirilmeli");

    // 3) Cihaz v43'e güncellenir ve normal çalışmaya devam eder -> tamamen temiz (ne şüpheli ne dikkat), tüm tokenlar usage_h'de eksiksiz!
    const r3 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devHakan,
        secret: secHakan,
        ts: now - 30,
        clientVer: 43,
        target: "darwin-arm64-c",
        exeSha: shaV43C,
        bodyObj: {
          v: 2,
          s: 43,
          o: "Darwin",
          hesap: { claude: "cccccccccccccccc" },
          eposta: { claude: "ekip-hesabi@ornek.com" },
          rows: [
            { h: saat, model: "claude-sonnet-4-6", sid: sidKalici, input: 750_000, output: 100_000, cw5m: 0, cw1h: 0, cr: 0, messages: 13 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(r3.status, 200);
    const devR3 = env.DB.sqlite.prepare("SELECT flags, srv_flags FROM devices WHERE id = ?").get(devHakan);
    assert.deepEqual(JSON.parse(devR3.flags), []);
    assert.deepEqual(JSON.parse(devR3.srv_flags), []);

    const korunanTamamlanan = env.DB.sqlite
      .prepare("SELECT input, output FROM usage_h WHERE device_id = ? AND sid = ?")
      .get(devHakan, sidTamamlanan);
    assert.deepEqual({ ...korunanTamamlanan }, { input: 3_534_715, output: 1_198_281 }, "Silinen oturumun önceden gönderilmiş tokenları usage_h'de eksiksiz korunmalı");

    // 4) Alt ajan dosyası silindiği için aktif sid kısmen azalırsa (önbellek sıfırlanmadan, oy yok):
    //    - Monotonik usage_h koruması 850.000 tokenı düşürmemeli!
    //    - Sahte azalan_claude üretmemeli!
    const r4 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devHakan,
        secret: secHakan,
        ts: now - 20,
        clientVer: 43,
        target: "darwin-arm64-c",
        exeSha: shaV43C,
        bodyObj: {
          v: 2,
          s: 43,
          o: "Darwin",
          hesap: { claude: "cccccccccccccccc" },
          eposta: { claude: "ekip-hesabi@ornek.com" },
          rows: [
            { h: saat, model: "claude-sonnet-4-6", sid: sidKalici, input: 500_000, output: 60_000, cw5m: 0, cw1h: 0, cr: 0, messages: 9 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(r4.status, 200);
    const kaliciR4 = env.DB.sqlite.prepare("SELECT input, output FROM usage_h WHERE device_id = ? AND sid = ?").get(devHakan, sidKalici);
    assert.deepEqual({ ...kaliciR4 }, { input: 750_000, output: 100_000 }, "Monotonik usage_h koruması aktif oturumun toplamını aşağı çekmemeli");
    assert.deepEqual(JSON.parse(env.DB.sqlite.prepare("SELECT srv_flags FROM devices WHERE id = ?").get(devHakan).srv_flags), []);

    // 5) Gerçek saldırı: onbellek.bin silinip (oy: ["claude"]) aktif oturum dosyası kırpılırsa:
    //    - azalan_claude ("s") ANINDA tetiklenmeli!
    //    - Monotonik usage_h koruması yine de 850.000 tokenı 100.000'e düşürmemeli!
    const r5 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devHakan,
        secret: secHakan,
        ts: now - 10,
        clientVer: 43,
        target: "darwin-arm64-c",
        exeSha: shaV43C,
        bodyObj: {
          v: 2,
          s: 43,
          o: "Darwin",
          oy: ["claude"],
          hesap: { claude: "cccccccccccccccc" },
          eposta: { claude: "ekip-hesabi@ornek.com" },
          rows: [
            { h: saat, model: "claude-sonnet-4-6", sid: sidKalici, input: 80_000, output: 20_000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(r5.status, 200);
    const srvR5 = JSON.parse(env.DB.sqlite.prepare("SELECT srv_flags FROM devices WHERE id = ?").get(devHakan).srv_flags);
    assert.equal(srvR5.length, 1);
    assert.equal(srvR5[0].k, "azalan_claude");
    assert.equal(srvR5[0].s, "s");
    assert.match(srvR5[0].t, /750 bin token eksildi/);
    const kaliciR5 = env.DB.sqlite.prepare("SELECT input, output FROM usage_h WHERE device_id = ? AND sid = ?").get(devHakan, sidKalici);
    assert.deepEqual({ ...kaliciR5 }, { input: 750_000, output: 100_000 }, "Saldırgan onbellek.bin silip dosyayı kırpsa bile usage_h düşmemeli");
  } finally {
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
  }
});

test("v44 aktif hesap geçişi: Claude ortak hesabı değiştiğinde aktif org özetiyle gelen cihazların profil e-postası ve kotası otomatik güncellenir", async () => {
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  const shaV44C = "44".repeat(32);
  const shaV44CM = "45".repeat(32);
  MANIFEST.ikili = {
    surum: 44,
    dosyalar: {
      "windows-amd64-c": { ad: "token-panosu-windows-amd64-c.exe", sha256: shaV44C, boyut: 1024 },
      "darwin-arm64-cm": { ad: "token-panosu-darwin-arm64-cm", sha256: shaV44CM, boyut: 1024 },
    },
  };
  MANIFEST.gecmis = {};

  try {
    const env = yeniOrtam();
    const cerez = await kurVeGirisYap(env);
    const now = Math.floor(Date.now() / 1000);
    const saat = Math.floor(now / 3600) * 3600 - 3600;
    const eskiOzet = "e5e5e5e5e5e50001";
    const yeniOzet = "e5e5e5e5e5e50002";
    const eskiEp = "ekip-hesabi@ornek.com";
    const yeniEp = "x7k2m9q4ab@privaterelay.appleid.com";

    const devTugba = "11111111111111111111111111111111";
    const secTugba = "22".repeat(32);
    const devHakan = "33333333333333333333333333333333";
    const secHakan = "44".repeat(32);

    env.DB.sqlite
      .prepare(
        `INSERT INTO devices (id, label, secret, created_at, last_ts, last_seen, client_ver, os, izinli_saglayici, calisan_paket, hesaplar, hesap_eposta, srv_flags)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?,?,?)`
      )
      .run(
        devTugba, "tuğba", secTugba, now - 7200, now - 600, now - 600, 44, "Darwin", "cm", "cm",
        JSON.stringify({ claude: yeniOzet }), JSON.stringify({ claude: yeniEp }), "[]",
        devHakan, "hakan", secHakan, now - 7200, now - 600, now - 600, 43, "Windows", "c", "c",
        JSON.stringify({ claude: eskiOzet }), JSON.stringify({ claude: eskiEp }),
        JSON.stringify([{ k: "farkli_hesap_claude", s: "b", t: "Ayrı Claude hesabı" }])
      );

    // 1) Ortak hesap kilidi yeni hesaba (x7k2m9q4ab@privaterelay.appleid.com / e5e5e5e5e5e50002) ayarlanır
    const kilitRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/hesap-kilit-ayarla`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ saglayici: "claude", eposta: yeniEp, ozet: yeniOzet }),
      }),
      env,
      bosCtx
    );
    assert.equal(kilitRes.status, 200);

    // 2) Hakan'in Windows bilgisayarı v44'e geçer ve model-catalog / masaüstü üzerinden aktif yeni org özetini gönderir
    //    (.claude.json eski kaldığı için istemci eski e-postayı sızdırmaz; yalnızca yeni org özetini gönderir):
    const rHakan = await worker.fetch(
      await gonderIstegiOlustur({
        device: devHakan,
        secret: secHakan,
        ts: now - 30,
        clientVer: 44,
        target: "windows-amd64-c",
        exeSha: shaV44C,
        os: "Windows",
        bodyObj: {
          v: 2,
          s: 44,
          o: "Windows",
          hesap: { claude: yeniOzet },
          rows: [
            { h: saat, model: "claude-sonnet-4-6", sid: "a1b2c3d4e5f60718", input: 240_000, output: 35_000, cw5m: 0, cw1h: 0, cr: 0, messages: 6 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rHakan.status, 200);
    const jHakan = await rHakan.json();
    assert.equal(jHakan.yazilan, 1, "Aktif yeni org özeti eşleştiği anda Hakan'in harcaması kabul edilmeli");

    // 3) Hakan'in cihaz profilindeki e-posta otomatik olarak yeni ortak e-postaya güncellenmiş ve farkli_hesap_claude kalkmış olmalı!
    const hRes = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(hRes.status, 200);
    const hJson = await hRes.json();
    const hakanCihaz = hJson.devices.find((d) => d.id === devHakan);
    assert.ok(hakanCihaz);
    assert.equal(hakanCihaz.hesaplar.claude, yeniOzet);
    assert.equal(hakanCihaz.hesapEposta.claude, yeniEp, "Hakan'in profil e-postası otomatik olarak yeni hesaba geçmeli");
    assert.equal(hakanCihaz.flags.some((f) => f.k === "farkli_hesap_claude"), false, "farkli_hesap_claude bayrağı kalkmalı");

    // 4) Ters sıra senaryosu: Yönetici önce yalnızca yeni e-postayı elle kilitler (özet henüz boş),
    //    önce Hakan yalnızca özetiyle gönderir, ardından Tuğba hem özet hem e-postayla gönderdiğinde
    //    Hakan'in bekleyen farkli_hesap_claude bayrağı otomatik temizlenip yeni e-posta profiline işlenmeli!
    const yeniEp2 = "ikinci.yeni@ekip.com";
    const yeniOzet2 = "9988776655443322";
    await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/hesap-kilit-ayarla`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ saglayici: "claude", eposta: yeniEp2 }),
      }),
      env,
      bosCtx
    );
    await worker.fetch(
      await gonderIstegiOlustur({
        device: devHakan,
        secret: secHakan,
        ts: now - 20,
        clientVer: 44,
        target: "windows-amd64-c",
        exeSha: shaV44C,
        os: "Windows",
        bodyObj: { v: 2, s: 44, o: "Windows", hesap: { claude: yeniOzet2 }, rows: [] },
      }),
      env,
      bosCtx
    );
    await worker.fetch(
      await gonderIstegiOlustur({
        device: devTugba,
        secret: secTugba,
        ts: now - 10,
        clientVer: 44,
        target: "darwin-arm64-cm",
        exeSha: shaV44CM,
        os: "Darwin",
        bodyObj: { v: 2, s: 44, o: "Darwin", hesap: { claude: yeniOzet2 }, eposta: { claude: yeniEp2 }, rows: [] },
      }),
      env,
      bosCtx
    );
    const hakanDb = env.DB.sqlite.prepare("SELECT hesap_eposta, srv_flags FROM devices WHERE id = ?").get(devHakan);
    assert.equal(JSON.parse(hakanDb.hesap_eposta).claude, yeniEp2);
    assert.deepEqual(JSON.parse(hakanDb.srv_flags), []);

    // 5) v45 haftalık sıfırlama senkronu: ortak hesap değişince eski hesabın oto_hafta_sifirlama kaydı silinir,
    //    yeni hesabın hr.claude zamanı geldiğinde anında yeni hafta başlangıcına geçilir:
    env.DB.sqlite
      .prepare("INSERT OR REPLACE INTO oto_hafta_sifirlama (saglayici, reset_at, okundu_at, cihaz_id) VALUES ('claude', ?, ?, ?)")
      .run(saat + 2 * 86400, now - 1000, devTugba);
    await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/hesap-kilit-ayarla`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ saglayici: "claude", eposta: "ucuncu.hesap@ekip.com", ozet: "aabbccddeeff0011" }),
      }),
      env,
      bosCtx
    );
    const silinenOto = env.DB.sqlite.prepare("SELECT * FROM oto_hafta_sifirlama WHERE saglayici = 'claude'").get();
    assert.equal(silinenOto, undefined, "Ortak hesap değişince eski oto_hafta_sifirlama temizlenmeli");

    const yeniHaftaBas = Math.floor((now - 12 * 3600) / 3600) * 3600;
    const yeniHaftaReset = yeniHaftaBas + 7 * 86400;
    const rYeniReset = await worker.fetch(
      await gonderIstegiOlustur({
        device: devTugba,
        secret: secTugba,
        ts: now - 2,
        clientVer: 44,
        target: "darwin-arm64-cm",
        exeSha: shaV44CM,
        os: "Darwin",
        bodyObj: {
          v: 2,
          s: 44,
          o: "Darwin",
          hesap: { claude: "aabbccddeeff0011" },
          eposta: { claude: "ucuncu.hesap@ekip.com" },
          hr: { claude: yeniHaftaReset },
          l: { t: now - 5, r: { "seven_day.used_percentage": 18, "seven_day.resets_at": yeniHaftaReset } },
          rows: [],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rYeniReset.status, 200);
    const hYeniReset = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    const jYeniReset = await hYeniReset.json();
    assert.equal(jYeniReset.start, yeniHaftaBas, "Yeni hesabın haftalık başlangıcı otomatik olarak yeni resets_at'e hizalanmalı");
    assert.equal(jYeniReset.limit.pct, 18);
  } finally {
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
  }
});

test("kotaPaylastir ve dilimBirlestir: marjinal kota paylaştırma boştaki üyenin yüzdesini artırmaz, 5 dk sınırlarını ve web artışını ayırır", () => {
  const bas = 1794931200; // 17 Kas 19:00 TRT
  const saat = 3600;
  const h1 = bas + 2 * saat; // 21:00
  const t0 = bas + 2 * saat + 840; // 21:14 (%0)
  const t4 = bas + 13 * saat + 1860; // 10:31 (%4)
  const hOpus = bas + 16 * saat; // 13:00
  const t33 = bas + 26 * saat + 1500; // 21:25 (%33)
  const hFable = bas + 30 * saat; // 01:00
  const t38 = bas + 42 * saat + 2400; // 13:40 (%38)
  const hSinir = bas + 48 * saat; // 19:00
  const t40 = hSinir + 559; // 19:09:19 (%40)

  const saatlik = [
    { device_id: "tugba", hour: h1 + 3 * saat, model: "claude-opus-5-5", usd: 50 },
    { device_id: "hakan", hour: h1 + 3 * saat, model: "claude-fable-5-2", usd: 50 },
    { device_id: "tugba", hour: hOpus, model: "claude-opus-5-5", usd: 660 },
    { device_id: "hakan", hour: hOpus, model: "claude-fable-5-2", usd: 55 },
    { device_id: "hakan", hour: hFable, model: "claude-fable-5-2", usd: 70 },
    // 19:00 sınır saatinde: Hakan 19:00-19:05 arası çalışır, Tuğba 19:15-19:20 arası (t40=19:09:19 SONRASI) çalışır!
    { device_id: "hakan", hour: hSinir, model: "claude-fable-5-2", usd: 12 },
    { device_id: "tugba", hour: hSinir, model: "claude-sonnet-5-5", usd: 40 },
  ];
  const besDk = [
    { device_id: "hakan", bucket: hSinir, model: "claude-fable-5-2", usd: 12 },
    { device_id: "tugba", bucket: hSinir + 900, model: "claude-sonnet-5-5", usd: 40 },
  ];
  const dilimler = dilimBirlestir(saatlik, besDk);
  const seri = [
    { t: t0, pct: 0 },
    { t: t4, pct: 4 },
    { t: t33, pct: 33 },
    { t: t38, pct: 38 },
    { t: t40, pct: 40 },
  ];

  const r38 = kotaPaylastir({ seri: seri.slice(0, 4), pct: 38, setAt: t38, bas, son: t38, dilimler });
  const r40 = kotaPaylastir({ seri, pct: 40, setAt: t40, bas, son: hSinir + 1500, dilimler });

  assert.ok(r38 && r40);
  // 19:15 bucket'ı t40'tan sonra olduğu için 38->40 artışında Tuğba'a 0.00% yazılmalı!
  assert.equal(Math.round((r40.byDevice.tugba - r38.byDevice.tugba) * 1e6), 0, "Boştaki/sonradan yazan Tuğba'ın yüzdesi 38->40 adımında artmamalı");
  assert.ok(r40.byDevice.tugba < 33.33, `Tuğba %33.33 altında kalmalı, gelen=${r40.byDevice.tugba}`);
  assert.ok(Math.abs((r40.byDevice.hakan - r38.byDevice.hakan) - 2) < 1e-6, "38->40 (%2) artışı yalnızca Hakan'e gitmeli");
  assert.equal(Math.round((r40.byDevice.tugba + r40.byDevice.hakan) * 1e6), 40_000_000);
  assert.equal(r40.kayitsizPct, 0);

  // 19:15-19:20 arası Tuğba çalıştıktan sonra 19:45'te %41 okunursa (+1%) o adım Tuğba'a yazılır;
  // ardından harcamasız +12 sa boşlukta %41 -> %44 (web/harici etiketi üretilmez) olursa o +%3 birikimli harcamaya göre dağıtılır
  const t41 = hSinir + 2700; // 19:45 (19:20 bitiminden 25 dk sonra -> 300 sn tamponu dışında)
  const t44 = hSinir + 12 * saat;
  const r44 = kotaPaylastir({
    seri: [...seri, { t: t41, pct: 41 }, { t: t44, pct: 44 }],
    pct: 44,
    setAt: t44,
    bas,
    son: t44,
    dilimler,
  });
  assert.equal(r44.kayitsizPct, 0, "Web / harici (kayitsizPct) üretilmemeli");
  assert.equal(Math.round(((r44.byDevice.tugba || 0) + (r44.byDevice.hakan || 0)) * 1e6), 44_000_000);
  assert.ok((r44.byDevice.tugba - r40.byDevice.tugba) >= 1, "19:45 (+1%) Tuğba payına + birikimli yedek payına eklenmeli");
  assert.ok((r44.byDevice.hakan - r40.byDevice.hakan) > 0, "Boşluktaki +%3 birikimli harcama oranında Hakan'e de dağıtılmalı");

  // Kısa gecikme (300 sn lookback) testi: kısa aralıkta 5 dk tamponu içindeki kullanım doğru kişiye atanır
  const tBak = hSinir + 3600;
  const dilimLookback = dilimBirlestir([], [{ device_id: "hakan", bucket: tBak - 300, model: "claude-opus-5-5", usd: 15 }]);
  const rBak = kotaPaylastir({
    seri: [{ t: tBak - 120, pct: 10 }, { t: tBak, pct: 12 }],
    pct: 12,
    setAt: tBak,
    bas: tBak - 3600,
    son: tBak,
    dilimler: dilimLookback,
  });
  assert.equal(Math.round(rBak.byDevice.hakan), 12);
  assert.equal(rBak.kayitsizPct, 0);

  // Canlı 3 kök hata için regresyon:
  // a) Bayat düşük CLI (%6 < %8) prevT çapasını ileri kaydırıp geceki Hakan harcamasını silemez
  const g0 = bas;
  const wrTest = bas + 7 * 86400;
  const eMonoton = etkinHafta(
    [
      { device_id: "tugba", t: g0 + 3600, w_pct: 8, w_reset: wrTest, ham: JSON.stringify({ kaynak_app: 1 }) },
      { device_id: "ferit", t: g0 + 5 * 3600, w_pct: 6, w_reset: wrTest, ham: JSON.stringify({ kaynak_app: 0 }) },
      { device_id: "tugba", t: g0 + 8 * 3600, w_pct: 13, w_reset: wrTest, ham: JSON.stringify({ kaynak_app: 1 }) },
    ],
    0,
    true
  );
  assert.equal(eMonoton?.seri.some((x) => x.pct === 6), false, "Bayat düşük CLI okuması (%6 < %8) seriden ayıklanmalı");
  const rMonoton = kotaPaylastir({
    seri: eMonoton.seri,
    pct: eMonoton.pct,
    setAt: eMonoton.set_at,
    bas: g0,
    son: g0 + 9 * 3600,
    dilimler: dilimBirlestir(
      [
        { device_id: "ferit", hour: g0, model: "claude-opus-5-5", usd: 80, max_upd: g0 + 3000 },
        { device_id: "hakan", hour: g0 + 3 * 3600, model: "claude-opus-5-5", usd: 50, max_upd: g0 + 3 * 3600 + 2400 },
      ],
      []
    ),
  });
  assert.equal(rMonoton.kayitsizPct, 0);
  assert.ok(Math.abs((rMonoton.byDevice.hakan || 0) - 5) < 1e-6, "Hakan'in gece harcaması korunup +5% Hakan'e yazılmalı");

  // b) dilimBirlestir usage_h - usage_5m küçük artığını (>=85% kapsanan saatte) boş dakikalara yaymaz
  const hKucuk = g0 + 10 * 3600;
  const dilimKucukArtik = dilimBirlestir(
    [{ device_id: "tugba", hour: hKucuk, model: "claude-fable-5-2", usd: 15.72, max_upd: hKucuk + 3500 }],
    [{ device_id: "tugba", bucket: hKucuk + 2400, model: "claude-fable-5-2", usd: 15.70 }]
  );
  assert.equal(dilimKucukArtik.length, 1, "Küçük artığın tamamı 5 dk dilimine ölçeklenmeli, saatlik sızıntı dilimi eklenmemeli");
  assert.ok(Math.abs(dilimKucukArtik[0].usd - 15.72 * CLAUDE_FABLE_KOTA_CARPANI) < 1e-6);

  // c) 23 saatlik boşlukta (+2%, $0.95 önemsiz/dış harcama): tüm +%2 Tuğba'a yığılmaz, birikimli harcamaya dengeli dağılır
  const hHakanCalisti = g0;
  const hTugbaAz = g0 + 20 * 3600;
  const t19 = g0 + 20 * 3600 + 1200; // 18:20
  const t21 = t19 + 23 * 3600; // +23 saat sonra
  const rBosluk = kotaPaylastir({
    seri: [{ t: hHakanCalisti + 3600, pct: 19 }, { t: t19, pct: 19 }, { t: t21, pct: 21 }],
    pct: 21,
    setAt: t21,
    bas: g0,
    son: t21,
    dilimler: dilimBirlestir(
      [
        { device_id: "hakan", hour: hHakanCalisti, model: "claude-opus-5-5", usd: 100, max_upd: hHakanCalisti + 3000 },
        { device_id: "tugba", hour: hTugbaAz, model: "claude-sonnet-5-5", usd: 0.95, max_upd: hTugbaAz + 600 },
      ],
      [{ device_id: "tugba", bucket: hTugbaAz, model: "claude-sonnet-5-5", usd: 0.95 }]
    ),
  });
  assert.equal(rBosluk.kayitsizPct, 0);
  assert.equal(Math.round(((rBosluk.byDevice.hakan || 0) + (rBosluk.byDevice.tugba || 0)) * 1e6), 21_000_000);
  assert.ok((rBosluk.byDevice.tugba || 0) < 0.5, `23 saatlik boşlukta Tuğba %0.5 altında kalmalı, gelen=${rBosluk.byDevice.tugba}`);
});

test("saglayiciKullanimTaban, oto_hafta_sifirlama uyumu, marjinal asimTablosu ve v45 cihaz hesap_gecis yalıtımı", async () => {
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  const shaV45C = "55".repeat(32);
  const shaV45CM = "56".repeat(32);
  MANIFEST.ikili = {
    surum: 45,
    dosyalar: {
      "windows-amd64-c": { ad: "token-panosu-windows-amd64-c.exe", sha256: shaV45C, boyut: 1024 },
      "darwin-arm64-cm": { ad: "token-panosu-darwin-arm64-cm", sha256: shaV45CM, boyut: 1024 },
    },
  };
  MANIFEST.gecmis = {};

  try {
    const env = yeniOrtam();
    const cerez = await kurVeGirisYap(env);
    const now = Math.floor(Date.now() / 1000);
    const hCur = Math.floor(now / 3600) * 3600;
    // Haftalık sıfırlama = hCur + 5 gün + 18 saat -> hafta başlangıcı (hBas) = hCur - 30 saat (< hCut)
    const yeniReset = hCur + 5 * 86400 + 18 * 3600;
    const hBas = yeniReset - 7 * 86400; // 30 saat önce (eski hesap penceresi başı)
    const hCut = hBas + 12 * 3600; // 18 saat önce (tam saat başı hesap geçişi kesimi)
    const ortakOzet = "1122334455667788";
    const ortakEp = "yeni@ortak.com";

    await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/uye`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ ad: "tuğba" }),
      }),
      env,
      bosCtx
    );
    await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/uye`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ ad: "hakan" }),
      }),
      env,
      bosCtx
    );
    await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/uye`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ ad: "ferit" }),
      }),
      env,
      bosCtx
    );
    const uyeRows = env.DB.sqlite.prepare("SELECT id, ad FROM uyeler").all();
    const uId = Object.fromEntries(uyeRows.map((u) => [u.ad, u.id]));

    const devTugba = "aa".repeat(16), secTugba = "11".repeat(32);
    const devHakan = "bb".repeat(16), secHakan = "22".repeat(32);
    const devFerit = "cc".repeat(16), secFerit = "33".repeat(32);

    env.DB.sqlite
      .prepare(
        `INSERT INTO devices (id, label, secret, created_at, last_ts, last_seen, client_ver, os, uye_id, izinli_saglayici, calisan_paket, hesaplar, hesap_eposta, srv_flags)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
      )
      .run(
        devTugba, "tuğba", secTugba, now - 86400 * 3, now - 3600, now - 3600, 45, "Darwin", uId["tuğba"], "cm", "cm",
        JSON.stringify({ claude: ortakOzet }), JSON.stringify({ claude: ortakEp }), "[]",
        devHakan, "hakan", secHakan, now - 86400 * 3, now - 3600, now - 3600, 45, "Windows", uId["hakan"], "c", "c",
        JSON.stringify({ claude: ortakOzet }), JSON.stringify({ claude: ortakEp }), "[]",
        devFerit, "ferit", secFerit, now - 86400 * 3, now - 3600, now - 3600, 45, "Windows", uId["ferit"], "c", "c",
        JSON.stringify({ claude: "99".repeat(8) }), JSON.stringify({ claude: "kisisel@ornek.net" }),
        JSON.stringify([{ k: "farkli_hesap_claude", s: "b", t: "Ayrı Claude hesabı" }])
      );

    await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/hesap-kilit-ayarla`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ saglayici: "claude", eposta: ortakEp, ozet: ortakOzet }),
      }),
      env,
      bosCtx
    );

    // Eski hesaba ait pre-cutover harcama ([hBas, hCut)) ile yeni hesap harcaması ([hCut, now]) ekle
    const sidEski = "ee".repeat(8), sidD1 = "dd".repeat(8), sidA1 = "ff".repeat(8);
    env.DB.sqlite
      .prepare(
        `INSERT INTO usage_h (device_id, hour, model, sid, input, output, cw5m, cw1h, cr, messages, updated_at)
         VALUES (?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?)`
      )
      .run(
        // Tuğba'ın eski hesap dönemindeki ($1000 eşdeğeri: 40M out) saatlik kaydı
        devTugba, hBas + 3600, "claude-opus-5-5", sidEski, 0, 50_000_000, 0, 0, 0, 10, now - 80000,
        // Tuğba'ın yeni hesap başından sonra (%0 -> %33) $200 harcaması (10M out * $20/M = $200)
        devTugba, hCut + 2 * 3600, "claude-opus-5-5", sidD1, 0, 10_000_000, 0, 0, 0, 5, now - 20000,
        // Hakan'in (%33 -> %40 arası) son 1 saatlik $20 harcaması (500K fable out * $40/M = $20)
        devHakan, hCur, "claude-fable-5-2", sidA1, 0, 500_000, 0, 0, 0, 4, now - 300
      );
    // Tuğba'ın eski hesap limit okuması (t < hCut) -> kesim sonrası yok sayılmalı!
    env.DB.sqlite
      .prepare("INSERT INTO limit_gecmis (device_id, t, w_pct, w_reset) VALUES (?,?,?,?)")
      .run(devTugba, hBas + 4000, 91, yeniReset);

    // Yönetici hesap değişim kesimini hCut'a ayarlar
    const ktRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/kullanim-taban`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ saglayici: "claude", t: hCut }),
      }),
      env,
      bosCtx
    );
    assert.equal(ktRes.status, 200);
    assert.equal((await ktRes.json()).kullanim_taban_t, hCut);

    // Tuğba ilk okumasını (t = hCut + 4*3600 -> %33) ve real resets_at'ini gönderir
    const rD33 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devTugba,
        secret: secTugba,
        ts: now - 40,
        clientVer: 45,
        target: "darwin-arm64-cm",
        exeSha: shaV45CM,
        bodyObj: {
          v: 2, s: 45, o: "Darwin",
          hesap: { claude: ortakOzet }, eposta: { claude: ortakEp },
          hr: { claude: yeniReset },
          l: { t: hCut + 4 * 3600, r: { "seven_day.used_percentage": 33, "seven_day.resets_at": yeniReset } },
          rows: [],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rD33.status, 200);

    // Hakan şimdi %40 gönderir; eski kümülatif formül olsaydı Tuğba %200/$220 * %40 = %36.36 > %33.33 aşım sanılacaktı!
    // Marjinal dağılımla Tuğba %33'te sabit kalırken Hakan %7 alır -> ikisine de aşım yok!
    const rA40 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devHakan,
        secret: secHakan,
        ts: now - 30,
        clientVer: 45,
        target: "windows-amd64-c",
        exeSha: shaV45C,
        bodyObj: {
          v: 2, s: 45, o: "Windows",
          hesap: { claude: ortakOzet }, eposta: { claude: ortakEp },
          l: { t: now - 35, r: { "seven_day.used_percentage": 40, "seven_day.resets_at": yeniReset } },
          rows: [],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rA40.status, 200);

    // Tuğba bir kez daha gönderim yaptığında sunucu Tuğba'a ASLA aşım bildirimi (asim) döndürmemeli
    const rDTekrar = await worker.fetch(
      await gonderIstegiOlustur({
        device: devTugba,
        secret: secTugba,
        ts: now - 20,
        clientVer: 45,
        target: "darwin-arm64-cm",
        exeSha: shaV45CM,
        bodyObj: { v: 2, s: 45, o: "Darwin", hesap: { claude: ortakOzet }, eposta: { claude: ortakEp }, rows: [] },
      }),
      env,
      bosCtx
    );
    const jDTekrar = await rDTekrar.json();
    assert.equal(jDTekrar.asim, null, "Marjinal dağılımda Hakan %33->%40 yaparken Tuğba aşım almamalı");

    // /api/hafta & /api/limit-analiz pre-cutover $1000 satırını hariç tutmalı, gerçek reset Salı fazını korumalı
    const [wkRes, anRes] = await Promise.all([
      worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx),
      worker.fetch(new Request(`${TEST_ORIGIN}/api/limit-analiz?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx),
    ]);
    assert.equal(wkRes.status, 200);
    assert.equal(anRes.status, 200);
    const wkJson = await wkRes.json();
    const anJson = await anRes.json();
    assert.equal(wkJson.start, hBas);
    assert.equal(wkJson.kullanim_taban_t, hCut);
    assert.equal(wkJson.limit.pct, 40);
    assert.equal(wkJson.haftaSifirlama.claude.sonrakiReset, yeniReset);
    assert.ok(Math.abs(wkJson.saglayiciOzeti.claude.usd - 220) < 0.01, `Eski $1000 harcaması elenmeli, toplam=$220 olmalı, gelen=${wkJson.saglayiciOzeti.claude.usd}`);
    assert.ok(Math.abs(anJson.saatlik.reduce((a, r) => a + r.usd, 0) - 220) < 0.01);

    // Ferit (client_ver=45) ayrı kişisel hesaptan ortak hesaba geçip eski saatlerdeki kişisel kullanımını (hCut)
    // ve yeni saatteki (hCur) ortak kullanımını yolladığında yalnızca hCur yazılır, hCut backfill engellenir!
    const rFerit = await worker.fetch(
      await gonderIstegiOlustur({
        device: devFerit,
        secret: secFerit,
        ts: now - 10,
        clientVer: 45,
        target: "windows-amd64-c",
        exeSha: shaV45C,
        bodyObj: {
          v: 2, s: 45, o: "Windows",
          hesap: { claude: ortakOzet }, eposta: { claude: ortakEp },
          rows: [
            { h: hCur - 3 * 3600, model: "claude-opus-5-5", sid: "aa".repeat(8), input: 1000, output: 100_000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 },
            { h: hCur, model: "claude-opus-5-5", sid: "bb".repeat(8), input: 1000, output: 50_000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 },
          ],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rFerit.status, 200);
    assert.equal((await rFerit.json()).yazilan, 1, "Ferit'in kişisel hesaptan ortak hesaba geçiş öncesi satırı engellenmeli, sadece geçiş sonrası saat yazılmalı");
    const feritRows = env.DB.sqlite.prepare("SELECT hour FROM usage_h WHERE device_id = ?").all(devFerit);
    assert.deepEqual(feritRows.map((r) => r.hour), [hCur]);
  } finally {
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
  }
});

test("v46 Claude App önceliği, CLI yedeği, son güncel yüzde ve app.html sözdizimi", async () => {
  const { satirKaynak, yeniSatirMi, etkinHafta, etkin5, DEDUPE_SN, APP_ONCELIK_SN } = await import("./limit.mjs");
  assert.equal(DEDUPE_SN, 240);
  assert.equal(APP_ONCELIK_SN, 1200);

  // Legacy Claude App tespiti yalnızca claudeLegacy=true iken aktif olmalı
  const legacyHam = JSON.stringify({ "seven_day.used_percentage": 41 });
  assert.equal(satirKaynak({ ham: legacyHam }, true), "app");
  assert.equal(satirKaynak({ ham: legacyHam }, false), null);
  assert.equal(satirKaynak({ ham: JSON.stringify({ "seven_day.used_percentage": 41, kaynak_app: 0 }) }, true), "cli");

  // App < 2s içinde ise CLI yerine App, pencere içinde ise en son güncellenen yüzde esas alınır (MAX değil)
  const wr = 1800000000;
  const haftalik = etkinHafta(
    [
      { device_id: "c1", t: 1000, w_pct: 55, w_reset: wr, ham: JSON.stringify({ "seven_day.used_percentage": 55, kaynak_app: 1 }) },
      { device_id: "c1", t: 1600, w_pct: 48, w_reset: wr, ham: JSON.stringify({ "seven_day.used_percentage": 48, kaynak_app: 1 }) },
      { device_id: "c1", t: 1700, w_pct: 79, w_reset: wr, ham: JSON.stringify({ "seven_day.used_percentage": 79, kaynak_app: 0 }) },
    ],
    0,
    true
  );
  assert.equal(haftalik?.pct, 48);
  assert.equal(haftalik?.set_at, 1600);
  assert.equal(haftalik?.kaynak, "app");

  // App > 2s eskiyse taze CLI'a geçer
  const yedekCli = etkinHafta(
    [
      { device_id: "c1", t: 1000, w_pct: 48, w_reset: wr, ham: JSON.stringify({ "seven_day.used_percentage": 48, kaynak_app: 1 }) },
      { device_id: "c1", t: 9000, w_pct: 62, w_reset: wr, ham: JSON.stringify({ "seven_day.used_percentage": 62, kaynak_app: 0 }) },
    ],
    0,
    true
  );
  assert.equal(yedekCli?.pct, 62);
  assert.equal(yedekCli?.set_at, 9000);
  assert.equal(yedekCli?.kaynak, "cli");

  // 5 saatlik pencere: resets_at olmasa bile taze App öncelikli + yakındaki CLI resets_at ile zenginleşir
  const simdi = 1795100000;
  const e5App = etkin5(
    [
      { device_id: "c1", t: simdi - 60, h_pct: 22, h_reset: null, ham: JSON.stringify({ kaynak_app: 1 }) },
      { device_id: "c1", t: simdi - 30, h_pct: 65, h_reset: simdi + 5000, ham: JSON.stringify({ kaynak_app: 0 }) },
    ],
    simdi,
    true
  );
  assert.deepEqual(e5App, { pct: 22, reset: simdi + 5000 });

  // yeniSatirMi: App eski/aynı t ile gelip 2s içindeki CLI'ı ezebilir; 240s altında aynı değer deduplanır
  const sonCli = { t: 1050, w_pct: 65, w_reset: wr, h_pct: 10, h_reset: null, kaynak_app: 0 };
  assert.equal(yeniSatirMi(sonCli, { t: 1000, w_pct: 38, w_reset: wr, h_pct: 10, h_reset: null, kaynak_app: 1 }, true), true);
  assert.equal(yeniSatirMi(sonCli, { t: 1200, w_pct: 65, w_reset: wr, h_pct: 10, h_reset: null, kaynak_app: 0 }, true), false);
  assert.equal(yeniSatirMi(sonCli, { t: 1290, w_pct: 65, w_reset: wr, h_pct: 10, h_reset: null, kaynak_app: 0 }, true), true);

  // HTTP /gonder + /api/hafta + /api/limit-analiz uçtan uca App > CLI ve aynı saniyede ON CONFLICT güncelleme doğrulaması
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  const shaV46CM = "61".repeat(32);
  MANIFEST.ikili = {
    surum: 46,
    dosyalar: {
      "darwin-arm64-cm": { ad: "token-panosu-darwin-arm64-cm", sha256: shaV46CM, boyut: 1024 },
    },
  };
  MANIFEST.gecmis = {};

  try {
    const env = yeniOrtam();
    const cerez = await kurVeGirisYap(env);
    const now = Math.floor(Date.now() / 1000);
    const devId = "dd".repeat(16);
    const secId = "44".repeat(32);
    const resetW = Math.floor(now / 3600) * 3600 + 5 * 86400;
    const reset5 = now + 7200;

    env.DB.sqlite
      .prepare(
        `INSERT INTO devices (id, label, secret, created_at, last_ts, last_seen, client_ver, os, izinli_saglayici, calisan_paket, hesaplar, hesap_eposta, srv_flags)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`
      )
      .run(devId, "tuğba", secId, now - 86400, now - 3600, now - 3600, 46, "Darwin", "cm", "cm", JSON.stringify({ claude: "aabbccddeeff0011" }), JSON.stringify({ claude: "tugba@ortak.com" }), "[]");

    // Önce CLI (t = now - 60, %52) gider
    const rCli = await worker.fetch(
      await gonderIstegiOlustur({
        device: devId,
        secret: secId,
        ts: now - 60,
        clientVer: 46,
        target: "darwin-arm64-cm",
        exeSha: shaV46CM,
        bodyObj: {
          v: 2,
          s: 46,
          o: "Darwin",
          l: {
            t: now - 60,
            r: {
              kaynak_app: 0,
              "seven_day.used_percentage": 52,
              "seven_day.resets_at": resetW,
              "five_hour.used_percentage": 41,
              "five_hour.resets_at": reset5,
            },
          },
          rows: [],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rCli.status, 200);

    // Aynı saniyeye App (t = now - 60, %38) gelince ON CONFLICT ile kaydı yükseltmeli
    const rAppAyniSaniye = await worker.fetch(
      await gonderIstegiOlustur({
        device: devId,
        secret: secId,
        ts: now - 55,
        clientVer: 46,
        target: "darwin-arm64-cm",
        exeSha: shaV46CM,
        bodyObj: {
          v: 2,
          s: 46,
          o: "Darwin",
          l: {
            t: now - 60,
            r: {
              kaynak_app: 1,
              "seven_day.used_percentage": 38,
              "seven_day.resets_at": resetW,
              "five_hour.used_percentage": 14,
            },
          },
          rows: [],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rAppAyniSaniye.status, 200);

    // Üstüne CLI yeniden daha taze bir saniyeyle (now - 30, %67) gelsin -> App hâlâ < 2s olduğundan baskın kalmalı
    const rCliSonra = await worker.fetch(
      await gonderIstegiOlustur({
        device: devId,
        secret: secId,
        ts: now - 30,
        clientVer: 46,
        target: "darwin-arm64-cm",
        exeSha: shaV46CM,
        bodyObj: {
          v: 2,
          s: 46,
          o: "Darwin",
          l: {
            t: now - 30,
            r: {
              kaynak_app: 0,
              "seven_day.used_percentage": 67,
              "seven_day.resets_at": resetW,
              "five_hour.used_percentage": 55,
              "five_hour.resets_at": reset5,
            },
          },
          rows: [],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rCliSonra.status, 200);

    const [wkRes, anRes] = await Promise.all([
      worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx),
      worker.fetch(new Request(`${TEST_ORIGIN}/api/limit-analiz?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx),
    ]);
    assert.equal(wkRes.status, 200);
    assert.equal(anRes.status, 200);
    const wk = await wkRes.json();
    const an = await anRes.json();
    assert.equal(wk.limit.pct, 38);
    assert.equal(wk.limit.kaynak, "app");
    assert.equal(wk.limit.h, 14);
    assert.equal(wk.limit.hr, reset5);
    const cliHam = an.ham.find((x) => x.kaynak === "cli");
    const appHam = an.ham.find((x) => x.kaynak === "app");
    assert.equal(appHam?.eski, false);
    assert.equal(cliHam?.eski, true);

    // app.html satır içi script sözdizimi kontrolü
    const htmlSrc = fs.readFileSync(new URL("./app.html", import.meta.url), "utf8");
    const scriptMatches = [...htmlSrc.matchAll(/<script(?:\s[^>]*)?>([\s\S]*?)<\/script>/g)];
    assert.ok(scriptMatches.length > 0);
    for (const m of scriptMatches) {
      new Function(m[1]);
    }
  } finally {
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
  }
});

test("etkinHafta plato çapası, max_upd saat kırpması ve sadeBirlestir max_upd koruması: boştaki Tuğba'a sonraki zıplamadan %0 pay", async () => {
  const { etkinHafta, dilimBirlestir, kotaPaylastir } = await import("./limit.mjs");
  const wr = 1795492800;
  const bas = 1795204800; // 23:00
  const t48 = 1795208797; // 00:06:37
  const t49a = 1795210897; // 00:41:37 (49% ilk okuma)
  const t49b = 1795211797;
  const t49c = 1795213597;
  const t49d = 1795215397; // 01:56:37 (49% son doğrulama)
  const h01 = 1795212000; // 01:00:00 saati
  const h01MaxUpd = 1795214911; // 01:48:31
  const hHakan = 1795298400; // ertesi gün
  const t68 = 1795342547; // +19% zıplama

  const rows = [
    { device_id: "tugba", t: t48, w_pct: 48, w_reset: wr, ham: JSON.stringify({ kaynak_app: 1 }) },
    { device_id: "tugba", t: t49a, w_pct: 49, w_reset: wr, ham: JSON.stringify({ kaynak_app: 1 }) },
    { device_id: "tugba", t: t49b, w_pct: 49, w_reset: wr, ham: JSON.stringify({ kaynak_app: 1 }) },
    { device_id: "tugba", t: t49c, w_pct: 49, w_reset: wr, ham: JSON.stringify({ kaynak_app: 1 }) },
    { device_id: "tugba", t: t49d, w_pct: 49, w_reset: wr, ham: JSON.stringify({ kaynak_app: 1 }) },
    { device_id: "tugba", t: t68, w_pct: 68, w_reset: wr, ham: JSON.stringify({ kaynak_app: 1 }) },
  ];

  // 1) etkinHafta aynı yüzdedeki ara noktaları elerken plato başlangıcı (t49a) ve bitişini (t49d) korumalı
  const etkin49 = etkinHafta(rows.slice(0, 5), bas, true);
  assert.deepEqual(etkin49?.seri, [
    { t: t48, pct: 48 },
    { t: t49a, pct: 49 },
    { t: t49d, pct: 49 },
  ]);

  const etkin68 = etkinHafta(rows, bas, true);
  assert.deepEqual(etkin68?.seri, [
    { t: t48, pct: 48 },
    { t: t49a, pct: 49 },
    { t: t49d, pct: 49 },
    { t: t68, pct: 68 },
  ]);

  // 2) 5m kovası silinmiş olsa bile max_upd (01:48:31) saat dilimini kırpar ve t49d (01:56:37) sonrası zıplamada Tuğba %0 alır
  const saatlik = [
    { device_id: "tugba", hour: 1795208400, model: "claude-opus-5-5", usd: 15, max_upd: 1795210500 },
    { device_id: "tugba", hour: h01, model: "claude-opus-5-5", usd: 20, max_upd: h01MaxUpd },
    { device_id: "hakan", hour: hHakan, model: "claude-fable-5-2", usd: 110, max_upd: hHakan + 1800 },
  ];
  const dilimler = dilimBirlestir(saatlik, []);
  const r49 = kotaPaylastir({ seri: etkin49.seri, pct: 49, setAt: t49d, bas, son: t49d, dilimler });
  const r68 = kotaPaylastir({ seri: etkin68.seri, pct: 68, setAt: t68, bas, son: t68, dilimler });
  assert.ok(Math.abs((r68.byDevice.tugba || 0) - (r49.byDevice.tugba || 0)) < 1e-9, "Boştaki Tuğba'ın yüzdesi 49->68 zıplamasında artmamalı");
  assert.ok(Math.abs(((r68.byDevice.hakan || 0) - (r49.byDevice.hakan || 0)) - 19) < 1e-9, "Tüm +19% artış aktif çalışan Hakan'e yazılmalı");
  assert.equal(r68.kayitsizPct, 0);

  // 3) Worker /api/hafta: sadeBirlestir max_upd'yi toplamak yerine MAX almalı; kota5 8 günü kapsarken recent5 son 12s'de kalmalı
  const env = yeniOrtam();
  const cerez = await kurVeGirisYap(env);
  const now = Math.floor(Date.now() / 1000);
  const curHour = Math.floor(now / 3600) * 3600;
  const oldHour = curHour - 2 * 86400;
  const oldBucket = Math.floor((now - 2 * 86400) / 300) * 300;
  const freshBucket = Math.floor((now - 300) / 300) * 300;
  const devId = "ee".repeat(16);
  const secId = "55".repeat(32);

  env.DB.sqlite
    .prepare(
      `INSERT INTO devices (id, label, secret, created_at, last_ts, last_seen, client_ver, os, izinli_saglayici, calisan_paket, hesaplar, hesap_eposta, srv_flags)
       VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`
    )
    .run(devId, "tuğba", secId, now - 86400 * 7, now - 60, now - 60, 46, "Darwin", "cm", "cm", "{}", "{}", "[]");

  const upd1 = oldHour + 900;
  const upd2 = oldHour + 2911;
  env.DB.sqlite
    .prepare("INSERT OR REPLACE INTO oto_hafta_sifirlama (saglayici, reset_at, okundu_at, cihaz_id) VALUES ('claude', ?, ?, ?)")
    .run(curHour + 4 * 86400, now, devId);

  env.DB.sqlite
    .prepare(
      `INSERT INTO usage_h (device_id, hour, model, sid, input, output, cw5m, cw1h, cr, messages, updated_at)
       VALUES (?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?)`
    )
    .run(
      devId, oldHour, "claude-haiku-5-5", "s1", 1000, 1000, 0, 0, 0, 1, upd1,
      devId, oldHour, "claude-haiku-5-5@uzun", "s2", 1000, 1000, 0, 0, 0, 1, upd2
    );

  env.DB.sqlite
    .prepare(
      `INSERT INTO usage_5m (device_id, bucket, model, sid, input, output, cw5m, cw1h, cr, messages)
       VALUES (?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?)`
    )
    .run(
      devId, oldBucket, "claude-haiku-5-5", "s1", 1000, 500, 0, 0, 0, 1,
      devId, freshBucket, "claude-haiku-5-5", "s3", 1000, 500, 0, 0, 0, 1
    );

  const wkRes = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
  assert.equal(wkRes.status, 200);
  const wk = await wkRes.json();
  const sadeSatir = wk.hourly.find((r) => r.hour === oldHour && r.model === "claude-haiku-5-5");
  assert.equal(sadeSatir?.max_upd, upd2, "sadeBirlestir max_upd alanını toplamamalı, en büyüğünü almalı");
  assert.equal(wk.recent5.length, 1);
  assert.equal(wk.recent5[0].bucket, freshBucket);
  assert.equal(wk.kota5.length, 2);
});

test("Claude Salı 07:00 sıfırlama ve hafta geçişinde bayat limit_okuma yalıtımı", async () => {
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  const shaV46CM = "62".repeat(32);
  MANIFEST.ikili = {
    surum: 46,
    dosyalar: {
      "darwin-arm64-cm": { ad: "token-panosu-darwin-arm64-cm", sha256: shaV46CM, boyut: 1024 },
    },
  };
  MANIFEST.gecmis = {};

  try {
    const env = yeniOrtam();
    const cerez = await kurVeGirisYap(env);
    const ayarRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/ayarlar`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({
          zamanDilimi: "Europe/Istanbul",
          saglayiciAyar: {
            claude: { haftaMod: "elle", haftaGun: 2, haftaSaat: 7 },
          },
        }),
      }),
      env,
      bosCtx
    );
    assert.equal(ayarRes.status, 200);

    // Önce Salı 07:00 Europe/Istanbul ayarını ve haftalık sınırı doğrula
    const ilkWkRes = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(ilkWkRes.status, 200);
    const ilkWk = await ilkWkRes.json();
    assert.equal(ilkWk.haftaSifirlama.claude.mod, "elle");
    assert.equal(ilkWk.haftaSifirlama.claude.gun, 2);
    assert.equal(ilkWk.haftaSifirlama.claude.saat, 7);
    assert.equal(ilkWk.haftaSifirlama.claude.baz, 446400);
    const trtParca = new Intl.DateTimeFormat("en-US", {
      timeZone: "Europe/Istanbul",
      weekday: "short",
      hour: "2-digit",
      minute: "2-digit",
      hourCycle: "h23",
    }).formatToParts(new Date(ilkWk.start * 1000));
    const trtObj = Object.fromEntries(trtParca.map((p) => [p.type, p.value]));
    assert.equal(trtObj.weekday, "Tue");
    assert.equal(trtObj.hour, "07");
    assert.equal(trtObj.minute, "00");

    // Şimdi now'a yakın sentetik bir hafta geçişi üzerinde limit_okuma davranışını test et
    const now = Math.floor(Date.now() / 1000);
    const trtSimdi = new Intl.DateTimeFormat("en-US", {
      timeZone: "Europe/Istanbul",
      weekday: "short",
      hour: "2-digit",
      hourCycle: "h23",
    }).formatToParts(new Date(now * 1000));
    const gunMap = { Sun: 0, Mon: 1, Tue: 2, Wed: 3, Thu: 4, Fri: 5, Sat: 6 };
    const trtSimdiObj = Object.fromEntries(trtSimdi.map((p) => [p.type, p.value]));
    // current, [now - 1800, now) penceresine düşsün diye şu anki TRT saatini elle sıfırlama yap
    const ayarGuncel = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/ayarlar`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({
          zamanDilimi: "Europe/Istanbul",
          saglayiciAyar: {
            claude: { haftaMod: "elle", haftaGun: gunMap[trtSimdiObj.weekday], haftaSaat: Number(trtSimdiObj.hour) % 24 },
          },
        }),
      }),
      env,
      bosCtx
    );
    assert.equal(ayarGuncel.status, 200);

    const devId = "cc".repeat(16);
    const secId = "66".repeat(32);
    env.DB.sqlite
      .prepare(
        `INSERT INTO devices (id, label, secret, created_at, last_ts, last_seen, client_ver, os, izinli_saglayici, calisan_paket, hesaplar, hesap_eposta, srv_flags)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`
      )
      .run(devId, "tuğba", secId, now - 86400 * 7, now - 3600, now - 3600, 46, "Darwin", "cm", "cm", JSON.stringify({ claude: "aabbccddeeff0011" }), JSON.stringify({ claude: "tugba@ortak.com" }), "[]");

    const preWkRes = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    const preWk = await preWkRes.json();
    const curStart = preWk.current;
    const oldReset = curStart;
    const newReset = curStart + 604800;

    // 1) Yeni hafta başlamadan önceki App okuması (curStart - 300, %96) limit_okuma'ya yazılsın
    const rEskiApp = await worker.fetch(
      await gonderIstegiOlustur({
        device: devId,
        secret: secId,
        ts: now - 40,
        clientVer: 46,
        target: "darwin-arm64-cm",
        exeSha: shaV46CM,
        bodyObj: {
          v: 2,
          s: 46,
          o: "Darwin",
          l: {
            t: curStart - 300,
            r: {
              kaynak_app: 1,
              "seven_day.used_percentage": 96,
              "seven_day.resets_at": oldReset,
            },
          },
          rows: [],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rEskiApp.status, 200);

    // /api/hafta yeni haftaya geçmişken önceki haftanın limit_okuma (%96) kaydı sızmamalı
    const temizWkRes = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(temizWkRes.status, 200);
    const temizWk = await temizWkRes.json();
    assert.equal(temizWk.limit, null, "Önceki haftanın limit_okuma satırı yeni haftada null olmalı");

    // 2) Sıfırlamadan hemen sonra (< 2 saat) CLI okuması (curStart + 30, %12) gelirse limit_okuma anında güncellenmeli
    const rYeniCli = await worker.fetch(
      await gonderIstegiOlustur({
        device: devId,
        secret: secId,
        ts: now - 30,
        clientVer: 46,
        target: "darwin-arm64-cm",
        exeSha: shaV46CM,
        bodyObj: {
          v: 2,
          s: 46,
          o: "Darwin",
          l: {
            t: curStart + 30,
            r: {
              kaynak_app: 0,
              "seven_day.used_percentage": 12,
              "seven_day.resets_at": newReset,
            },
          },
          rows: [],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rYeniCli.status, 200);
    let okumaRow = env.DB.sqlite.prepare("SELECT okundu_at, ham FROM limit_okuma WHERE id = 1").get();
    assert.equal(okumaRow.okundu_at, curStart + 30);
    assert.equal(JSON.parse(okumaRow.ham)["seven_day.used_percentage"], 12);

    // 3) Gecikmiş eski-hafta App okuması (curStart - 120, %97) gelirse yeni-hafta CLI kaydını ezmemeli
    const rGecikmisApp = await worker.fetch(
      await gonderIstegiOlustur({
        device: devId,
        secret: secId,
        ts: now - 10,
        clientVer: 46,
        target: "darwin-arm64-cm",
        exeSha: shaV46CM,
        bodyObj: {
          v: 2,
          s: 46,
          o: "Darwin",
          l: {
            t: curStart - 120,
            r: {
              kaynak_app: 1,
              "seven_day.used_percentage": 97,
              "seven_day.resets_at": oldReset,
            },
          },
          rows: [],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(rGecikmisApp.status, 200);
    okumaRow = env.DB.sqlite.prepare("SELECT okundu_at, ham FROM limit_okuma WHERE id = 1").get();
    assert.equal(okumaRow.okundu_at, curStart + 30, "Gecikmiş eski-hafta App okuması yeni-hafta CLI kaydını ezmemeli");
    assert.equal(JSON.parse(okumaRow.ham)["seven_day.used_percentage"], 12);
  } finally {
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
  }
});

test("v47 çoklu cihaz limit önceliği, Gemini aşım bildirimi ve cihaz bildirim modu (kullandikca/tek/kapali)", async () => {
  const { etkinHafta } = await import("./limit.mjs");
  const wr = 1800000000;
  // App (Tuğba) vs >20 dk taze CLI (Ferit) vs daha taze App (Hakan) + ±1 saat w_reset yuvarlaması
  const eCliTaze = etkinHafta(
    [
      { device_id: "tugba", t: 1000, w_pct: 40, w_reset: wr, ham: JSON.stringify({ "seven_day.used_percentage": 40, kaynak_app: 1 }) },
      { device_id: "ferit", t: 2500, w_pct: 47, w_reset: wr + 3600, ham: JSON.stringify({ "seven_day.used_percentage": 47, kaynak_app: 0 }) },
    ],
    0,
    true
  );
  assert.equal(eCliTaze?.pct, 47);
  assert.equal(eCliTaze?.kaynak, "cli");
  assert.equal(eCliTaze?.device_id, "ferit");

  const eAppHakan = etkinHafta(
    [
      { device_id: "tugba", t: 1000, w_pct: 40, w_reset: wr, ham: JSON.stringify({ "seven_day.used_percentage": 40, kaynak_app: 1 }) },
      { device_id: "ferit", t: 2500, w_pct: 47, w_reset: wr + 3600, ham: JSON.stringify({ "seven_day.used_percentage": 47, kaynak_app: 0 }) },
      { device_id: "hakan", t: 2900, w_pct: 51, w_reset: wr, ham: JSON.stringify({ "seven_day.used_percentage": 51, kaynak_app: 1 }) },
    ],
    0,
    true
  );
  assert.equal(eAppHakan?.pct, 51);
  assert.equal(eAppHakan?.kaynak, "app");
  assert.equal(eAppHakan?.device_id, "hakan");

  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  const shaV47CM = "71".repeat(32);
  const shaV47M = "72".repeat(32);
  MANIFEST.ikili = {
    surum: 47,
    dosyalar: {
      "darwin-arm64-cm": { ad: "token-panosu-darwin-arm64-cm", sha256: shaV47CM, boyut: 1024 },
      "darwin-arm64-m": { ad: "token-panosu-darwin-arm64-m", sha256: shaV47M, boyut: 1024 },
    },
  };
  MANIFEST.gecmis = {};

  try {
    const env = yeniOrtam();
    const adminCerez = await kurVeGirisYap(env);
    const now = Math.floor(Date.now() / 1000);
    const saat = Math.floor(now / 3600) * 3600;
    const gemReset = saat + 4 * 86400;

    // Gemini ofisi için 2 üye (Yağmur + Zühre -> %50 hak) ve bir Claude üyesi
    const uYagmur = "11".repeat(8);
    const uZuhre = "22".repeat(8);
    const kYagmur = "33".repeat(8);
    const devYagmur = "aa".repeat(16);
    const secYagmur = "10".repeat(32);
    const devZuhre = "bb".repeat(16);
    const secZuhre = "20".repeat(32);

    env.DB.sqlite.prepare("INSERT INTO uyeler (id, ad, created_at) VALUES (?,?,?), (?,?,?)").run(uYagmur, "Yağmur", now - 1000, uZuhre, "Zühre", now - 1000);
    // Yağmur adına oturum üret (Claude + Gemini yetkili)
    const kulEkleRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/kullanici`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: adminCerez },
        body: JSON.stringify({
          kullanici_adi: "yagmur",
          ad: "Yağmur",
          rol: "uye",
          ofisler: { claude: "uye", gemini: "uye" },
          uye_id: uYagmur,
        }),
      }),
      env,
      bosCtx
    );
    assert.equal(kulEkleRes.status, 200);
    const davetToken = new URL((await kulEkleRes.json()).baglanti.link).searchParams.get("t");
    const yagmurSetRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/sifre-belirle`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, "cf-connecting-ip": "198.51.100.77" },
        body: JSON.stringify({ t: davetToken, sifre: "YagmurSifre123!" }),
      }),
      env,
      bosCtx
    );
    assert.equal(yagmurSetRes.status, 200);
    const yagmurCerez = (yagmurSetRes.headers.get("set-cookie") || "").split(";")[0];
    assert.ok(yagmurCerez.startsWith("oturum="));

    const clDevId = "dd".repeat(16);
    const secClDev = "30".repeat(32);
    const shaV47C = "73".repeat(32);
    MANIFEST.ikili.dosyalar["linux-amd64-c"] = { ad: "token-panosu-linux-amd64-c", sha256: shaV47C, boyut: 1024 };
    env.DB.sqlite
      .prepare(
        `INSERT INTO devices (id, label, secret, created_at, last_ts, last_seen, client_ver, os, uye_id, izinli_saglayici, calisan_paket, hesaplar, hesap_eposta, srv_flags)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
      )
      .run(
        devYagmur, "yağmur-mac", secYagmur, now - 86400, now - 3600, now - 3600, 47, "Darwin", uYagmur, "m", "m", JSON.stringify({ gemini: "aa11" }), JSON.stringify({ gemini: "ekip@gem.com" }), "[]",
        devZuhre, "zuhre-win", secZuhre, now - 86400, now - 3600, now - 3600, 47, "Windows", uZuhre, "m", "m", JSON.stringify({ gemini: "aa11" }), JSON.stringify({ gemini: "ekip@gem.com" }), "[]",
        clDevId, "ferit-linux", secClDev, now - 86400, now - 3600, now - 3600, 47, "Linux", uYagmur, "c", "c", "{}", "{}", "[]"
      );

    // Claude /api/hafta kaynak_cihaz kontrolü (/api/gonder üzerinden gerçek CLI limiti gönder)
    const clSync = await worker.fetch(
      await gonderIstegiOlustur({
        device: clDevId,
        secret: secClDev,
        ts: now - 30,
        clientVer: 47,
        target: "linux-amd64-c",
        exeSha: shaV47C,
        bodyObj: {
          v: 2,
          s: 47,
          o: "Linux",
          l: {
            t: now - 30,
            r: { "seven_day.used_percentage": 29, "seven_day.resets_at": saat + 5 * 86400, kaynak_app: 0 },
          },
          rows: [],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(clSync.status, 200);
    const wkCl = await (await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: adminCerez } }), env, bosCtx)).json();
    assert.equal(wkCl.limit.kaynak_cihaz, "ferit-linux");
    assert.equal(wkCl.limit.kaynak, "cli");

    // Gemini harcamasını yalnızca Yağmur yapsın (%80 ortak kota -> Yağmur %80 / hak %50 => aşım!)
    const gSync1 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devYagmur,
        secret: secYagmur,
        ts: now - 40,
        clientVer: 47,
        target: "darwin-arm64-m",
        exeSha: shaV47M,
        bodyObj: {
          v: 2,
          s: 47,
          o: "Darwin",
          eposta: { gemini: "ekip@gem.com" },
          hesap: { gemini: "aa11" },
          lp: {
            gemini: {
              t: now - 40,
              r: { "agy_gemini.used_percentage": 80, "agy_gemini.resets_at": gemReset },
            },
          },
          rows: [{ h: saat, model: "agy-gemini-4-neon", sid: "ab".repeat(8), input: 50000, output: 10000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 }],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(gSync1.status, 200);
    const j1 = await gSync1.json();
    assert.ok(j1.asim && j1.asim.saglayicilar && j1.asim.saglayicilar.gemini, "Gemini pay aşımı bildirim nesnesi dönmeli");
    assert.equal(j1.asim.mod, "kullandikca");
    assert.equal(j1.asim.saglayicilar.gemini.w[0], 80);
    assert.equal(j1.asim.saglayicilar.gemini.w[1], 50);

    // Yağmur başkasının cihazının bildirim modunu değiştiremez (403)
    const forbRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/hesap/cihaz-bildirim`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: yagmurCerez },
        body: JSON.stringify({ device_id: devZuhre, bildirim_mod: "kapali" }),
      }),
      env,
      bosCtx
    );
    assert.equal(forbRes.status, 403);

    // Yağmur kendi cihazını "tek" yapabilmeli
    const tekRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/hesap/cihaz-bildirim`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: yagmurCerez },
        body: JSON.stringify({ device_id: devYagmur, bildirim_mod: "tek" }),
      }),
      env,
      bosCtx
    );
    assert.equal(tekRes.status, 200);
    assert.equal((await tekRes.json()).bildirim_mod, "tek");
    const hesapJson = await (await worker.fetch(new Request(`${TEST_ORIGIN}/api/hesap`, { headers: { cookie: yagmurCerez } }), env, bosCtx)).json();
    assert.equal(hesapJson.cihazlar.find((c) => c.id === devYagmur)?.bildirim_mod, "tek");

    const gSyncTek = await worker.fetch(
      await gonderIstegiOlustur({
        device: devYagmur,
        secret: secYagmur,
        ts: now - 30,
        clientVer: 47,
        target: "darwin-arm64-m",
        exeSha: shaV47M,
        bodyObj: { v: 2, s: 47, o: "Darwin", rows: [] },
      }),
      env,
      bosCtx
    );
    assert.equal((await gSyncTek.json()).asim?.mod, "tek");

    // Yönetici cihazı "kapali" yaptığında asim: null dönmeli
    const kapaliRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/cihaz-bildirim`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: adminCerez },
        body: JSON.stringify({ device_id: devYagmur, bildirim_mod: "kapali" }),
      }),
      env,
      bosCtx
    );
    assert.equal(kapaliRes.status, 200);
    const gSyncKapali = await worker.fetch(
      await gonderIstegiOlustur({
        device: devYagmur,
        secret: secYagmur,
        ts: now - 20,
        clientVer: 47,
        target: "darwin-arm64-m",
        exeSha: shaV47M,
        bodyObj: { v: 2, s: 47, o: "Darwin", rows: [] },
      }),
      env,
      bosCtx
    );
    assert.equal((await gSyncKapali.json()).asim, null);
  } finally {
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
  }
});

test("v48 usage_5m monotonik koruma: küçülen dilim ve saat verisi önceki yüksek usage_5m değerini ezmez", async () => {
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  const shaV48C = "81".repeat(32);
  MANIFEST.ikili = {
    surum: 48,
    dosyalar: {
      "darwin-arm64-c": { ad: "token-panosu-darwin-arm64-c", sha256: shaV48C, boyut: 1024 },
    },
  };
  MANIFEST.gecmis = {};

  try {
    const env = yeniOrtam();
    await kurVeGirisYap(env);
    const now = Math.floor(Date.now() / 1000);
    const saat = Math.floor(now / 3600) * 3600;
    const dilim = Math.floor((now - 600) / 300) * 300;
    const uId = "44".repeat(8);
    const devId = "ee".repeat(16);
    const sec = "40".repeat(32);
    const sid = "ab".repeat(8);

    env.DB.sqlite.prepare("INSERT INTO uyeler (id, ad, created_at) VALUES (?,?,?)").run(uId, "TestÜye", now - 1000);
    env.DB.sqlite
      .prepare(
        `INSERT INTO devices (id, label, secret, created_at, last_ts, last_seen, client_ver, os, uye_id, izinli_saglayici, calisan_paket, hesaplar, hesap_eposta, srv_flags)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
      )
      .run(devId, "test-mac", sec, now - 86400, now - 3600, now - 3600, 48, "Darwin", uId, "c", "c", "{}", "{}", "[]");

    // 1) İlk geçerli gönderim: saatlik ve 5-dk dilimde 100k input + 20k output
    const r1 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devId,
        secret: sec,
        ts: now - 30,
        clientVer: 48,
        target: "darwin-arm64-c",
        exeSha: shaV48C,
        bodyObj: {
          v: 2,
          s: 48,
          o: "Darwin",
          rows: [{ h: saat, model: "claude-sonnet-4-6", sid, input: 100_000, output: 20_000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 }],
          m: [{ t: dilim, model: "claude-sonnet-4-6", sid, input: 100_000, output: 20_000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 }],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(r1.status, 200);

    // 2) Normal artış: 150k input + 30k output yazılabilmeli
    const r2 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devId,
        secret: sec,
        ts: now - 20,
        clientVer: 48,
        target: "darwin-arm64-c",
        exeSha: shaV48C,
        bodyObj: {
          v: 2,
          s: 48,
          o: "Darwin",
          rows: [{ h: saat, model: "claude-sonnet-4-6", sid, input: 150_000, output: 30_000, cw5m: 0, cw1h: 0, cr: 0, messages: 3 }],
          m: [{ t: dilim, model: "claude-sonnet-4-6", sid, input: 150_000, output: 30_000, cw5m: 0, cw1h: 0, cr: 0, messages: 3 }],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(r2.status, 200);

    // 3) Kötü niyetli küçültme: aktif oturumun son 5 dk dilimi (veya saati) aşağı çekilirse usage_5m korunmalı!
    const r3 = await worker.fetch(
      await gonderIstegiOlustur({
        device: devId,
        secret: sec,
        ts: now - 10,
        clientVer: 48,
        target: "darwin-arm64-c",
        exeSha: shaV48C,
        bodyObj: {
          v: 2,
          s: 48,
          o: "Darwin",
          rows: [{ h: saat, model: "claude-sonnet-4-6", sid, input: 10_000, output: 2_000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 }],
          m: [{ t: dilim, model: "claude-sonnet-4-6", sid, input: 10_000, output: 2_000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 }],
        },
      }),
      env,
      bosCtx
    );
    assert.equal(r3.status, 200);

    const dbRow5 = env.DB.sqlite
      .prepare("SELECT input, output, messages FROM usage_5m WHERE device_id = ? AND bucket = ? AND sid = ?")
      .get(devId, dilim, sid);
    assert.equal(dbRow5.input, 150_000);
    assert.equal(dbRow5.output, 30_000);
    assert.equal(dbRow5.messages, 3);

    const dbRowH = env.DB.sqlite
      .prepare("SELECT input, output, messages FROM usage_h WHERE device_id = ? AND hour = ? AND sid = ?")
      .get(devId, saat, sid);
    assert.equal(dbRowH.input, 150_000);
    assert.equal(dbRowH.output, 30_000);
  } finally {
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
  }
});

test("aşım tablosu: yeni veri taşıyan gönderimler ASIM süresi içinde ağır sorguları yinelemez; süre, hafta devri, üyelik ve yönetici değişikliği yeniler", async () => {
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  const eskiCachesDesc = Object.getOwnPropertyDescriptor(globalThis, "caches");
  const gercekDateNow = Date.now;
  const sha = "91".repeat(32);
  MANIFEST.ikili = { surum: 47, dosyalar: { "darwin-arm64-cm": { ad: "token-panosu-darwin-arm64-cm", sha256: sha, boyut: 1024 } } };
  MANIFEST.gecmis = {};

  // Süresi dolan kayıtları kendiliğinden silmeyen Edge Cache taklidi: tazelik denetimi kodda olmalı
  const edgeStore = new Map();
  const sahteCache = {
    async match(req) { const hit = edgeStore.get(req.url); return hit ? hit.clone() : undefined; },
    async put(req, res) { edgeStore.set(req.url, res.clone()); },
    async delete(req) { return edgeStore.delete(req.url); },
  };
  Object.defineProperty(globalThis, "caches", { configurable: true, writable: true, value: { default: sahteCache } });

  const t0 = Math.floor(gercekDateNow() / 1000);
  let simdi = t0;
  Date.now = () => simdi * 1000;

  try {
    const env = yeniOrtam();
    const cerez = await kurVeGirisYap(env);
    const sifirlama = Math.floor(t0 / 3600) * 3600 + 3 * 86400;
    const uA = "a1".repeat(8), uB = "b1".repeat(8);
    const cihaz = {
      A: { id: "a2".repeat(16), sec: "a3".repeat(32), kat: 9 },
      B: { id: "b2".repeat(16), sec: "b3".repeat(32), kat: 1 },
    };
    env.DB.sqlite.prepare("INSERT INTO uyeler (id, ad, created_at) VALUES (?,?,?), (?,?,?)").run(uA, "Ada", t0 - 1000, uB, "Bulut", t0 - 1000);
    for (const [c, uye] of [[cihaz.A, uA], [cihaz.B, uB]]) {
      env.DB.sqlite
        .prepare("INSERT INTO devices (id, label, secret, created_at, client_ver, os, uye_id, izinli_saglayici) VALUES (?,?,?,?,?,?,?,?)")
        .run(c.id, uye, c.sec, t0 - 1000, 47, "Darwin", uye, "cm");
    }

    let sira = 0;
    // an: t0'dan itibaren saniye. Her gönderim yeni kullanım taşır; saat farkı metni her seferinde değiştiği için cihaz meta verisi de değişir.
    const gonder = async (c, an, { limit = true, claudeEposta = "ortak@ornek.com", surum = 47, durum = 200 } = {}) => {
      simdi = t0 + an;
      sira++;
      const ts = simdi - 200 + sira;
      const saat = Math.floor(simdi / 3600) * 3600;
      const satir = (model) => ({ model, sid: "cd".repeat(8), input: 10_000 * c.kat * sira, output: 1000 * c.kat * sira, cw5m: 0, cw1h: 0, cr: 0, messages: sira });
      const modeller = ["claude-sonnet-4-6", "agy-gemini-4-neon"];
      const okuma = (r) => ({ t: simdi - 5, r });
      env.DB.sorgular.length = 0;
      const res = await worker.fetch(
        await gonderIstegiOlustur({
          device: c.id, secret: c.sec, ts, clientVer: surum, target: "darwin-arm64-cm", exeSha: sha,
          bodyObj: {
            v: 2, s: surum, o: "Darwin",
            eposta: { claude: claudeEposta, gemini: "ortak@ornek.com" },
            ...(limit ? {
              l: okuma({ "seven_day.used_percentage": 75 + sira, "seven_day.resets_at": sifirlama, kaynak_app: 1 }),
              lp: { gemini: okuma({ "agy_gemini.used_percentage": 75 + sira, "agy_gemini.resets_at": sifirlama }) },
            } : {}),
            rows: modeller.map((m) => ({ h: saat, ...satir(m) })),
            m: modeller.map((m) => ({ t: Math.floor(simdi / 300) * 300, ...satir(m) })),
          },
        }),
        env,
        bosCtx
      );
      assert.equal(res.status, durum);
      const say = (re) => env.DB.sorgular.filter((s) => re.test(s)).length;
      const govde = await res.json();
      if (durum === 200) assert.ok(govde.yazilan > 0, "her gönderim yeni veri yazmalı");
      return {
        govde,
        agir: {
          claude: say(/FROM limit_gecmis WHERE t >= \? AND t < \? AND w_pct IS NOT NULL ORDER BY t LIMIT 5000/),
          gemini: say(/FROM saglayici_limit_gecmis WHERE saglayici = \? AND t >= \? AND t < \? ORDER BY t LIMIT 5000/),
          saatlik: say(/MAX\(u\.updated_at\) AS max_upd\s+FROM usage_h u/),
          bes: say(/FROM usage_5m u\s+WHERE u\.bucket >= \?/),
        },
      };
    };
    const yonet = async (yol, govde) => {
      const res = await worker.fetch(
        new Request(`${TEST_ORIGIN}/api/yonetim/${yol}`, {
          method: "POST",
          headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
          body: JSON.stringify(govde),
        }),
        env,
        bosCtx
      );
      assert.equal(res.status, 200);
    };
    const toplayici = () => {
      const t = { claude: 0, gemini: 0, saatlik: 0, bes: 0 };
      return { t, ekle: (r) => { for (const k of Object.keys(t)) t[k] += r.agir[k]; return r; } };
    };
    const BIR = { claude: 1, gemini: 1, saatlik: 2, bes: 2 };
    const HIC = { claude: 0, gemini: 0, saatlik: 0, bes: 0 };

    // 1) Süre içinde art arda gönderimler: sağlayıcı başına tek ağır hesap
    const ilk = toplayici();
    let son;
    for (let i = 0; i < 6; i++) son = ilk.ekle(await gonder(i % 2 ? cihaz.B : cihaz.A, i * 60));
    assert.deepEqual(ilk.t, BIR, "süre içindeki 6 gönderimde sağlayıcı başına tek hesap");
    assert.ok((await gonder(cihaz.A, 360)).govde.asim?.saglayicilar?.claude, "payını aşan cihaza bildirim dönmeli");

    // Reddedilen (eski sürüm) gönderim önbelleği bozmaz
    await gonder(cihaz.B, 370, { surum: 41, durum: 403 });
    assert.deepEqual((await gonder(cihaz.A, 380)).agir, HIC, "reddedilen gönderim yeniden hesaplatmamalı");

    // Yeni isolate: Edge Cache'ten okur
    env.DB.__testKimlik = Symbol("asim-yeni-isolate");
    assert.deepEqual((await gonder(cihaz.A, 420)).agir, HIC, "yeni isolate Edge Cache'i kullanmalı");

    // 2) Süre ilk hesaptan sayılır (edge'den okumak uzatmaz)
    assert.deepEqual((await gonder(cihaz.A, 899)).agir, HIC);
    assert.deepEqual((await gonder(cihaz.A, 901)).agir, BIR, "süre dolunca yeniden hesaplanmalı");
    assert.deepEqual((await gonder(cihaz.B, 960)).agir, HIC);

    // 3) Yönetici değişikliği hemen yeniden hesaplatır
    await yonet("uye-adlandir", { id: uA, ad: "Ada Yeni" });
    const adli = await gonder(cihaz.A, 1020);
    assert.deepEqual(adli.agir, BIR, "yönetici değişikliği yeniden hesaplatmalı");
    assert.equal(adli.govde.asim.ad, "Ada Yeni");
    await yonet("kullanim-taban", { saglayici: "claude", t: t0 + 1000 });
    const kesim = await gonder(cihaz.A, 1080);
    assert.equal(kesim.agir.claude, 1, "elle dönem sıfırlaması yeniden hesaplatmalı");
    assert.notEqual(kesim.govde.asim?.saglayicilar?.claude?.wk, adli.govde.asim.saglayicilar.claude.wk);

    // 4) Ortak hesap üyeliği değişimi (farkli_hesap_*) yeniden hesaplatır; aynı bayrak yinelenince hesaplatmaz
    await gonder(cihaz.A, 1140);
    const uyelik = toplayici();
    uyelik.ekle(await gonder(cihaz.B, 1200, { claudeEposta: "kisisel@ornek.com" }));
    uyelik.ekle(await gonder(cihaz.A, 1260));
    assert.deepEqual(uyelik.t, BIR, "üyelik değişince sağlayıcı başına bir yeni hesap");
    assert.deepEqual((await gonder(cihaz.B, 1320, { claudeEposta: "kisisel@ornek.com" })).agir, HIC);

    // 5) Hafta devri: süre dolmadan bile önceki haftanın tablosu kullanılmaz
    const devir = sifirlama - t0;
    assert.ok((await gonder(cihaz.A, devir - 100)).govde.asim, "devirden önce bildirim olmalı");
    const yeniHafta = await gonder(cihaz.A, devir + 100, { limit: false });
    assert.deepEqual(yeniHafta.agir, { claude: 1, gemini: 1, saatlik: 0, bes: 0 }, "yeni haftada limit okuması yokken yalnızca limit tabloları denetlenmeli, usage_v/usage5_v taranmamalı");
    assert.equal(yeniHafta.govde.asim, null, "yeni haftada eski aşım bildirimi dönmemeli");
  } finally {
    Date.now = gercekDateNow;
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
    if (eskiCachesDesc) Object.defineProperty(globalThis, "caches", eskiCachesDesc);
    else delete globalThis.caches;
  }
});

test("schema_tam.sql ile taze kurulum kod içi şema göçüyle aynı tablo ve sütunları üretir", async () => {
  const semaOzeti = (db) => {
    const out = {};
    for (const { name } of db.sqlite.prepare("SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'fiyat_meta'").all()) {
      out[name] = db.sqlite.prepare(`SELECT name, type, "notnull" AS nn, dflt_value AS d FROM pragma_table_info('${name}') ORDER BY name`).all().map((r) => `${r.name}:${r.type}:${r.nn}:${r.d}`);
    }
    return out;
  };
  const tetikle = (env) => worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta`), env, bosCtx);
  const taze = yeniOrtam();
  taze.DB.sqlite.exec(fs.readFileSync(new URL("../schema_tam.sql", import.meta.url), "utf8"));
  await tetikle(taze);
  const kod = yeniOrtam();
  await tetikle(kod);
  assert.deepEqual(semaOzeti(taze.DB), semaOzeti(kod.DB), "schema_tam.sql kod içi şemadan geride kalmamalı (ör. devices.hesap_gecis)");
});

test("D1 kotası koruması: gerçek origin Edge Cache, değişmeyen gönderim fast-path, agy jitter bastırma, sağlayıcı bazlı önbellek silme ve aşım erken çıkışı", async () => {
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  const eskiCachesDesc = Object.getOwnPropertyDescriptor(globalThis, "caches");
  const shaV48 = "82".repeat(32);
  MANIFEST.ikili = {
    surum: 48,
    dosyalar: {
      "darwin-arm64": { ad: "token-panosu-darwin-arm64", sha256: shaV48, boyut: 2048 },
    },
  };
  MANIFEST.gecmis = {};

  const edgeStore = new Map();
  const sahteCache = {
    async match(req) {
      const hit = edgeStore.get(typeof req === "string" ? req : req.url);
      return hit ? hit.clone() : undefined;
    },
    async put(req, res) {
      edgeStore.set(typeof req === "string" ? req : req.url, res.clone());
    },
    async delete(req) {
      return edgeStore.delete(typeof req === "string" ? req : req.url);
    },
  };
  Object.defineProperty(globalThis, "caches", { configurable: true, writable: true, value: { default: sahteCache } });

  try {
    const env = yeniOrtam();
    const cerez = await kurVeGirisYap(env);
    const now = Math.floor(Date.now() / 1000);
    const saat = Math.floor(now / 3600) * 3600;
    const dilim = Math.floor((now - 300) / 300) * 300;
    const uId = "55".repeat(8);
    const devId = "ff".repeat(16);
    const sec = "50".repeat(32);
    const sidGem = "cd".repeat(8);

    env.DB.sqlite.prepare("INSERT INTO uyeler (id, ad, created_at) VALUES (?,?,?)").run(uId, "KotaTest", now - 1000);
    env.DB.sqlite
      .prepare(
        `INSERT INTO devices (id, label, secret, created_at, last_ts, last_seen, client_ver, os, uye_id, izinli_saglayici, calisan_paket, hesaplar, hesap_eposta, srv_flags)
         VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`
      )
      .run(devId, "kota-mac", sec, now - 86400, now - 3600, now - 3600, 48, "Darwin", uId, "cgm", "cgm", "{}", "{}", "[]");

    // 1) Edge Cache anahtarları gerçek istek origin'ini kullanmalı (.internal değil!)
    const hCla1 = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(hCla1.status, 200);
    const cacheUrls = [...edgeStore.keys()];
    assert.ok(cacheUrls.some((u) => u.startsWith(`${TEST_ORIGIN}/__tp_cache/v5/`)), `Gerçek origin Edge Cache anahtarı bekleniyordu: ${cacheUrls.join(", ")}`);
    assert.equal(cacheUrls.some((u) => u.includes(".internal")), false, "Bozuk .internal origin artık kullanılmamalı");

    // 2) İlk gönderim veriyi yazar ve ChatGPT limiti olmadığı için asimTablosuSaglayici("chatgpt") usage_v/usage5_v taramaz
    const gonderBody = {
      v: 2,
      s: 48,
      o: "Darwin",
      rows: [{ h: saat, model: "agy-gemini-4-carbon", sid: sidGem, input: 50_000, output: 5_000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 }],
      m: [{ t: dilim, model: "agy-gemini-4-carbon", sid: sidGem, input: 50_000, output: 5_000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 }],
      lp: {
        gemini: {
          t: now - 40,
          r: {
            "seven_day.used_percentage": 20.0,
            "seven_day.resets_at": now + 5 * 86400,
            "agy_gemini.used_percentage": 20.0,
            "agy_gemini.resets_at": now + 5 * 86400,
          },
        },
      },
    };
    env.DB.sorgular.length = 0;
    const s1 = await worker.fetch(
      await gonderIstegiOlustur({ device: devId, secret: sec, ts: now - 40, clientVer: 48, target: "darwin-arm64", exeSha: shaV48, bodyObj: gonderBody }),
      env,
      bosCtx
    );
    assert.equal(s1.status, 200);
    // ChatGPT limit okuması yokken aşım usage_h taraması çalışmamalı (gemini limitli olduğu için yalnızca gemini tarar)
    const usageVSorgular1 = env.DB.sorgular.filter((s) => /MAX\(u\.updated_at\) AS max_upd\s+FROM usage_h u/i.test(s));
    assert.equal(usageVSorgular1.length, 1, `Yalnızca aktif limitli gemini aşım usage_h taramalıydı: ${usageVSorgular1.length}`);

    // Claude /api/hafta RAM + Edge önbelleğini ısıt
    await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);

    // 3) Aynı saat/dilim verisi + 0.1% / resets_at 12sn jitter ile 2. gönderim -> usage_h/usage_5m okunmamalı, yeni limit satırı yazılmamalı, claude önbelleği silinmemeli!
    const jitterBody = {
      ...gonderBody,
      lp: {
        gemini: {
          t: now - 20,
          r: {
            "seven_day.used_percentage": 20.1,
            "seven_day.resets_at": now + 5 * 86400 + 12,
            "agy_gemini.used_percentage": 20.1,
            "agy_gemini.resets_at": now + 5 * 86400 + 12,
          },
        },
      },
    };
    env.DB.sorgular.length = 0;
    const s2 = await worker.fetch(
      await gonderIstegiOlustur({ device: devId, secret: sec, ts: now - 20, clientVer: 48, target: "darwin-arm64", exeSha: shaV48, bodyObj: jitterBody }),
      env,
      bosCtx
    );
    assert.equal(s2.status, 200);
    assert.equal((await s2.json()).yazilan, 0);
    assert.equal(env.DB.sorgular.some((s) => /FROM usage_h WHERE device_id =/i.test(s)), false, "Değişmeyen veri usage_h okumamalı");
    assert.equal(env.DB.sorgular.some((s) => /FROM usage_5m WHERE device_id =/i.test(s)), false, "Değişmeyen dilim usage_5m okumamalı");
    assert.equal(env.DB.sqlite.prepare("SELECT COUNT(*) AS c FROM saglayici_limit_gecmis WHERE saglayici = 'gemini'").get().c, 1, "Alt-eşik %0.1 ve 12sn reset sapması yeni satır yazmamalı");

    env.DB.sorgular.length = 0;
    const hClaKorundu = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(hClaKorundu.status, 200);
    assert.equal(env.DB.sorgular.some((s) => /FROM usage_h u/i.test(s)), false, "Gemini güncellemesi Claude /api/hafta önbelleğini bozmamalı");

    // 4) Gemini'de gerçek artış (>= %0.5) geldiğinde Gemini kaydedilmeli ama Claude /api/hafta önbelleği YİNE korunmalı
    const gercekArtisBody = {
      v: 2,
      s: 48,
      o: "Darwin",
      rows: [{ h: saat, model: "agy-gemini-4-carbon", sid: sidGem, input: 75_000, output: 8_000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 }],
      m: [{ t: dilim, model: "agy-gemini-4-carbon", sid: sidGem, input: 75_000, output: 8_000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 }],
      lp: {
        gemini: {
          t: now - 10,
          r: {
            "seven_day.used_percentage": 22.0,
            "seven_day.resets_at": now + 5 * 86400,
            "agy_gemini.used_percentage": 22.0,
            "agy_gemini.resets_at": now + 5 * 86400,
          },
        },
      },
    };
    const s3 = await worker.fetch(
      await gonderIstegiOlustur({ device: devId, secret: sec, ts: now - 10, clientVer: 48, target: "darwin-arm64", exeSha: shaV48, bodyObj: gercekArtisBody }),
      env,
      bosCtx
    );
    assert.equal(s3.status, 200);
    assert.equal((await s3.json()).yazilan, 2);
    assert.equal(env.DB.sqlite.prepare("SELECT COUNT(*) AS c FROM saglayici_limit_gecmis WHERE saglayici = 'gemini'").get().c, 2);

    env.DB.sorgular.length = 0;
    const hClaHalaKorundu = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(hClaHalaKorundu.status, 200);
    assert.equal(env.DB.sorgular.some((s) => /FROM usage_h u/i.test(s)), false, "Gemini veri + limit yazımı da Claude önbelleğini silmemeli");
  } finally {
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
    if (eskiCachesDesc) Object.defineProperty(globalThis, "caches", eskiCachesDesc);
    else delete globalThis.caches;
  }
});

test("v51 kota doğruluğu: CLI plato çapası kaymaz, Fable 2.2x kota ağırlığı ve Limit Analizi usd_agirlikli", async () => {
  const { etkinHafta, dilimBirlestir, kotaPaylastir, CLAUDE_FABLE_KOTA_CARPANI } = await import("./limit.mjs");
  const wr = 1796702400;
  const bas = wr - 7 * 86400;
  const t25App = bas + 2 * 3600;
  const t25Cli1 = t25App + 2 * 3600;
  const t25Cli2 = t25App + 4 * 3600;
  const t26App = t25Cli2 + 1800; // 30 dk sonra App gerçek +1% artışı okur

  // 1) CLI'ın 4 saat boyunca %25 tekrarlaması plato çapasını ileri kaydırmamalı; Deniz'in o 4 saatteki harcaması korunmalı
  const eCliPlat = etkinHafta(
    [
      { device_id: "tugba", t: t25App, w_pct: 25, w_reset: wr, ham: JSON.stringify({ kaynak_app: 1 }) },
      { device_id: "deniz", t: t25Cli1, w_pct: 25, w_reset: wr, ham: JSON.stringify({ kaynak_app: 0 }) },
      { device_id: "deniz", t: t25Cli2, w_pct: 25, w_reset: wr, ham: JSON.stringify({ kaynak_app: 0 }) },
      { device_id: "tugba", t: t26App, w_pct: 26, w_reset: wr, ham: JSON.stringify({ kaynak_app: 1 }) },
    ],
    bas,
    true
  );
  assert.deepEqual(
    eCliPlat.seri,
    [
      { t: t25App, pct: 25 },
      { t: t26App, pct: 26 },
    ],
    "Bayat/eksik CLI tekrarı plato çapasını t25Cli2'ye kaydırmamalı"
  );
  const dilimPlat = dilimBirlestir(
    [],
    [
      { device_id: "tugba", bucket: bas + 3600, model: "claude-opus-5-5", usd: 100 },
      { device_id: "deniz", bucket: t25App + 3600, model: "claude-opus-5-5", usd: 20 },
      { device_id: "hakan", bucket: t25Cli2 + 600, model: "claude-opus-5-5", usd: 20 },
    ]
  );
  const rPlat = kotaPaylastir({ seri: eCliPlat.seri, pct: 26, setAt: t26App, bas, son: t26App, dilimler: dilimPlat });
  assert.ok(Math.abs((rPlat.byDevice.deniz || 0) - 0.5) < 1e-6, `Deniz +1% adımının yarısını (0.5%) almalı: ${rPlat.byDevice.deniz}`);
  assert.ok(Math.abs((rPlat.byDevice.hakan || 0) - 0.5) < 1e-6, `Hakan +1% adımının yarısını (0.5%) almalı: ${rPlat.byDevice.hakan}`);

  // 2) Çakışan saatte Fable ($20) vs Opus ($20): Fable 2.2x ağırlıkla 2.2 / 3.2 = %68.75 pay almalı
  const tBas = bas + 3600;
  const tSon = tBas + 3600;
  const dilimCakis = dilimBirlestir(
    [
      { device_id: "hakan", hour: tBas, model: "claude-fable-5-2", usd: 20, max_upd: tSon },
      { device_id: "tugba", hour: tBas, model: "claude-opus-5-5", usd: 20, max_upd: tSon },
    ],
    []
  );
  const rCakis = kotaPaylastir({ seri: [{ t: tSon, pct: 10 }], pct: 10, setAt: tSon, bas: tBas, son: tSon, dilimler: dilimCakis });
  const beklenenHakan = 10 * (CLAUDE_FABLE_KOTA_CARPANI / (CLAUDE_FABLE_KOTA_CARPANI + 1));
  const beklenenTugba = 10 * (1 / (CLAUDE_FABLE_KOTA_CARPANI + 1));
  assert.ok(Math.abs(rCakis.byDevice.hakan - beklenenHakan) < 1e-6, `Fable ağırlıklı Hakan payı ${beklenenHakan} olmalı: ${rCakis.byDevice.hakan}`);
  assert.ok(Math.abs(rCakis.byDevice.tugba - beklenenTugba) < 1e-6, `Opus Tuğba payı ${beklenenTugba} olmalı: ${rCakis.byDevice.tugba}`);

  // 3) /api/limit-analiz?saglayici=claude: ham usd resmî fiyat kalırken usd_agirlikli Fable'ı 2.2x ağırlıklandırır
  const env = yeniOrtam();
  const cerez = await kurVeGirisYap(env);
  const now = Math.floor(Date.now() / 1000);
  const saat = Math.floor(now / 3600) * 3600 - 3600;
  const devId = "a1".repeat(16);
  env.DB.sqlite
    .prepare("INSERT INTO devices (id, label, secret, created_at, last_seen, client_ver, os) VALUES (?, 'test', ?, ?, ?, 51, 'Darwin')")
    .run(devId, "11".repeat(32), now - 3600, now);
  env.DB.sqlite
    .prepare("INSERT INTO usage_h (device_id, hour, model, sid, input, output, cw5m, cw1h, cr, messages, updated_at) VALUES (?, ?, 'claude-fable-5-2', 's1', 1000000, 0, 0, 0, 0, 1, ?)")
    .run(devId, saat, now); // $8 API
  env.DB.sqlite
    .prepare("INSERT INTO usage_h (device_id, hour, model, sid, input, output, cw5m, cw1h, cr, messages, updated_at) VALUES (?, ?, 'claude-opus-5-5', 's2', 1000000, 0, 0, 0, 0, 1, ?)")
    .run(devId, saat, now); // $4 API
  const res = await worker.fetch(new Request(`${TEST_ORIGIN}/api/limit-analiz?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
  assert.equal(res.status, 200);
  const analiz = await res.json();
  const s = analiz.saatlik.find((x) => x.hour === saat);
  assert.ok(s, "saatlik satır bulunmalı");
  assert.ok(Math.abs(s.usd - 12) < 1e-6, `Ham API toplamı $12 kalmalı: ${s.usd}`);
  assert.ok(Math.abs(s.usd_agirlikli - (8 * CLAUDE_FABLE_KOTA_CARPANI + 4)) < 1e-6, `Kota ağırlıklı toplam 8*2.2+4=21.6 olmalı: ${s.usd_agirlikli}`);
});

test("v51 D1 kalkanı: usage_5m indeks taraması (SCAN yok), haric doğrudan filtre, Edge Cache ingest-imza ve 2-saat artımlı denetim", async () => {
  const eskiCachesDesc = Object.getOwnPropertyDescriptor(globalThis, "caches");
  const edgeStore = new Map();
  const sahteCache = {
    async match(req) {
      const hit = edgeStore.get(typeof req === "string" ? req : req.url);
      return hit ? hit.clone() : undefined;
    },
    async put(req, res) {
      edgeStore.set(typeof req === "string" ? req : req.url, res.clone());
    },
    async delete(req) {
      return edgeStore.delete(typeof req === "string" ? req : req.url);
    },
  };
  Object.defineProperty(globalThis, "caches", { configurable: true, writable: true, value: { default: sahteCache } });
  const eskiIkili = MANIFEST.ikili;
  const eskiGecmis = MANIFEST.gecmis;
  try {
    const shaV51 = "cc".repeat(32);
    MANIFEST.ikili = { surum: 51, dosyalar: { "darwin-arm64": { ad: "token-panosu-darwin-arm64", sha256: shaV51, boyut: 1024 } } };
    MANIFEST.gecmis = {};

    const env = yeniOrtam();
    const cerez = await kurVeGirisYap(env);
    const now = Math.floor(Date.now() / 1000);
    const saatSimdi = Math.floor(now / 3600) * 3600;
    const saatEski = saatSimdi - 2 * 86400; // 2 gün önce
    const dilim = Math.floor(now / 300) * 300 - 300;

    // 1) EXPLAIN QUERY PLAN: usage_5m aralık+grup sorgusu tam tablo taraması (SCAN) yerine indeks araması (SEARCH) yapmalı
    const plan = env.DB.sqlite
      .prepare("EXPLAIN QUERY PLAN SELECT u.device_id, u.bucket, u.model, SUM(u.input) FROM usage_5m u WHERE u.bucket >= ? AND u.bucket < ? GROUP BY u.bucket, u.device_id, u.model")
      .all(dilim - 3600, dilim + 3600)
      .map((r) => r.detail)
      .join(" | ");
    assert.ok(/SEARCH u USING INDEX usage_5m_bucket_dev_model/i.test(plan), `usage_5m indeks araması kullanmalı: ${plan}`);
    assert.ok(!/\bSCAN\b/i.test(plan), `usage_5m tam tablo taraması yapmamalı: ${plan}`);

    // 2) Cihaz ekle + hariç tutulan oturum ekle + /api/hafta'da NOT EXISTS olmadan doğru hariç tutmayı doğrula
    const devId = "b2".repeat(16);
    const sec = "66".repeat(32);
    const sidNormal = "11".repeat(8);
    const sidHaric = "22".repeat(8);
    env.DB.sqlite
      .prepare("INSERT INTO devices (id, label, secret, created_at, last_seen, client_ver, os) VALUES (?, 'mac-v51', ?, ?, ?, 51, 'Darwin')")
      .run(devId, sec, now - 7200, now - 60);
    env.DB.sqlite
      .prepare("INSERT INTO haric (device_id, sid, added_at, note) VALUES (?, ?, ?, 'test')")
      .run(devId, sidHaric, now - 3600);

    const ilkBody = {
      v: 2,
      s: 51,
      o: "Darwin",
      rows: [
        { h: saatEski, model: "claude-opus-5-5", sid: sidNormal, input: 100_000, output: 10_000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 },
        { h: saatSimdi, model: "claude-opus-5-5", sid: sidNormal, input: 50_000, output: 5_000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 },
        { h: saatSimdi, model: "claude-opus-5-5", sid: sidHaric, input: 900_000, output: 90_000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 },
      ],
      m: [{ t: dilim, model: "claude-opus-5-5", sid: sidNormal, input: 50_000, output: 5_000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 }],
    };
    const r1 = await worker.fetch(
      await gonderIstegiOlustur({ device: devId, secret: sec, ts: now - 40, clientVer: 51, target: "darwin-arm64", exeSha: shaV51, bodyObj: ilkBody }),
      env,
      bosCtx
    );
    assert.equal(r1.status, 200);

    env.DB.sorgular.length = 0;
    const wRes = await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx);
    assert.equal(wRes.status, 200);
    const wData = await wRes.json();
    const toplamIn = (wData.hourly || []).filter((x) => x.device_id === devId).reduce((a, x) => a + x.input, 0);
    assert.ok(toplamIn <= 150_000 && toplamIn >= 50_000, `Haric tutulan 900k oturumu hariç bırakılmalı, gelen input: ${toplamIn}`);
    assert.equal(
      env.DB.sorgular.some((s) => /FROM usage_v\b|FROM usage5_v\b|NOT EXISTS \(SELECT 1 FROM haric/i.test(s)),
      false,
      "Küçük haric tablosunda satır başı NOT EXISTS alt-sorgusu çalışmamalı"
    );

    // 3) Soğuk isolate (RAM önbelleği sıfırlanır) aynı veriyle tekrar gönderim -> Edge Cache ingest-imza yakalamalı, 0 usage_h/usage_5m okuması!
    env.DB.__testKimlik = Symbol("v51-soguk-isolate-1");
    env.DB.sorgular.length = 0;
    const r2 = await worker.fetch(
      await gonderIstegiOlustur({ device: devId, secret: sec, ts: now - 30, clientVer: 51, target: "darwin-arm64", exeSha: shaV51, bodyObj: ilkBody }),
      env,
      bosCtx
    );
    assert.equal(r2.status, 200);
    assert.equal((await r2.json()).yazilan, 0);
    assert.equal(env.DB.sorgular.some((s) => /SELECT .* FROM usage_h WHERE device_id =/i.test(s)), false, "Soğuk isolate Edge Cache ingest-imza sayesinde usage_h okumamalı");
    assert.equal(env.DB.sorgular.some((s) => /SELECT .* FROM usage_5m WHERE device_id =/i.test(s)), false, "Soğuk isolate Edge Cache ingest-imza sayesinde usage_5m okumamalı");

    // 4) Yalnızca son saat değiştiğinde (2 gün önceki saat aynı) -> prevH sorgusu 192 saat yerine yalnızca son 2 saati (sonIkiSaat) okumalı!
    const sonSaatDegistiBody = {
      ...ilkBody,
      rows: [
        ilkBody.rows[0], // 2 gün önce (değişmedi)
        { h: saatSimdi, model: "claude-opus-5-5", sid: sidNormal, input: 80_000, output: 8_000, cw5m: 0, cw1h: 0, cr: 0, messages: 2 },
        ilkBody.rows[2],
      ],
    };
    let okunanPrevHAlt = null;
    const eskiPrepare = env.DB.prepare.bind(env.DB);
    env.DB.prepare = (sql) => {
      const stmt = eskiPrepare(sql);
      if (/SELECT hour, model, sid, input, output, cw5m, cw1h, cr, messages FROM usage_h WHERE device_id = \? AND hour >= \?/i.test(sql)) {
        const eskiBind = stmt.bind.bind(stmt);
        stmt.bind = (...args) => {
          okunanPrevHAlt = args[1];
          return eskiBind(...args);
        };
      }
      return stmt;
    };
    const r3 = await worker.fetch(
      await gonderIstegiOlustur({ device: devId, secret: sec, ts: now - 20, clientVer: 51, target: "darwin-arm64", exeSha: shaV51, bodyObj: sonSaatDegistiBody }),
      env,
      bosCtx
    );
    assert.equal(r3.status, 200);
    assert.equal(okunanPrevHAlt, saatSimdi - 3600, `Yalnızca son 2 saat okunmalıydı (${saatSimdi - 3600}), okunan: ${okunanPrevHAlt}`);

    // 5) 2 gün önceki saat küçültülürse (sohbet kırpma) eskiSaatImza uyuşmaz -> tam 192 saat okunur ve eski yüksek değer korunur!
    okunanPrevHAlt = null;
    const eskiSaatKuculduBody = {
      ...sonSaatDegistiBody,
      rows: [
        { h: saatEski, model: "claude-opus-5-5", sid: sidNormal, input: 10_000, output: 1_000, cw5m: 0, cw1h: 0, cr: 0, messages: 1 },
        sonSaatDegistiBody.rows[1],
        sonSaatDegistiBody.rows[2],
      ],
    };
    const r4 = await worker.fetch(
      await gonderIstegiOlustur({ device: devId, secret: sec, ts: now - 10, clientVer: 51, target: "darwin-arm64", exeSha: shaV51, bodyObj: eskiSaatKuculduBody }),
      env,
      bosCtx
    );
    assert.equal(r4.status, 200);
    assert.ok(okunanPrevHAlt <= saatEski, `Eski saat değişince tam pencere denetimine düşmeliydi, okunan: ${okunanPrevHAlt}`);
    const korunanEski = env.DB.sqlite
      .prepare("SELECT input FROM usage_h WHERE device_id = ? AND hour = ? AND sid = ?")
      .get(devId, saatEski, sidNormal);
    assert.equal(korunanEski.input, 100_000, "Eski saatteki 100k token monotonik olarak korunmalı");
  } finally {
    MANIFEST.ikili = eskiIkili;
    MANIFEST.gecmis = eskiGecmis;
    if (eskiCachesDesc) Object.defineProperty(globalThis, "caches", eskiCachesDesc);
    else delete globalThis.caches;
  }
});

test("Fable geç elle giriş koruması: giriş sonrası harcama önceki payı sulandırmaz, yazım hatası budanır, tekrar giriş ft'yi kaydırmaz", async () => {
  // 1) Saf birim testi: fableSerisiOlustur monoton budama + yinelenen yüzde zaman damgası koruması
  const t0 = 1796702400;
  const temizSeri = fableSerisiOlustur([
    { t: t0 + 3600, ham: JSON.stringify({ "model_fable.used_percentage": 5 }) },
    { t: t0 + 7200, ham: JSON.stringify({ "model_fable.used_percentage": 19 }) },
    { t: t0 + 10800, ham: JSON.stringify({ "model_fable.used_percentage": 83 }) }, // yazım hatası
    { t: t0 + 10810, ham: JSON.stringify({ "model_fable.used_percentage": 33 }) }, // düzeltme
    { t: t0 + 14400, ham: JSON.stringify({ "model_fable.used_percentage": 33 }) }, // aynı değer tekrar
    { t: t0 + 18000, ham: JSON.stringify({ "model_fable.used_percentage": 46 }) },
  ]);
  assert.deepEqual(temizSeri, [
    { t: t0 + 3600, pct: 5 },
    { t: t0 + 7200, pct: 19 },
    { t: t0 + 10810, pct: 33 },
    { t: t0 + 18000, pct: 46 },
  ]);

  // 2) Saf birim testi: fableKotaPaylastir giriş sonrası harcamayı önceki paya bulaştırmaz
  const dilimler = [
    { device_id: "hakan", t: t0 + 600, sure: 300, usd: 80 },
    { device_id: "tugba", t: t0 + 900, sure: 300, usd: 20 },
    // Girişten (t0 + 3600) SONRA Deniz $50 harcar, yönetici henüz Fable % girmemiştir:
    { device_id: "deniz", t: t0 + 7200, sure: 300, usd: 50 },
  ];
  const f1 = fableKotaPaylastir({
    fseri: [{ t: t0 + 3600, pct: 33 }],
    bas: t0,
    son: t0 + 10800,
    dilimler,
  });
  assert.equal(f1.pct, 33);
  assert.equal(f1.ft, t0 + 3600);
  assert.ok(Math.abs((f1.byDevice.hakan || 0) - 26.4) < 0.05, `Hakan payı sulanmamalı (26.4), gelen: ${f1.byDevice.hakan}`);
  assert.ok(Math.abs((f1.byDevice.tugba || 0) - 6.6) < 0.05, `Tuğba payı sulanmamalı (6.6), gelen: ${f1.byDevice.tugba}`);
  assert.equal(f1.byDevice.deniz || 0, 0, "Giriş sonrası harcayan Deniz eski %33'ten pay çalmamalı");
  assert.equal(f1.sonrasiUsd, 50);
  assert.equal(f1.sonrasiByDevice.deniz, 50);

  // Yönetici 4 saat geç olarak %48 girdiğinde (+%15 artış) yalnızca giriş sonrası harcayan Deniz'e yazılır
  const f2 = fableKotaPaylastir({
    fseri: [
      { t: t0 + 3600, pct: 33 },
      { t: t0 + 14400, pct: 48 },
    ],
    bas: t0,
    son: t0 + 14400,
    dilimler,
  });
  assert.ok(Math.abs((f2.byDevice.hakan || 0) - 26.4) < 0.05);
  assert.ok(Math.abs((f2.byDevice.tugba || 0) - 6.6) < 0.05);
  assert.ok(Math.abs((f2.byDevice.deniz || 0) - 15.0) < 0.05, `Geç girilen +%15 yalnızca Deniz'e gitmeli, gelen: ${f2.byDevice.deniz}`);
  assert.equal(f2.sonrasiUsd, 0);

  // 3) Uçtan uca Worker testi: asim.f sulanmaması + /api/yonetim/fable-yuzde yazım hatası / tekrar giriş koruması
  const env = yeniOrtam();
  const cerez = await kurVeGirisYap(env);
  const now = Math.floor(Date.now() / 1000);
  const saatEski = Math.floor((now - 7200) / 3600) * 3600;
  const dilimEski = Math.floor((now - 5400) / 300) * 300;
  const saatYeni = Math.floor(now / 3600) * 3600;
  const dilimYeni = Math.floor((now - 300) / 300) * 300;
  const devHakan = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1";
  const devDeniz = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2";
  const secHakan = "11".repeat(32);
  env.DB.sqlite
    .prepare("INSERT INTO devices (id, label, secret, created_at, client_ver, izinli_saglayici) VALUES (?,?,?,?,?,?), (?,?,?,?,?,?)")
    .run(devHakan, "hakan", secHakan, now - 9000, 51, "c", devDeniz, "deniz", "22".repeat(32), now - 9000, 51, "c");

  // Hakan girişten önce Fable kullanır, Fable %55 (hak %50 -> aşım!) girilir; ardından Deniz çok daha fazla Fable harcar!
  const ft = now - 3600;
  env.DB.sqlite
    .prepare("INSERT INTO usage_h (device_id, hour, model, sid, input, output, cw5m, cw1h, cr, messages, updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?,?)")
    .run(
      devHakan, saatEski, "claude-fable-5-2", "1111111111111111", 500000, 100000, 0, 0, 0, 5, ft - 60,
      devDeniz, saatYeni, "claude-fable-5-2", "2222222222222222", 2000000, 500000, 0, 0, 0, 10, now - 10
    );
  env.DB.sqlite
    .prepare("INSERT INTO usage_5m (device_id, bucket, model, sid, input, output, cw5m, cw1h, cr, messages) VALUES (?,?,?,?,?,?,?,?,?,?), (?,?,?,?,?,?,?,?,?,?)")
    .run(
      devHakan, dilimEski, "claude-fable-5-2", "1111111111111111", 500000, 100000, 0, 0, 0, 5,
      devDeniz, dilimYeni, "claude-fable-5-2", "2222222222222222", 2000000, 500000, 0, 0, 0, 10
    );
  env.DB.sqlite
    .prepare("INSERT INTO limit_gecmis (device_id, t, w_pct, w_reset, h_pct, h_reset, ham) VALUES ('fable', ?, NULL, NULL, NULL, NULL, ?)")
    .run(ft, JSON.stringify({ "model_fable.used_percentage": 55 }));

  // Hakan'ın /api/gonder cevabındaki asim.f, Deniz'in ft sonrası harcamasıyla sulanıp kaybolmamalı!
  const eskiIkili = MANIFEST.ikili;
  const shaV51 = "a".repeat(64);
  MANIFEST.ikili = { surum: 51, dosyalar: { "darwin-arm64-c": { sha256: shaV51 } } };
  try {
    const gRes = await worker.fetch(
      await gonderIstegiOlustur({
        device: devHakan,
        secret: secHakan,
        ts: now,
        clientVer: 51,
        target: "darwin-arm64-c",
        exeSha: shaV51,
        bodyObj: { v: 2, s: 51, o: "Darwin", rows: [] },
      }),
      env,
      bosCtx
    );
    assert.equal(gRes.status, 200);
    const gJson = await gRes.json();
    assert.ok(gJson.asim && Array.isArray(gJson.asim.f), "Hakan'ın Fable aşım uyarısı ft sonrası harcamayla kaybolmamalı");
    assert.equal(gJson.asim.f[0], 55, `Hakan'ın Fable yüzdesi 55 kalmalı, gelen: ${gJson.asim.f[0]}`);
    assert.equal(gJson.asim.f[1], 50);

    // Aynı Fable %55'i tekrar kaydetmek ft'yi kaydırmamalı
    const tekrarRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/fable-yuzde`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ pct: 55 }),
      }),
      env,
      bosCtx
    );
    assert.equal(tekrarRes.status, 200);
    assert.equal((await tekrarRes.json()).degismedi, true);
    const hTekrar = await (
      await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx)
    ).json();
    assert.equal(hTekrar.limit.ft, ft, "Aynı değer tekrar girildiğinde ft ileri kaymamalı");

    // Yazım hatası (95) -> düzeltme (60): 95 silinmeli, 55 korunmalı, seri [55, 60] olmalı
    const hataRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/fable-yuzde`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ pct: 95 }),
      }),
      env,
      bosCtx
    );
    assert.equal(hataRes.status, 200);
    const duzeltRes = await worker.fetch(
      new Request(`${TEST_ORIGIN}/api/yonetim/fable-yuzde`, {
        method: "POST",
        headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
        body: JSON.stringify({ pct: 60 }),
      }),
      env,
      bosCtx
    );
    assert.equal(duzeltRes.status, 200);
    const hDuzelt = await (
      await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx)
    ).json();
    assert.deepEqual(
      hDuzelt.limit.fseri.map((x) => x.pct),
      [55, 60],
      "95 yazım hatası silinip 55 -> 60 monoton serisi korunmalı"
    );
  } finally {
    MANIFEST.ikili = eskiIkili;
  }
});

test("otomatik limit verisi gelen sağlayıcılarda elle yüzde değiştirme kilidi (Fable hariç, sıfırlama açık)", async () => {
  const env = yeniOrtam();
  const cerez = await kurVeGirisYap(env);
  const now = Math.floor(Date.now() / 1000);
  const devOrtak = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3";
  const devAyri = "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4";

  env.DB.sqlite
    .prepare("INSERT INTO devices (id, label, secret, created_at, client_ver, izinli_saglayici, srv_flags) VALUES (?,?,?,?,?,?,?), (?,?,?,?,?,?,?)")
    .run(
      devOrtak, "hakan", "11".repeat(32), now - 5000, 51, "cgm", "[]",
      devAyri, "deniz-ayri", "22".repeat(32), now - 5000, 51, "cgm", JSON.stringify([{ k: "farkli_hesap_claude", s: "b", t: "Ayrı Claude hesabı" }])
    );

  // 1) Yalnızca ayrı-hesap cihazından Claude okuması varsa ortak hesap kilitlenmemeli
  env.DB.sqlite
    .prepare("INSERT INTO limit_gecmis (device_id, t, w_pct, w_reset, h_pct, h_reset, ham) VALUES (?,?,?,?,?,?,?)")
    .run(devAyri, now - 120, 12, now + 3 * 86400, 5, now + 3600, JSON.stringify({ kaynak_app: 1, "seven_day.used_percentage": 12 }));

  const clAcikRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/claude-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ pct: 18 }),
    }),
    env,
    bosCtx
  );
  assert.equal(clAcikRes.status, 200, "Ayrı hesap okuması ortak Claude manuel girişini kilitlememeli");

  // 2) Ortak cihazdan otomatik Claude okuması gelince elle değiştirme 409 ile engellenmeli; sıfırlama (null) ve Fable açık kalmalı!
  env.DB.sqlite
    .prepare("INSERT INTO limit_gecmis (device_id, t, w_pct, w_reset, h_pct, h_reset, ham) VALUES (?,?,?,?,?,?,?)")
    .run(devOrtak, now - 60, 22, now + 3 * 86400, 14, now + 3600, JSON.stringify({ kaynak_app: 1, "seven_day.used_percentage": 22 }));

  const clHafta = await (
    await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx)
  ).json();
  assert.equal(clHafta.limit.oto_var, true);

  const clKilitW = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/claude-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ pct: 50 }),
    }),
    env,
    bosCtx
  );
  assert.equal(clKilitW.status, 409, "Otomatik Claude verisi varken elle haftalık yüzde 409 dönmeli");

  const clKilitH = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/claude-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ h_pct: 40 }),
    }),
    env,
    bosCtx
  );
  assert.equal(clKilitH.status, 409, "Otomatik Claude verisi varken elle 5 saatlik yüzde 409 dönmeli");

  const clSifirla = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/claude-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ pct: null, h_pct: null }),
    }),
    env,
    bosCtx
  );
  assert.equal(clSifirla.status, 200, "Eski elle düzeltmeyi kaldırmak (null) her zaman açık kalmalı");

  const fableAcik = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/fable-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ pct: 33 }),
    }),
    env,
    bosCtx
  );
  assert.equal(fableAcik.status, 200, "Fable elle girişi otomatik Claude verisi olsa da açık kalmalı");

  // 3) Gemini ana + 3P otomatik okumaları varken ikisi de 409 ile kilitlenmeli; ChatGPT okuması yokken açık, gelince kilitli!
  env.DB.sqlite
    .prepare("INSERT INTO saglayici_limit_gecmis (saglayici, device_id, t, w_pct, w_reset, h_pct, h_reset, ham) VALUES (?,?,?,?,?,?,?,?)")
    .run(
      "gemini",
      devOrtak,
      now - 60,
      58,
      now + 3 * 86400,
      null,
      null,
      JSON.stringify({
        "agy_gemini.used_percentage": 58,
        "agy_gemini.resets_at": now + 3 * 86400,
        "agy_claude.used_percentage": 92,
        "agy_claude.resets_at": now + 2 * 86400,
      })
    );

  const gemHafta = await (
    await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=gemini`, { headers: { cookie: cerez } }), env, bosCtx)
  ).json();
  assert.equal(gemHafta.limit.oto_var, true);
  assert.equal(gemHafta.limit.oto_3p_var, true);

  const gemKilitAna = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/saglayici-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ saglayici: "gemini", pct: 40 }),
    }),
    env,
    bosCtx
  );
  assert.equal(gemKilitAna.status, 409);

  const gemKilit3p = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/saglayici-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ saglayici: "gemini", cpct: 70 }),
    }),
    env,
    bosCtx
  );
  assert.equal(gemKilit3p.status, 409);

  const gemSifirla = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/saglayici-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ saglayici: "gemini", pct: null, cpct: null }),
    }),
    env,
    bosCtx
  );
  assert.equal(gemSifirla.status, 200);

  // ChatGPT: otomatik veri yokken açık -> otomatik veri gelince 409 kilitli
  const gptAcik = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/saglayici-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ saglayici: "chatgpt", pct: 25 }),
    }),
    env,
    bosCtx
  );
  assert.equal(gptAcik.status, 200);

  env.DB.sqlite
    .prepare("INSERT INTO saglayici_limit_gecmis (saglayici, device_id, t, w_pct, w_reset, h_pct, h_reset, ham) VALUES (?,?,?,?,?,?,?,?)")
    .run("chatgpt", devOrtak, now - 30, 31, now + 4 * 86400, null, null, JSON.stringify({ "seven_day.used_percentage": 31 }));

  const gptHafta = await (
    await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=chatgpt`, { headers: { cookie: cerez } }), env, bosCtx)
  ).json();
  assert.equal(gptHafta.limit.oto_var, true);

  const gptKilit = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/saglayici-yuzde`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ saglayici: "chatgpt", pct: 45 }),
    }),
    env,
    bosCtx
  );
  assert.equal(gptKilit.status, 409);
});

test("v52 aktif birikim platosu düzeltmesi, sonArtisT bekleme bildirimi ve hafta ortası erken sıfırlama w_reset hizalaması", async () => {
  // 1) Kısa süreli aktif birikim platosu (<= 1 sa): Hakan 01:25-01:35 arasında $17 harcarken %6 plato sürer,
  //    01:38'de Deniz $3 harcayıp %7'ye çıkarınca +%1 artışın büyük payı Hakan'da kalmalı (silinmemeli!).
  const bas = 1796939465;
  const t6a = bas + 1800; // 6% ilk okuma
  const t6b = bas + 2400; // 10 dk sonra hâlâ 6% (aktif birikim platosu)
  const t7 = bas + 2700;  // 5 dk sonra 7% (+1% artış)
  const dilimlerAktif = [
    { device_id: "deniz", t: bas + 300, sure: 300, usd: 90 },
    { device_id: "hakan", t: t6a + 60, sure: 300, usd: 17 },  // plato sırasında aktif birikim!
    { device_id: "deniz", t: t6b, sure: 300, usd: 3 },        // plato sonrası küçük tetikleme (tamamı [t6b, t7] içinde)
  ];
  const rAktif6 = kotaPaylastir({
    seri: [{ t: t6a, pct: 6 }, { t: t6b, pct: 6 }],
    pct: 6,
    setAt: t6b,
    bas,
    son: t6b + 120,
    dilimler: dilimlerAktif,
  });
  assert.equal(rAktif6.sonArtisT, t6a, "Aktif birikim platosunda sonArtisT son gerçek yüzde artışında (t6a) kalmalı");

  const rAktif7 = kotaPaylastir({
    seri: [{ t: t6a, pct: 6 }, { t: t6b, pct: 6 }, { t: t7, pct: 7 }],
    pct: 7,
    setAt: t7,
    bas,
    son: t7,
    dilimler: dilimlerAktif,
  });
  const hakanPay = rAktif7.byDevice.hakan || 0;
  const denizPay = rAktif7.byDevice.deniz || 0;
  assert.ok(Math.abs(hakanPay - 0.85) < 0.02, `Plato sırasında $17 harcayan Hakan +%0,85 almalıydı, gelen: ${hakanPay}`);
  assert.ok(Math.abs(denizPay - 6.15) < 0.02, `Deniz 6 + 0,15 = 6,15 olmalıydı, gelen: ${denizPay}`);

  // 2) Kısa plato sonrası çoklu (+2%) artışta platonun payı en fazla %0,99 ile sınırlı kalmalı
  const dilimlerCoklu = [
    { device_id: "deniz", t: bas + 300, sure: 300, usd: 90 },
    { device_id: "hakan", t: t6a + 60, sure: 300, usd: 20 },
    { device_id: "deniz", t: t6b + 60, sure: 300, usd: 20 },
  ];
  const rCoklu8 = kotaPaylastir({
    seri: [{ t: t6a, pct: 6 }, { t: t6b, pct: 6 }, { t: t7, pct: 8 }],
    pct: 8,
    setAt: t7,
    bas,
    son: t7,
    dilimler: dilimlerCoklu,
  });
  assert.ok((rCoklu8.byDevice.hakan || 0) <= 0.991 && (rCoklu8.byDevice.hakan || 0) >= 0.95, `Çoklu artışta plato katkısı %0,99'u aşmamalı, gelen: ${rCoklu8.byDevice.hakan}`);

  // 3) Uzun boş beklemede (> 1 saat) plato çapası korunur: boştaki kişi sonraki +1% artıştan %0 alır
  const t7Uzak = t6b + 5400; // 1,5 saat sonra
  const dilimlerUzak = [
    { device_id: "deniz", t: bas + 300, sure: 300, usd: 90 },
    { device_id: "hakan", t: t6a + 60, sure: 300, usd: 17 },
    { device_id: "deniz", t: t6b + 5100, sure: 300, usd: 25 },
  ];
  const rUzak = kotaPaylastir({
    seri: [{ t: t6a, pct: 6 }, { t: t6b, pct: 6 }, { t: t7Uzak, pct: 7 }],
    pct: 7,
    setAt: t7Uzak,
    bas,
    son: t7Uzak,
    dilimler: dilimlerUzak,
  });
  assert.equal(rUzak.byDevice.hakan || 0, 0, "1 saatten uzun boş beklemede eski plato harcaması sonraki artışa karışmamalı");

  // 4) Sabit haftaMod='elle' etkinken App'in hafta ortası erken sıfırlamadan tahmin ettiği yanlış w_reset (> end + 2s),
  //    CLI cihazının gerçek w_reset okumasını dışlamamalı!
  const env = yeniOrtam();
  const cerez = await kurVeGirisYap(env);
  const now = Math.floor(Date.now() / 1000);
  const devApp = "e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5";
  const devCli = "f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6f6";
  env.DB.sqlite
    .prepare("INSERT INTO devices (id, label, secret, created_at, client_ver, izinli_saglayici) VALUES (?,?,?,?,?,?), (?,?,?,?,?,?)")
    .run(devApp, "hakan-app", "11".repeat(32), now - 7200, 52, "c", devCli, "tugba-cli", "22".repeat(32), now - 7200, 52, "c");

  // Claude haftalık başlangıcını elle sabitle (Salı 07:00)
  const ayarRes = await worker.fetch(
    new Request(`${TEST_ORIGIN}/api/yonetim/ayarlar`, {
      method: "POST",
      headers: { "content-type": "application/json", origin: TEST_ORIGIN, cookie: cerez },
      body: JSON.stringify({ saglayici: "claude", haftaMod: "elle", haftaGun: 2, haftaSaat: 7 }),
    }),
    env,
    bosCtx
  );
  assert.equal(ayarRes.status, 200);
  const hIlk = await (
    await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx)
  ).json();
  const haftaBitis = hIlk.end;

  // App cihazı 30 dk önce yanlış/ileri tahmin edilmiş w_reset (haftaBitis + 3 gün) ile %7 gönderdi;
  // CLI cihazı 2 dk önce gerçek w_reset (haftaBitis + 1 sa) ile %9 gönderdi!
  env.DB.sqlite
    .prepare("INSERT INTO limit_gecmis (device_id, t, w_pct, w_reset, h_pct, h_reset, ham) VALUES (?,?,?,?,?,?,?), (?,?,?,?,?,?,?)")
    .run(
      devApp, now - 1800, 7, haftaBitis + 3 * 86400, null, null, JSON.stringify({ kaynak_app: 1, "seven_day.used_percentage": 7 }),
      devCli, now - 120, 9, haftaBitis + 3600, null, null, JSON.stringify({ kaynak_app: 0, "seven_day.used_percentage": 9 })
    );
  // Doğrudan SQLite yazımı sonrası RAM önbelleğini tazelemek için yeni isolate simüle et
  env.DB.__testKimlik = Symbol("v52-reset-hizala");

  const hSon = await (
    await worker.fetch(new Request(`${TEST_ORIGIN}/api/hafta?saglayici=claude`, { headers: { cookie: cerez } }), env, bosCtx)
  ).json();
  assert.equal(hSon.limit.pct, 9, "App'in yanlış ileri w_reset tahmini CLI'ın güncel %9 okumasını dışlamamalıydı");
  assert.deepEqual(hSon.limit.seri.map((p) => p.pct), [7, 9]);
});
