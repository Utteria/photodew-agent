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

const AGENT_REPO = 'Utteria/photodew-agent';
const AGENT_ASSETS = [
  'PhotoDew-Agent-macos-arm64.dmg',
  'PhotoDew-Agent-macos-amd64.dmg',
  'PhotoDew-Agent-macos-arm64.tar.gz',
  'PhotoDew-Agent-macos-amd64.tar.gz',
  'PhotoDew-Agent-windows-amd64-setup.exe',
  'PhotoDew-Agent-windows-arm64-setup.exe',
  'PhotoDew-Agent-windows-amd64-portable.zip',
  'PhotoDew-Agent-windows-arm64-portable.zip',
  'PhotoDew-Agent-linux-amd64.tar.gz',
  'PhotoDew-Agent-linux-arm64.tar.gz',
  'PhotoDew-Agent-linux-amd64.deb',
  'PhotoDew-Agent-linux-arm64.deb',
  'SHA256SUMS.txt',
];
const UPSTREAM_MODELS = {
  'u2netp.onnx': 'https://mltest.utteria.com/models/u2netp.onnx',
  'silueta.onnx': 'https://mltest.utteria.com/models/silueta.onnx',
};

let memLatestTag = null;
let memLatestTagAt = 0;

async function resolveLatestAgentTag(env) {
  const now = Date.now();
  if (memLatestTag && now - memLatestTagAt < 2 * 60 * 1000) {
    return memLatestTag;
  }
  try {
    const res = await fetch(`https://github.com/${AGENT_REPO}/releases/latest`, {
      redirect: 'manual',
      headers: { 'User-Agent': 'PhotoDew-R2-Mirror/1.0' },
    });
    const loc = res.headers.get('Location') || '';
    const m = loc.match(/\/releases\/tag\/(v\d+\.\d+\.\d+)/);
    if (m) {
      memLatestTag = m[1];
      memLatestTagAt = now;
      await env.FONTS_BUCKET.put('agent/latest-tag.txt', memLatestTag, {
        httpMetadata: { contentType: 'text/plain; charset=utf-8' },
      });
      return memLatestTag;
    }
  } catch {
    // Fall through to R2 backup
  }
  const saved = await env.FONTS_BUCKET.get('agent/latest-tag.txt');
  if (saved) {
    const tag = (await saved.text()).trim();
    if (/^v\d+\.\d+\.\d+$/.test(tag)) {
      memLatestTag = tag;
      memLatestTagAt = now;
      return tag;
    }
  }
  return null;
}

function contentTypeForReleaseFile(filename) {
  const lower = filename.toLowerCase();
  if (lower.endsWith('.dmg')) return 'application/x-apple-diskimage';
  if (lower.endsWith('.exe')) return 'application/vnd.microsoft.portable-executable';
  if (lower.endsWith('.zip')) return 'application/zip';
  if (lower.endsWith('.tar.gz')) return 'application/gzip';
  if (lower.endsWith('.deb')) return 'application/vnd.debian.binary-package';
  if (lower.endsWith('.txt')) return 'text/plain; charset=utf-8';
  return 'application/octet-stream';
}

async function handleAgentLatestJson(env, origin) {
  const tag = await resolveLatestAgentTag(env);
  if (!tag) return respond('Latest release unavailable', 502);
  const version = tag.replace(/^v/, '');
  const payload = {
    tag_name: tag,
    version,
    html_url: `https://github.com/${AGENT_REPO}/releases/tag/${tag}`,
    base_url: `${origin}/agent/releases/${tag}`,
    assets: AGENT_ASSETS.map((name) => ({
      name,
      browser_download_url: `${origin}/agent/releases/${tag}/${name}`,
    })),
  };
  return respond(JSON.stringify(payload, null, 2), 200, {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'public, max-age=120',
  });
}

async function handleAgentReleaseAsset(request, env, tag, filename) {
  if (!/^v\d+\.\d+\.\d+$/.test(tag)) return respond('Invalid tag', 400);
  if (!/^(PhotoDew-Agent-[a-zA-Z0-9._-]+\.(dmg|exe|zip|tar\.gz|deb)|SHA256SUMS\.txt)$/.test(filename)) {
    return respond('Invalid release asset', 400);
  }
  const r2Key = `agent/releases/${tag}/${filename}`;
  const ct = contentTypeForReleaseFile(filename);

  if (request.method === 'HEAD') {
    const head = await env.FONTS_BUCKET.head(r2Key);
    if (head) {
      return respond(null, 200, {
        'Content-Type': head.httpMetadata?.contentType || ct,
        'Content-Length': String(head.size),
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Cache': 'HIT',
      });
    }
  } else {
    const cached = await env.FONTS_BUCKET.get(r2Key);
    if (cached) {
      return respond(cached.body, 200, {
        'Content-Type': cached.httpMetadata?.contentType || ct,
        'Content-Length': String(cached.size),
        'Content-Disposition': filename === 'SHA256SUMS.txt' ? 'inline' : `attachment; filename="${filename}"`,
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Cache': 'HIT',
      });
    }
  }

  const upstream = `https://github.com/${AGENT_REPO}/releases/download/${tag}/${filename}`;
  const upRes = await fetch(upstream, {
    headers: { 'User-Agent': 'PhotoDew-R2-Mirror/1.0' },
  });
  if (!upRes.ok) return respond('Release asset not found upstream', upRes.status === 404 ? 404 : 502);
  const buf = await upRes.arrayBuffer();

  await env.FONTS_BUCKET.put(r2Key, buf, {
    httpMetadata: { contentType: ct, cacheControl: 'public, max-age=31536000, immutable' },
    customMetadata: { tag, filename },
  });

  return respond(request.method === 'HEAD' ? null : buf, 200, {
    'Content-Type': ct,
    'Content-Length': String(buf.byteLength),
    'Content-Disposition': filename === 'SHA256SUMS.txt' ? 'inline' : `attachment; filename="${filename}"`,
    'Cache-Control': 'public, max-age=31536000, immutable',
    'X-Cache': 'MISS',
  });
}

async function handleModelDownload(request, env, filename) {
  if (!/^[a-z0-9._-]+\.onnx$/.test(filename)) {
    return respond('Invalid model filename', 400);
  }
  const r2Key = `models/${filename}`;

  if (request.method === 'HEAD') {
    const head = await env.FONTS_BUCKET.head(r2Key);
    if (head) {
      return respond(null, 200, {
        'Content-Type': 'application/octet-stream',
        'Content-Length': String(head.size),
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Cache': 'HIT',
      });
    }
  } else {
    const cached = await env.FONTS_BUCKET.get(r2Key);
    if (cached) {
      return respond(cached.body, 200, {
        'Content-Type': 'application/octet-stream',
        'Content-Length': String(cached.size),
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Cache': 'HIT',
      });
    }
  }

  const upstream = UPSTREAM_MODELS[filename];
  if (!upstream) return respond('Model not found', 404);

  const upRes = await fetch(upstream, {
    headers: { 'User-Agent': 'PhotoDew-R2-Mirror/1.0' },
  });
  if (!upRes.ok) return respond('Upstream model download failed', 502);
  const buf = await upRes.arrayBuffer();

  await env.FONTS_BUCKET.put(r2Key, buf, {
    httpMetadata: { contentType: 'application/octet-stream', cacheControl: 'public, max-age=31536000, immutable' },
    customMetadata: { filename },
  });

  return respond(request.method === 'HEAD' ? null : buf, 200, {
    'Content-Type': 'application/octet-stream',
    'Content-Length': String(buf.byteLength),
    'Cache-Control': 'public, max-age=31536000, immutable',
    'X-Cache': 'MISS',
  });
}

async function handleRuntimeDownload(request, env, version, filename) {
  if (!/^v1\.\d+\.\d+$/.test(version)) return respond('Invalid runtime version', 400);
  if (!/^onnxruntime-(osx|linux|win)-[a-z0-9_]+-1\.\d+\.\d+\.(tgz|zip)$/.test(filename)) {
    return respond('Invalid runtime archive', 400);
  }
  const r2Key = `runtime/${version}/${filename}`;
  const ct = filename.endsWith('.zip') ? 'application/zip' : 'application/gzip';

  if (request.method === 'HEAD') {
    const head = await env.FONTS_BUCKET.head(r2Key);
    if (head) {
      return respond(null, 200, {
        'Content-Type': ct,
        'Content-Length': String(head.size),
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Cache': 'HIT',
      });
    }
  } else {
    const cached = await env.FONTS_BUCKET.get(r2Key);
    if (cached) {
      return respond(cached.body, 200, {
        'Content-Type': ct,
        'Content-Length': String(cached.size),
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Cache': 'HIT',
      });
    }
  }

  const upstream = `https://github.com/microsoft/onnxruntime/releases/download/${version}/${filename}`;
  const upRes = await fetch(upstream, {
    headers: { 'User-Agent': 'PhotoDew-R2-Mirror/1.0' },
  });
  if (!upRes.ok) return respond('Upstream runtime download failed', upRes.status === 404 ? 404 : 502);
  const buf = await upRes.arrayBuffer();

  await env.FONTS_BUCKET.put(r2Key, buf, {
    httpMetadata: { contentType: ct, cacheControl: 'public, max-age=31536000, immutable' },
    customMetadata: { version, filename },
  });

  return respond(request.method === 'HEAD' ? null : buf, 200, {
    'Content-Type': ct,
    'Content-Length': String(buf.byteLength),
    'Cache-Control': 'public, max-age=31536000, immutable',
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
      return respond(JSON.stringify({ ok: true, service: 'photodew-cdn-mirror', version: 4 }), 200, {
        'Content-Type': 'application/json; charset=utf-8',
      });
    }

    if (path === '/agent/latest.json') {
      return handleAgentLatestJson(env, url.origin);
    }

    const latestFileMatch = path.match(/^\/agent\/latest\/([^/]+)$/);
    if (latestFileMatch) {
      const tag = await resolveLatestAgentTag(env);
      if (!tag) return respond('Latest release unavailable', 502);
      return Response.redirect(`${url.origin}/agent/releases/${tag}/${latestFileMatch[1]}`, 302);
    }

    const releaseAssetMatch = path.match(/^\/agent\/releases\/([^/]+)\/([^/]+)$/);
    if (releaseAssetMatch) {
      return handleAgentReleaseAsset(request, env, releaseAssetMatch[1], releaseAssetMatch[2]);
    }

    const modelMatch = path.match(/^\/models\/([^/]+)$/);
    if (modelMatch) {
      return handleModelDownload(request, env, modelMatch[1]);
    }

    const runtimeMatch = path.match(/^\/runtime\/([^/]+)\/([^/]+)$/);
    if (runtimeMatch) {
      return handleRuntimeDownload(request, env, runtimeMatch[1], runtimeMatch[2]);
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

    const specimenMatch = path.match(/^\/specimens\/([a-z0-9-]+)\.png$/);
    if (specimenMatch) {
      const obj = await env.FONTS_BUCKET.get(`specimens/${specimenMatch[1]}.png`);
      if (!obj) return respond('Specimen not found', 404);
      return respond(obj.body, 200, {
        'Content-Type': 'image/png',
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Cache': 'HIT',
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
