#!/usr/bin/env node
// SPDX-License-Identifier: MIT
// Fault-injection self-test for scripts/check-copy-compliance.mjs.
// Verifies that:
//   1. Lock 1 exits 1 when English stuffing is injected into a non-English locale in i18n.js
//   2. Lock 2 exits 1 when a forbidden word (e.g. "headless", "Unlimited Rollback", "Non-Generative") or non-role @utteria.com email is injected
//   3. A clean compliant fixture (using support@utteria.com) exits 0

import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const CHECKER = path.join(__dirname, 'check-copy-compliance.mjs');

const LOCALE_CODES = [
  ['en', 'ltr'], ['zh-CN', 'ltr'], ['zh-TW', 'ltr'], ['ja', 'ltr'], ['ko', 'ltr'], ['es', 'ltr'],
  ['fr', 'ltr'], ['de', 'ltr'], ['pt-BR', 'ltr'], ['ru', 'ltr'], ['it', 'ltr'], ['vi', 'ltr'],
  ['th', 'ltr'], ['ar', 'rtl'], ['id', 'ltr'], ['tr', 'ltr'], ['pl', 'ltr'], ['nl', 'ltr'],
  ['uk', 'ltr'], ['cs', 'ltr'], ['sv', 'ltr'], ['ro', 'ltr'], ['hu', 'ltr'], ['el', 'ltr'],
  ['he', 'rtl'], ['fa', 'rtl'], ['hi', 'ltr'], ['bn', 'ltr'], ['ms', 'ltr'], ['da', 'ltr'],
  ['fi', 'ltr'], ['nb', 'ltr'], ['sk', 'ltr'], ['bg', 'ltr'], ['hr', 'ltr'], ['ca', 'ltr'],
];

function buildCleanFixture(dir, overrides = {}) {
  const mk = (rel, content) => {
    const full = path.join(dir, rel);
    fs.mkdirSync(path.dirname(full), { recursive: true });
    fs.writeFileSync(full, content, 'utf8');
  };

  const enDict = {
    openWeb: 'Open photodew.com →',
    officialDownloadBtn: 'Official Site ↗',
    localFontsLegalNotice: 'Only import licensed fonts.',
    officialCatalogLegalNotice: 'Official catalog links to foundry sites.',
    statConnection: 'Connection Status',
    statusConnected: 'Connected',
    studioDesc: 'Keep up to 30 recent versions (2 GB cap per workspace).',
    wsTitle: 'Direct-Save Folders',
    wsDesc: 'Up to 30 recent versions per file (2 GB cap).',
    wsInitialBackupLabel: 'Initial backup',
    wsKindManual: 'Saved',
    wsKindAutosave: 'Autosave',
    wsKindRestore: 'Restored',
    fontStylesCount: '{count} styles',
    fontWeightsCount: '{count} weights',
    activityLocalOrigin: 'This computer',
    loadingText: 'Loading…',
    ariaLanguage: 'Language',
    ariaSource: 'Source',
    ariaScript: 'Script',
    ariaCategory: 'Category',
    ariaStudioModules: 'Studio Modules',
    tokenTitle: 'Browser Connection Code',
  };

  const localesArr = LOCALE_CODES.map(([code, dirVal]) => ({ code, nativeName: code, dir: dirVal }));
  const messages = { en: enDict };
  for (const [code, dirVal] of LOCALE_CODES) {
    if (code === 'en') continue;
    const isNonLatin = ['zh-CN', 'zh-TW', 'ja', 'ko', 'ru', 'uk', 'bg', 'ar', 'he', 'fa', 'th', 'hi', 'bn', 'el'].includes(code);
    const tok = isNonLatin ? '测试译文' : `trad-${code}`;
    messages[code] = {};
    for (const k of Object.keys(enDict)) {
      if (k === 'openWeb') {
        messages[code][k] = dirVal === 'rtl' ? 'افتح photodew.com ←' : `${tok} photodew.com →`;
      } else if (k === 'officialDownloadBtn') {
        messages[code][k] = dirVal === 'rtl' ? 'الموقع الرسمي' : `${tok} ↗`;
      } else if (enDict[k].includes('{count}')) {
        messages[code][k] = `{count} ${tok}`;
      } else {
        messages[code][k] = `${tok}-${k.length}`;
      }
    }
  }

  if (overrides.mutateMessages) overrides.mutateMessages(messages);

  mk(
    'internal/gui/assets/i18n.js',
    `window.PHOTODEW_LOCALES = ${JSON.stringify(localesArr, null, 2)};\nwindow.PHOTODEW_MESSAGES = ${JSON.stringify(messages, null, 2)};\n`,
  );
  mk(
    'internal/gui/assets/index.html',
    `<!doctype html><html><body><select data-i18n-aria-label="ariaLanguage" aria-label="Language"></select><span data-i18n="statConnection">Connection Status</span></body></html>`,
  );
  mk(
    'internal/gui/assets/styles.css',
    `.pd-catalog-card__specimen-img { object-position: left center; }\n[dir="rtl"] .pd-catalog-card__specimen-img { object-position: right center; }\n`,
  );
  const freeForeverLine =
    'Both PhotoDew and PhotoDew Agent are permanently 100% free and open-source — there are no paid tiers, no Pro version, no subscriptions, and no activation codes.';
  mk(
    'PRIVACY.md',
    overrides.privacy ??
      [
        '# Privacy Notice',
        freeForeverLine,
        'Maintained by Beijing Chaoshuang Technology Co., Ltd.',
        'Room 801, Tower B, 8/F, Building 1, No. 28 Xinxi Road, Haidian District, Beijing, 100085, China',
        'Contact: support@utteria.com',
        'Terms: https://photodew.com/terms',
        'Privacy: https://photodew.com/privacy',
        'Governing law: People\'s Republic of China, competent People\'s Court of Haidian District, Beijing, China.',
      ].join('\n'),
  );
  mk(
    'README.md',
    overrides.readme ??
      [
        '# PhotoDew Agent',
        freeForeverLine,
        'Supports open-source fonts like Be Vietnam Pro, Crimson Pro, and Source Code Pro.',
        'photodew-agent --daemon --port 43123',
        'Beijing Chaoshuang Technology Co., Ltd.',
        'support@utteria.com',
        'https://photodew.com/terms',
        'https://photodew.com/privacy',
      ].join('\n'),
  );
  mk(
    '.github/workflows/release.yml',
    overrides.releaseYml ??
      [
        'Maintainer: Beijing Chaoshuang Technology Co., Ltd. <support@utteria.com>',
        'desc "Local font and workspace helper for PhotoDew"',
      ].join('\n'),
  );
  mk('internal/desktop/tray_darwin.go', 'package desktop\n// clean tray\n');
  mk('cmd/photodew-agent/main.go', 'package main\n// --daemon flag\n');
  mk('cloudflare-fonts-mirror/src/index.js', 'export const CACHE_MODE = "DIRECT";\n');
  mk(
    'spec/contract-v1/extension-handoff-v1.schema.json',
    JSON.stringify({ properties: { resized: {}, originalWidth: {}, originalHeight: {} } }),
  );
  mk('internal/catalog/official.go', 'package catalog\n// https://fonts.alibabagroup.com/\n');
}

function runChecker(dir) {
  return spawnSync(process.execPath, [CHECKER, '--root', dir], { encoding: 'utf8' });
}

const tmpBase = fs.mkdtempSync(path.join(os.tmpdir(), 'pd-compliance-selftest-'));
try {
  // Test 1: Clean fixture (with support@utteria.com) MUST pass (exit 0)
  const cleanDir = path.join(tmpBase, 'clean');
  buildCleanFixture(cleanDir);
  const resClean = runChecker(cleanDir);
  assert.equal(resClean.status, 0, `Expected clean fixture exit 0, got ${resClean.status}:\n${resClean.stderr}`);
  console.log(`[SELF-TEST PASS] Clean compliant fixture (support@utteria.com allowed) -> exit ${resClean.status}`);

  // Test 2: Lock 1 Fault Injection (English stuffing in zh-CN) MUST fail (exit 1)
  const lock1Dir = path.join(tmpBase, 'fault-lock1-stuffing');
  buildCleanFixture(lock1Dir, {
    mutateMessages(msgs) {
      msgs['zh-CN'].tokenTitle = '浏览器连接码（Connection Code）';
    },
  });
  const resLock1 = runChecker(lock1Dir);
  assert.equal(resLock1.status, 1, `Expected Lock 1 fault-injection exit 1, got ${resLock1.status}`);
  assert.match(resLock1.stderr, /\[LOCK1\]/, `Expected [LOCK1] error in stderr:\n${resLock1.stderr}`);
  console.log(`[SELF-TEST PASS] Lock 1 fault injection (English stuffing in zh-CN) -> exit ${resLock1.status}`);
  console.log(resLock1.stderr.trim());

  // Test 3: Lock 2 Fault Injection (Forbidden words "headless" + "Unlimited Rollback") MUST fail (exit 1)
  const lock2Dir = path.join(tmpBase, 'fault-lock2-forbidden');
  buildCleanFixture(lock2Dir, {
    readme: [
      '# PhotoDew Agent',
      'Both PhotoDew and PhotoDew Agent are permanently 100% free and open-source — there are no paid tiers, no Pro version, no subscriptions, and no activation codes.',
      'photodew-agent --daemon --headless',
      'Unlimited Rollback included!',
      'Beijing Chaoshuang Technology Co., Ltd.',
      'support@utteria.com',
      'https://photodew.com/terms',
      'https://photodew.com/privacy',
    ].join('\n'),
  });
  const resLock2 = runChecker(lock2Dir);
  assert.equal(resLock2.status, 1, `Expected Lock 2 fault-injection exit 1, got ${resLock2.status}`);
  assert.match(resLock2.stderr, /\[LOCK2\]/, `Expected [LOCK2] error in stderr:\n${resLock2.stderr}`);
  console.log(`[SELF-TEST PASS] Lock 2 fault injection (forbidden words) -> exit ${resLock2.status}`);
  console.log(resLock2.stderr.trim());

  // Test 4: Lock 2 Fault Injection (Paid / Pro / Subscription / Entitlement family) MUST fail (exit 1)
  const lock2PaidDir = path.join(tmpBase, 'fault-lock2-paid-pro');
  buildCleanFixture(lock2PaidDir, {
    readme: [
      '# PhotoDew Agent',
      'Both PhotoDew and PhotoDew Agent are permanently 100% free and open-source — there are no paid tiers, no Pro version, no subscriptions, and no activation codes.',
      'Upgrade to Pro for PhotoDew Pro Subscription and Entitlement access, or 升级到专业版.',
      'photodew-agent --daemon --port 43123',
      'Beijing Chaoshuang Technology Co., Ltd.',
      'support@utteria.com',
      'https://photodew.com/terms',
      'https://photodew.com/privacy',
    ].join('\n'),
  });
  const resLock2Paid = runChecker(lock2PaidDir);
  assert.equal(resLock2Paid.status, 1, `Expected Lock 2 paid/Pro fault-injection exit 1, got ${resLock2Paid.status}`);
  assert.match(resLock2Paid.stderr, /paid-photodew-pro/, `Expected paid-photodew-pro in stderr:\n${resLock2Paid.stderr}`);
  assert.match(resLock2Paid.stderr, /paid-upgrade-to-pro/, `Expected paid-upgrade-to-pro in stderr:\n${resLock2Paid.stderr}`);
  assert.match(resLock2Paid.stderr, /paid-subscription/, `Expected paid-subscription in stderr:\n${resLock2Paid.stderr}`);
  assert.match(resLock2Paid.stderr, /paid-entitlement/, `Expected paid-entitlement in stderr:\n${resLock2Paid.stderr}`);
  assert.match(resLock2Paid.stderr, /paid-pro-intl/, `Expected paid-pro-intl in stderr:\n${resLock2Paid.stderr}`);
  console.log(`[SELF-TEST PASS] Lock 2 fault injection (paid/Pro/Subscription/Entitlement) -> exit ${resLock2Paid.status}`);
  console.log(resLock2Paid.stderr.trim());

  // Test 5: Lock 2 Fault Injection (non-role @utteria.com email) MUST fail (exit 1)
  const lock2EmailDir = path.join(tmpBase, 'fault-lock2-non-role-email');
  buildCleanFixture(lock2EmailDir, {
    readme: [
      '# PhotoDew Agent',
      'Both PhotoDew and PhotoDew Agent are permanently 100% free and open-source — there are no paid tiers, no Pro version, no subscriptions, and no activation codes.',
      'photodew-agent --daemon --port 43123',
      'Beijing Chaoshuang Technology Co., Ltd.',
      'Contact: alice@utteria.com or support@utteria.com',
      'https://photodew.com/terms',
      'https://photodew.com/privacy',
    ].join('\n'),
  });
  const resLock2Email = runChecker(lock2EmailDir);
  assert.equal(resLock2Email.status, 1, `Expected Lock 2 non-role email fault-injection exit 1, got ${resLock2Email.status}`);
  assert.match(resLock2Email.stderr, /\[LOCK2\]/, `Expected [LOCK2] error in stderr:\n${resLock2Email.stderr}`);
  assert.match(resLock2Email.stderr, /non-role-utteria-email/, `Expected non-role-utteria-email in stderr:\n${resLock2Email.stderr}`);
  assert.match(resLock2Email.stderr, /alice@utteria\.com/, `Expected alice@utteria.com match in stderr:\n${resLock2Email.stderr}`);
  console.log(`[SELF-TEST PASS] Lock 2 fault injection (non-role @utteria.com email) -> exit ${resLock2Email.status}`);
  console.log(resLock2Email.stderr.trim());

  console.log('\nALL FAULT-INJECTION SELF-TESTS PASSED!');
} finally {
  fs.rmSync(tmpBase, { recursive: true, force: true });
}
