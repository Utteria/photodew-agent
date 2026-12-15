// SPDX-License-Identifier: MIT
// Cloudflare Worker + R2 Read-Through Global Multi-Source Font Mirror for fonts.photodew.com
// Supports:
//   - Google Fonts (1,995+ open-source fonts)
//   - Fontsource Independent Open-Source Foundries (260+ fonts: Velvetyne, Collletttivo, League, SIL, etc.)
//   - Direct GitHub Releases Open-Source Superstars (LXGW WenKai, Smiley Sans, Pretendard, Wanted Sans, etc.)
//   - Cloud-updated Tier-2 Official Commercial-Free Directory (/official.json)

const CORS_HEADERS = {
  'Access-Control-Allow-Origin': '*',
  'Access-Control-Allow-Methods': 'GET, HEAD, OPTIONS',
  'Access-Control-Allow-Headers': 'Content-Type',
  'Access-Control-Expose-Headers': 'X-Font-SHA256, X-Cache',
};

const MODERN_UA =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36';
const LEGACY_UA = 'Mozilla/5.0';

let memCatalog = null;
let memCatalogAt = 0;

async function sha256Hex(buffer) {
  const digest = await crypto.subtle.digest('SHA-256', buffer);
  return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('');
}

function respond(body, status = 200, extraHeaders = {}) {
  return new Response(body, {
    status,
    headers: { ...CORS_HEADERS, ...extraHeaders },
  });
}

async function resolveCatalogEntry(env, id) {
  const now = Date.now();
  if (!memCatalog || now - memCatalogAt > 5 * 60 * 1000) {
    const obj = await env.FONTS_BUCKET.get('catalog.json');
    if (!obj) return null;
    memCatalog = await obj.json();
    memCatalogAt = now;
  }
  return (memCatalog.fonts || []).find((f) => f.id === id) || null;
}

function extractWoff2Url(css) {
  const withFormat = css.match(/url\((https:\/\/fonts\.gstatic\.com\/[^)]+)\)\s*format\(['"]woff2['"]\)/);
  if (withFormat) return withFormat[1];
  const withExt = css.match(/url\((https:\/\/fonts\.gstatic\.com\/[^)]+\.woff2)\)/);
  if (withExt) return withExt[1];
  const generic = css.match(/url\((https:\/\/fonts\.gstatic\.com\/[^)]+)\)/);
  return generic ? generic[1] : null;
}

function extractTtfUrl(css) {
  const withExt = css.match(/url\((https:\/\/fonts\.gstatic\.com\/[^)]+\.(?:ttf|otf))\)/);
  if (withExt) return withExt[1];
  const withFormat = css.match(/url\((https:\/\/fonts\.gstatic\.com\/[^)]+)\)\s*format\(['"](?:truetype|opentype)['"]\)/);
  if (withFormat) return withFormat[1];
  const generic = css.match(/url\((https:\/\/fonts\.gstatic\.com\/[^)]+)\)/);
  return generic ? generic[1] : null;
}

async function fetchGoogleCss(family, weight, sampleText, ua) {
  const attempts = [];
  if (weight) {
    attempts.push({ spec: `${family}:wght@${weight}`, text: sampleText });
  }
  attempts.push({ spec: family, text: sampleText });
  if (sampleText) {
    if (weight) attempts.push({ spec: `${family}:wght@${weight}`, text: '' });
    attempts.push({ spec: family, text: '' });
  }

  for (const att of attempts) {
    const cssUrl = new URL('https://fonts.googleapis.com/css2');
    cssUrl.searchParams.set('family', att.spec);
    if (att.text) cssUrl.searchParams.set('text', att.text);
    const res = await fetch(cssUrl.toString(), { headers: { 'User-Agent': ua } });
    if (!res.ok) continue;
    const css = await res.text();
    if (css.includes('fonts.gstatic.com/')) {
      return css;
    }
  }
  return null;
}

function pickWeight(entry, requested) {
  const weights = Array.isArray(entry?.weights) && entry.weights.length > 0 ? entry.weights.map(String) : ['400'];
  if (requested && weights.includes(requested)) return requested;
  if (weights.includes('400')) return '400';
  return weights[0];
}

function contentTypeForUrl(u, fallback = 'font/ttf') {
  const lower = String(u || '').toLowerCase();
  if (lower.endsWith('.woff2')) return 'font/woff2';
  if (lower.endsWith('.otf')) return 'font/otf';
  if (lower.endsWith('.ttf')) return 'font/ttf';
  return fallback;
}

async function resolveFontsourceUrls(id, requestedWeight, preferredSubset) {
  const res = await fetch(`https://api.fontsource.org/v1/fonts/${encodeURIComponent(id)}`);
  if (!res.ok) return null;
  const meta = await res.json();
  const variants = meta.variants || {};
  const availWeights = Object.keys(variants);
  if (availWeights.length === 0) return null;
  const weightKey =
    (requestedWeight && variants[requestedWeight] ? requestedWeight : null) ||
    (variants['400'] ? '400' : availWeights[0]);
  const styles = variants[weightKey] || {};
  const subsetMap = styles.normal || Object.values(styles)[0] || {};
  const subsetKey =
    (preferredSubset && subsetMap[preferredSubset] ? preferredSubset : null) ||
    (meta.defSubset && subsetMap[meta.defSubset] ? meta.defSubset : null) ||
    (subsetMap.latin ? 'latin' : Object.keys(subsetMap)[0]);
  if (!subsetKey || !subsetMap[subsetKey]?.url) return null;
  return subsetMap[subsetKey].url;
}

// Fixed specimen samples per writing system — strictly bounded R2 cache (no arbitrary text= abuse).
const FIXED_SPECIMENS = {
  all: 'The quick brown fox jumps over the lazy dog · 0123456789',
  latin: 'The quick brown fox jumps over the lazy dog · 0123456789',
  'chinese-sc': '永字八法 · 本地纯手工精修，创造清晰动人的视觉作品 2026',
  'chinese-tc': '永字八法 · 本地純手工精修，創造清晰動人的視覺作品 2026',
  japanese: 'いろはにほへと ちりぬるを · 美しいタイポグラフィ 2026',
  korean: '다람쥐 헌 쳇바퀴에 타고파 · 선명하고 아름다운 타이포그래피 2026',
  cyrillic: 'Съешь же ещё этих мягких французских булок · 0123456789',
  arabic: 'أبجد هوز حطي كلمن سعفص قرشت · تصميم احترافي 2026',
  indic: 'सभी मनुष्यों को गौरव और अधिकारों के मामले में जन्मजात स्वतंत्रता',
  thai: 'เป็นมนุษย์สุดประเสริฐเลิศคุณค่า · ออกแบบกราฟิก 2026',
  vietnamese: 'Chỉnh sửa ảnh chuyên nghiệp ngay trên máy tính · 2026',
  greek: 'Ξεσκεπάζω την ψυχοφθόρα βδελυγμία · 0123456789',
  hebrew: 'דג סקרן שט בים מאוכזב ולפתע מצא חברה · 2026',
};

async function handlePreviewWoff2(env, id, url) {
  const entry = await resolveCatalogEntry(env, id);
  const family = url.searchParams.get('family') || entry?.family || '';
  const weightParam = url.searchParams.get('weight') || '';
  const rawScript = (url.searchParams.get('script') || 'latin').toLowerCase();
  const scriptKey = Object.prototype.hasOwnProperty.call(FIXED_SPECIMENS, rawScript) ? rawScript : 'latin';
  const sampleText = FIXED_SPECIMENS[scriptKey];
  if (!family && !entry) return respond('Font not found', 404);

  const source = entry?.source || 'google';
  const prefWeight = pickWeight(entry, /^[1-9]00$/.test(weightParam) ? weightParam : '');

  // Source 2: Fontsource independent open-source foundries (exact URL via Fontsource detail API)
  if (source === 'fontsource') {
    const subset = entry.defSubset || 'latin';
    const r2Key = `previews/${id}/fs-${subset}-${prefWeight}.woff2`;
    const cached = await env.FONTS_BUCKET.get(r2Key);
    if (cached) {
      return respond(cached.body, 200, {
        'Content-Type': 'font/woff2',
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Cache': 'HIT',
      });
    }
    const urls = await resolveFontsourceUrls(id, prefWeight, subset);
    const upstream = urls?.woff2 || urls?.woff || urls?.ttf;
    if (!upstream) return respond('Upstream Fontsource preview unavailable', 502);
    const fontRes = await fetch(upstream);
    if (!fontRes.ok) return respond('Upstream Fontsource preview fetch failed', 502);
    const buf = await fontRes.arrayBuffer();
    const ct = contentTypeForUrl(upstream, 'font/woff2');
    await env.FONTS_BUCKET.put(r2Key, buf, {
      httpMetadata: { contentType: ct, cacheControl: 'public, max-age=31536000, immutable' },
    });
    return respond(buf, 200, {
      'Content-Type': ct,
      'Cache-Control': 'public, max-age=31536000, immutable',
      'X-Cache': 'MISS',
    });
  }

  // Source 3: Direct GitHub Releases open-source superstars (cached TTF/OTF preview)
  if (source === 'direct' && entry?.files) {
    const fileUrl = entry.files[prefWeight] || Object.values(entry.files)[0];
    if (!fileUrl) return respond('No direct preview file', 404);
    const ct = contentTypeForUrl(fileUrl, 'font/ttf');
    const r2Key = `ttf/${id}/${prefWeight}.ttf`;
    const cached = await env.FONTS_BUCKET.get(r2Key);
    if (cached) {
      return respond(cached.body, 200, {
        'Content-Type': cached.httpMetadata?.contentType || ct,
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Cache': 'HIT',
      });
    }
    const fontRes = await fetch(fileUrl);
    if (!fontRes.ok) return respond('Upstream direct preview unavailable', 502);
    const buf = await fontRes.arrayBuffer();
    const sha = await sha256Hex(buf);
    await env.FONTS_BUCKET.put(r2Key, buf, {
      httpMetadata: { contentType: ct, cacheControl: 'public, max-age=31536000, immutable' },
      customMetadata: { sha256: sha, family, weight: prefWeight },
    });
    return respond(buf, 200, {
      'Content-Type': ct,
      'Cache-Control': 'public, max-age=31536000, immutable',
      'X-Cache': 'MISS',
    });
  }

  // Source 1: Google Fonts CSS2 fixed-specimen woff2 subset (strictly bounded R2 keys)
  const r2Key = `previews/${id}/s-${scriptKey}.woff2`;

  const cached = await env.FONTS_BUCKET.get(r2Key);
  if (cached) {
    return respond(cached.body, 200, {
      'Content-Type': 'font/woff2',
      'Cache-Control': 'public, max-age=31536000, immutable',
      'X-Cache': 'HIT',
    });
  }

  let css = await fetchGoogleCss(family, prefWeight, sampleText, MODERN_UA);
  if (!css && entry && Array.isArray(entry.weights) && entry.weights.length > 0) {
    const firstW = String(entry.weights[0]);
    if (firstW !== prefWeight) {
      css = await fetchGoogleCss(family, firstW, sampleText, MODERN_UA);
    }
  }
  if (!css) return respond('Upstream preview unavailable', 502);
  const fontUrl = extractWoff2Url(css);
  if (!fontUrl) return respond('No woff2 preview found', 404);

  const fontRes = await fetch(fontUrl);
  if (!fontRes.ok) return respond('Upstream font fetch failed', 502);
  const buf = await fontRes.arrayBuffer();

  await env.FONTS_BUCKET.put(r2Key, buf, {
    httpMetadata: { contentType: 'font/woff2', cacheControl: 'public, max-age=31536000, immutable' },
  });

  return respond(buf, 200, {
    'Content-Type': 'font/woff2',
    'Cache-Control': 'public, max-age=31536000, immutable',
    'X-Cache': 'MISS',
  });
}

async function handleDownloadTtf(env, id, weight, url) {
  const entry = await resolveCatalogEntry(env, id);
  const family = url.searchParams.get('family') || entry?.family || '';
  if (!family && !entry) return respond('Font not found', 404);

  const safeWeight = /^[1-9]00$/.test(weight) ? weight : '400';
  const r2Key = `ttf/${id}/${safeWeight}.ttf`;

  const cached = await env.FONTS_BUCKET.get(r2Key);
  if (cached) {
    return respond(cached.body, 200, {
      'Content-Type': cached.httpMetadata?.contentType || 'font/ttf',
      'Cache-Control': 'public, max-age=31536000, immutable',
      'X-Font-SHA256': cached.customMetadata?.sha256 || '',
      'X-Cache': 'HIT',
    });
  }

  const source = entry?.source || 'google';
  let fontUrl = null;

  if (source === 'fontsource') {
    const subset = entry.defSubset || 'latin';
    const w = pickWeight(entry, safeWeight);
    const urls = await resolveFontsourceUrls(id, w, subset);
    fontUrl = urls?.ttf || null;
  } else if (source === 'direct' && entry?.files) {
    fontUrl = entry.files[safeWeight] || entry.files[pickWeight(entry, safeWeight)] || Object.values(entry.files)[0];
  } else {
    const css = await fetchGoogleCss(family, safeWeight, '', LEGACY_UA);
    if (!css) return respond('Upstream TTF unavailable', 502);
    fontUrl = extractTtfUrl(css);
  }

  if (!fontUrl) return respond('No installable font found', 404);

  const fontRes = await fetch(fontUrl);
  if (!fontRes.ok) return respond('Upstream font download failed', 502);
  const buf = await fontRes.arrayBuffer();
  const sha = await sha256Hex(buf);
  const ct = contentTypeForUrl(fontUrl, 'font/ttf');

  await env.FONTS_BUCKET.put(r2Key, buf, {
    httpMetadata: { contentType: ct, cacheControl: 'public, max-age=31536000, immutable' },
    customMetadata: { sha256: sha, family, weight: safeWeight },
  });

  return respond(buf, 200, {
    'Content-Type': ct,
    'Cache-Control': 'public, max-age=31536000, immutable',
    'X-Font-SHA256': sha,
    'X-Cache': 'MISS',
  });
}

export default {
  async fetch(request, env) {
    if (request.method === 'OPTIONS') {
      return respond(null, 204);
    }
    if (request.method !== 'GET' && request.method !== 'HEAD') {
      return respond('Method not allowed', 405);
    }

    const url = new URL(request.url);
    const path = url.pathname;

    if (path === '/' || path === '/health') {
      return respond(JSON.stringify({ ok: true, service: 'photodew-fonts-mirror', version: 2 }), 200, {
        'Content-Type': 'application/json; charset=utf-8',
      });
    }

    if (path === '/catalog.json') {
      const obj = await env.FONTS_BUCKET.get('catalog.json');
      if (!obj) return respond('Catalog not synced yet', 503);
      return respond(obj.body, 200, {
        'Content-Type': 'application/json; charset=utf-8',
        'Cache-Control': 'public, max-age=1800',
      });
    }

    if (path === '/official.json') {
      const obj = await env.FONTS_BUCKET.get('official.json');
      if (!obj) return respond('Official directory not synced yet', 503);
      return respond(obj.body, 200, {
        'Content-Type': 'application/json; charset=utf-8',
        'Cache-Control': 'public, max-age=1800',
      });
    }

    const previewMatch = path.match(/^\/preview\/([a-z0-9-]+)\.woff2$/);
    if (previewMatch) {
      return handlePreviewWoff2(env, previewMatch[1], url);
    }

    const downloadMatch = path.match(/^\/download\/([a-z0-9-]+)\/([1-9]00)\.ttf$/);
    if (downloadMatch) {
      return handleDownloadTtf(env, downloadMatch[1], downloadMatch[2], url);
    }

    return respond('Not found', 404);
  },
};
