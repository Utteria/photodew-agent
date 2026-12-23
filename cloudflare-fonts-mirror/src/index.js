// SPDX-License-Identifier: MIT
// Cloudflare Worker + R2 Read-Through Global Multi-Source Mirror for
// fonts.photodew.com and downloads.photodew.com
// Supports:
//   - Google Fonts (1,995+ open-source Tier-1 fonts)
//   - Fontsource Independent Open-Source Foundries (260+ Tier-1 fonts)
//   - Direct GitHub Releases Open-Source Superstars (Tier-1 fonts)
//   - Cloud-updated Tier-2 Official Commercial-Free Directory (/official.json — metadata only)
//   - Verified Agent Releases (/agent/releases/*), Pinned ONNX Models (/models/*),
//     and Pinned ONNX Runtime Archives (/runtime/*)

const CORS_HEADERS = {
  'Access-Control-Allow-Origin': '*',
  'Access-Control-Allow-Methods': 'GET, HEAD, OPTIONS',
  'Access-Control-Allow-Headers': 'Content-Type, Range',
  'Access-Control-Expose-Headers': 'X-Font-SHA256, X-Content-SHA256, X-Cache, Content-Length, Content-Range, Accept-Ranges',
};

const MODERN_UA =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36';
const LEGACY_UA = 'Mozilla/5.0';

export const CANONICAL_CACHE_ORIGIN = 'https://fonts.photodew.com';
export const MAX_EDGE_CACHE_BYTES = 32 * 1024 * 1024; // 32 MiB
export const MAX_FONT_BYTES = 32 * 1024 * 1024; // 32 MiB
export const MAX_R2_OBJECT_BYTES = 200 * 1024 * 1024; // 200 MiB
export const MIN_MULTIPART_PART_BYTES = 5 * 1024 * 1024; // 5 MiB (Cloudflare R2 minimum for non-final parts)
export const DEFAULT_MULTIPART_PART_BYTES = 8 * 1024 * 1024; // 8 MiB

const SHA256_HEX_RE = /^[0-9a-f]{64}$/;
const ALLOWED_TIER1_LICENSES = new Set(['OFL-1.1', 'Apache-2.0', 'MIT', 'UFL-1.0', 'CC0-1.0']);

// Pure-JS FIPS 180-4 incremental SHA-256 (zero external dependencies).
const SHA256_K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

export class StreamingSha256 {
  constructor() {
    this._h0 = 0x6a09e667;
    this._h1 = 0xbb67ae85;
    this._h2 = 0x3c6ef372;
    this._h3 = 0xa54ff53a;
    this._h4 = 0x510e527f;
    this._h5 = 0x9b05688c;
    this._h6 = 0x1f83d9ab;
    this._h7 = 0x5be0cd19;
    this._block = new Uint8Array(64);
    this._blockLen = 0;
    this._w = new Uint32Array(64);
    this._totalBytes = 0;
    this._finalized = false;
  }

  _compress(buf, offset) {
    const w = this._w;
    for (let i = 0; i < 16; i += 1) {
      const p = offset + (i << 2);
      w[i] = ((buf[p] << 24) | (buf[p + 1] << 16) | (buf[p + 2] << 8) | buf[p + 3]) >>> 0;
    }
    for (let i = 16; i < 64; i += 1) {
      const w15 = w[i - 15];
      const s0 = ((w15 >>> 7) | (w15 << 25)) ^ ((w15 >>> 18) | (w15 << 14)) ^ (w15 >>> 3);
      const w2 = w[i - 2];
      const s1 = ((w2 >>> 17) | (w2 << 15)) ^ ((w2 >>> 19) | (w2 << 13)) ^ (w2 >>> 10);
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
    }

    let a = this._h0;
    let b = this._h1;
    let c = this._h2;
    let d = this._h3;
    let e = this._h4;
    let f = this._h5;
    let g = this._h6;
    let h = this._h7;

    for (let i = 0; i < 64; i += 1) {
      const S1 = ((e >>> 6) | (e << 26)) ^ ((e >>> 11) | (e << 21)) ^ ((e >>> 25) | (e << 7));
      const ch = (e & f) ^ (~e & g);
      const temp1 = (h + S1 + ch + SHA256_K[i] + w[i]) >>> 0;
      const S0 = ((a >>> 2) | (a << 30)) ^ ((a >>> 13) | (a << 19)) ^ ((a >>> 22) | (a << 10));
      const maj = (a & b) ^ (a & c) ^ (b & c);
      const temp2 = (S0 + maj) >>> 0;

      h = g;
      g = f;
      f = e;
      e = (d + temp1) >>> 0;
      d = c;
      c = b;
      b = a;
      a = (temp1 + temp2) >>> 0;
    }

    this._h0 = (this._h0 + a) >>> 0;
    this._h1 = (this._h1 + b) >>> 0;
    this._h2 = (this._h2 + c) >>> 0;
    this._h3 = (this._h3 + d) >>> 0;
    this._h4 = (this._h4 + e) >>> 0;
    this._h5 = (this._h5 + f) >>> 0;
    this._h6 = (this._h6 + g) >>> 0;
    this._h7 = (this._h7 + h) >>> 0;
  }

  update(chunk) {
    if (this._finalized) {
      throw new Error('StreamingSha256 cannot be updated after digestHex()');
    }
    const data = chunk instanceof Uint8Array ? chunk : new Uint8Array(chunk);
    const len = data.byteLength;
    if (len === 0) return this;

    this._totalBytes += len;
    let offset = 0;

    if (this._blockLen > 0) {
      const need = 64 - this._blockLen;
      if (len < need) {
        this._block.set(data, this._blockLen);
        this._blockLen += len;
        return this;
      }
      this._block.set(data.subarray(0, need), this._blockLen);
      this._compress(this._block, 0);
      this._blockLen = 0;
      offset = need;
    }

    while (offset + 64 <= len) {
      this._compress(data, offset);
      offset += 64;
    }

    if (offset < len) {
      const rem = len - offset;
      this._block.set(data.subarray(offset), 0);
      this._blockLen = rem;
    }
    return this;
  }

  digestHex() {
    if (!this._finalized) {
      this._finalized = true;
      const bitLen = BigInt(this._totalBytes) * 8n;
      this._block[this._blockLen] = 0x80;
      this._blockLen += 1;

      if (this._blockLen > 56) {
        this._block.fill(0, this._blockLen, 64);
        this._compress(this._block, 0);
        this._blockLen = 0;
      }
      this._block.fill(0, this._blockLen, 56);

      const view = new DataView(this._block.buffer, this._block.byteOffset, 64);
      view.setUint32(56, Number((bitLen >> 32n) & 0xffffffffn), false);
      view.setUint32(60, Number(bitLen & 0xffffffffn), false);
      this._compress(this._block, 0);
    }

    const words = [this._h0, this._h1, this._h2, this._h3, this._h4, this._h5, this._h6, this._h7];
    return words.map((w) => w.toString(16).padStart(8, '0')).join('');
  }
}

function createIncrementalSha256() {
  // Prefer native Cloudflare Workers crypto.DigestStream when available; fall back to pure-JS FIPS 180-4 StreamingSha256.
  if (typeof crypto !== 'undefined' && typeof crypto.DigestStream === 'function') {
    const digestStream = new crypto.DigestStream('SHA-256');
    digestStream.digest.catch(() => {});
    const writer = digestStream.getWriter();
    return {
      async update(u8) {
        await writer.write(u8);
      },
      async digestHex() {
        await writer.close();
        const digest = await digestStream.digest;
        return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('');
      },
      async abort() {
        try {
          await writer.abort();
        } catch {
          // ignore
        }
      },
    };
  }

  const hasher = new StreamingSha256();
  return {
    async update(u8) {
      hasher.update(u8);
    },
    async digestHex() {
      return hasher.digestHex();
    },
    async abort() {},
  };
}

// Authoritative pinned ONNX Runtime v1.23.1 platform archives matching internal/models/infer.go.
// Official SHA-256 digests verified from GitHub Releases API:
// https://api.github.com/repos/microsoft/onnxruntime/releases/tags/v1.23.1
export const ALLOWED_RUNTIMES = Object.freeze({
  'v1.23.1': Object.freeze({
    'onnxruntime-osx-arm64-1.23.1.tgz': '24b9d8ad4b45e481d36cd24f766d4f257834dd0254d168c11c5cb8103b2ab7b6',
    'onnxruntime-osx-x86_64-1.23.1.tgz': '06a105c0936accea5ad26ef9b835d3cfb76387e98075c652219d479362ab5ab9',
    'onnxruntime-win-x64-1.23.1.zip': 'd57817ee1e1aec8a7b4973ded0536f9be19ce0aa2152ff06a07952ed44790ed7',
    'onnxruntime-win-arm64-1.23.1.zip': '1890c8b84791d796c49c4a615d0b746c0272fcca64da6be03d03952c2c1a495e',
    'onnxruntime-linux-x64-1.23.1.tgz': 'ddb1f137cd9c662df971ae84f05f5873f0181bac9fdd99b1ea4d60362be72cb3',
    'onnxruntime-linux-aarch64-1.23.1.tgz': '263267fa063c1a86d755268f492eabbc62887542c4a9417a21d628219805061a',
  }),
});

// Authoritative pinned v0.7.5 ONNX models matching internal/models/models.go.
export const MODEL_SPECS = Object.freeze({
  'u2netp.onnx': Object.freeze({
    url: 'https://github.com/danielgatis/rembg/releases/download/v0.0.0/u2netp.onnx',
    sha256: '309c8469258dda742793dce0ebea8e6dd393174f89934733ecc8b14c76f4ddd8',
    bytes: 4_574_861,
  }),
  'silueta.onnx': Object.freeze({
    url: 'https://github.com/danielgatis/rembg/releases/download/v0.0.0/silueta.onnx',
    sha256: '75da6c8d2f8096ec743d071951be73b4a8bc7b3e51d9a6625d63644f90ffeedb',
    bytes: 44_173_029,
  }),
});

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
const AGENT_ASSETS_SET = new Set(AGENT_ASSETS);

let memCatalog = null;
let memCatalogAt = 0;
let memLatestTag = null;
let memLatestTagAt = 0;
const inFlight = new Map();

export function __resetCachesForTest() {
  memCatalog = null;
  memCatalogAt = 0;
  memLatestTag = null;
  memLatestTagAt = 0;
  inFlight.clear();
}

async function cancelStreamSafe(body) {
  if (!body || typeof body.cancel !== 'function') return;
  try {
    await body.cancel();
  } catch {
    // ignore stream cancellation errors
  }
}

async function abortMultipartSafe(multipart) {
  if (!multipart || typeof multipart.abort !== 'function') return;
  try {
    await multipart.abort();
  } catch {
    // ignore multipart abort errors
  }
}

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

function getEdgeCache() {
  if (typeof caches !== 'undefined' && caches && caches.default) {
    return caches.default;
  }
  return null;
}

export function buildCanonicalCacheKeyUrl(pathname, canonicalSearch = '') {
  return `${CANONICAL_CACHE_ORIGIN}${pathname}${canonicalSearch}`;
}

function isRangeRequest(request) {
  return request.headers.has('Range');
}

async function matchEdgeCache(request, cacheKeyUrl) {
  if (!cacheKeyUrl || isRangeRequest(request)) return null;
  const cache = getEdgeCache();
  if (!cache) return null;
  const hit = await cache.match(new Request(cacheKeyUrl, { method: 'GET' }));
  if (!hit) return null;
  const headers = new Headers(hit.headers);
  for (const [k, v] of Object.entries(CORS_HEADERS)) {
    if (!headers.has(k)) headers.set(k, v);
  }
  headers.set('X-Cache', 'EDGE-HIT');
  if (request.method === 'HEAD') {
    await cancelStreamSafe(hit.body);
    return new Response(null, { status: hit.status, headers });
  }
  return new Response(hit.body, { status: hit.status, headers });
}

async function putEdgeCache(request, ctx, cacheKeyUrl, response) {
  if (!cacheKeyUrl || !response) return;
  if (request.method !== 'GET') return;
  const cache = getEdgeCache();
  if (!cache) return;
  if (response.status !== 200) return;
  if (response.headers.has('Content-Range')) return;
  if (response.headers.get('X-Cache') === 'DIRECT') return;
  const cc = (response.headers.get('Cache-Control') || '').toLowerCase();
  if (cc.includes('no-store') || cc.includes('private')) return;

  const contentLength = parseContentLength(response.headers);
  if (contentLength === null || contentLength > MAX_EDGE_CACHE_BYTES) return;

  const cloned = response.clone();
  const putPromise = cache.put(new Request(cacheKeyUrl, { method: 'GET' }), cloned);
  if (ctx && typeof ctx.waitUntil === 'function') {
    ctx.waitUntil(putPromise);
  } else {
    await putPromise;
  }
}

export function parseContentLength(headers) {
  const encoding = (headers.get('Content-Encoding') || '').trim().toLowerCase();
  if (encoding && encoding !== 'identity') return null;
  const raw = headers.get('Content-Length');
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const parsed = Number(trimmed);
  if (!Number.isSafeInteger(parsed) || parsed <= 0) return null;
  return parsed;
}

function parseByteRange(rangeHeader, totalSize) {
  if (!rangeHeader || totalSize <= 0) return null;
  const match = rangeHeader.trim().match(/^bytes=(\d*)-(\d*)$/);
  if (!match) return { invalid: true };
  const [, startStr, endStr] = match;
  if (startStr === '' && endStr === '') return { invalid: true };

  let start;
  let end;
  if (startStr === '') {
    const suffixLen = Number(endStr);
    if (!Number.isSafeInteger(suffixLen) || suffixLen <= 0) return { invalid: true };
    start = Math.max(0, totalSize - suffixLen);
    end = totalSize - 1;
  } else {
    start = Number(startStr);
    end = endStr === '' ? totalSize - 1 : Number(endStr);
    if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end)) return { invalid: true };
    if (start >= totalSize || end < start) return { invalid: true };
    end = Math.min(end, totalSize - 1);
  }
  return { invalid: false, start, end, length: end - start + 1 };
}

function createFixedLengthStream(expectedLength) {
  return new FixedLengthStream(expectedLength);
}

async function readBoundedSinglePass(body, expectedLength, maxBytes) {
  if (!body) {
    return { ok: false, reason: 'empty_body' };
  }
  if (expectedLength !== null && expectedLength > maxBytes) {
    await cancelStreamSafe(body);
    return { ok: false, reason: 'too_large' };
  }

  const reader = body.getReader();
  try {
    if (expectedLength !== null) {
      const out = new Uint8Array(expectedLength);
      let offset = 0;
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        const u8 = value instanceof Uint8Array ? value : new Uint8Array(value);
        if (offset + u8.byteLength > expectedLength) {
          await reader.cancel().catch(() => {});
          return { ok: false, reason: 'length_mismatch' };
        }
        out.set(u8, offset);
        offset += u8.byteLength;
      }
      if (offset !== expectedLength) {
        return { ok: false, reason: 'length_mismatch' };
      }
      return { ok: true, bytes: out };
    }

    const chunks = [];
    let total = 0;
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      const u8 = value instanceof Uint8Array ? value : new Uint8Array(value);
      total += u8.byteLength;
      if (total > maxBytes) {
        await reader.cancel().catch(() => {});
        return { ok: false, reason: 'too_large' };
      }
      chunks.push(u8);
    }
    if (chunks.length === 1) {
      return { ok: true, bytes: chunks[0] };
    }
    const merged = new Uint8Array(total);
    let offset = 0;
    for (const c of chunks) {
      merged.set(c, offset);
      offset += c.byteLength;
    }
    return { ok: true, bytes: merged };
  } catch {
    await reader.cancel().catch(() => {});
    return { ok: false, reason: 'stream_error' };
  } finally {
    reader.releaseLock();
  }
}

async function streamVerifiedToR2Multipart(
  bucket,
  r2Key,
  body,
  declaredLength,
  expectedSha256,
  ct,
  customMetadata = {},
  partSize = DEFAULT_MULTIPART_PART_BYTES,
) {
  if (!body) {
    return { status: 502, error: 'Upstream returned empty body' };
  }
  const effectivePartSize = Math.max(MIN_MULTIPART_PART_BYTES, Math.min(partSize, DEFAULT_MULTIPART_PART_BYTES));
  let multipart;
  try {
    multipart = await bucket.createMultipartUpload(r2Key, {
      httpMetadata: { contentType: ct, cacheControl: 'public, max-age=31536000, immutable' },
      customMetadata: { ...customMetadata, sha256: expectedSha256.toLowerCase() },
    });
  } catch {
    await cancelStreamSafe(body);
    return { status: 502, error: 'Failed to initialize R2 multipart upload' };
  }

  const hasher = createIncrementalSha256();
  const partBuf = new Uint8Array(effectivePartSize);
  let partOffset = 0;
  let partNumber = 1;
  let totalBytes = 0;
  const uploadedParts = [];

  const reader = body.getReader();
  try {
    while (true) {
      const { done, value } = await reader.read();
      if (done) break;
      const u8 = value instanceof Uint8Array ? value : new Uint8Array(value);
      if (u8.byteLength === 0) continue;

      totalBytes += u8.byteLength;
      if (totalBytes > MAX_R2_OBJECT_BYTES || (declaredLength !== null && totalBytes > declaredLength)) {
        await reader.cancel().catch(() => {});
        await hasher.abort();
        await abortMultipartSafe(multipart);
        return { status: 502, error: 'Upstream asset exceeded maximum allowed size' };
      }

      await hasher.update(u8);

      let srcOffset = 0;
      while (srcOffset < u8.byteLength) {
        const space = effectivePartSize - partOffset;
        const take = Math.min(space, u8.byteLength - srcOffset);
        partBuf.set(u8.subarray(srcOffset, srcOffset + take), partOffset);
        partOffset += take;
        srcOffset += take;
        if (partOffset === effectivePartSize) {
          const uploaded = await multipart.uploadPart(partNumber, partBuf);
          uploadedParts.push(uploaded);
          partNumber += 1;
          partOffset = 0;
        }
      }
    }

    if (totalBytes === 0 || (declaredLength !== null && totalBytes !== declaredLength)) {
      await hasher.abort();
      await abortMultipartSafe(multipart);
      return { status: 502, error: 'Upstream asset stream length mismatch' };
    }

    if (partOffset > 0) {
      const uploaded = await multipart.uploadPart(partNumber, partBuf.subarray(0, partOffset));
      uploadedParts.push(uploaded);
      partOffset = 0;
    }

    const actualSha = await hasher.digestHex();
    if (!SHA256_HEX_RE.test(actualSha) || actualSha.toLowerCase() !== expectedSha256.toLowerCase()) {
      await abortMultipartSafe(multipart);
      return { status: 502, error: 'Upstream SHA-256 verification failed' };
    }

    await multipart.complete(uploadedParts);
    return { status: 200, storedInR2: true, sha: actualSha, totalBytes };
  } catch {
    await reader.cancel().catch(() => {});
    await hasher.abort();
    await abortMultipartSafe(multipart);
    return { status: 502, error: 'Upstream verified stream failed' };
  } finally {
    reader.releaseLock();
  }
}

async function singleFlight(key, fn) {
  if (inFlight.has(key)) {
    return inFlight.get(key);
  }
  const promise = Promise.resolve().then(fn);
  inFlight.set(key, promise);
  try {
    return await promise;
  } finally {
    if (inFlight.get(key) === promise) {
      inFlight.delete(key);
    }
  }
}

async function serveFromR2(request, env, r2Key, defaultContentType, extraHeaders = {}) {
  if (request.method === 'HEAD') {
    const head = await env.FONTS_BUCKET.head(r2Key);
    if (!head) return null;
    const headers = {
      'Content-Type': head.httpMetadata?.contentType || defaultContentType,
      'Content-Length': String(head.size),
      'Accept-Ranges': 'bytes',
      'Cache-Control': 'public, max-age=31536000, immutable',
      'X-Cache': 'HIT',
      ...extraHeaders,
    };
    if (head.customMetadata?.sha256 && !headers['X-Font-SHA256'] && !headers['X-Content-SHA256']) {
      headers['X-Content-SHA256'] = head.customMetadata.sha256;
    }
    return respond(null, 200, headers);
  }

  if (isRangeRequest(request)) {
    const head = await env.FONTS_BUCKET.head(r2Key);
    if (!head) return null;
    const parsed = parseByteRange(request.headers.get('Range'), head.size);
    if (!parsed || parsed.invalid) {
      return respond('Range Not Satisfiable', 416, {
        'Content-Range': `bytes */${head.size}`,
      });
    }
    const ranged = await env.FONTS_BUCKET.get(r2Key, {
      range: { offset: parsed.start, length: parsed.length },
    });
    if (!ranged) return null;
    return respond(ranged.body, 206, {
      'Content-Type': ranged.httpMetadata?.contentType || defaultContentType,
      'Content-Length': String(parsed.length),
      'Content-Range': `bytes ${parsed.start}-${parsed.end}/${head.size}`,
      'Accept-Ranges': 'bytes',
      'Cache-Control': 'public, max-age=31536000, immutable',
      'X-Cache': 'HIT',
      ...extraHeaders,
    });
  }

  const cached = await env.FONTS_BUCKET.get(r2Key);
  if (!cached) return null;
  const headers = {
    'Content-Type': cached.httpMetadata?.contentType || defaultContentType,
    'Content-Length': String(cached.size),
    'Accept-Ranges': 'bytes',
    'Cache-Control': 'public, max-age=31536000, immutable',
    'X-Cache': 'HIT',
    ...extraHeaders,
  };
  if (cached.customMetadata?.sha256 && !headers['X-Font-SHA256'] && !headers['X-Content-SHA256']) {
    headers['X-Content-SHA256'] = cached.customMetadata.sha256;
  }
  return respond(cached.body, 200, headers);
}

function isTier1CatalogEntry(entry) {
  if (!entry || typeof entry !== 'object') return false;
  if (entry.source === 'official' || entry.officialUrl) return false;
  if (!ALLOWED_TIER1_LICENSES.has(entry.license)) return false;
  return true;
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
    if (!res.ok) {
      await cancelStreamSafe(res.body);
      continue;
    }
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
  if (!res.ok) {
    await cancelStreamSafe(res.body);
    return null;
  }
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

async function handlePreviewWoff2(request, env, ctx, id, url) {
  const entry = await resolveCatalogEntry(env, id);
  if (!isTier1CatalogEntry(entry)) {
    return { response: respond('Font not found', 404), cacheKeyUrl: null };
  }

  const family = entry.family || '';
  const weightParam = url.searchParams.get('weight') || '';
  const rawScript = (url.searchParams.get('script') || 'latin').toLowerCase();
  const scriptKey = Object.prototype.hasOwnProperty.call(FIXED_SPECIMENS, rawScript) ? rawScript : 'latin';
  const sampleText = FIXED_SPECIMENS[scriptKey];
  const source = entry.source || 'google';
  const prefWeight = pickWeight(entry, /^[1-9]00$/.test(weightParam) ? weightParam : '');

  const cacheKeyUrl = buildCanonicalCacheKeyUrl(
    `/preview/${id}.woff2`,
    `?script=${scriptKey}&weight=${prefWeight}`,
  );
  const edgeHit = await matchEdgeCache(request, cacheKeyUrl);
  if (edgeHit) {
    return { response: edgeHit, cacheKeyUrl: null };
  }

  // Source 2: Fontsource independent open-source foundries
  if (source === 'fontsource') {
    const subset = entry.defSubset || 'latin';
    const r2Key = `previews/${id}/fs-${subset}-w${prefWeight}.woff2`;
    const r2Hit = await serveFromR2(request, env, r2Key, 'font/woff2');
    if (r2Hit) return { response: r2Hit, cacheKeyUrl };

    const urls = await resolveFontsourceUrls(id, prefWeight, subset);
    const upstream = urls?.woff2 || urls?.woff || urls?.ttf;
    if (!upstream) return { response: respond('Upstream Fontsource preview unavailable', 502), cacheKeyUrl: null };
    const ct = contentTypeForUrl(upstream, 'font/woff2');
    return {
      response: await fetchAndCacheUnverifiedAsset(request, env, ctx, r2Key, upstream, ct, {
        family,
        weight: prefWeight,
      }),
      cacheKeyUrl,
    };
  }

  // Source 3: Direct GitHub Releases open-source superstars (cached TTF/OTF preview)
  if (source === 'direct' && entry.files) {
    const fileUrl = entry.files[prefWeight] || Object.values(entry.files)[0];
    if (!fileUrl) return { response: respond('No direct preview file', 404), cacheKeyUrl: null };
    const ct = contentTypeForUrl(fileUrl, 'font/ttf');
    const r2Key = `ttf/${id}/${prefWeight}.ttf`;
    const r2Hit = await serveFromR2(request, env, r2Key, ct);
    if (r2Hit) return { response: r2Hit, cacheKeyUrl };

    return {
      response: await fetchAndCacheFontBinary(
        request,
        env,
        r2Key,
        async () => ({ url: fileUrl, contentType: ct }),
        family,
        prefWeight,
      ),
      cacheKeyUrl,
    };
  }

  // Source 1: Google Fonts CSS2 fixed-specimen woff2 subset (strictly bounded R2 keys, aligned with prefWeight)
  const r2Key = `previews/${id}/s-${scriptKey}-w${prefWeight}.woff2`;
  const r2Hit = await serveFromR2(request, env, r2Key, 'font/woff2');
  if (r2Hit) return { response: r2Hit, cacheKeyUrl };

  const result = await singleFlight(`preview:${r2Key}`, async () => {
    let css = await fetchGoogleCss(family, prefWeight, sampleText, MODERN_UA);
    if (!css && Array.isArray(entry.weights) && entry.weights.length > 0) {
      const firstW = String(entry.weights[0]);
      if (firstW !== prefWeight) {
        css = await fetchGoogleCss(family, firstW, sampleText, MODERN_UA);
      }
    }
    if (!css) return { status: 502, error: 'Upstream preview unavailable' };
    const fontUrl = extractWoff2Url(css);
    if (!fontUrl) return { status: 404, error: 'No woff2 preview found' };

    const fontRes = await fetch(fontUrl, { headers: { 'Accept-Encoding': 'identity' } });
    if (!fontRes.ok) {
      await cancelStreamSafe(fontRes.body);
      return { status: 502, error: 'Upstream font fetch failed' };
    }

    const declaredLength = parseContentLength(fontRes.headers);
    if (declaredLength === null || declaredLength > MAX_R2_OBJECT_BYTES) {
      return {
        status: 200,
        stream: fontRes.body,
        streamClaimed: false,
        directStream: true,
        upstreamUrl: fontUrl,
        contentType: 'font/woff2',
      };
    }

    const read = await readBoundedSinglePass(fontRes.body, declaredLength, MAX_R2_OBJECT_BYTES);
    if (!read.ok) return { status: 502, error: 'Upstream preview stream error' };

    await env.FONTS_BUCKET.put(r2Key, read.bytes, {
      httpMetadata: { contentType: 'font/woff2', cacheControl: 'public, max-age=31536000, immutable' },
      customMetadata: { family, script: scriptKey, weight: prefWeight },
    });
    return { status: 200, bytes: read.bytes, contentType: 'font/woff2' };
  });

  if (result.error) {
    return { response: respond(result.error, result.status), cacheKeyUrl: null };
  }
  if (result.directStream) {
    let stream = null;
    if (request.method === 'HEAD') {
      if (!result.streamClaimed) {
        result.streamClaimed = true;
        await cancelStreamSafe(result.stream);
      }
    } else if (!result.streamClaimed) {
      result.streamClaimed = true;
      stream = result.stream;
    } else {
      const directRes = await fetch(result.upstreamUrl, { headers: { 'Accept-Encoding': 'identity' } });
      if (!directRes.ok) {
        await cancelStreamSafe(directRes.body);
        return { response: respond('Upstream font fetch failed', 502), cacheKeyUrl: null };
      }
      stream = directRes.body;
    }
    return {
      response: respond(stream, 200, {
        'Content-Type': result.contentType,
        'Cache-Control': 'no-store',
        'X-Cache': 'DIRECT',
      }),
      cacheKeyUrl: null,
    };
  }
  return {
    response: respond(request.method === 'HEAD' ? null : result.bytes, 200, {
      'Content-Type': result.contentType,
      'Content-Length': String(result.bytes.byteLength),
      'Accept-Ranges': 'bytes',
      'Cache-Control': 'public, max-age=31536000, immutable',
      'X-Cache': 'MISS',
    }),
    cacheKeyUrl,
  };
}

// B3-3: Hard invariant — NEVER return 200 OK from fetchAndCacheFontBinary without a valid 64-hex X-Font-SHA256.
// Missing Content-Length streams are read bounded up to MAX_FONT_BYTES (32 MiB); exceeding 32 MiB cancels and returns 502.
async function fetchAndCacheFontBinary(request, env, r2Key, resolveUrl, family, weight) {
  const result = await singleFlight(`font:${r2Key}`, async () => {
    const resolved = await resolveUrl();
    if (!resolved || resolved.error) {
      return { status: resolved?.status || 404, error: resolved?.error || 'No installable font found' };
    }
    const fontUrl = resolved.url;
    const ct = resolved.contentType || contentTypeForUrl(fontUrl, 'font/ttf');

    const fontRes = await fetch(fontUrl, { headers: { 'Accept-Encoding': 'identity' } });
    if (!fontRes.ok) {
      await cancelStreamSafe(fontRes.body);
      return { status: 502, error: 'Upstream font download failed' };
    }

    const declaredLength = parseContentLength(fontRes.headers);
    if (declaredLength !== null && declaredLength > MAX_FONT_BYTES) {
      await cancelStreamSafe(fontRes.body);
      return { status: 502, error: 'Upstream font exceeds maximum allowed size' };
    }

    const read = await readBoundedSinglePass(fontRes.body, declaredLength, MAX_FONT_BYTES);
    if (!read.ok || !read.bytes || read.bytes.byteLength === 0) {
      return { status: 502, error: 'Upstream font stream integrity error or exceeds 32 MiB limit' };
    }

    const sha = await sha256Hex(read.bytes);
    if (!SHA256_HEX_RE.test(sha)) {
      return { status: 502, error: 'Font SHA-256 verification failed' };
    }

    await env.FONTS_BUCKET.put(r2Key, read.bytes, {
      httpMetadata: { contentType: ct, cacheControl: 'public, max-age=31536000, immutable' },
      customMetadata: { sha256: sha, family, weight },
    });
    return { status: 200, bytes: read.bytes, sha, contentType: ct };
  });

  if (result.error || !SHA256_HEX_RE.test(result.sha || '')) {
    return respond(result.error || 'Font SHA-256 unavailable', result.status || 502);
  }
  return respond(request.method === 'HEAD' ? null : result.bytes, 200, {
    'Content-Type': result.contentType,
    'Content-Length': String(result.bytes.byteLength),
    'Accept-Ranges': 'bytes',
    'Cache-Control': 'public, max-age=31536000, immutable',
    'X-Font-SHA256': result.sha,
    'X-Cache': 'MISS',
  });
}

// B3-2: No tee() for > 32 MiB unverified assets; singleFlight lock is held throughout the FixedLengthStream R2 put;
// leader and followers serve via serveFromR2 once R2 put completes; HEAD explicitly cancels any upstream body.
async function fetchAndCacheUnverifiedAsset(request, env, _ctx, r2Key, upstreamUrl, ct, customMetadata = {}, extraResponseHeaders = {}) {
  if (request.method === 'HEAD') {
    const upRes = await fetch(upstreamUrl, {
      method: 'HEAD',
      headers: { 'User-Agent': 'PhotoDew-R2-Mirror/1.0', 'Accept-Encoding': 'identity' },
    });
    await cancelStreamSafe(upRes.body);
    if (!upRes.ok) {
      return respond('Upstream asset download failed', upRes.status === 404 ? 404 : 502);
    }
    const declaredLength = parseContentLength(upRes.headers);
    const headers = {
      'Content-Type': ct,
      'Accept-Ranges': 'bytes',
      'Cache-Control': 'public, max-age=31536000, immutable',
      'X-Cache': 'MISS',
      ...extraResponseHeaders,
    };
    if (declaredLength !== null) {
      headers['Content-Length'] = String(declaredLength);
    }
    return respond(null, 200, headers);
  }

  const result = await singleFlight(`asset:${r2Key}`, async () => {
    const upRes = await fetch(upstreamUrl, {
      headers: { 'User-Agent': 'PhotoDew-R2-Mirror/1.0', 'Accept-Encoding': 'identity' },
    });
    if (!upRes.ok) {
      await cancelStreamSafe(upRes.body);
      return { status: upRes.status === 404 ? 404 : 502, error: 'Upstream asset download failed' };
    }

    const declaredLength = parseContentLength(upRes.headers);
    if (declaredLength === null || declaredLength > MAX_R2_OBJECT_BYTES) {
      return {
        status: 200,
        stream: upRes.body,
        streamClaimed: false,
        directStream: true,
        contentType: ct,
      };
    }

    // For > 32 MiB and <= 200 MiB known-length assets, stream directly into R2 via FixedLengthStream
    // without tee() while holding the singleFlight lock until the R2 write finishes cleanly.
    if (declaredLength > MAX_EDGE_CACHE_BYTES) {
      if (!upRes.body) {
        return { status: 502, error: 'Upstream asset returned empty body' };
      }
      const fixed = createFixedLengthStream(declaredLength);
      const pipeAbort = new AbortController();
      const pipePromise = upRes.body.pipeTo(fixed.writable, { signal: pipeAbort.signal });
      const putPromise = env.FONTS_BUCKET.put(r2Key, fixed.readable, {
        httpMetadata: { contentType: ct, cacheControl: 'public, max-age=31536000, immutable' },
        customMetadata,
      }).catch((err) => {
        pipeAbort.abort();
        // Release TransformStream readable backpressure if R2.put rejected before consuming/cancelling readable.
        void cancelStreamSafe(fixed.readable);
        throw err;
      });
      const settled = await Promise.allSettled([pipePromise, putPromise]);
      const failed = settled.find((s) => s.status === 'rejected');
      if (failed) {
        pipeAbort.abort();
        await cancelStreamSafe(fixed.readable);
        await cancelStreamSafe(upRes.body);
        return { status: 502, error: 'Upstream asset stream failed' };
      }
      return {
        status: 200,
        storedInR2: true,
        contentLength: declaredLength,
        contentType: ct,
      };
    }

    const read = await readBoundedSinglePass(upRes.body, declaredLength, MAX_EDGE_CACHE_BYTES);
    if (!read.ok) {
      return { status: 502, error: 'Upstream asset stream integrity error' };
    }
    await env.FONTS_BUCKET.put(r2Key, read.bytes, {
      httpMetadata: { contentType: ct, cacheControl: 'public, max-age=31536000, immutable' },
      customMetadata,
    });
    return { status: 200, bytes: read.bytes, contentType: ct };
  });

  if (result.error) {
    return respond(result.error, result.status);
  }
  if (result.directStream) {
    let stream = null;
    if (!result.streamClaimed) {
      result.streamClaimed = true;
      stream = result.stream;
    } else {
      const directRes = await fetch(upstreamUrl, {
        headers: { 'User-Agent': 'PhotoDew-R2-Mirror/1.0', 'Accept-Encoding': 'identity' },
      });
      if (!directRes.ok) {
        await cancelStreamSafe(directRes.body);
        return respond('Upstream asset download failed', 502);
      }
      stream = directRes.body;
    }
    return respond(stream, 200, {
      'Content-Type': result.contentType,
      'Cache-Control': 'no-store',
      'X-Cache': 'DIRECT',
      ...extraResponseHeaders,
    });
  }
  if (result.storedInR2) {
    const r2Hit = await serveFromR2(request, env, r2Key, result.contentType, extraResponseHeaders);
    if (r2Hit) return r2Hit;
    return respond('Cached asset unavailable', 502);
  }
  return respond(result.bytes, 200, {
    'Content-Type': result.contentType,
    'Content-Length': String(result.bytes.byteLength),
    'Accept-Ranges': 'bytes',
    'Cache-Control': 'public, max-age=31536000, immutable',
    'X-Cache': 'MISS',
    ...extraResponseHeaders,
  });
}

// B3-1: Verified assets > 32 MiB or with unknown Content-Length stream via R2 Multipart Upload
// (8 MiB parts, >= 5 MiB non-final parts) + incremental SHA-256, aborting on any error or hash mismatch.
async function fetchAndCacheVerifiedAsset(request, env, r2Key, upstreamUrl, expectedSha256, ct, customMetadata = {}) {
  const result = await singleFlight(`verified:${r2Key}`, async () => {
    const upRes = await fetch(upstreamUrl, {
      headers: { 'User-Agent': 'PhotoDew-R2-Mirror/1.0', 'Accept-Encoding': 'identity' },
    });
    if (!upRes.ok) {
      await cancelStreamSafe(upRes.body);
      return { status: upRes.status === 404 ? 404 : 502, error: 'Upstream download failed' };
    }

    const declaredLength = parseContentLength(upRes.headers);
    if (declaredLength !== null && declaredLength > MAX_R2_OBJECT_BYTES) {
      await cancelStreamSafe(upRes.body);
      return { status: 502, error: 'Upstream asset exceeds maximum size' };
    }

    // Small known-length verified assets (<= 32 MiB): single-pass bounded read + WebCrypto SHA-256 + R2 put.
    if (declaredLength !== null && declaredLength <= MAX_EDGE_CACHE_BYTES) {
      const read = await readBoundedSinglePass(upRes.body, declaredLength, MAX_EDGE_CACHE_BYTES);
      if (!read.ok) {
        return { status: 502, error: 'Upstream asset stream integrity error' };
      }

      const actualSha = await sha256Hex(read.bytes);
      if (!SHA256_HEX_RE.test(actualSha) || actualSha.toLowerCase() !== expectedSha256.toLowerCase()) {
        return { status: 502, error: 'Upstream SHA-256 verification failed' };
      }

      await env.FONTS_BUCKET.put(r2Key, read.bytes, {
        httpMetadata: { contentType: ct, cacheControl: 'public, max-age=31536000, immutable' },
        customMetadata: { ...customMetadata, sha256: actualSha },
      });
      return { status: 200, bytes: read.bytes, sha: actualSha };
    }

    // > 32 MiB or unknown Content-Length: stream in <= 8 MiB R2 Multipart parts with incremental SHA-256.
    return streamVerifiedToR2Multipart(
      env.FONTS_BUCKET,
      r2Key,
      upRes.body,
      declaredLength,
      expectedSha256,
      ct,
      customMetadata,
      DEFAULT_MULTIPART_PART_BYTES,
    );
  });

  if (result.error) {
    return respond(result.error, result.status);
  }
  if (result.storedInR2) {
    const r2Hit = await serveFromR2(request, env, r2Key, ct);
    if (r2Hit) return r2Hit;
    return respond('Cached verified asset unavailable', 502);
  }
  return respond(request.method === 'HEAD' ? null : result.bytes, 200, {
    'Content-Type': ct,
    'Content-Length': String(result.bytes.byteLength),
    'Accept-Ranges': 'bytes',
    'Cache-Control': 'public, max-age=31536000, immutable',
    'X-Content-SHA256': result.sha,
    'X-Cache': 'MISS',
  });
}

async function handleDownloadTtf(request, env, id, weight) {
  const entry = await resolveCatalogEntry(env, id);
  if (!isTier1CatalogEntry(entry)) {
    return respond('Font not found', 404);
  }

  if (!/^[1-9]00$/.test(weight)) {
    return respond('Invalid font weight', 404);
  }
  const allowedWeights = Array.isArray(entry.weights) ? entry.weights.map(String) : [];
  if (!allowedWeights.includes(weight)) {
    return respond('Font weight not available', 404);
  }

  const safeWeight = weight;
  const family = entry.family || '';
  const r2Key = `ttf/${id}/${safeWeight}.ttf`;

  if (request.method === 'HEAD') {
    const head = await env.FONTS_BUCKET.head(r2Key);
    if (head && SHA256_HEX_RE.test(head.customMetadata?.sha256 || '')) {
      return respond(null, 200, {
        'Content-Type': head.httpMetadata?.contentType || 'font/ttf',
        'Content-Length': String(head.size),
        'Accept-Ranges': 'bytes',
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Font-SHA256': head.customMetadata.sha256,
        'X-Cache': 'HIT',
      });
    }
  } else if (!isRangeRequest(request)) {
    const cached = await env.FONTS_BUCKET.get(r2Key);
    if (cached && SHA256_HEX_RE.test(cached.customMetadata?.sha256 || '')) {
      return respond(cached.body, 200, {
        'Content-Type': cached.httpMetadata?.contentType || 'font/ttf',
        'Content-Length': String(cached.size),
        'Accept-Ranges': 'bytes',
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Font-SHA256': cached.customMetadata.sha256,
        'X-Cache': 'HIT',
      });
    }
    if (cached) {
      await cancelStreamSafe(cached.body);
    }
  } else {
    const ranged = await serveFromR2(request, env, r2Key, 'font/ttf');
    if (ranged) return ranged;
  }

  const source = entry.source || 'google';
  return fetchAndCacheFontBinary(
    request,
    env,
    r2Key,
    async () => {
      if (source === 'fontsource') {
        const subset = entry.defSubset || 'latin';
        const urls = await resolveFontsourceUrls(id, safeWeight, subset);
        if (!urls?.ttf) return { status: 404, error: 'No installable font found' };
        return { url: urls.ttf, contentType: contentTypeForUrl(urls.ttf, 'font/ttf') };
      }
      if (source === 'direct' && entry.files) {
        const directUrl = entry.files[safeWeight] || null;
        if (!directUrl) return { status: 404, error: 'No installable font found' };
        return { url: directUrl, contentType: contentTypeForUrl(directUrl, 'font/ttf') };
      }
      const css = await fetchGoogleCss(family, safeWeight, '', LEGACY_UA);
      if (!css) return { status: 502, error: 'Upstream TTF unavailable' };
      const ttfUrl = extractTtfUrl(css);
      if (!ttfUrl) return { status: 404, error: 'No installable font found' };
      return { url: ttfUrl, contentType: contentTypeForUrl(ttfUrl, 'font/ttf') };
    },
    family,
    safeWeight,
  );
}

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
    await cancelStreamSafe(res.body);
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
  const body = JSON.stringify(payload, null, 2);
  return respond(body, 200, {
    'Content-Type': 'application/json; charset=utf-8',
    'Content-Length': String(new TextEncoder().encode(body).byteLength),
    'Cache-Control': 'public, max-age=120',
  });
}

async function handleAgentReleaseAsset(request, env, ctx, tag, filename) {
  if (!/^v\d+\.\d+\.\d+$/.test(tag)) return respond('Invalid tag', 400);
  if (!AGENT_ASSETS_SET.has(filename)) {
    return respond('Release asset not found', 404);
  }
  const r2Key = `agent/releases/${tag}/${filename}`;
  const ct = contentTypeForReleaseFile(filename);
  const disposition = filename === 'SHA256SUMS.txt' ? 'inline' : `attachment; filename="${filename}"`;
  const extraHeaders = { 'Content-Disposition': disposition };

  const r2Hit = await serveFromR2(request, env, r2Key, ct, extraHeaders);
  if (r2Hit) return r2Hit;

  const upstream = `https://github.com/${AGENT_REPO}/releases/download/${tag}/${filename}`;
  return fetchAndCacheUnverifiedAsset(request, env, ctx, r2Key, upstream, ct, { tag, filename }, extraHeaders);
}

async function handleModelDownload(request, env, filename) {
  if (!Object.hasOwn(MODEL_SPECS, filename)) {
    return respond('Model not found', 404);
  }
  const spec = MODEL_SPECS[filename];
  const r2Key = `models/${filename}`;

  const r2Hit = await serveFromR2(request, env, r2Key, 'application/octet-stream');
  if (r2Hit) return r2Hit;

  return fetchAndCacheVerifiedAsset(
    request,
    env,
    r2Key,
    spec.url,
    spec.sha256,
    'application/octet-stream',
    { filename },
  );
}

async function handleRuntimeDownload(request, env, version, filename) {
  if (!Object.hasOwn(ALLOWED_RUNTIMES, version)) {
    return respond('Runtime not found', 404);
  }
  const versionMap = ALLOWED_RUNTIMES[version];
  if (!Object.hasOwn(versionMap, filename)) {
    return respond('Runtime archive not found', 404);
  }
  const expectedSha256 = versionMap[filename];
  const r2Key = `runtime/${version}/${filename}`;
  const ct = filename.endsWith('.zip') ? 'application/zip' : 'application/gzip';

  const r2Hit = await serveFromR2(request, env, r2Key, ct);
  if (r2Hit) return r2Hit;

  const upstream = `https://github.com/microsoft/onnxruntime/releases/download/${version}/${filename}`;
  return fetchAndCacheVerifiedAsset(
    request,
    env,
    r2Key,
    upstream,
    expectedSha256,
    ct,
    { version, filename },
  );
}

export default {
  async fetch(request, env, ctx) {
    if (request.method === 'OPTIONS') {
      return respond(null, 204);
    }
    if (request.method !== 'GET' && request.method !== 'HEAD') {
      return respond('Method not allowed', 405);
    }

    const url = new URL(request.url);
    const path = url.pathname;

    if (path === '/' || path === '/health') {
      return respond(JSON.stringify({ ok: true, service: 'photodew-cdn-mirror', version: 5 }), 200, {
        'Content-Type': 'application/json; charset=utf-8',
      });
    }

    if (path === '/agent/latest.json') {
      return handleAgentLatestJson(env, url.origin);
    }

    const latestFileMatch = path.match(/^\/agent\/latest\/([^/]+)$/);
    if (latestFileMatch) {
      if (!AGENT_ASSETS_SET.has(latestFileMatch[1])) {
        return respond('Release asset not found', 404);
      }
      const tag = await resolveLatestAgentTag(env);
      if (!tag) return respond('Latest release unavailable', 502);
      return Response.redirect(`${url.origin}/agent/releases/${tag}/${latestFileMatch[1]}`, 302);
    }

    // Preview route constructs its canonical cache key from resolved (scriptKey, prefWeight)
    const previewMatch = path.match(/^\/preview\/([a-z0-9-]+)\.woff2$/);
    if (previewMatch) {
      const { response, cacheKeyUrl } = await handlePreviewWoff2(request, env, ctx, previewMatch[1], url);
      if (cacheKeyUrl) {
        await putEdgeCache(request, ctx, cacheKeyUrl, response);
      }
      return response;
    }

    // All remaining immutable/cacheable routes share canonical hostname-normalized Edge Cache keys
    let cacheKeyUrl = null;
    let response = null;

    const releaseAssetMatch = path.match(/^\/agent\/releases\/([^/]+)\/([^/]+)$/);
    if (releaseAssetMatch) {
      cacheKeyUrl = buildCanonicalCacheKeyUrl(path);
      const hit = await matchEdgeCache(request, cacheKeyUrl);
      if (hit) return hit;
      response = await handleAgentReleaseAsset(request, env, ctx, releaseAssetMatch[1], releaseAssetMatch[2]);
    }

    const modelMatch = !response ? path.match(/^\/models\/([^/]+)$/) : null;
    if (modelMatch) {
      cacheKeyUrl = buildCanonicalCacheKeyUrl(path);
      const hit = await matchEdgeCache(request, cacheKeyUrl);
      if (hit) return hit;
      response = await handleModelDownload(request, env, modelMatch[1]);
    }

    const runtimeMatch = !response ? path.match(/^\/runtime\/([^/]+)\/([^/]+)$/) : null;
    if (runtimeMatch) {
      cacheKeyUrl = buildCanonicalCacheKeyUrl(path);
      const hit = await matchEdgeCache(request, cacheKeyUrl);
      if (hit) return hit;
      response = await handleRuntimeDownload(request, env, runtimeMatch[1], runtimeMatch[2]);
    }

    if (!response && path === '/catalog.json') {
      cacheKeyUrl = buildCanonicalCacheKeyUrl(path);
      const hit = await matchEdgeCache(request, cacheKeyUrl);
      if (hit) return hit;
      const obj = await env.FONTS_BUCKET.get('catalog.json');
      if (!obj) return respond('Catalog not synced yet', 503);
      if (request.method === 'HEAD') {
        await cancelStreamSafe(obj.body);
      }
      response = respond(request.method === 'HEAD' ? null : obj.body, 200, {
        'Content-Type': 'application/json; charset=utf-8',
        'Content-Length': String(obj.size),
        'Cache-Control': 'public, max-age=1800',
      });
    }

    if (!response && path === '/official.json') {
      cacheKeyUrl = buildCanonicalCacheKeyUrl(path);
      const hit = await matchEdgeCache(request, cacheKeyUrl);
      if (hit) return hit;
      const obj = await env.FONTS_BUCKET.get('official.json');
      if (!obj) return respond('Official directory not synced yet', 503);
      if (request.method === 'HEAD') {
        await cancelStreamSafe(obj.body);
      }
      response = respond(request.method === 'HEAD' ? null : obj.body, 200, {
        'Content-Type': 'application/json; charset=utf-8',
        'Content-Length': String(obj.size),
        'Cache-Control': 'public, max-age=1800',
      });
    }

    const specimenMatch = !response ? path.match(/^\/specimens\/([a-z0-9-]+)\.png$/) : null;
    if (specimenMatch) {
      cacheKeyUrl = buildCanonicalCacheKeyUrl(path);
      const hit = await matchEdgeCache(request, cacheKeyUrl);
      if (hit) return hit;
      const obj = await env.FONTS_BUCKET.get(`specimens/${specimenMatch[1]}.png`);
      if (!obj) return respond('Specimen not found', 404);
      if (request.method === 'HEAD') {
        await cancelStreamSafe(obj.body);
      }
      response = respond(request.method === 'HEAD' ? null : obj.body, 200, {
        'Content-Type': 'image/png',
        'Content-Length': String(obj.size),
        'Cache-Control': 'public, max-age=31536000, immutable',
        'X-Cache': 'HIT',
      });
    }

    const downloadMatch = !response ? path.match(/^\/download\/([a-z0-9-]+)\/([1-9]00)\.ttf$/) : null;
    if (downloadMatch) {
      cacheKeyUrl = buildCanonicalCacheKeyUrl(path);
      const hit = await matchEdgeCache(request, cacheKeyUrl);
      if (hit) return hit;
      response = await handleDownloadTtf(request, env, downloadMatch[1], downloadMatch[2]);
    }

    if (response) {
      await putEdgeCache(request, ctx, cacheKeyUrl, response);
      return response;
    }

    return respond('Not found', 404);
  },
};
