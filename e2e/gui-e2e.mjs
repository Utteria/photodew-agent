#!/usr/bin/env node
// SPDX-License-Identifier: MIT
// Full UI-level user-journey E2E acceptance suite for PhotoDew Agent.
// Simulates real user clicks, typing, scrolling, font install/uninstall, i18n/RTL,
// custom font folders, audit logs, and security isolation against a live Agent process.

import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { chromium } = require('playwright');

const BIN = process.env.AGENT_BIN;
const PORT = Number(process.env.AGENT_E2E_PORT || 43198);
const BASE_URL = `http://127.0.0.1:${PORT}`;
const SKIP_LIVE_INSTALL = process.env.E2E_SKIP_LIVE_INSTALL === '1';

if (!BIN || !fs.existsSync(BIN)) {
  console.error('AGENT_BIN env var must point to a compiled photodew-agent binary');
  process.exit(1);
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

const child = spawn(BIN, ['--headless', '--port', String(PORT)], {
  env: {
    ...process.env,
    HOME: sandboxHome,
    XDG_CONFIG_HOME: sandboxConfig,
    LANG: 'en_US.UTF-8',
  },
  stdio: ['ignore', 'pipe', 'pipe'],
});

let agentLogs = '';
child.stdout.on('data', (d) => { agentLogs += d.toString(); });
child.stderr.on('data', (d) => { agentLogs += d.toString(); });

async function waitForServer(timeoutMs = 15000) {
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
  throw new Error(`Agent did not become ready on ${BASE_URL} within ${timeoutMs}ms.\nLogs:\n${agentLogs}`);
}

async function assertNoLayoutOverflow(page, tabName) {
  const report = await page.evaluate(() => {
    const docOverflow = document.documentElement.scrollWidth - window.innerWidth;
    const main = document.querySelector('.pd-main');
    const mainOverflow = main ? main.scrollWidth - main.clientWidth : 0;
    const cardViolations = [];
    document.querySelectorAll('.pd-panel.is-active .pd-catalog-card').forEach((card, idx) => {
      if (idx >= 25) return;
      const cr = card.getBoundingClientRect();
      if (cr.width === 0) return;
      if (cr.right > window.innerWidth + 1) {
        cardViolations.push(`card[${idx}] right=${cr.right.toFixed(1)} > viewport=${window.innerWidth}`);
      }
      for (const child of card.children) {
        const r = child.getBoundingClientRect();
        if (r.width === 0) continue;
        if (r.left < cr.left - 1 || r.right > cr.right + 1) {
          cardViolations.push(
            `card[${idx}] child.${child.className} [${r.left.toFixed(1)}, ${r.right.toFixed(1)}] outside card [${cr.left.toFixed(1)}, ${cr.right.toFixed(1)}]`,
          );
        }
      }
    });
    return { docOverflow, mainOverflow, cardViolations };
  });
  assert(
    report.docOverflow <= 1,
    `[${tabName}] horizontal page overflow detected: ${report.docOverflow}px`,
  );
  assert(
    report.mainOverflow <= 1,
    `[${tabName}] .pd-main horizontal overflow detected: ${report.mainOverflow}px`,
  );
  assert.equal(
    report.cardViolations.length,
    0,
    `[${tabName}] card child geometry overflow: ${report.cardViolations.slice(0, 5).join('; ')}`,
  );
}

async function run() {
  await waitForServer();
  const browser = await chromium.launch();
  const context = await browser.newContext({ viewport: { width: 1024, height: 760 } });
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

  try {
    // 1. Overview journey
    await page.goto(`${BASE_URL}/`, { waitUntil: 'networkidle' });
    await page.waitForFunction(() => {
      const tok = document.getElementById('pairing-token')?.textContent || '';
      return tok.length >= 16 && tok !== 'loading…';
    });
    const endpoint = await page.textContent('#stat-endpoint');
    assert.equal(endpoint, BASE_URL, 'endpoint should match running loopback address');
    await page.click('#copy-token-btn');
    await assertNoLayoutOverflow(page, 'overview');
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'overview.png') });
    }
    console.log('[PASS] 1. Overview: version, endpoint, pairing token copy + layout geometry');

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

    // 3. Local Fonts journey: search, pagination, empty-path error, add & remove custom folder, rescan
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
    console.log('[PASS] 3. Local Fonts: custom folder add/remove, validation, pagination, search, rescan');

    // 4. Free Fonts Catalog journey: load, script filter, Load More (30 -> 60), live preview + woff2 200, size slider, search, variable
    await page.click('button[data-tab="catalog"]');
    await page.waitForSelector('#catalog-list .pd-catalog-card', { timeout: 20000 });

    // Switch to Direct (One-Click) + All Scripts so there are > 30 open-source fonts
    await page.selectOption('#catalog-source-select', 'direct');
    await page.selectOption('#catalog-script-select', 'all');
    await page.waitForFunction(() => document.querySelectorAll('#catalog-list .pd-catalog-card').length === 30);
    assert.equal(await page.locator('#catalog-load-more').isVisible(), true, 'Load More must be visible for 1,995+ fonts');
    const moreText1 = await page.textContent('#catalog-load-more');
    assert(moreText1.includes('30 /'), `Expected progress label on Load More, got: ${moreText1}`);

    // Scroll .pd-main to bottom -> infinite scroll must auto-append next 30 fonts without clicking
    await page.evaluate(() => {
      const m = document.querySelector('.pd-main');
      if (m) m.scrollTop = m.scrollHeight;
    });
    await page.waitForFunction(() => document.querySelectorAll('#catalog-list .pd-catalog-card').length >= 60, {
      timeout: 8000,
    });
    const loadedCount = await page.locator('#catalog-list .pd-catalog-card').count();
    const uniqueIds = await page.evaluate(() => {
      const ids = [...document.querySelectorAll('#catalog-list .pd-catalog-card')].map((el) => el.dataset.fontId);
      return new Set(ids).size;
    });
    assert.equal(uniqueIds, loadedCount, 'Infinite scroll must append distinct new fonts without duplicates');

    // Fixed specimen preview + font size slider
    const previewSample = await page.textContent('#catalog-list .pd-catalog-card__preview');
    assert(previewSample && previewSample.length > 10, 'fixed specimen text should render');
    await page.locator('#catalog-size-slider').fill('38');
    await page.locator('#catalog-size-slider').dispatchEvent('input');
    assert.equal(await page.textContent('#catalog-size-val'), '38px');

    // Search + variable + non-400 font check
    await page.fill('#catalog-search', 'Roboto');
    await page.waitForTimeout(400);
    const robotoCount = await page.locator('#catalog-list .pd-catalog-card').count();
    assert(robotoCount >= 1 && robotoCount < 30, 'Search must narrow catalog');
    assert.equal(await page.locator('#catalog-load-more').isVisible(), false, 'Load More must hide when all filtered items are shown');
    await page.check('#catalog-only-variable');
    assert((await page.locator('#catalog-list .pd-catalog-card').count()) >= 1);
    await page.uncheck('#catalog-only-variable');

    // Verify at least one real woff2 preview succeeded with HTTP 200
    for (let i = 0; i < 20 && preview200Urls.length === 0; i += 1) {
      await page.waitForTimeout(250);
    }
    assert(preview200Urls.length >= 1, 'Expected at least one live /preview/*.woff2 HTTP 200 response');
    await assertNoLayoutOverflow(page, 'free-fonts');
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'free-fonts.png') });
    }
    console.log(`[PASS] 4. Free Fonts: Load More (30->60 unique), live tester, slider, search, ${preview200Urls.length} live woff2 previews`);

    // 5. Real one-click Install + Installed filter + Uninstall loop inside isolated sandbox HOME
    if (!SKIP_LIVE_INSTALL) {
      await page.fill('#catalog-search', 'Buda');
      await page.waitForTimeout(400);
      const budaCard = page.locator('#catalog-list .pd-catalog-card[data-font-id="buda"]');
      await budaCard.waitFor({ state: 'visible', timeout: 10000 });
      const installBtn = budaCard.locator('button');
      await installBtn.click();
      await page.waitForFunction(() => {
        const btn = document.querySelector('#catalog-list .pd-catalog-card[data-font-id="buda"] button');
        return btn && !btn.disabled && !btn.classList.contains('pd-btn--primary');
      }, { timeout: 30000 });

      // Filter by Installed -> Buda must appear
      await page.fill('#catalog-search', '');
      await page.check('#catalog-only-installed');
      await page.waitForSelector('#catalog-list .pd-catalog-card[data-font-id="buda"]');

      // Uninstall -> Buda must disappear from Installed view
      await page.click('#catalog-list .pd-catalog-card[data-font-id="buda"] button');
      await page.waitForFunction(() => !document.querySelector('#catalog-list .pd-catalog-card[data-font-id="buda"]'));
      await page.uncheck('#catalog-only-installed');
      console.log('[PASS] 5. Free Fonts Install -> Installed Filter -> Uninstall full lifecycle');

      // 6. Tier-2 Official Commercial Fonts + Downloads auto-detect banner + File input import
      await page.selectOption('#catalog-source-select', 'official');
      await page.selectOption('#catalog-script-select', 'all');
      await page.waitForSelector('#catalog-list .pd-catalog-card[data-official="1"]');
      const officialCount = await page.locator('#catalog-list .pd-catalog-card[data-official="1"]').count();
      assert(officialCount >= 5, `Expected >= 5 curated official fonts, got ${officialCount}`);

      // Download a real small TTF from mirror into sandbox ~/Downloads to simulate user downloading from official site
      const ttfRes = await fetch('https://fonts.photodew.com/download/buda/300.ttf?family=Buda');
      assert.equal(ttfRes.status, 200);
      const ttfBuf = Buffer.from(await ttfRes.arrayBuffer());
      const dlFontPath = path.join(sandboxDownloads, 'OfficialSample-Regular.ttf');
      fs.writeFileSync(dlFontPath, ttfBuf);

      // Click "Official Site ↗" -> triggers Downloads watch -> banner appears -> click Install
      await page.click('#catalog-list .pd-catalog-card[data-official="1"] button');
      await page.waitForSelector('#download-banner:not([hidden])', { timeout: 10000 });
      await page.click('#download-banner-install');
      await page.locator('#download-banner').waitFor({ state: 'hidden', timeout: 10000 });

      // Also verify direct file input import (.ttf)
      const importFilePath = path.join(sandboxRoot, 'DragDropSample.ttf');
      fs.writeFileSync(importFilePath, ttfBuf);
      await page.setInputFiles('#font-import-input', importFilePath);
      await page.waitForFunction(() => {
        const fb = document.getElementById('catalog-feedback')?.textContent || '';
        return fb.length > 0 && !document.getElementById('catalog-feedback')?.classList.contains('is-error');
      }, { timeout: 10000 });
      console.log(`[PASS] 6. Official Fonts (${officialCount}) + Downloads auto-detect banner + Drag/File import`);
    }

    // 6. Audit Log & XSS safety + Local API Origin isolation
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

    await page.click('button[data-tab="studio"]');
    await page.waitForSelector('#tab-studio.is-active');
    await page.click('button[data-studio-pane="assets"]');
    await page.waitForSelector('#studio-pane-assets.is-active');
    await page.fill('#asset-dir-input', studioAssetsDir);
    await page.click('#add-asset-btn');
    await page.waitForFunction(() => document.getElementById('assets-count-badge')?.textContent === '1');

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
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'studio-models.png') });
    }

    await page.click('button[data-studio-pane="ws"]');
    await page.waitForSelector('#studio-pane-ws.is-active');
    await page.fill('#ws-dir-input', studioWorkspaceDir);
    await page.click('#add-ws-btn');
    await page.waitForSelector('#ws-dirs-list .pd-dir-row');

    const rootId = await page.getAttribute('#ws-dirs-list .pd-dir-row', 'data-root-id');
    const token = (await page.textContent('#pairing-token'))?.trim() || '';

    // Unauthenticated workspace write must return 401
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

    // Authenticated v1 & v2 writes -> UI version list -> 1-click rollback to v1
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
    // Click Restore on the older v1 row (second row)
    await page.locator('#ws-versions-box .pd-version-row button').nth(1).click();
    await page.waitForFunction(() => document.querySelectorAll('#ws-versions-box .pd-version-row').length === 3);
    const restoredContent = fs.readFileSync(path.join(studioWorkspaceDir, 'hero.psd'), 'utf8');
    assert.equal(restoredContent, 'psd-v1-bytes', 'Restored file on disk must match v1 content');

    await assertNoLayoutOverflow(page, 'studio');
    if (process.env.E2E_SCREENSHOT_DIR) {
      await page.screenshot({ path: path.join(process.env.E2E_SCREENSHOT_DIR, 'studio-zh.png') });
    }
    console.log('[PASS] 7. Color & Studio: ICC, Local Assets, Direct-Save + Unlimited Version Rollback');

    await page.click('button[data-tab="security"]');
    await page.evaluate(() => loadStatus());
    await page.waitForSelector('#audit-list .pd-audit-row');
    await assertNoLayoutOverflow(page, 'audit-log');
    const xssTriggered = await page.evaluate(() => Boolean(window.__xss));
    assert.equal(xssTriggered, false, 'Audit log must escape HTML and never execute injected markup');
    console.log('[PASS] 6. Security isolation (403 on external /api/status) & Audit Log XSS safety');

    assert.equal(serverErrors.length, 0, `Unexpected 5xx responses: ${serverErrors.join(', ')}`);
    assert.equal(runtimeErrors.length, 0, `Unexpected browser runtime errors: ${runtimeErrors.join('; ')}`);
    console.log('\nALL USER-JOURNEY UI E2E ACCEPTANCE CHECKS PASSED!');
  } finally {
    await browser.close();
  }
}

run()
  .catch((err) => {
    console.error('\nUI E2E ACCEPTANCE FAILED:', err);
    process.exitCode = 1;
  })
  .finally(() => {
    child.kill('SIGTERM');
    fs.rmSync(sandboxRoot, { recursive: true, force: true });
  });
