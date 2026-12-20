// SPDX-License-Identifier: MIT
import { createHash } from 'node:crypto';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import * as workerModule from '../src/index.js';

const worker = workerModule.default;

// Authoritative SHA-256 digests verified from:
// - internal/models/models.go (u2netp.onnx, silueta.onnx)
// - GitHub Releases API https://api.github.com/repos/microsoft/onnxruntime/releases/tags/v1.23.1
const EXPECTED_MODEL_SHA256 = {
  'u2netp.onnx': '309c8469258dda742793dce0ebea8e6dd393174f89934733ecc8b14c76f4ddd8',
  'silueta.onnx': '75da6c8d2f8096ec743d071951be73b4a8bc7b3e51d9a6625d63644f90ffeedb',
};

const EXPECTED_RUNTIME_SHA256 = {
  'onnxruntime-osx-arm64-1.23.1.tgz': '24b9d8ad4b45e481d36cd24f766d4f257834dd0254d168c11c5cb8103b2ab7b6',
  'onnxruntime-osx-x86_64-1.23.1.tgz': '06a105c0936accea5ad26ef9b835d3cfb76387e98075c652219d479362ab5ab9',
  'onnxruntime-win-x64-1.23.1.zip': 'd57817ee1e1aec8a7b4973ded0536f9be19ce0aa2152ff06a07952ed44790ed7',
  'onnxruntime-win-arm64-1.23.1.zip': '1890c8b84791d796c49c4a615d0b746c0272fcca64da6be03d03952c2c1a495e',
  'onnxruntime-linux-x64-1.23.1.tgz': 'ddb1f137cd9c662df971ae84f05f5873f0181bac9fdd99b1ea4d60362be72cb3',
  'onnxruntime-linux-aarch64-1.23.1.tgz': '263267fa063c1a86d755268f492eabbc62887542c4a9417a21d628219805061a',
};

const TEST_CATALOG = {
  version: 1,
  fonts: [
    {
      id: 'inter',
      family: 'Inter',
      category: 'sans-serif',
      scripts: ['latin'],
      weights: [400, 700],
      license: 'OFL-1.1',
      source: 'google',
    },
    {
      id: 'lxgw-wenkai',
      family: 'LXGW WenKai',
      category: 'handwriting',
      scripts: ['chinese-sc', 'latin'],
      weights: [400, 500],
      license: 'OFL-1.1',
      source: 'direct',
      files: {
        '400': 'https://github.com/lxgw/LxgwWenKai/releases/latest/download/LXGWWenKai-Regular.ttf',
        '500': 'https://github.com/lxgw/LxgwWenKai/releases/latest/download/LXGWWenKai-Medium.ttf',
      },
    },
    {
      // Adversarial entry simulating a Tier-2 font accidentally appearing in catalog.json
      id: 'official-commercial-test',
      family: 'Commercial Test Font',
      category: 'sans-serif',
      scripts: ['latin'],
      weights: [400],
      license: 'Free Commercial · Official',
      source: 'official',
      officialUrl: 'https://foundry.example.com/commercial-test',
    },
  ],
};

const TEST_OFFICIAL = {
  version: 1,
  fonts: [
    {
      id: 'official-satoshi',
      family: 'Satoshi',
      foundry: 'Fontshare / ITF',
      category: 'sans-serif',
      scripts: ['latin'],
      weights: [400, 700],
      license: 'Free Commercial · Official',
      officialUrl: 'https://www.fontshare.com/fonts/satoshi',
    },
  ],
};

function hexToArrayBuffer(hex) {
  const out = new Uint8Array(hex.length / 2);
  for (let i = 0; i < out.length; i += 1) {
    out[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  }
  return out.buffer;
}

function bytesEqual(a, b) {
  if (a.byteLength !== b.byteLength) return false;
  for (let i = 0; i < a.byteLength; i += 1) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

async function toUint8Array(value) {
  if (value instanceof Uint8Array) return new Uint8Array(value);
  if (value instanceof ArrayBuffer) return new Uint8Array(value.slice(0));
  if (ArrayBuffer.isView(value)) {
    return new Uint8Array(value.buffer.slice(value.byteOffset, value.byteOffset + value.byteLength));
  }
  if (typeof value === 'string') return new TextEncoder().encode(value);
  if (value && typeof value.getReader === 'function') {
    const reader = value.getReader();
    const chunks = [];
    let total = 0;
    while (true) {
      const { done, value: chunk } = await reader.read();
      if (done) break;
      const u8 = chunk instanceof Uint8Array ? chunk : new Uint8Array(chunk);
      chunks.push(u8);
      total += u8.byteLength;
    }
    const merged = new Uint8Array(total);
    let offset = 0;
    for (const c of chunks) {
      merged.set(c, offset);
      offset += c.byteLength;
    }
    return merged;
  }
  throw new Error(`Unsupported mock R2 put body type: ${typeof value}`);
}

class MockR2Bucket {
  constructor() {
    this.store = new Map();
    this.gets = [];
    this.heads = [];
    this.puts = [];
  }

  seed(key, value, options = {}) {
    const bytes = typeof value === 'string' ? new TextEncoder().encode(value) : new Uint8Array(value);
    this.store.set(key, {
      bytes,
      httpMetadata: options.httpMetadata || {},
      customMetadata: options.customMetadata || {},
    });
  }

  async get(key, options) {
    this.gets.push(key);
    const rec = this.store.get(key);
    if (!rec) return null;
    let slice = rec.bytes;
    let rangeMeta;
    if (options?.range && typeof options.range === 'object') {
      const { offset = 0, length } = options.range;
      const start = Math.max(0, offset);
      const end = length !== undefined ? Math.min(rec.bytes.byteLength, start + length) : rec.bytes.byteLength;
      slice = rec.bytes.slice(start, end);
      rangeMeta = { offset: start, length: slice.byteLength };
    }
    const copy = new Uint8Array(slice);
    return {
      key,
      size: rec.bytes.byteLength,
      range: rangeMeta,
      httpMetadata: rec.httpMetadata,
      customMetadata: rec.customMetadata,
      body: new ReadableStream({
        start(controller) {
          controller.enqueue(copy);
          controller.close();
        },
      }),
      async arrayBuffer() {
        return copy.buffer.slice(0);
      },
      async text() {
        return new TextDecoder().decode(copy);
      },
      async json() {
        return JSON.parse(new TextDecoder().decode(copy));
      },
    };
  }

  async head(key) {
    this.heads.push(key);
    const rec = this.store.get(key);
    if (!rec) return null;
    return {
      key,
      size: rec.bytes.byteLength,
      httpMetadata: rec.httpMetadata,
      customMetadata: rec.customMetadata,
    };
  }

  async put(key, value, options = {}) {
    const bytes = await toUint8Array(value);
    this.puts.push({ key, size: bytes.byteLength, options });
    this.store.set(key, {
      bytes,
      httpMetadata: options.httpMetadata || {},
      customMetadata: options.customMetadata || {},
    });
    return { key, size: bytes.byteLength };
  }
}

class MockEdgeCache {
  constructor() {
    this.entries = new Map();
    this.matches = [];
    this.puts = [];
  }

  _normalizeKey(key) {
    if (typeof key === 'string') return key;
    if (key instanceof URL) return key.toString();
    if (key && typeof key.url === 'string') return key.url;
    throw new Error(`Invalid cache key: ${String(key)}`);
  }

  async match(key) {
    const url = this._normalizeKey(key);
    this.matches.push(url);
    const stored = this.entries.get(url);
    if (!stored) return undefined;
    return new Response(stored.bytes.slice(0), {
      status: stored.status,
      headers: new Headers(stored.headers),
    });
  }

  async put(key, response) {
    const url = this._normalizeKey(key);
    if (response.status === 206) {
      throw new TypeError('Cannot cache partial (206) response');
    }
    const bytes = new Uint8Array(await response.arrayBuffer());
    const headers = [...response.headers.entries()];
    this.puts.push({ url, status: response.status, size: bytes.byteLength });
    this.entries.set(url, { status: response.status, headers, bytes });
  }
}

class MockExecutionContext {
  constructor() {
    this.promises = [];
  }

  waitUntil(promise) {
    this.promises.push(Promise.resolve(promise));
  }

  async drain() {
    while (this.promises.length > 0) {
      const batch = this.promises.splice(0, this.promises.length);
      await Promise.all(batch);
    }
  }
}

function makeChunkedStream(chunks) {
  return new ReadableStream({
    start(controller) {
      for (const c of chunks) {
        controller.enqueue(typeof c === 'string' ? new TextEncoder().encode(c) : c);
      }
      controller.close();
    },
  });
}

describe('cloudflare-fonts-mirror hardening & fault-injection suite', () => {
  let bucket;
  let env;
  let edgeCache;
  let ctx;
  let fetchCalls;
  let fetchHandler;
  let originalFetch;
  let originalCaches;

  beforeEach(() => {
    workerModule.__resetCachesForTest?.();

    bucket = new MockR2Bucket();
    bucket.seed('catalog.json', JSON.stringify(TEST_CATALOG), {
      httpMetadata: { contentType: 'application/json; charset=utf-8' },
    });
    bucket.seed('official.json', JSON.stringify(TEST_OFFICIAL), {
      httpMetadata: { contentType: 'application/json; charset=utf-8' },
    });
    env = { FONTS_BUCKET: bucket };

    edgeCache = new MockEdgeCache();
    ctx = new MockExecutionContext();
    fetchCalls = [];
    fetchHandler = async (url) => {
      throw new Error(`Unexpected real network fetch attempted in offline test: ${url}`);
    };

    originalFetch = globalThis.fetch;
    globalThis.fetch = vi.fn(async (input, init) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      fetchCalls.push({ url, init });
      return fetchHandler(url, init);
    });

    originalCaches = globalThis.caches;
    globalThis.caches = { default: edgeCache };
  });

  afterEach(() => {
    vi.restoreAllMocks();
    globalThis.fetch = originalFetch;
    if (originalCaches === undefined) {
      delete globalThis.caches;
    } else {
      globalThis.caches = originalCaches;
    }
  });

  function stubDigestForFixture(fixtureBytes, pinnedHex) {
    const realDigest = crypto.subtle.digest.bind(crypto.subtle);
    const spy = vi.spyOn(crypto.subtle, 'digest').mockImplementation(async (algo, data) => {
      const u8 =
        data instanceof Uint8Array
          ? data
          : data instanceof ArrayBuffer
            ? new Uint8Array(data)
            : new Uint8Array(data.buffer, data.byteOffset, data.byteLength);
      if (String(algo).toUpperCase() === 'SHA-256' && bytesEqual(u8, fixtureBytes)) {
        return hexToArrayBuffer(pinnedHex);
      }
      return realDigest(algo, data);
    });
    return spy;
  }

  // (a) Unlisted runtime version / archive -> 404 & 0 R2 put()
  it('(a) rejects unlisted /runtime/v1.18.0/... and unlisted v1.23.1 files with 404 and 0 R2 puts', async () => {
    fetchHandler = async () =>
      new Response(new Uint8Array([1, 2, 3, 4]), {
        status: 200,
        headers: { 'Content-Length': '4' },
      });

    const resOldVer = await worker.fetch(
      new Request('https://downloads.photodew.com/runtime/v1.18.0/onnxruntime-linux-x64-1.18.0.tgz'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(resOldVer.status).toBe(404);

    const resCuda = await worker.fetch(
      new Request('https://downloads.photodew.com/runtime/v1.23.1/onnxruntime-linux-x64-gpu-1.23.1.tgz'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(resCuda.status).toBe(404);

    const resProto = await worker.fetch(
      new Request('https://downloads.photodew.com/runtime/constructor/toString'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(resProto.status).toBe(404);

    expect(bucket.puts).toHaveLength(0);
    expect(fetchCalls).toHaveLength(0);
    expect(edgeCache.puts).toHaveLength(0);
  });

  // (b) Allowlisted runtime with tampered bytes -> fail closed & 0 R2 put()
  it('(b) fails closed on tampered allowlisted /runtime/v1.23.1/... bytes with 0 R2 puts (real WebCrypto SHA-256)', async () => {
    const tamperedBytes = new TextEncoder().encode('tampered-onnxruntime-archive-bytes');
    fetchHandler = async (url) => {
      expect(url).toBe(
        'https://github.com/microsoft/onnxruntime/releases/download/v1.23.1/onnxruntime-osx-arm64-1.23.1.tgz',
      );
      return new Response(tamperedBytes, {
        status: 200,
        headers: { 'Content-Length': String(tamperedBytes.byteLength) },
      });
    };

    const res = await worker.fetch(
      new Request('https://downloads.photodew.com/runtime/v1.23.1/onnxruntime-osx-arm64-1.23.1.tgz'),
      env,
      ctx,
    );
    await ctx.drain();

    expect(res.status).toBeGreaterThanOrEqual(500);
    expect(bucket.puts).toHaveLength(0);
    expect(edgeCache.puts).toHaveLength(0);
  });

  // (b-happy) Valid allowlisted runtime warms R2 + Edge Cache
  it('(b-valid) verifies allowlisted runtime SHA-256, writes R2 once, and warms Edge Cache', async () => {
    const runtimeBytes = new TextEncoder().encode('valid-ort-osx-arm64-archive');
    const digestSpy = stubDigestForFixture(
      runtimeBytes,
      EXPECTED_RUNTIME_SHA256['onnxruntime-osx-arm64-1.23.1.tgz'],
    );

    fetchHandler = async () =>
      new Response(runtimeBytes, {
        status: 200,
        headers: { 'Content-Length': String(runtimeBytes.byteLength) },
      });

    const reqUrl = 'https://downloads.photodew.com/runtime/v1.23.1/onnxruntime-osx-arm64-1.23.1.tgz';
    const res1 = await worker.fetch(new Request(reqUrl), env, ctx);
    await ctx.drain();
    expect(res1.status).toBe(200);
    expect(new Uint8Array(await res1.arrayBuffer())).toEqual(runtimeBytes);
    expect(digestSpy).toHaveBeenCalled();
    expect(bucket.puts).toHaveLength(1);
    expect(bucket.puts[0].key).toBe('runtime/v1.23.1/onnxruntime-osx-arm64-1.23.1.tgz');
    expect(edgeCache.puts).toHaveLength(1);

    const r2GetsBeforeSecond = bucket.gets.length;
    const res2 = await worker.fetch(new Request(reqUrl), env, ctx);
    await ctx.drain();
    expect(res2.status).toBe(200);
    expect(new Uint8Array(await res2.arrayBuffer())).toEqual(runtimeBytes);
    expect(bucket.gets.length).toBe(r2GetsBeforeSecond);
    expect(fetchCalls).toHaveLength(1);
  });

  // (c) /download/<id>/900.ttf not in entry.weights -> 404 & 0 R2 put()
  it('(c) rejects /download/<id>/900.ttf when weight is not in entry.weights with 404 and 0 R2 puts, and serves valid weight with real SHA-256', async () => {
    const fakeTtf = new TextEncoder().encode('OTTO-valid-inter-400-ttf-bytes');
    const expectedTtfSha = createHash('sha256').update(fakeTtf).digest('hex');

    fetchHandler = async (url) => {
      if (url.startsWith('https://fonts.googleapis.com/css2')) {
        return new Response('@font-face { src: url(https://fonts.gstatic.com/s/inter/v18/inter-400.ttf) format("truetype"); }', {
          status: 200,
          headers: { 'Content-Type': 'text/css' },
        });
      }
      if (url === 'https://fonts.gstatic.com/s/inter/v18/inter-400.ttf') {
        return new Response(fakeTtf, {
          status: 200,
          headers: { 'Content-Length': String(fakeTtf.byteLength) },
        });
      }
      throw new Error(`Unexpected URL: ${url}`);
    };

    const badRes = await worker.fetch(
      new Request('https://fonts.photodew.com/download/inter/900.ttf'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(badRes.status).toBe(404);
    expect(bucket.puts).toHaveLength(0);
    expect(fetchCalls).toHaveLength(0);

    const okRes = await worker.fetch(
      new Request('https://fonts.photodew.com/download/inter/400.ttf'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(okRes.status).toBe(200);
    expect(okRes.headers.get('X-Font-SHA256')).toBe(expectedTtfSha);
    expect(new Uint8Array(await okRes.arrayBuffer())).toEqual(fakeTtf);
    expect(bucket.puts.map((p) => p.key)).toEqual(['ttf/inter/400.ttf']);
  });

  // (d) /models/u2netp.onnx 1st fetch warms Edge Cache, 2nd fetch hits Edge Cache with 0 R2 get()
  it('(d) warms Edge Cache on 1st /models/u2netp.onnx fetch and serves 2nd fetch from Edge Cache with 0 R2 gets', async () => {
    const modelBytes = new TextEncoder().encode('synthetic-u2netp-onnx-model-payload');
    stubDigestForFixture(modelBytes, EXPECTED_MODEL_SHA256['u2netp.onnx']);

    fetchHandler = async (url) => {
      expect(url).toBe('https://mltest.utteria.com/models/u2netp.onnx');
      return new Response(modelBytes, {
        status: 200,
        headers: { 'Content-Length': String(modelBytes.byteLength) },
      });
    };

    const res1 = await worker.fetch(
      new Request('https://downloads.photodew.com/models/u2netp.onnx'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(res1.status).toBe(200);
    expect(new Uint8Array(await res1.arrayBuffer())).toEqual(modelBytes);
    expect(bucket.puts.map((p) => p.key)).toEqual(['models/u2netp.onnx']);
    expect(edgeCache.puts).toHaveLength(1);

    const getsAfterFirst = bucket.gets.length;
    const res2 = await worker.fetch(
      new Request('https://downloads.photodew.com/models/u2netp.onnx'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(res2.status).toBe(200);
    expect(new Uint8Array(await res2.arrayBuffer())).toEqual(modelBytes);
    expect(bucket.gets.length).toBe(getsAfterFirst);
    expect(fetchCalls).toHaveLength(1);
  });

  it('(d-release) warms Edge Cache on /agent/releases/* and skips Edge Cache for responses > 32 MiB', async () => {
    const sumsBytes = new TextEncoder().encode('deadbeef  PhotoDew-Agent-macos-arm64.dmg\n');
    fetchHandler = async (url) => {
      expect(url).toBe('https://github.com/Utteria/photodew-agent/releases/download/v0.7.5/SHA256SUMS.txt');
      return new Response(sumsBytes, {
        status: 200,
        headers: { 'Content-Length': String(sumsBytes.byteLength) },
      });
    };

    const res1 = await worker.fetch(
      new Request('https://downloads.photodew.com/agent/releases/v0.7.5/SHA256SUMS.txt'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(res1.status).toBe(200);
    expect(edgeCache.puts).toHaveLength(1);

    const getsAfterFirst = bucket.gets.length;
    const res2 = await worker.fetch(
      new Request('https://downloads.photodew.com/agent/releases/v0.7.5/SHA256SUMS.txt'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(res2.status).toBe(200);
    expect(bucket.gets.length).toBe(getsAfterFirst);
    expect(fetchCalls).toHaveLength(1);

    // Pre-seed a >32 MiB asset in R2 (metadata size > 32 MiB) via custom stub to verify 32 MiB Edge Cache threshold
    const bigSize = 33 * 1024 * 1024;
    const originalGet = bucket.get.bind(bucket);
    vi.spyOn(bucket, 'get').mockImplementation(async (key, options) => {
      if (key === 'agent/releases/v0.7.5/PhotoDew-Agent-macos-arm64.dmg') {
        bucket.gets.push(key);
        return {
          key,
          size: bigSize,
          httpMetadata: { contentType: 'application/x-apple-diskimage' },
          customMetadata: {},
          body: makeChunkedStream(['dmg-header']),
        };
      }
      return originalGet(key, options);
    });

    const edgePutsBeforeBig = edgeCache.puts.length;
    const bigRes = await worker.fetch(
      new Request('https://downloads.photodew.com/agent/releases/v0.7.5/PhotoDew-Agent-macos-arm64.dmg'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(bigRes.status).toBe(200);
    expect(edgeCache.puts.length).toBe(edgePutsBeforeBig);

    // Also verify Range / 206 requests never pollute Edge Cache
    const edgePutsBeforeRange = edgeCache.puts.length;
    const rangeRes = await worker.fetch(
      new Request('https://downloads.photodew.com/agent/releases/v0.7.5/SHA256SUMS.txt', {
        headers: { Range: 'bytes=0-3' },
      }),
      env,
      ctx,
    );
    await ctx.drain();
    expect(rangeRes.status).toBe(206);
    expect(await rangeRes.text()).toBe('dead');
    expect(edgeCache.puts.length).toBe(edgePutsBeforeRange);
  });

  // (e) 10 concurrent cold requests to same model trigger exactly 1 upstream fetch()
  it('(e) deduplicates 10 concurrent cold requests to /models/u2netp.onnx into exactly 1 upstream fetch and 1 R2 put', async () => {
    const modelBytes = new TextEncoder().encode('concurrent-singleflight-u2netp-bytes');
    stubDigestForFixture(modelBytes, EXPECTED_MODEL_SHA256['u2netp.onnx']);

    let releaseUpstream;
    const upstreamGate = new Promise((resolve) => {
      releaseUpstream = resolve;
    });

    fetchHandler = async () => {
      await upstreamGate;
      return new Response(modelBytes, {
        status: 200,
        headers: { 'Content-Length': String(modelBytes.byteLength) },
      });
    };

    const pending = Array.from({ length: 10 }, () =>
      worker.fetch(new Request('https://downloads.photodew.com/models/u2netp.onnx'), env, ctx),
    );

    // Let all 10 requests enter the worker and queue behind singleFlight
    await new Promise((r) => setTimeout(r, 20));
    releaseUpstream();

    const responses = await Promise.all(pending);
    await ctx.drain();

    expect(fetchCalls).toHaveLength(1);
    expect(bucket.puts).toHaveLength(1);
    for (const res of responses) {
      expect(res.status).toBe(200);
      expect(new Uint8Array(await res.arrayBuffer())).toEqual(modelBytes);
    }
  });

  // (f) Tampered model SHA-256 -> error & 0 R2 put(); unlisted model -> 404 & 0 R2 put()
  it('(f) fails closed on tampered /models/u2netp.onnx SHA-256 with 0 R2 puts, and returns 404 for unlisted models', async () => {
    const tamperedModel = new TextEncoder().encode('tampered-model-weights-do-not-cache');
    fetchHandler = async () =>
      new Response(tamperedModel, {
        status: 200,
        headers: { 'Content-Length': String(tamperedModel.byteLength) },
      });

    const tamperedRes = await worker.fetch(
      new Request('https://downloads.photodew.com/models/u2netp.onnx'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(tamperedRes.status).toBeGreaterThanOrEqual(500);
    expect(bucket.puts).toHaveLength(0);
    expect(edgeCache.puts).toHaveLength(0);

    const unlistedRes = await worker.fetch(
      new Request('https://downloads.photodew.com/models/birefnet-lite.onnx'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(unlistedRes.status).toBe(404);
    expect(bucket.puts).toHaveLength(0);
    expect(fetchCalls).toHaveLength(1); // Only the tampered u2netp fetch occurred
  });

  // (g) Unknown Content-Length upstream streams to client with 0 R2 put()
  it('(g) streams unknown Content-Length upstream directly to client with 0 R2 puts and 0 Edge Cache puts', async () => {
    fetchHandler = async (url) => {
      if (url.includes('PhotoDew-Agent-macos-arm64.dmg')) {
        return new Response(makeChunkedStream(['chunk-1-', 'chunk-2-', 'chunk-3']), {
          status: 200,
          // Intentionally omit Content-Length
        });
      }
      if (url.startsWith('https://fonts.googleapis.com/css2')) {
        return new Response('@font-face { src: url(https://fonts.gstatic.com/s/inter/v18/chunked.ttf) format("truetype"); }', {
          status: 200,
          headers: { 'Content-Type': 'text/css' },
        });
      }
      if (url === 'https://fonts.gstatic.com/s/inter/v18/chunked.ttf') {
        return new Response(makeChunkedStream(['ttf-part-a-', 'ttf-part-b']), {
          status: 200,
          // Intentionally omit Content-Length
        });
      }
      throw new Error(`Unexpected URL: ${url}`);
    };

    const dmgRes = await worker.fetch(
      new Request('https://downloads.photodew.com/agent/releases/v0.7.5/PhotoDew-Agent-macos-arm64.dmg'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(dmgRes.status).toBe(200);
    expect(await dmgRes.text()).toBe('chunk-1-chunk-2-chunk-3');

    const ttfRes = await worker.fetch(
      new Request('https://fonts.photodew.com/download/inter/400.ttf'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(ttfRes.status).toBe(200);
    expect(await ttfRes.text()).toBe('ttf-part-a-ttf-part-b');

    // Oversized (> 200 MiB) declared Content-Length also bypasses R2 & streams directly
    fetchHandler = async () =>
      new Response(makeChunkedStream(['huge-stream-prefix']), {
        status: 200,
        headers: { 'Content-Length': String(201 * 1024 * 1024) },
      });
    const hugeRes = await worker.fetch(
      new Request('https://downloads.photodew.com/agent/releases/v0.7.5/PhotoDew-Agent-windows-amd64-setup.exe'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(hugeRes.status).toBe(200);
    expect(await hugeRes.text()).toBe('huge-stream-prefix');

    expect(bucket.puts).toHaveLength(0);
    expect(edgeCache.puts).toHaveLength(0);
  });

  // (h) Preview R2 key includes w<prefWeight> matching cache key
  it('(h) includes w<prefWeight> in preview R2 key aligned with Edge Cache key (no weight collision)', async () => {
    const woff400 = new TextEncoder().encode('woff2-inter-400');
    const woff700 = new TextEncoder().encode('woff2-inter-700');

    fetchHandler = async (url) => {
      if (url.startsWith('https://fonts.googleapis.com/css2')) {
        const u = new URL(url);
        const fam = u.searchParams.get('family') || '';
        const w = fam.includes('700') ? '700' : '400';
        return new Response(
          `@font-face { src: url(https://fonts.gstatic.com/s/inter/v18/inter-${w}.woff2) format('woff2'); }`,
          { status: 200, headers: { 'Content-Type': 'text/css' } },
        );
      }
      if (url.endsWith('inter-400.woff2')) {
        return new Response(woff400, { status: 200, headers: { 'Content-Length': String(woff400.byteLength) } });
      }
      if (url.endsWith('inter-700.woff2')) {
        return new Response(woff700, { status: 200, headers: { 'Content-Length': String(woff700.byteLength) } });
      }
      throw new Error(`Unexpected URL: ${url}`);
    };

    const res400 = await worker.fetch(
      new Request('https://fonts.photodew.com/preview/inter.woff2?script=latin&weight=400'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(res400.status).toBe(200);
    expect(new Uint8Array(await res400.arrayBuffer())).toEqual(woff400);

    const res700 = await worker.fetch(
      new Request('https://fonts.photodew.com/preview/inter.woff2?script=latin&weight=700'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(res700.status).toBe(200);
    expect(new Uint8Array(await res700.arrayBuffer())).toEqual(woff700);

    expect(bucket.puts.map((p) => p.key)).toEqual([
      'previews/inter/s-latin-w400.woff2',
      'previews/inter/s-latin-w700.woff2',
    ]);
    expect(edgeCache.puts.map((p) => p.url)).toEqual([
      'https://fonts.photodew.com/preview/inter.woff2?script=latin&weight=400',
      'https://fonts.photodew.com/preview/inter.woff2?script=latin&weight=700',
    ]);
  });

  // (i) Tier 2 commercial-free font triggers 0 proxy fetch() and 0 R2 put()
  it('(i) preserves strict Tier 1 / Tier 2 license boundary: Tier 2 font triggers 0 proxy fetches and 0 R2 puts', async () => {
    fetchHandler = async () => {
      throw new Error('Tier 2 font must never trigger upstream proxy fetch');
    };

    // Case 1: Tier 2 font in official.json only, even with ?family= query injection
    const dlTier2 = await worker.fetch(
      new Request('https://fonts.photodew.com/download/official-satoshi/400.ttf?family=Satoshi'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(dlTier2.status).toBe(404);

    const prevTier2 = await worker.fetch(
      new Request('https://fonts.photodew.com/preview/official-satoshi.woff2?family=Satoshi&script=latin'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(prevTier2.status).toBe(404);

    // Case 2: Non-open-source / official entry even if present inside catalog.json
    const dlCommercial = await worker.fetch(
      new Request('https://fonts.photodew.com/download/official-commercial-test/400.ttf'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(dlCommercial.status).toBe(404);

    const prevCommercial = await worker.fetch(
      new Request('https://fonts.photodew.com/preview/official-commercial-test.woff2?script=latin'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(prevCommercial.status).toBe(404);

    expect(fetchCalls).toHaveLength(0);
    expect(bucket.puts).toHaveLength(0);

    // Official metadata directory endpoint remains served cleanly
    const officialRes = await worker.fetch(
      new Request('https://fonts.photodew.com/official.json'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(officialRes.status).toBe(200);
    const officialJson = await officialRes.json();
    expect(officialJson.fonts[0].officialUrl).toBe('https://www.fontshare.com/fonts/satoshi');
  });

  // (j) fonts.photodew.com vs downloads.photodew.com Edge Cache key normalization
  it('(j) normalizes Edge Cache key across fonts.photodew.com and downloads.photodew.com without cache fragmentation', async () => {
    const modelBytes = new TextEncoder().encode('canonical-host-edge-cache-u2netp');
    stubDigestForFixture(modelBytes, EXPECTED_MODEL_SHA256['u2netp.onnx']);

    fetchHandler = async () =>
      new Response(modelBytes, {
        status: 200,
        headers: { 'Content-Length': String(modelBytes.byteLength) },
      });

    // Warm via fonts.photodew.com
    const res1 = await worker.fetch(
      new Request('https://fonts.photodew.com/models/u2netp.onnx'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(res1.status).toBe(200);
    expect(edgeCache.puts).toHaveLength(1);

    // Fetch via downloads.photodew.com — must hit the exact same Edge Cache entry with 0 R2 get()
    const getsAfterFirst = bucket.gets.length;
    const res2 = await worker.fetch(
      new Request('https://downloads.photodew.com/models/u2netp.onnx'),
      env,
      ctx,
    );
    await ctx.drain();
    expect(res2.status).toBe(200);
    expect(new Uint8Array(await res2.arrayBuffer())).toEqual(modelBytes);
    expect(bucket.gets.length).toBe(getsAfterFirst);
    expect(fetchCalls).toHaveLength(1);
    expect(edgeCache.puts).toHaveLength(1);
  });

  // Static contract check for pinned authoritative digests
  it('(contract) exports exact static ALLOWED_RUNTIMES and MODEL_SPECS with authoritative SHA-256 digests', () => {
    expect(workerModule.ALLOWED_RUNTIMES).toBeDefined();
    expect(Object.keys(workerModule.ALLOWED_RUNTIMES)).toEqual(['v1.23.1']);
    expect(workerModule.ALLOWED_RUNTIMES['v1.23.1']).toEqual(EXPECTED_RUNTIME_SHA256);

    expect(workerModule.MODEL_SPECS).toBeDefined();
    expect(Object.keys(workerModule.MODEL_SPECS).sort()).toEqual(['silueta.onnx', 'u2netp.onnx']);
    expect(workerModule.MODEL_SPECS['u2netp.onnx'].sha256).toBe(EXPECTED_MODEL_SHA256['u2netp.onnx']);
    expect(workerModule.MODEL_SPECS['silueta.onnx'].sha256).toBe(EXPECTED_MODEL_SHA256['silueta.onnx']);
  });

  // HEAD request must not poison Edge Cache with an empty body
  it('(head) does not store null-body HEAD response in Edge Cache before subsequent GET', async () => {
    const modelBytes = new TextEncoder().encode('head-safety-u2netp-bytes');
    stubDigestForFixture(modelBytes, EXPECTED_MODEL_SHA256['u2netp.onnx']);

    fetchHandler = async () =>
      new Response(modelBytes, {
        status: 200,
        headers: { 'Content-Length': String(modelBytes.byteLength) },
      });

    const headRes = await worker.fetch(
      new Request('https://downloads.photodew.com/models/u2netp.onnx', { method: 'HEAD' }),
      env,
      ctx,
    );
    await ctx.drain();
    expect(headRes.status).toBe(200);
    expect(headRes.headers.get('Content-Length')).toBe(String(modelBytes.byteLength));
    expect(edgeCache.puts).toHaveLength(0);

    const getRes = await worker.fetch(
      new Request('https://downloads.photodew.com/models/u2netp.onnx', { method: 'GET' }),
      env,
      ctx,
    );
    await ctx.drain();
    expect(getRes.status).toBe(200);
    expect(new Uint8Array(await getRes.arrayBuffer())).toEqual(modelBytes);
    expect(edgeCache.puts).toHaveLength(1);
  });
});
