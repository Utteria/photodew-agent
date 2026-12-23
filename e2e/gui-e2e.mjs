#!/usr/bin/env node
// SPDX-License-Identifier: MIT
// 100% Offline Hermetic UI-level user-journey E2E acceptance suite for PhotoDew Agent.
// Uses an embedded loopback HTTP fixture server for fonts catalog/preview/TTF,
// ONNX models, and updater manifests — zero external network requests allowed.

import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { chromium } = require('playwright');

const BIN = process.env.AGENT_BIN;
const PORT = Number(process.env.AGENT_E2E_PORT || 43198);
const BASE_URL = `http://127.0.0.1:${PORT}`;

if (!BIN || !fs.existsSync(BIN)) {
  console.error('AGENT_BIN env var must point to a compiled photodew-agent binary');
  process.exit(1);
}

// 1x1 transparent PNG for official font specimen images
const TINY_PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==',
  'base64',
);

// Build a spec-compliant minimal TrueType (.ttf) SFNT binary accepted by both
// golang.org/x/image/font/sfnt.Parse and Chromium's OpenType Sanitizer (FontFace).
function buildMinimalTTF(familyName, styleName = 'Regular') {
  const sfntChecksum = (buf) => {
    let sum = 0;
    const len = buf.length;
    for (let i = 0; i < len; i += 4) {
      const b0 = buf[i] || 0;
      const b1 = buf[i + 1] || 0;
      const b2 = buf[i + 2] || 0;
      const b3 = buf[i + 3] || 0;
      sum = (sum + (((b0 << 24) >>> 0) | (b1 << 16) | (b2 << 8) | b3)) >>> 0;
    }
    return sum >>> 0;
  };

  const pad4 = (buf) => {
    const rem = buf.length % 4;
    return rem === 0 ? buf : Buffer.concat([buf, Buffer.alloc(4 - rem)]);
  };

  const utf16be = (str) => {
    const out = Buffer.alloc(str.length * 2);
    for (let i = 0; i < str.length; i += 1) {
      out.writeUInt16BE(str.charCodeAt(i), i * 2);
    }
    return out;
  };

  // head (54 bytes)
  const head = Buffer.alloc(54);
  head.writeUInt32BE(0x00010000, 0); // version 1.0
  head.writeUInt32BE(0x00010000, 4); // fontRevision 1.0
  head.writeUInt32BE(0, 8); // checkSumAdjustment (filled later)
  head.writeUInt32BE(0x5f0f3cf5, 12); // magicNumber
  head.writeUInt16BE(0x000b, 16); // flags
  head.writeUInt16BE(1000, 18); // unitsPerEm
  head.writeInt16BE(0, 36); // xMin
  head.writeInt16BE(0, 38); // yMin
  head.writeInt16BE(500, 40); // xMax
  head.writeInt16BE(700, 42); // yMax
  head.writeUInt16BE(0, 44); // macStyle
  head.writeUInt16BE(8, 46); // lowestRecPPEM
  head.writeInt16BE(2, 48); // fontDirectionHint
  head.writeInt16BE(0, 50); // indexToLocFormat (short)
  head.writeInt16BE(0, 52); // glyphDataFormat

  // hhea (36 bytes)
  const hhea = Buffer.alloc(36);
  hhea.writeUInt32BE(0x00010000, 0); // version 1.0
  hhea.writeInt16BE(800, 4); // ascender
  hhea.writeInt16BE(-200, 6); // descender
  hhea.writeInt16BE(0, 8); // lineGap
  hhea.writeUInt16BE(600, 10); // advanceWidthMax
  hhea.writeInt16BE(0, 12); // minLeftSideBearing
  hhea.writeInt16BE(0, 14); // minRightSideBearing
  hhea.writeInt16BE(500, 16); // xMaxExtent
  hhea.writeInt16BE(1, 18); // caretSlopeRise
  hhea.writeInt16BE(0, 20); // caretSlopeRun
  hhea.writeUInt16BE(2, 34); // numberOfHMetrics

  // maxp (32 bytes, TrueType v1.0)
  const maxp = Buffer.alloc(32);
  maxp.writeUInt32BE(0x00010000, 0);
  maxp.writeUInt16BE(2, 4); // numGlyphs (.notdef + space)
  maxp.writeUInt16BE(4, 6); // maxPoints
  maxp.writeUInt16BE(1, 8); // maxContours

  // OS/2 (version 4, 96 bytes)
  const os2 = Buffer.alloc(96);
  os2.writeUInt16BE(4, 0); // version
  os2.writeInt16BE(600, 2); // xAvgCharWidth
  os2.writeUInt16BE(400, 4); // usWeightClass
  os2.writeUInt16BE(5, 6); // usWidthClass
  os2.writeUInt16BE(0, 8); // fsType (installable)
  os2.writeInt16BE(650, 10); // ySubscriptXSize
  os2.writeInt16BE(600, 12); // ySubscriptYSize
  os2.writeInt16BE(0, 14); // ySubscriptXOffset
  os2.writeInt16BE(75, 16); // ySubscriptYOffset
  os2.writeInt16BE(650, 18); // ySuperscriptXSize
  os2.writeInt16BE(600, 20); // ySuperscriptYSize
  os2.writeInt16BE(0, 22); // ySuperscriptXOffset
  os2.writeInt16BE(350, 24); // ySuperscriptYOffset
  os2.writeInt16BE(50, 26); // yStrikeoutSize
  os2.writeInt16BE(300, 28); // yStrikeoutPosition
  os2.write('PDRT', 58, 'ascii'); // achVendID
  os2.writeUInt16BE(0x0040, 62); // fsSelection (REGULAR)
  os2.writeUInt16BE(0x0020, 64); // usFirstCharIndex
  os2.writeUInt16BE(0x007e, 66); // usLastCharIndex
  os2.writeInt16BE(800, 68); // sTypoAscender
  os2.writeInt16BE(-200, 70); // sTypoDescender
  os2.writeInt16BE(0, 72); // sTypoLineGap
  os2.writeUInt16BE(800, 74); // usWinAscent
  os2.writeUInt16BE(200, 76); // usWinDescent
  os2.writeUInt32BE(1, 78); // ulCodePageRange1 (Latin 1)
  os2.writeInt16BE(500, 86); // sxHeight
  os2.writeInt16BE(700, 88); // sCapHeight
  os2.writeUInt16BE(0, 90); // usDefaultChar
  os2.writeUInt16BE(0x0020, 92); // usBreakChar
  os2.writeUInt16BE(1, 94); // usMaxContext

  // hmtx (2 glyphs x 4 bytes)
  const hmtx = Buffer.alloc(8);
  hmtx.writeUInt16BE(600, 0);
  hmtx.writeInt16BE(0, 2);
  hmtx.writeUInt16BE(600, 4);
  hmtx.writeInt16BE(0, 6);

  // glyf (1 simple rectangular contour for glyph 0 .notdef, empty glyph 1)
  // Simple glyph: numberOfContours=1, bbox=(0,0,500,700), endPts=[3], instrLen=0,
  // 4 points using on-curve + short deltas.
  const glyf = Buffer.from([
    0x00, 0x01, // numberOfContours = 1
    0x00, 0x00, // xMin = 0
    0x00, 0x00, // yMin = 0
    0x01, 0xf4, // xMax = 500
    0x02, 0xbc, // yMax = 700
    0x00, 0x03, // endPtsOfContours[0] = 3
    0x00, 0x00, // instructionLength = 0
    // flags: 4 points, all on-curve (0x01)
    // pt0: (0,0) -> xSame(0x10), ySame(0x20) -> 0x31
    // pt1: (500,0) -> x 16-bit, ySame(0x20) -> 0x21
    // pt2: (500,700) -> xSame(0x10), y 16-bit -> 0x11
    // pt3: (0,700) -> x 16-bit (-500), ySame(0x20) -> 0x21
    0x31, 0x21, 0x11, 0x21,
    // xCoordinates: +500, -500
    0x01, 0xf4, 0xfe, 0x0c,
    // yCoordinates: +700
    0x02, 0xbc,
  ]);
  const glyfPadded = pad4(glyf);

  // loca (short format: offsets divided by 2; 3 entries for 2 glyphs)
  const loca = Buffer.alloc(6);
  loca.writeUInt16BE(0, 0);
  loca.writeUInt16BE(glyfPadded.length / 2, 2);
  loca.writeUInt16BE(glyfPadded.length / 2, 4);

  // cmap (format 4 mapping 0x0020..0x007E -> glyph 1, plus 0xFFFF sentinel)
  const segCount = 2;
  const subtableLen = 14 + segCount * 8 + 2; // 32 bytes
  const cmap = Buffer.alloc(4 + 8 + subtableLen);
  cmap.writeUInt16BE(0, 0); // version
  cmap.writeUInt16BE(1, 2); // numTables
  cmap.writeUInt16BE(3, 4); // platformID = Windows
  cmap.writeUInt16BE(1, 6); // encodingID = Unicode BMP
  cmap.writeUInt32BE(12, 8); // offset
  let o = 12;
  cmap.writeUInt16BE(4, o); o += 2; // format 4
  cmap.writeUInt16BE(subtableLen, o); o += 2; // length
  cmap.writeUInt16BE(0, o); o += 2; // language
  cmap.writeUInt16BE(segCount * 2, o); o += 2; // segCountX2
  cmap.writeUInt16BE(4, o); o += 2; // searchRange
  cmap.writeUInt16BE(1, o); o += 2; // entrySelector
  cmap.writeUInt16BE(0, o); o += 2; // rangeShift
  cmap.writeUInt16BE(0x007e, o); o += 2; // endCode[0]
  cmap.writeUInt16BE(0xffff, o); o += 2; // endCode[1]
  cmap.writeUInt16BE(0, o); o += 2; // reservedPad
  cmap.writeUInt16BE(0x0020, o); o += 2; // startCode[0]
  cmap.writeUInt16BE(0xffff, o); o += 2; // startCode[1]
  cmap.writeInt16BE(1 - 0x0020, o); o += 2; // idDelta[0] (maps 0x20 -> 1)
  cmap.writeInt16BE(1, o); o += 2; // idDelta[1]
  cmap.writeUInt16BE(0, o); o += 2; // idRangeOffset[0]
  cmap.writeUInt16BE(0, o); // idRangeOffset[1]

  // name table (Platform 3, Encoding 1, Language 0x0409)
  const psName = `${familyName.replace(/[^A-Za-z0-9]/g, '')}-${styleName.replace(/[^A-Za-z0-9]/g, '')}`;
  const fullName = `${familyName} ${styleName}`;
  const nameEntries = [
    [1, familyName],
    [2, styleName],
    [3, `PhotoDew:${psName}`],
    [4, fullName],
    [5, 'Version 1.0'],
    [6, psName],
  ];
  const encodedNames = nameEntries.map(([id, val]) => ({ id, buf: utf16be(val) }));
  const stringOffset = 6 + encodedNames.length * 12;
  const totalStringBytes = encodedNames.reduce((acc, e) => acc + e.buf.length, 0);
  const nameTable = Buffer.alloc(stringOffset + totalStringBytes);
  nameTable.writeUInt16BE(0, 0); // format 0
  nameTable.writeUInt16BE(encodedNames.length, 2);
  nameTable.writeUInt16BE(stringOffset, 4);
  let strCursor = 0;
  encodedNames.forEach((e, idx) => {
    const recOff = 6 + idx * 12;
    nameTable.writeUInt16BE(3, recOff); // platformID = Windows
    nameTable.writeUInt16BE(1, recOff + 2); // encodingID = Unicode BMP
    nameTable.writeUInt16BE(0x0409, recOff + 4); // en-US
    nameTable.writeUInt16BE(e.id, recOff + 6);
    nameTable.writeUInt16BE(e.buf.length, recOff + 8);
    nameTable.writeUInt16BE(strCursor, recOff + 10);
    e.buf.copy(nameTable, stringOffset + strCursor);
    strCursor += e.buf.length;
  });

  // post (format 3.0, 32 bytes)
  const post = Buffer.alloc(32);
  post.writeUInt32BE(0x00030000, 0);

  const tables = [
    { tag: 'OS/2', data: os2 },
    { tag: 'cmap', data: cmap },
    { tag: 'glyf', data: glyfPadded },
    { tag: 'head', data: head },
    { tag: 'hhea', data: hhea },
    { tag: 'hmtx', data: hmtx },
    { tag: 'loca', data: loca },
    { tag: 'maxp', data: maxp },
    { tag: 'name', data: nameTable },
    { tag: 'post', data: post },
  ].sort((a, b) => (a.tag < b.tag ? -1 : 1));

  const numTables = tables.length;
  const searchRange = 16 * Math.pow(2, Math.floor(Math.log2(numTables)));
  const entrySelector = Math.floor(Math.log2(numTables));
  const rangeShift = numTables * 16 - searchRange;

  const headerBuf = Buffer.alloc(12 + numTables * 16);
  headerBuf.writeUInt32BE(0x00010000, 0);
  headerBuf.writeUInt16BE(numTables, 4);
  headerBuf.writeUInt16BE(searchRange, 6);
  headerBuf.writeUInt16BE(entrySelector, 8);
  headerBuf.writeUInt16BE(rangeShift, 10);

  let offset = headerBuf.length;
  let headOffsetInFont = 0;
  const parts = [headerBuf];

  tables.forEach((t, idx) => {
    const padded = pad4(t.data);
    const recOff = 12 + idx * 16;
    headerBuf.write(t.tag, recOff, 4, 'ascii');
    headerBuf.writeUInt32BE(sfntChecksum(padded), recOff + 4);
    headerBuf.writeUInt32BE(offset, recOff + 8);
    headerBuf.writeUInt32BE(t.data.length, recOff + 12);
    if (t.tag === 'head') headOffsetInFont = offset;
    parts.push(padded);
    offset += padded.length;
  });

  const fontBuf = Buffer.concat(parts);
  const wholeSum = sfntChecksum(fontBuf);
  const adjustment = (0xb1b0afba - wholeSum) >>> 0;
  fontBuf.writeUInt32BE(adjustment, headOffsetInFont + 8);
  return fontBuf;
}

// Prepare deterministic synthetic models & fonts for the offline fixture server
const u2netpPayload = Buffer.alloc(320 * 1024, 0x55);
const u2netpSHA256 = crypto.createHash('sha256').update(u2netpPayload).digest('hex');
const siluetaPayload = Buffer.alloc(640 * 1024, 0x66);
const siluetaSHA256 = crypto.createHash('sha256').update(siluetaPayload).digest('hex');

const catalogFontsFixture = [
  {
    id: 'roboto',
    family: 'Roboto',
    category: 'sans-serif',
    scripts: ['latin', 'cyrillic', 'greek', 'vietnamese'],
    weights: [400, 700],
    variable: true,
    license: 'Apache-2.0',
    rank: 1,
  },
  {
    id: 'buda',
    family: 'Buda',
    category: 'display',
    scripts: ['latin'],
    weights: [300],
    variable: false,
    license: 'OFL-1.1',
    rank: 2,
  },
];
for (let i = 1; i <= 63; i += 1) {
  const num = String(i).padStart(2, '0');
  catalogFontsFixture.push({
    id: `fixture-font-${num}`,
    family: `Fixture Sans ${num}`,
    category: i % 2 === 0 ? 'serif' : 'sans-serif',
    scripts: ['latin', 'chinese-sc', 'japanese'],
    weights: i % 3 === 0 ? [400, 700] : [400],
    variable: i % 5 === 0,
    license: 'OFL-1.1',
    rank: i + 2,
  });
}

const officialFontsFixture = Array.from({ length: 6 }, (_, idx) => ({
  id: `official-fixture-${idx + 1}`,
  family: `Official Commercial ${idx + 1}`,
  foundry: 'Fixture Foundry',
  category: 'sans-serif',
  scripts: ['latin', 'chinese-sc', 'japanese'],
  weights: [400, 700],
  license: 'Commercial Free',
  officialUrl: `https://example.invalid/official-fixture-${idx + 1}`,
  specimenNote: `Official Commercial ${idx + 1} Specimen`,
}));

const updaterAssetNames = [
  'PhotoDew-Agent-macos-arm64.dmg',
  'PhotoDew-Agent-macos-amd64.dmg',
  'PhotoDew-Agent-linux-amd64.tar.gz',
  'PhotoDew-Agent-linux-arm64.tar.gz',
  'PhotoDew-Agent-windows-amd64-setup.exe',
  'PhotoDew-Agent-windows-arm64-setup.exe',
];

function startFixtureServer() {
  return new Promise((resolve, reject) => {
    const ttfCache = new Map();
    const getTTF = (family) => {
      if (!ttfCache.has(family)) ttfCache.set(family, buildMinimalTTF(family));
      return ttfCache.get(family);
    };

    const server = http.createServer((req, res) => {
      const urlObj = new URL(req.url || '/', `http://${req.headers.host}`);
      const pathname = urlObj.pathname;
      const addr = server.address();
      const base = `http://127.0.0.1:${addr.port}`;

      if (pathname === '/catalog.json') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(
          JSON.stringify({
            version: 1,
            updatedAt: '2026-12-21T00:00:00Z',
            total: catalogFontsFixture.length,
            mirrorBase: base,
            fonts: catalogFontsFixture,
          }),
        );
        return;
      }

      if (pathname === '/official.json') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ fonts: officialFontsFixture }));
        return;
      }

      if (pathname.startsWith('/preview/') && pathname.endsWith('.woff2')) {
        const fam = urlObj.searchParams.get('family') || 'Fixture Preview';
        const ttf = getTTF(fam);
        res.writeHead(200, {
          'Content-Type': 'font/ttf',
          'Access-Control-Allow-Origin': '*',
          'Cache-Control': 'no-store',
        });
        res.end(ttf);
        return;
      }

      if (pathname.startsWith('/specimens/') && pathname.endsWith('.png')) {
        res.writeHead(200, {
          'Content-Type': 'image/png',
          'Access-Control-Allow-Origin': '*',
        });
        res.end(TINY_PNG);
        return;
      }

      if (pathname.startsWith('/download/') && pathname.endsWith('.ttf')) {
        const fam = urlObj.searchParams.get('family') || 'Fixture Font';
        const ttf = getTTF(fam);
        const sha = crypto.createHash('sha256').update(ttf).digest('hex');
        res.writeHead(200, {
          'Content-Type': 'font/ttf',
          'X-Font-SHA256': sha,
        });
        res.end(ttf);
        return;
      }

      if (pathname === '/models/u2netp.onnx') {
        // Stream in 10 chunks so SSE progress events fire cleanly before completion
        res.writeHead(200, {
          'Content-Type': 'application/octet-stream',
          'Content-Length': String(u2netpPayload.length),
        });
        const chunkSize = u2netpPayload.length / 10;
        let idx = 0;
        const timer = setInterval(() => {
          if (res.writableEnded || res.destroyed) {
            clearInterval(timer);
            return;
          }
          const slice = u2netpPayload.subarray(idx * chunkSize, (idx + 1) * chunkSize);
          res.write(slice);
          idx += 1;
          if (idx >= 10) {
            clearInterval(timer);
            res.end();
          }
        }, 35);
        res.on('close', () => clearInterval(timer));
        return;
      }

      if (pathname === '/models/silueta.onnx') {
        // Slow stream so UI displays progress + SSE emits running events + user can click Cancel
        res.writeHead(200, {
          'Content-Type': 'application/octet-stream',
          'Content-Length': String(siluetaPayload.length),
        });
        const chunkSize = 32 * 1024;
        let offset = 0;
        // Write first chunk immediately so progress > 0 arrives quickly
        res.write(siluetaPayload.subarray(0, chunkSize));
        offset += chunkSize;
        const timer = setInterval(() => {
          if (res.writableEnded || res.destroyed) {
            clearInterval(timer);
            return;
          }
          if (offset >= siluetaPayload.length) {
            clearInterval(timer);
            res.end();
            return;
          }
          res.write(siluetaPayload.subarray(offset, Math.min(offset + chunkSize, siluetaPayload.length)));
          offset += chunkSize;
        }, 250);
        res.on('close', () => clearInterval(timer));
        return;
      }

      if (pathname === '/updater/latest.json') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(
          JSON.stringify({
            tag_name: 'v9.9.9',
            html_url: 'https://github.com/Utteria/photodew-agent/releases/tag/v9.9.9',
            assets: [
              ...updaterAssetNames.map((name) => ({
                name,
                browser_download_url: `${base}/updater/${name}`,
              })),
              {
                name: 'SHA256SUMS.txt',
                browser_download_url: `${base}/updater/SHA256SUMS.txt`,
              },
            ],
          }),
        );
        return;
      }

      if (pathname === '/updater/SHA256SUMS.txt') {
        // Deliberately mismatched checksum to verify fail-closed updater error handling in UI
        const tamperedHash = '0'.repeat(64);
        const body = updaterAssetNames.map((name) => `${tamperedHash}  ${name}\n`).join('');
        res.writeHead(200, { 'Content-Type': 'text/plain; charset=utf-8' });
        res.end(body);
        return;
      }

      if (pathname.startsWith('/updater/PhotoDew-Agent-')) {
        res.writeHead(200, { 'Content-Type': 'application/octet-stream' });
        res.end(Buffer.from('hermetic-tampered-update-payload-bytes'));
        return;
      }

      res.writeHead(404);
      res.end('not found');
    });

    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve({ server, baseUrl: `http://127.0.0.1:${addr.port}` });
    });
  });
}

// Isolate HOME / XDG_CONFIG_HOME so font installs & config writes never touch the host user's dirs.
const sandboxRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'photodew-agent-e2e-'));
const sandboxHome = path.join(sandboxRoot, 'home');
const sandboxDownloads = path.join(sandboxHome, 'Downloads');
const sandboxConfig = path.join(sandboxRoot, 'config');
const customFontDir = path.join(sandboxRoot, 'custom-fonts');
const studioAssetsDir = path.join(sandboxRoot, 'studio-assets');
const studioWorkspaceDir = path.join(sandboxRoot, 'studio-workspace');
fs.mkdirSync(sandboxDownloads, { recursive: true });
fs.mkdirSync(sandboxConfig, { recursive: true });
fs.mkdirSync(customFontDir, { recursive: true });
fs.mkdirSync(studioAssetsDir, { recursive: true });
fs.mkdirSync(studioWorkspaceDir, { recursive: true });
fs.writeFileSync(path.join(studioAssetsDir, 'cinema.cube'), 'LUT_3D_SIZE 17\n');
fs.writeFileSync(path.join(customFontDir, 'CustomRegular.ttf'), buildMinimalTTF('Custom Fixture', 'Regular'));
fs.writeFileSync(path.join(customFontDir, 'CustomBold.ttf'), buildMinimalTTF('Custom Fixture', 'Bold'));

const LAYOUT_SELECTORS = [
  '.pd-catalog-card',
  '.pd-model-row',
  '.pd-dir-row',
  '.pd-version-row',
  '.pd-audit-row',
  '.pd-stat-card',
  '.pd-update-card',
];
const checkedLayoutSelectors = new Set();

async function assertNoLayoutOverflow(page, tabName) {
  const report = await page.evaluate((selectors) => {
    const docOverflow = document.documentElement.scrollWidth - window.innerWidth;
    const main = document.querySelector('.pd-main');
    const mainOverflow = main ? main.scrollWidth - main.clientWidth : 0;
    const violations = [];
    const seen = [];

    for (const sel of selectors) {
      const nodes = [...document.querySelectorAll(`.pd-panel.is-active ${sel}`)];
      let visibleCount = 0;
      nodes.forEach((el, idx) => {
        if (idx >= 25) return;
        const cr = el.getBoundingClientRect();
        if (cr.width === 0 || cr.height === 0) return;
        visibleCount += 1;
        if (cr.right > window.innerWidth + 1 || cr.left < -1) {
          violations.push(`${sel}[${idx}] [${cr.left.toFixed(1)}, ${cr.right.toFixed(1)}] outside viewport [0, ${window.innerWidth}]`);
        }
        for (const child of el.children) {
          const r = child.getBoundingClientRect();
          if (r.width === 0 || r.height === 0) continue;
          if (r.left < cr.left - 1 || r.right > cr.right + 1) {
            violations.push(
              `${sel}[${idx}] child.${child.className} [${r.left.toFixed(1)}, ${r.right.toFixed(1)}] outside container [${cr.left.toFixed(1)}, ${cr.right.toFixed(1)}]`,
            );
          }
        }
      });
      if (visibleCount > 0) seen.push(sel);
    }

    return { docOverflow, mainOverflow, violations, seen };
  }, LAYOUT_SELECTORS);

  for (const s of report.seen) checkedLayoutSelectors.add(s);

  assert(
    report.docOverflow <= 1,
    `[${tabName}] horizontal page overflow detected: ${report.docOverflow}px`,
  );
  assert(
    report.mainOverflow <= 1,
    `[${tabName}] .pd-main horizontal overflow detected: ${report.mainOverflow}px`,
  );
  assert.equal(
    report.violations.length,
    0,
    `[${tabName}] container child geometry overflow: ${report.violations.slice(0, 5).join('; ')}`,
  );
}

// Subscribe to Agent SSE /events stream and collect parsed job events
function connectJobSSE(baseUrl, token) {
  const events = [];
  const controller = new AbortController();
  let readyResolve;
  const ready = new Promise((r) => { readyResolve = r; });

  const done = (async () => {
    const res = await fetch(`${baseUrl}/events?token=${encodeURIComponent(token)}`, {
      headers: { Origin: 'https://photodew.com', Accept: 'text/event-stream' },
      signal: controller.signal,
    });
    assert.equal(res.status, 200, 'SSE /events must return HTTP 200 with valid pairing token');
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    while (true) {
      const { value, done: streamDone } = await reader.read();
      if (streamDone) break;
      buffer += decoder.decode(value, { stream: true });
      const frames = buffer.split('\n\n');
      buffer = frames.pop() || '';
      for (const frame of frames) {
        let evName = '';
        let dataStr = '';
        for (const line of frame.split('\n')) {
          if (line.startsWith('event:')) evName = line.slice(6).trim();
          else if (line.startsWith('data:')) dataStr += line.slice(5).trim();
        }
        if (evName === 'ready') readyResolve();
        if (evName === 'job' && dataStr) {
          try {
            events.push(JSON.parse(dataStr));
          } catch {
            // ignore malformed frame
          }
        }
      }
    }
  })().catch(() => {
    // aborted cleanly on shutdown
  });

  return {
    ready,
    events,
    close: () => controller.abort(),
    done,
  };
}

let child = null;
let fixtureServer = null;

async function waitForServer(agentLogsRef, timeoutMs = 15000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const r = await fetch(`${BASE_URL}/api/status`);
      if (r.ok) return;
    } catch {
      // retry
    }
    await new Promise((r) => setTimeout(r, 150));
  }
  throw new Error(`Agent did not become ready on ${BASE_URL} within ${timeoutMs}ms.\nLogs:\n${agentLogsRef.value}`);
}

async function run() {
  const fixture = await startFixtureServer();
  fixtureServer = fixture.server;
  const fixtureBase = fixture.baseUrl;

  const agentLogsRef = { value: '' };
  child = spawn(BIN, ['--daemon', '--port', String(PORT)], {
    env: {
      ...process.env,
      HOME: sandboxHome,
      XDG_CONFIG_HOME: sandboxConfig,
      LANG: 'en_US.UTF-8',
      PHOTODEW_CATALOG_MIRROR_URL: fixtureBase,
      PHOTODEW_MODELS_MIRROR_URL: `${fixtureBase}/models`,
      PHOTODEW_MODELS_SHA256_OVERRIDES: `u2netp=${u2netpSHA256}:${u2netpPayload.length},silueta=${siluetaSHA256}:${siluetaPayload.length}`,
      PHOTODEW_UPDATER_MANIFEST_URL: `${fixtureBase}/updater/latest.json`,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  child.stdout.on('data', (d) => { agentLogsRef.value += d.toString(); });
  child.stderr.on('data', (d) => { agentLogsRef.value += d.toString(); });

  await waitForServer(agentLogsRef);
  const browser = await chromium.launch();
  const context = await browser.newContext({ viewport: { width: 1024, height: 760 } });

  const externalRequests = [];
  await context.route('**/*', (route) => {
    const reqUrl = route.request().url();
    if (reqUrl.startsWith('data:') || reqUrl.startsWith('blob:')) {
      return route.continue();
    }
    const parsed = new URL(reqUrl);
    if (parsed.hostname !== '127.0.0.1' && parsed.hostname !== 'localhost') {
      externalRequests.push(reqUrl);
      return route.abort('blockedbyclient');
    }
    return route.continue();
  });

  const page = await context.newPage();

  const runtimeErrors = [];
  const preview200Urls = [];
  const serverErrors = [];

  page.on('pageerror', (err) => runtimeErrors.push(`pageerror: ${err.message}`));
  page.on('console', (msg) => {
    if (msg.type() === 'error') runtimeErrors.push(`console.error: ${msg.text()}`);
  });
  page.on('response', (res) => {
    const url = res.url();
    if (url.includes('/preview/') && url.includes('.woff2') && res.status() === 200) {
      preview200Urls.push(url);
    }
    if (url.startsWith(BASE_URL) && res.status() >= 500) {
      serverErrors.push(`${res.status()} ${url}`);
    }
  });

  let sseClient = null;

  try {
    // 1. Overview journey + Updater tampered-checksum fail-closed UI verification
    await page.goto(`${BASE_URL}/`, { waitUntil: 'networkidle' });
    await page.waitForFunction(() => {
      const tok = (document.getElementById('pairing-token')?.textContent || '').trim();
      return /^[0-9a-f]{16,}$/i.test(tok);
    });
    const connStatus = (await page.textContent('#stat-endpoint'))?.trim() || '';
    assert(connStatus.length > 0 && !connStatus.includes('127.0.0.1'), `connection status should be human-friendly, got: ${connStatus}`);
    const statusJson = await (await fetch(`${BASE_URL}/api/status`)).json();
    assert.equal(statusJson.endpoint, BASE_URL, '/api/status endpoint should match running loopback address');
    await page.click('#copy-token-btn');

    // Trigger manual update check against local fixture server -> v9.9.9 available
    await page.click('#check-update-btn');
    await page.waitForSelector('#update-card.is-available', { timeout: 10000 });
    const verBadge = await page.textContent('#update-card-ver');
    assert(verBadge && verBadge.includes('9.9.9'), `Expected v9.9.9 in update card, got: ${verBadge}`);
    await assertNoLayoutOverflow(page, 'overview');

    // Click Update & Restart -> tampered SHA256SUMS.txt MUST fail closed and surface error in UI
    await page.click('#apply-update-btn');
    await page.waitForFunction(() => {
      const desc = document.getElementById('update-card-desc');
      return desc && desc.classList.contains('is-error') && /checksum/i.test(desc.textContent || '');
    }, undefined, { timeout: 15000 });
    await assertNoLayoutOverflow(page, 'overview-update-error');
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'overview.png') });
    }
    console.log('[PASS] 1. Overview: version, endpoint, pairing token, updater checksum-failure UI + layout geometry');

    // 2. Global i18n & RTL journey + strict 36-locale 100% key coverage gate
    const i18nAudit = await page.evaluate(() => {
      const locales = (window.PHOTODEW_LOCALES || []).map((l) => l.code);
      const msgs = window.PHOTODEW_MESSAGES || {};
      const en = msgs.en || {};
      const enKeys = Object.keys(en);
      const issues = [];
      for (const code of locales) {
        const dict = msgs[code];
        if (!dict) {
          issues.push(`missing locale ${code}`);
          continue;
        }
        for (const k of enKeys) {
          if (!dict[k] || !String(dict[k]).trim()) {
            issues.push(`${code}.${k} missing`);
          }
        }
        if (code !== 'en' && (dict.catalogTitle === en.catalogTitle || dict.catalogDesc === en.catalogDesc)) {
          issues.push(`${code} catalog copy untranslated`);
        }
      }
      return { localeCount: locales.length, keyCount: enKeys.length, issues };
    });
    assert.equal(i18nAudit.localeCount, 36, 'Expected 36 locales');
    assert.equal(i18nAudit.issues.length, 0, `i18n coverage gaps: ${i18nAudit.issues.slice(0, 10).join(', ')}`);

    await page.selectOption('#locale-select', 'ar');
    assert.equal(await page.getAttribute('html', 'dir'), 'rtl', 'Arabic must switch document to RTL');
    await assertNoLayoutOverflow(page, 'rtl-ar-overview');
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'rtl-ar-overview.png') });
    }
    await page.selectOption('#locale-select', 'ja');
    assert.equal(await page.getAttribute('html', 'dir'), 'ltr', 'Japanese must be LTR');
    const jaCatalogTitle = await page.textContent('#tab-catalog h1');
    assert.notEqual(jaCatalogTitle, 'Global Free Commercial Fonts', 'Japanese catalog title must be translated');
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.click('button[data-tab="catalog"]');
      await page.waitForSelector('#catalog-list .pd-catalog-card', { timeout: 20000 });
      await page.waitForTimeout(400);
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'ja-catalog.png') });
      await page.click('button[data-tab="overview"]');
    }
    await page.selectOption('#locale-select', 'zh-CN');
    assert.equal(await page.getAttribute('html', 'lang'), 'zh-CN');
    console.log(`[PASS] 2. i18n 100% coverage (${i18nAudit.localeCount} locales x ${i18nAudit.keyCount} keys) & RTL switching`);

    // 3. Local Fonts journey: real click on #import-fonts-local-btn (filechooser), custom folder, style pills, slider, search, rescan
    await page.click('button[data-tab="fonts"]');
    await page.waitForSelector('#tab-fonts.is-active');
    await page.click('#add-dir-btn');
    await page.waitForSelector('#dir-feedback.is-error');

    await page.fill('#custom-dir-input', customFontDir);
    await page.click('#add-dir-btn');
    await page.waitForFunction(
      (dir) => (document.getElementById('custom-dirs-list')?.textContent || '').includes(dir),
      customFontDir,
    );
    await assertNoLayoutOverflow(page, 'local-fonts-with-custom-dir');

    // Real user click on #import-fonts-local-btn triggering filechooser (NO direct setInputFiles bypass)
    const localImportPath = path.join(sandboxRoot, 'LocalChooserSample.ttf');
    fs.writeFileSync(localImportPath, buildMinimalTTF('Local Chooser Font', 'Regular'));
    const [localChooser] = await Promise.all([
      page.waitForEvent('filechooser'),
      page.click('#import-fonts-local-btn'),
    ]);
    await localChooser.setFiles(localImportPath);
    await page.waitForFunction(() => {
      const fb = document.getElementById('dir-feedback');
      return fb && (fb.textContent || '').includes('Local Chooser Font') && !fb.classList.contains('is-error');
    }, undefined, { timeout: 10000 });

    await page.click('#custom-dirs-list .pd-dir-row button');
    await page.waitForFunction(
      (dir) => !(document.getElementById('custom-dirs-list')?.textContent || '').includes(dir),
      customFontDir,
    );

    const localCountBefore = await page.locator('#font-list .pd-font-row').count();
    if (await page.locator('#fonts-load-more').isVisible()) {
      await page.click('#fonts-load-more');
      const localCountAfter = await page.locator('#font-list .pd-font-row').count();
      assert(localCountAfter > localCountBefore, 'Local Fonts Load More must append more rows');
    }
    await page.locator('#local-size-slider').fill('36');
    await page.locator('#local-size-slider').dispatchEvent('input');
    assert.equal(await page.textContent('#local-size-val'), '36px');
    const stylePills = page.locator('#font-list .pd-style-pill');
    if ((await stylePills.count()) >= 2) {
      await stylePills.nth(1).click();
    }
    await page.waitForTimeout(200);
    await assertNoLayoutOverflow(page, 'local-fonts');
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'local-fonts.png') });
    }

    await page.fill('#font-search', '__definitely_nonexistent_font_xyz__');
    assert.equal(await page.locator('#font-list .pd-font-row').count(), 0);
    await page.fill('#font-search', '');
    await page.click('#rescan-fonts-btn');
    console.log('[PASS] 3. Local Fonts: #import-fonts-local-btn filechooser, custom folder, pagination, search, rescan');

    // 4. Free Fonts Catalog journey (100% offline fixture mirror): infinite scroll 30 -> 60, preview 200, slider, search, variable
    await page.click('button[data-tab="catalog"]');
    await page.waitForSelector('#catalog-list .pd-catalog-card', { timeout: 20000 });

    await page.selectOption('#catalog-source-select', 'direct');
    await page.selectOption('#catalog-script-select', 'all');
    await page.waitForFunction(() => document.querySelectorAll('#catalog-list .pd-catalog-card').length === 30);
    assert.equal(await page.locator('#catalog-load-more').isVisible(), true, 'Load More must be visible for 65 fixture fonts');
    const moreText1 = await page.textContent('#catalog-load-more');
    assert(moreText1.includes('30 /'), `Expected progress label on Load More, got: ${moreText1}`);

    // Scroll .pd-main to bottom -> infinite scroll must auto-append next 30 fonts
    await page.evaluate(() => {
      const m = document.querySelector('.pd-main');
      if (m) m.scrollTop = m.scrollHeight;
    });
    await page.waitForFunction(() => document.querySelectorAll('#catalog-list .pd-catalog-card').length >= 60, undefined, {
      timeout: 8000,
    });
    const loadedCount = await page.locator('#catalog-list .pd-catalog-card').count();
    const uniqueIds = await page.evaluate(() => {
      const ids = [...document.querySelectorAll('#catalog-list .pd-catalog-card')].map((el) => el.dataset.fontId);
      return new Set(ids).size;
    });
    assert.equal(uniqueIds, loadedCount, 'Infinite scroll must append distinct new fonts without duplicates');

    const previewSample = await page.textContent('#catalog-list .pd-catalog-card__preview');
    assert(previewSample && previewSample.length > 10, 'fixed specimen text should render');
    await page.locator('#catalog-size-slider').fill('38');
    await page.locator('#catalog-size-slider').dispatchEvent('input');
    assert.equal(await page.textContent('#catalog-size-val'), '38px');

    await page.fill('#catalog-search', 'Roboto');
    await page.waitForTimeout(400);
    const robotoCount = await page.locator('#catalog-list .pd-catalog-card').count();
    assert(robotoCount >= 1 && robotoCount < 30, 'Search must narrow catalog');
    assert.equal(await page.locator('#catalog-load-more').isVisible(), false, 'Load More must hide when all filtered items are shown');
    await page.check('#catalog-only-variable');
    assert((await page.locator('#catalog-list .pd-catalog-card').count()) >= 1);
    await page.uncheck('#catalog-only-variable');

    for (let i = 0; i < 20 && preview200Urls.length === 0; i += 1) {
      await page.waitForTimeout(150);
    }
    assert(preview200Urls.length >= 1, 'Expected at least one hermetic /preview/*.woff2 HTTP 200 response');
    assert(
      preview200Urls.every((u) => u.startsWith(fixtureBase)),
      `All preview URLs must hit local fixture server, got: ${preview200Urls.join(', ')}`,
    );
    await assertNoLayoutOverflow(page, 'free-fonts');
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'free-fonts.png') });
    }
    console.log(`[PASS] 4. Free Fonts (offline): Load More (30->60 unique), slider, search, ${preview200Urls.length} hermetic woff2 previews`);

    // 5. Real one-click Install (verified X-Font-SHA256) + Installed filter + Uninstall loop
    await page.fill('#catalog-search', 'Buda');
    await page.waitForTimeout(400);
    const budaCard = page.locator('#catalog-list .pd-catalog-card[data-font-id="buda"]');
    await budaCard.waitFor({ state: 'visible', timeout: 10000 });
    await budaCard.locator('button').click();
    await page.waitForFunction(() => {
      const btn = document.querySelector('#catalog-list .pd-catalog-card[data-font-id="buda"] button');
      return btn && !btn.disabled && !btn.classList.contains('pd-btn--primary');
    }, undefined, { timeout: 15000 });

    await page.fill('#catalog-search', '');
    await page.check('#catalog-only-installed');
    await page.waitForSelector('#catalog-list .pd-catalog-card[data-font-id="buda"]');

    await page.click('#catalog-list .pd-catalog-card[data-font-id="buda"] button');
    await page.waitForFunction(() => !document.querySelector('#catalog-list .pd-catalog-card[data-font-id="buda"]'));
    await page.uncheck('#catalog-only-installed');
    console.log('[PASS] 5. Free Fonts Install (X-Font-SHA256 verified) -> Installed Filter -> Uninstall lifecycle');

    // 6. Tier-2 Official Commercial Fonts + Downloads auto-detect banner + real #import-fonts-catalog-btn filechooser click
    await page.selectOption('#catalog-source-select', 'official');
    await page.selectOption('#catalog-script-select', 'all');
    await page.waitForSelector('#catalog-list .pd-catalog-card[data-official="1"]');
    const officialCount = await page.locator('#catalog-list .pd-catalog-card[data-official="1"]').count();
    assert(officialCount >= 5, `Expected >= 5 curated official fonts, got ${officialCount}`);

    // Write a valid hermetic TTF into sandbox ~/Downloads to simulate user downloading from official site
    const dlFontPath = path.join(sandboxDownloads, 'OfficialSample-Regular.ttf');
    fs.writeFileSync(dlFontPath, buildMinimalTTF('Official Sample', 'Regular'));

    await page.click('#catalog-list .pd-catalog-card[data-official="1"] button');
    await page.waitForSelector('#download-banner:not([hidden])', { timeout: 10000 });
    await page.click('#download-banner-install');
    await page.locator('#download-banner').waitFor({ state: 'hidden', timeout: 10000 });

    // Real user click on #import-fonts-catalog-btn triggering filechooser (NO direct setInputFiles bypass)
    const catalogImportPath = path.join(sandboxRoot, 'CatalogChooserSample.ttf');
    fs.writeFileSync(catalogImportPath, buildMinimalTTF('Catalog Chooser Font', 'Regular'));
    const [catalogChooser] = await Promise.all([
      page.waitForEvent('filechooser'),
      page.click('#import-fonts-catalog-btn'),
    ]);
    await catalogChooser.setFiles(catalogImportPath);
    await page.waitForFunction(() => {
      const fb = document.getElementById('catalog-feedback');
      return fb && (fb.textContent || '').includes('Catalog Chooser Font') && !fb.classList.contains('is-error');
    }, undefined, { timeout: 10000 });
    console.log(`[PASS] 6. Official Fonts (${officialCount}) + Downloads banner + #import-fonts-catalog-btn filechooser`);

    // 7. Studio: Assets, Cutout Models (Download + SSE progress + Cancel + Complete + Remove), Workspaces + Rollback
    const blockedRes = await fetch(`${BASE_URL}/api/status`, {
      headers: { Origin: 'https://photodew.com' },
    });
    assert.equal(blockedRes.status, 403, '/api/status must reject external origins with 403');

    const rpcRes = await fetch(`${BASE_URL}/rpc`, {
      method: 'POST',
      headers: {
        Origin: 'https://photodew.com',
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({ id: 'xss-check', method: '<img src=x onerror="window.__xss=1">', params: {} }),
    });
    assert.equal(rpcRes.status, 401);

    const token = (await page.textContent('#pairing-token'))?.trim() || '';
    sseClient = connectJobSSE(BASE_URL, token);
    await sseClient.ready;

    await page.click('button[data-tab="studio"]');
    await page.waitForSelector('#tab-studio.is-active');
    await page.click('button[data-studio-pane="assets"]');
    await page.waitForSelector('#studio-pane-assets.is-active');
    await page.fill('#asset-dir-input', studioAssetsDir);
    await page.click('#add-asset-btn');
    await page.waitForFunction(() => document.getElementById('assets-count-badge')?.textContent === '1');

    // Models pane: test slow download + live progress bar + SSE progress + Cancel, then full verified download + Remove
    await page.click('button[data-studio-pane="models"]');
    await page.waitForSelector('#studio-pane-models.is-active');
    await page.waitForFunction(() => document.querySelectorAll('#models-list .pd-model-row').length === 2);
    const modelsRpc = await fetch(`${BASE_URL}/rpc`, {
      method: 'POST',
      headers: { Origin: 'https://photodew.com', 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: 'models-list', method: 'agent.models.list', params: {} }),
    });
    assert.equal(modelsRpc.status, 200);
    const modelsRpcData = await modelsRpc.json();
    assert.equal(modelsRpcData.result?.models?.length, 2, 'agent.models.list must return u2netp + silueta');

    // (a) Slow download on silueta -> progress bar + SSE running progress -> click Cancel -> SSE cancelled
    const siluetaRow = page.locator('#models-list .pd-model-row[data-model-id="silueta"]');
    await siluetaRow.locator('button.pd-btn--primary').click();
    await siluetaRow.locator('.pd-progress-track').waitFor({ state: 'visible', timeout: 8000 });
    await assertNoLayoutOverflow(page, 'studio-models-downloading');

    // Wait for at least one SSE running progress event for silueta
    const sseWaitStart = Date.now();
    while (
      Date.now() - sseWaitStart < 8000 &&
      !sseClient.events.some((e) => e.modelId === 'silueta' && e.state === 'running' && e.progress > 0)
    ) {
      await page.waitForTimeout(100);
    }
    assert(
      sseClient.events.some((e) => e.modelId === 'silueta' && e.state === 'running' && e.progress > 0),
      `Expected SSE running progress event for silueta, got: ${JSON.stringify(sseClient.events)}`,
    );

    // Click Cancel button on silueta row
    await siluetaRow.locator('button.pd-btn--ghost').click();
    await siluetaRow.locator('button.pd-btn--primary').waitFor({ state: 'visible', timeout: 8000 });
    const cancelWaitStart = Date.now();
    while (
      Date.now() - cancelWaitStart < 5000 &&
      !sseClient.events.some((e) => e.modelId === 'silueta' && e.state === 'cancelled')
    ) {
      await page.waitForTimeout(100);
    }
    assert(
      sseClient.events.some((e) => e.modelId === 'silueta' && e.state === 'cancelled'),
      `Expected SSE cancelled event for silueta, got: ${JSON.stringify(sseClient.events)}`,
    );

    // (b) Full verified download on u2netp -> SSE progress + completed -> Installed badge -> Remove
    const u2netpRow = page.locator('#models-list .pd-model-row[data-model-id="u2netp"]');
    await u2netpRow.locator('button.pd-btn--primary').click();
    await u2netpRow.locator('.pd-badge--success').waitFor({ state: 'visible', timeout: 15000 });
    assert(
      sseClient.events.some((e) => e.modelId === 'u2netp' && e.state === 'running' && e.progress > 0),
      `Expected SSE running progress event for u2netp, got: ${JSON.stringify(sseClient.events)}`,
    );
    assert(
      sseClient.events.some((e) => e.modelId === 'u2netp' && e.state === 'completed' && e.progress === 1),
      `Expected SSE completed event for u2netp, got: ${JSON.stringify(sseClient.events)}`,
    );
    await assertNoLayoutOverflow(page, 'studio-models-installed');
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'studio-models.png') });
    }
    // Remove u2netp cleanly
    await u2netpRow.locator('button.pd-btn--ghost').click();
    await u2netpRow.locator('button.pd-btn--primary').waitFor({ state: 'visible', timeout: 8000 });

    await page.click('button[data-studio-pane="ws"]');
    await page.waitForSelector('#studio-pane-ws.is-active');
    await page.fill('#ws-dir-input', studioWorkspaceDir);
    await page.click('#add-ws-btn');
    await page.waitForSelector('#ws-dirs-list .pd-dir-row');

    const rootId = await page.getAttribute('#ws-dirs-list .pd-dir-row', 'data-root-id');

    const unauthWs = await fetch(`${BASE_URL}/rpc`, {
      method: 'POST',
      headers: { Origin: 'https://photodew.com', 'Content-Type': 'application/json' },
      body: JSON.stringify({
        id: 'ws-unauth',
        method: 'agent.workspace.write',
        params: { rootId, relPath: 'hero.psd', dataBase64: Buffer.from('v1').toString('base64') },
      }),
    });
    assert.equal(unauthWs.status, 401, 'workspace write without pairing token must return 401');

    for (const [label, content] of [['Draft 1', 'psd-v1-bytes'], ['Draft 2', 'psd-v2-bytes']]) {
      const wr = await fetch(`${BASE_URL}/rpc`, {
        method: 'POST',
        headers: {
          Origin: 'https://photodew.com',
          'Content-Type': 'application/json',
          'X-Photoia-Token': token,
        },
        body: JSON.stringify({
          id: 'ws-write',
          method: 'agent.workspace.write',
          params: {
            rootId,
            relPath: 'hero.psd',
            kind: 'manual',
            label,
            dataBase64: Buffer.from(content).toString('base64'),
          },
        }),
      });
      assert.equal(wr.status, 200);
    }

    await page.click('#ws-dirs-list .pd-dir-row button');
    await page.waitForSelector('#ws-versions-box .pd-version-row');
    await page.click('#ws-versions-box .pd-version-row button');
    await page.waitForFunction(() => document.querySelectorAll('#ws-versions-box .pd-version-row').length === 2);
    await page.locator('#ws-versions-box .pd-version-row button').nth(1).click();
    await page.waitForFunction(() => document.querySelectorAll('#ws-versions-box .pd-version-row').length === 3);
    const restoredContent = fs.readFileSync(path.join(studioWorkspaceDir, 'hero.psd'), 'utf8');
    assert.equal(restoredContent, 'psd-v1-bytes', 'Restored file on disk must match v1 content');

    await assertNoLayoutOverflow(page, 'studio-ws');
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'studio-zh.png') });
    }
    console.log('[PASS] 7. Studio: Assets, Models (SSE progress/cancel/verify/remove), Direct-Save + Version Rollback');

    // 8. Audit Log & XSS safety + geometry check
    await page.click('button[data-tab="security"]');
    await page.evaluate(() => loadStatus());
    await page.waitForSelector('#audit-list .pd-audit-row');
    await assertNoLayoutOverflow(page, 'audit-log');
    const xssTriggered = await page.evaluate(() => Boolean(window.__xss));
    assert.equal(xssTriggered, false, 'Audit log must escape HTML and never execute injected markup');
    console.log('[PASS] 8. Security isolation (403 on external /api/status) & Audit Log XSS safety');

    // Confirm all 7 required layout selectors were actually observed and verified
    const missingSelectors = LAYOUT_SELECTORS.filter((s) => !checkedLayoutSelectors.has(s));
    assert.equal(
      missingSelectors.length,
      0,
      `Expected all layout selectors to be verified, missing: ${missingSelectors.join(', ')}`,
    );

    assert.equal(externalRequests.length, 0, `Offline hermetic violation — external requests attempted: ${externalRequests.join(', ')}`);
    assert.equal(serverErrors.length, 0, `Unexpected 5xx responses: ${serverErrors.join(', ')}`);
    assert.equal(runtimeErrors.length, 0, `Unexpected browser runtime errors: ${runtimeErrors.join('; ')}`);
    console.log('\nALL OFFLINE HERMETIC USER-JOURNEY UI E2E ACCEPTANCE CHECKS PASSED!');
  } finally {
    if (sseClient) sseClient.close();
    await browser.close();
  }
}

run()
  .catch((err) => {
    console.error('\nUI E2E ACCEPTANCE FAILED:', err);
    process.exitCode = 1;
  })
  .finally(() => {
    if (child) child.kill('SIGTERM');
    if (fixtureServer) fixtureServer.close();
    fs.rmSync(sandboxRoot, { recursive: true, force: true });
  });
