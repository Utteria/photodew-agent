// SPDX-License-Identifier: MIT
// Cloudflare Worker + R2 Read-Through Global Font Mirror for fonts.photodew.com

const CORS_HEADERS = {
  'Access-Control-Allow-Origin': '*',
  'Access-Control-Allow-Methods': 'GET, HEAD, OPTIONS',
  'Access-Control-Allow-Headers': 'Content-Type',
  'Access-Control-Expose-Headers': 'X-Font-SHA256, X-Cache',
};

const MODERN_UA =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36';
const LEGACY_UA = 'Mozilla/5.0';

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

async function resolveCatalogFamily(env, id) {
  const obj = await env.FONTS_BUCKET.get('catalog.json');
  if (!obj) return null;
  const catalog = await obj.json();
  return (catalog.fonts || []).find((f) => f.id === id) || null;
}

async function handlePreviewWoff2(env, id, url) {
  const familyParam = url.searchParams.get('family') || '';
  const sampleText = (url.searchParams.get('text') || '').slice(0, 80);
  let family = familyParam;
  if (!family) {
    const entry = await resolveCatalogFamily(env, id);
    if (!entry) return respond('Font not found', 404);
    family = entry.family;
  }

  const textKey = sampleText ? await sha256Hex(new TextEncoder().encode(sampleText)) : 'default';
  const r2Key = `previews/${id}/${textKey.slice(0, 16)}.woff2`;

  const cached = await env.FONTS_BUCKET.get(r2Key);
  if (cached) {
    return respond(cached.body, 200, {
      'Content-Type': 'font/woff2',
      'Cache-Control': 'public, max-age=31536000, immutable',
      'X-Cache': 'HIT',
    });
  }

  const cssUrl = new URL('https://fonts.googleapis.com/css2');
  cssUrl.searchParams.set('family', `${family}:wght@400`);
  if (sampleText) cssUrl.searchParams.set('text', sampleText);

  const cssRes = await fetch(cssUrl.toString(), { headers: { 'User-Agent': MODERN_UA } });
  if (!cssRes.ok) return respond('Upstream preview unavailable', 502);
  const css = await cssRes.text();
  const match = css.match(/url\((https:\/\/fonts\.gstatic\.com\/[^)]+\.woff2)\)/);
  if (!match) return respond('No woff2 preview found', 404);

  const fontRes = await fetch(match[1]);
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
  const familyParam = url.searchParams.get('family') || '';
  let family = familyParam;
  if (!family) {
    const entry = await resolveCatalogFamily(env, id);
    if (!entry) return respond('Font not found', 404);
    family = entry.family;
  }

  const safeWeight = /^[1-9]00$/.test(weight) ? weight : '400';
  const r2Key = `ttf/${id}/${safeWeight}.ttf`;

  const cached = await env.FONTS_BUCKET.get(r2Key);
  if (cached) {
    return respond(cached.body, 200, {
      'Content-Type': 'font/ttf',
      'Cache-Control': 'public, max-age=31536000, immutable',
      'X-Font-SHA256': cached.customMetadata?.sha256 || '',
      'X-Cache': 'HIT',
    });
  }

  const cssUrl = new URL('https://fonts.googleapis.com/css2');
  cssUrl.searchParams.set('family', `${family}:wght@${safeWeight}`);

  const cssRes = await fetch(cssUrl.toString(), { headers: { 'User-Agent': LEGACY_UA } });
  if (!cssRes.ok) return respond('Upstream TTF unavailable', 502);
  const css = await cssRes.text();
  const match = css.match(/url\((https:\/\/fonts\.gstatic\.com\/[^)]+\.(?:ttf|otf))\)/);
  if (!match) return respond('No installable TTF found', 404);

  const fontRes = await fetch(match[1]);
  if (!fontRes.ok) return respond('Upstream TTF download failed', 502);
  const buf = await fontRes.arrayBuffer();
  const sha = await sha256Hex(buf);

  await env.FONTS_BUCKET.put(r2Key, buf, {
    httpMetadata: { contentType: 'font/ttf', cacheControl: 'public, max-age=31536000, immutable' },
    customMetadata: { sha256: sha, family, weight: safeWeight },
  });

  return respond(buf, 200, {
    'Content-Type': 'font/ttf',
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
      return respond(JSON.stringify({ ok: true, service: 'photodew-fonts-mirror' }), 200, {
        'Content-Type': 'application/json; charset=utf-8',
      });
    }

    if (path === '/catalog.json') {
      const obj = await env.FONTS_BUCKET.get('catalog.json');
      if (!obj) return respond('Catalog not synced yet', 503);
      return respond(obj.body, 200, {
        'Content-Type': 'application/json; charset=utf-8',
        'Cache-Control': 'public, max-age=3600',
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
