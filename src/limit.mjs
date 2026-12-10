// Limit okumalarının saf (veritabanından bağımsız) mantığı. Hem Worker hem node testi kullanır.
//
// Kural özeti
//  - Haftalık yüzde bir pencere içinde düşmez; pencere = aynı seven_day.resets_at (en yakın saate yuvarlanır).
//    Etkin değer = pencerenin okumaları arasındaki EN BÜYÜK w_pct (t >= taban olanlar).
//    Boşta kalmış bir oturum eski yüzdesini yeni zaman damgasıyla yeniden gönderebilir; MAX bunu etkisiz kılar.
//  - Elle "Fable sıfırlaması" gerçekten düşürür: taban (limit_taban_t) öncesi okumalar yok sayılır.
//  - 5 saatlik değer aynı fikir: aynı h_reset'te en büyük h_pct, yalnızca h_reset > şimdi ise.

export const SAAT = 3600;
export const DEDUPE_SN = 240; // değişmeyen değer en geç 4 dakikada bir yeniden kaydedilir
export const APP_ONCELIK_SN = 1200; // Claude Desktop (App) son 20 dakika içinde okunduysa CLI yerine önceliklidir
// Claude Fable modelleri haftalık abonelik kotasını API doları başına ~2.2x daha hızlı tüketir
// (D1 54-adım regresyonu: 2.19x; MulletIQ 1.95x, SemiAnalysis 2.38x). Yalnızca kota % ağırlığında uygulanır.
export const CLAUDE_FABLE_KOTA_CARPANI = 2.2;
export function kotaAgirlikOf(model) {
  return /^claude-fable/i.test(String(model || "")) ? CLAUDE_FABLE_KOTA_CARPANI : 1;
}

// Pencere anahtarı: reset zamanı en yakın saate yuvarlanır (küçük sapmaları yutar)
export const pencereAnahtari = (reset) => Math.round(reset / SAAT);

// Okuma satırının kaynağını belirler: "elle" | "app" | "cli" | null
export function satirKaynak(r, claudeLegacy = false) {
  if (!r || typeof r !== "object") return null;
  if (r.device_id === "" || r.manual === 1 || r.manual === true) return "elle";
  let h = null;
  if (r.ham) {
    if (typeof r.ham === "object") h = r.ham;
    else if (typeof r.ham === "string") {
      try { h = JSON.parse(r.ham); } catch {}
    }
  }
  if (h && (h.manual === 1 || h.manual === true)) return "elle";
  if (r.kaynak_app === 1 || (h && h.kaynak_app === 1)) return "app";
  if (r.kaynak_app === 0 || (h && h.kaynak_app === 0)) return "cli";
  if (
    claudeLegacy &&
    h &&
    typeof h === "object" &&
    Object.hasOwn(h, "seven_day.used_percentage") &&
    !Object.hasOwn(h, "seven_day.resets_at") &&
    !Object.hasOwn(h, "agy_gemini.used_percentage") &&
    !Object.hasOwn(h, "thirty_day.used_percentage")
  ) {
    return "app";
  }
  return null;
}

// Ham limit okumasından (istemci "l.r") geçmiş satırı üretir. haftaSonu: okumanın düştüğü haftanın bitişi.
export function satirOf(lim, haftaSonu) {
  const r = lim.r;
  const sayi = (k) => (Number.isFinite(r[k]) ? r[k] : null);
  const w_pct = sayi("seven_day.used_percentage");
  let w_reset = sayi("seven_day.resets_at");
  if (w_pct !== null && w_reset === null) w_reset = haftaSonu; // reset bilinmiyorsa pencere = o haftanın bitişi
  const h_pct = sayi("five_hour.used_percentage");
  const h_reset = h_pct !== null ? sayi("five_hour.resets_at") : null;
  const kaynak_app = r.kaynak_app === 1 ? 1 : r.kaynak_app === 0 ? 0 : null;
  return { t: lim.t, w_pct, w_reset, h_pct, h_reset, kaynak_app };
}

// Aynı cihazın son satırıyla karşılaştırır: değer/kaynak değiştiyse ya da 4 dk geçtiyse (veya App CLI'ın önüne geçiyorsa) yeni satır yazılır.
export function yeniSatirMi(son, s, claudeLegacy = false) {
  if (!son) return true;
  const sonKay = satirKaynak(son, claudeLegacy);
  const yeniKay = satirKaynak(s, claudeLegacy);
  if (s.t <= son.t) {
    return yeniKay === "app" && sonKay !== "app" && son.t - s.t <= APP_ONCELIK_SN;
  }
  if (
    s.w_pct !== son.w_pct ||
    s.w_reset !== son.w_reset ||
    s.h_pct !== son.h_pct ||
    s.h_reset !== son.h_reset ||
    (yeniKay && yeniKay !== sonKay)
  ) {
    return true;
  }
  return s.t - son.t >= DEDUPE_SN;
}

// Verilen satırlardan (bir haftanın) etkin haftalık değeri üretir.
// rows: [{t, w_pct, w_reset, ham?, device_id?, kaynak_app?}], taban: bu t'den önceki okumalar yok sayılır.
// Dönüş: {pct, set_at, wr, seri, kaynak} ya da null. Claude App öncelikli ve en son güncellenen okumanın yüzdesi esas alınır.
export function etkinHafta(rows, taban = 0, claudeLegacy = false) {
  const ok = rows
    .filter((r) => Number.isFinite(r.w_pct) && Number.isFinite(r.w_reset) && r.t >= (taban || 0))
    .sort((a, b) => a.t - b.t || (satirKaynak(a, claudeLegacy) === "app" ? 1 : 0) - (satirKaynak(b, claudeLegacy) === "app" ? 1 : 0));
  if (!ok.length) return null;
  const son = Math.max(...ok.map((r) => pencereAnahtari(r.w_reset))); // en yeni pencere (eski pencereden gecikmiş okuma sayılmaz)
  const pencere = ok
    .filter((r) => Math.abs(pencereAnahtari(r.w_reset) - son) <= 2)
    .map((r) => ({ ...r, _k: satirKaynak(r, claudeLegacy) }));
  const appSatirlari = pencere.filter((r) => r._k === "app");
  const appYakindaVar = (t) => appSatirlari.some((a) => Math.abs(t - a.t) <= APP_ONCELIK_SN);
  let yetkili = appSatirlari.length
    ? pencere.filter((r) => r._k === "app" || r._k === "elle" || r.device_id === "" || !appYakindaVar(r.t))
    : pencere;
  if (!yetkili.length) yetkili = pencere;
  let enYuksekPct = -Infinity;
  const suzulenYetkili = [];
  for (const r of yetkili) {
    if (r._k === "cli" && r.w_pct < enYuksekPct - 1e-9) continue;
    suzulenYetkili.push(r);
    if (r.w_pct > enYuksekPct) enYuksekPct = r.w_pct;
  }
  const sonYetkili = suzulenYetkili[suzulenYetkili.length - 1] || yetkili[yetkili.length - 1];
  const seri = [];
  for (const r of suzulenYetkili) {
    const n = seri.length;
    if (!n || r.w_pct !== seri[n - 1].pct) {
      seri.push({ t: r.t, pct: r.w_pct });
    } else if (r._k !== "cli") {
      // Yalnızca güvenilir (App / elle / CLI dışı) okumalar aynı yüzde sürerken plato bitiş çapasını
      // ileri taşıyabilir. CLI -1% aşağı yuvarlama ve boşta bayat önbellek nedeniyle plato çapasını
      // kaydırıp önceki harcamayı bir sonraki adımdan düşürmemelidir.
      if (n >= 2 && seri[n - 2].pct === r.w_pct) {
        seri[n - 1] = { t: r.t, pct: r.w_pct };
      } else if (r.t > seri[n - 1].t) {
        seri.push({ t: r.t, pct: r.w_pct });
      }
    }
  }
  return { pct: sonYetkili.w_pct, set_at: sonYetkili.t, wr: son * SAAT, seri, kaynak: sonYetkili._k || null, device_id: sonYetkili.device_id || "" };
}

// Şu anki 5 saatlik pencere: App öncelikli ve en güncel okumanın yüzdesi.
export function etkin5(rows, now, claudeLegacy = false) {
  const sirali = (rows || [])
    .filter((r) => r && Number.isFinite(r.t))
    .map((r) => ({ ...r, _k: satirKaynak(r, claudeLegacy) }))
    .sort((a, b) => a.t - b.t || (a._k === "app" ? 1 : 0) - (b._k === "app" ? 1 : 0));
  let sonAppRow = null;
  for (const r of sirali) {
    if (r._k === "app") sonAppRow = r;
  }
  const tazeApp5h = [];
  const diger5h = [];
  for (const r of sirali) {
    if (!Number.isFinite(r.h_pct)) continue;
    const gecerliReset = Number.isFinite(r.h_reset) && r.h_reset > now;
    const resetsizApp =
      r._k === "app" &&
      (r.h_reset === null || r.h_reset === undefined) &&
      r.t > now - 3600 &&
      (!sonAppRow || r.t >= sonAppRow.t);
    if (!gecerliReset && !resetsizApp) continue;
    if (r._k === "app") tazeApp5h.push(r);
    else diger5h.push(r);
  }
  const tum5h = [...tazeApp5h, ...diger5h].sort((a, b) => a.t - b.t);
  if (!tum5h.length) return null;
  const sonGenelT = tum5h[tum5h.length - 1].t;
  if (tazeApp5h.length > 0 && sonGenelT - tazeApp5h[tazeApp5h.length - 1].t <= APP_ONCELIK_SN) {
    const sonApp5 = tazeApp5h[tazeApp5h.length - 1];
    let res = Number.isFinite(sonApp5.h_reset) && sonApp5.h_reset > now ? sonApp5.h_reset : null;
    if (res === null && diger5h.length > 0) {
      const sonCli5 = diger5h[diger5h.length - 1];
      if (Number.isFinite(sonCli5.h_reset) && sonCli5.h_reset > now && Math.abs(sonCli5.t - sonApp5.t) <= APP_ONCELIK_SN) {
        res = sonCli5.h_reset;
      }
    }
    return { pct: sonApp5.h_pct, reset: res };
  }
  const son5 = tum5h[tum5h.length - 1];
  return { pct: son5.h_pct, reset: Number.isFinite(son5.h_reset) ? son5.h_reset : null };
}

// Saatlik ve 5 dakikalık harcama satırlarını (kota ağırlıklı usd ile) birleştirerek marjinal dağılım dilimleri üretir.
export function dilimBirlestir(saatlikSatirlar, besDkSatirlar, modelUygun = null, agirlikFn = kotaAgirlikOf) {
  const saatlikMap = new Map();
  for (const r of saatlikSatirlar || []) {
    if (!r || !r.device_id || !Number.isFinite(r.hour) || !Number.isFinite(r.usd) || r.usd <= 0) continue;
    if (modelUygun && !modelUygun(r.model)) continue;
    const w = agirlikFn ? agirlikFn(r.model) : 1;
    const u = r.usd * w;
    if (!(u > 0)) continue;
    const k = `${r.device_id}|${r.hour}`;
    const mu = Number.isFinite(r.max_upd) ? r.max_upd : 0;
    const prev = saatlikMap.get(k);
    if (prev) {
      prev.usd += u;
      if (mu > prev.maxUpd) prev.maxUpd = mu;
    } else {
      saatlikMap.set(k, { device_id: r.device_id, hour: r.hour, usd: u, maxUpd: mu });
    }
  }
  const besMap = new Map();
  for (const r of besDkSatirlar || []) {
    if (!r || !r.device_id || !Number.isFinite(r.bucket) || !Number.isFinite(r.usd) || r.usd <= 0) continue;
    if (modelUygun && !modelUygun(r.model)) continue;
    const w = agirlikFn ? agirlikFn(r.model) : 1;
    const u = r.usd * w;
    if (!(u > 0)) continue;
    const saat = Math.floor(r.bucket / SAAT) * SAAT;
    const k = `${r.device_id}|${saat}`;
    let g = besMap.get(k);
    if (!g) {
      g = { device_id: r.device_id, toplamUsd: 0, kutular: new Map() };
      besMap.set(k, g);
    }
    g.toplamUsd += u;
    g.kutular.set(r.bucket, (g.kutular.get(r.bucket) || 0) + u);
  }
  const dilimler = [];
  for (const [k, s] of saatlikMap) {
    const b = besMap.get(k);
    const sure = s.maxUpd > s.hour && s.maxUpd < s.hour + SAAT
      ? Math.max(300, Math.min(SAAT, s.maxUpd - s.hour))
      : SAAT;
    if (b && b.kutular.size > 0) {
      const kalan = s.usd - b.toplamUsd;
      if (kalan > 1e-6 && b.toplamUsd >= s.usd * 0.85) {
        const olcek = s.usd / b.toplamUsd;
        for (const [bucket, usd] of b.kutular) {
          dilimler.push({ device_id: s.device_id, t: bucket, sure: 300, usd: usd * olcek });
        }
      } else {
        for (const [bucket, usd] of b.kutular) {
          dilimler.push({ device_id: s.device_id, t: bucket, sure: 300, usd });
        }
        if (kalan > 1e-6) {
          dilimler.push({ device_id: s.device_id, t: s.hour, sure, usd: kalan });
        }
      }
    } else {
      dilimler.push({ device_id: s.device_id, t: s.hour, sure, usd: s.usd });
    }
  }
  for (const [k, b] of besMap) {
    if (saatlikMap.has(k)) continue;
    for (const [bucket, usd] of b.kutular) {
      dilimler.push({ device_id: b.device_id, t: bucket, sure: 300, usd });
    }
  }
  return dilimler;
}

// Parçalı (aralık bazlı) marjinal kota paylaştırma: her limit artış adımını yalnızca o aralıkta çalışan cihazlara dağıtır.
export function kotaPaylastir({ seri = [], pct, setAt = 0, elle = false, bas = 0, son = 0, dilimler = [] } = {}) {
  if (pct === null || pct === undefined || !Number.isFinite(pct) || pct < 0) return null;
  if (pct === 0) return { pct: 0, byDevice: {}, kayitsizPct: 0 };

  const duzgunSeri = (seri || [])
    .filter((p) => p && Number.isFinite(p.t) && Number.isFinite(p.pct) && (son <= 0 || p.t <= son))
    .sort((a, b) => a.t - b.t);

  const aralikPayi = (a, b) => {
    const map = new Map();
    let top = 0;
    if (b <= a) return { map, top };
    for (const s of dilimler) {
      const ov = Math.max(0, Math.min(s.t + s.sure, b) - Math.max(s.t, a));
      if (ov <= 0) continue;
      const u = s.usd * (ov / s.sure);
      if (u <= 0) continue;
      map.set(s.device_id, (map.get(s.device_id) || 0) + u);
      top += u;
    }
    return { map, top };
  };

  const adimlar = [];
  let sonArtisT = bas;
  let sonPlatoT = bas;
  if (elle && duzgunSeri.length <= 1) {
    const bitis = Math.max(bas + 1, son || setAt || bas + 1);
    adimlar.push({ bas, son: bitis, dp: pct, platoBas: bas });
    sonArtisT = bitis;
    sonPlatoT = bitis;
  } else {
    let prevPct = 0;
    let platoBas = bas;
    let platoSon = bas;
    for (const p of duzgunSeri) {
      if (p.pct > prevPct + 1e-9) {
        const b = Math.max(platoSon + 1, p.t);
        adimlar.push({ bas: platoSon, son: b, dp: p.pct - prevPct, platoBas });
        prevPct = p.pct;
        platoBas = Math.max(platoSon, p.t);
        platoSon = platoBas;
        sonArtisT = platoBas;
        sonPlatoT = platoBas;
      } else if (Math.abs(p.pct - prevPct) <= 1e-9 && p.t > platoSon) {
        // Aynı yüzdeyi doğrulayan son okuma plato bitişini ileri taşır; bayat düşüşler (p.pct < prevPct) asla çapayı taşımaz
        platoSon = p.t;
        sonPlatoT = platoSon;
      }
    }
    if (pct > prevPct + 1e-9) {
      const bitis = (setAt > platoSon && (son <= 0 || setAt <= son))
        ? setAt
        : (son > platoSon ? son : platoSon + 1);
      const b = Math.max(platoSon + 1, bitis);
      adimlar.push({ bas: platoSon, son: b, dp: pct - prevPct, platoBas });
      sonArtisT = b;
      sonPlatoT = b;
    }
  }

  const sonSinir = Math.max(bas + 1, son || setAt || (adimlar.length ? adimlar[adimlar.length - 1].son : bas + 1));
  const toplamTum = aralikPayi(bas, sonSinir);
  const ortUsdBirim = toplamTum.top > 1e-9 && pct > 0 ? toplamTum.top / pct : 0;

  const byDevice = {};
  const ekle = (map, top, pay) => {
    if (top <= 1e-9 || pay <= 0) return false;
    for (const [devId, u] of map) {
      byDevice[devId] = (byDevice[devId] || 0) + pay * (u / top);
    }
    return true;
  };
  const yedekDagit = (bitis, pay) => {
    const birik = aralikPayi(bas, bitis);
    if (ekle(birik.map, birik.top, pay)) return;
    ekle(toplamTum.map, toplamTum.top, pay);
  };

  for (const adim of adimlar) {
    // Aktif birikim platosu koruması: tam sayı yüzde henüz +1% eşiğini geçmediği için
    // kısa süreli (<= 1 saat) aynı yüzde okuması (adim.bas) geldiyse, [platoBas, adim.bas] arasındaki
    // harcamalar bu artışın (< %1'lik) parçasıdır ve silinmemelidir.
    // Uzun boş beklemelerde (> 1 saat) adim.bas (plato sonu) çapası korunur; boştaki kişi asla yükselmez.
    if (adim.platoBas !== undefined && adim.bas > adim.platoBas && adim.son - adim.bas <= SAAT) {
      const plato = aralikPayi(adim.platoBas, adim.bas);
      if (plato.top > 1e-9) {
        const sonAralik = aralikPayi(adim.bas, adim.son);
        if (adim.dp <= 1 + 1e-9) {
          const birlesik = aralikPayi(adim.platoBas, adim.son);
          const beklenen = ortUsdBirim * adim.dp;
          if (beklenen > 0 && birlesik.top < beklenen * 0.25) {
            const dogrudanPay = adim.dp * (birlesik.top / beklenen);
            ekle(birlesik.map, birlesik.top, dogrudanPay);
            yedekDagit(adim.son, adim.dp - dogrudanPay);
          } else {
            ekle(birlesik.map, birlesik.top, adim.dp);
          }
          continue;
        }
        if (sonAralik.top > 1e-9) {
          const top = plato.top + sonAralik.top;
          const platoPay = Math.min(0.99, adim.dp * (plato.top / top));
          ekle(plato.map, plato.top, platoPay);
          const kalanDp = adim.dp - platoPay;
          const beklenen = ortUsdBirim * kalanDp;
          if (beklenen > 0 && sonAralik.top < beklenen * 0.25) {
            const dogrudanPay = kalanDp * (sonAralik.top / beklenen);
            ekle(sonAralik.map, sonAralik.top, dogrudanPay);
            yedekDagit(adim.son, kalanDp - dogrudanPay);
          } else {
            ekle(sonAralik.map, sonAralik.top, kalanDp);
          }
          continue;
        }
      }
    }
    let { map, top } = aralikPayi(adim.bas, adim.son);
    if (top <= 1e-9 && adim.bas > bas && adim.son - adim.bas <= 1800) {
      ({ map, top } = aralikPayi(Math.max(bas, adim.bas - 300), adim.son));
    }
    if (top <= 1e-9) {
      yedekDagit(adim.son, adim.dp);
      continue;
    }
    const beklenen = ortUsdBirim * adim.dp;
    if (beklenen > 0 && top < beklenen * 0.25) {
      const dogrudanPay = adim.dp * (top / beklenen);
      ekle(map, top, dogrudanPay);
      yedekDagit(adim.son, adim.dp - dogrudanPay);
    } else {
      ekle(map, top, adim.dp);
    }
  }
  const dagitilanTop = Object.values(byDevice).reduce((a, v) => a + v, 0);
  if (dagitilanTop > pct + 1e-9) {
    const olcek = pct / dagitilanTop;
    for (const k of Object.keys(byDevice)) byDevice[k] *= olcek;
  }
  const olcumT = son > 0 && son - sonPlatoT > SAAT ? sonPlatoT : sonArtisT;
  return { pct, byDevice, kayitsizPct: 0, sonArtisT: olcumT };
}

// Fable yüzdesi okumalarından (ham JSON satırları) temiz, monoton seriyi üretir.
// Düzeltme amaçlı daha düşük bir değer girildiyse önceki yüksek yazım hataları geriye dönük budanır;
// aynı değerin tekrar girilmesi zaman damgasını (ft) ileri kaydırmaz.
export function fableSerisiOlustur(rows, taban = 0) {
  const adaylar = [];
  for (const r of rows || []) {
    if (!r || !Number.isFinite(r.t) || r.t < (taban || 0)) continue;
    let f = null;
    if (r.ham && typeof r.ham === "object") f = r.ham;
    else if (typeof r.ham === "string") {
      try { f = JSON.parse(r.ham); } catch { continue; }
    }
    if (!f || typeof f !== "object") continue;
    const k = Object.keys(f).find((x) => /fable/i.test(x) && x.endsWith("used_percentage") && Number.isFinite(f[x]));
    if (!k) continue;
    const pct = Number(f[k]);
    if (!Number.isFinite(pct) || pct < 0 || pct > 100) continue;
    adaylar.push({ t: r.t, pct });
  }
  adaylar.sort((a, b) => a.t - b.t);
  const seri = [];
  for (const a of adaylar) {
    while (seri.length && seri[seri.length - 1].pct > a.pct + 1e-9) {
      seri.pop();
    }
    if (!seri.length || a.pct > seri[seri.length - 1].pct + 1e-9) {
      seri.push({ t: a.t, pct: a.pct });
    }
  }
  return seri;
}

// Fable payını yalnızca son elle giriş anına (ft) kadar kilitler; girişten sonra yapılan Fable harcamaları
// önceki kullanıcıların Fable yüzdesini sulandırmaz, ayrı olarak sonrasiByDevice / sonrasiUsd içinde raporlanır.
export function fableKotaPaylastir({ fseri = [], bas = 0, son = 0, dilimler = [] } = {}) {
  const aktifSeri = (fseri || [])
    .filter((p) => p && Number.isFinite(p.t) && Number.isFinite(p.pct) && (son <= 0 || p.t <= son))
    .sort((a, b) => a.t - b.t);

  const aralikTopla = (a, b) => {
    const byDevice = {};
    let toplam = 0;
    if (b <= a) return { byDevice, toplam };
    for (const s of dilimler || []) {
      const ov = Math.max(0, Math.min(s.t + s.sure, b) - Math.max(s.t, a));
      if (ov <= 0) continue;
      const u = s.usd * (ov / s.sure);
      if (u <= 0) continue;
      byDevice[s.device_id] = (byDevice[s.device_id] || 0) + u;
      toplam += u;
    }
    return { byDevice, toplam };
  };

  if (!aktifSeri.length) {
    const ust = son > bas ? son : bas;
    const bekleyen = aralikTopla(bas, ust);
    return {
      pct: null,
      ft: null,
      byDevice: {},
      sonrasiByDevice: bekleyen.byDevice,
      sonrasiUsd: bekleyen.toplam,
    };
  }

  const sonNokta = aktifSeri[aktifSeri.length - 1];
  const pay = kotaPaylastir({
    seri: aktifSeri,
    pct: sonNokta.pct,
    setAt: sonNokta.t,
    elle: false,
    bas,
    son: sonNokta.t,
    dilimler,
  });
  const sonrasi = son > sonNokta.t ? aralikTopla(sonNokta.t, son) : { byDevice: {}, toplam: 0 };
  return {
    pct: sonNokta.pct,
    ft: sonNokta.t,
    byDevice: pay ? pay.byDevice : {},
    sonrasiByDevice: sonrasi.byDevice,
    sonrasiUsd: sonrasi.toplam,
  };
}
