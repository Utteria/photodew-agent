#!/usr/bin/env node
// SPDX-License-Identifier: MIT
// Dual CI Hard Lock for PhotoDew Agent Copy Compliance & 36-Locale Integrity:
//   Lock 1: Anti-English-stuffing, 36-locale completeness, index.html drift & RTL checks
//   Lock 2: 0-hit forbidden words, KYB/Privacy/Spec/Catalog/Worker/Release compliance scan
//
// Usage:
//   node scripts/check-copy-compliance.mjs [--root <repoRoot>] [--self-test]

import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);
const DEFAULT_ROOT = path.resolve(__dirname, '..');

// Strictly non-forbidden brand, format, path, unit, and protocol tokens allowed in non-English copy.
const ALLOWLIST_NON_LATIN_RE = new RegExp(
  [
    '\\{[a-zA-Z0-9_]+\\}',
    'https?:\\/\\/[^\\s"\'<>()]+',
    '~\\/[A-Za-z0-9._/-]+',
    '\\/Users\\/[A-Za-z0-9._/-]+',
    '\\bPhotoDew(?:\\s+Agent)?\\b',
    '\\bphotodew\\.com\\b',
    '\\bSIL\\s+OFL(?:-[0-9.]+)?\\b',
    '\\bApache\\s+2\\.0\\b',
    '\\bMIT\\b',
    '\\bUFL\\b',
    '\\bCC0\\b',
    '\\bEULA\\b',
    '\\bHTTPS\\b',
    '\\bHTTP\\b',
    '\\bWOFF2\\b',
    '\\bTTF\\b',
    '\\bOTF\\b',
    '\\bTTC\\b',
    '\\bZIP\\b',
    '\\bICC\\b',
    '\\bCMYK\\b',
    '\\bRGB\\b',
    '\\bP3\\b',
    '\\bLUTs?\\b',
    '\\bPNG\\b',
    '\\bSVG\\b',
    '\\bPSD\\b',
    '\\bCmd\\+S\\b',
    '\\bCtrl\\+S\\b',
    '\\bOS\\b',
    '\\bGB\\b',
    '\\bMB\\b',
    '\\bKB\\b',
    '\\.[a-z0-9]{2,5}\\b',
    '\\bv\\d+(?:\\.\\d+)*\\b',
  ].join('|'),
  'g',
);

const NON_LATIN_LOCALES = new Set([
  'zh-CN',
  'zh-TW',
  'ja',
  'ko',
  'ru',
  'uk',
  'bg',
  'ar',
  'he',
  'fa',
  'th',
  'hi',
  'bn',
  'el',
]);

const RTL_LOCALES = new Set(['ar', 'he', 'fa']);

// Exact verbatim free-forever legal disclosure sentence permitted in README.md and PRIVACY.md.
const VERBATIM_FREE_FOREVER_LINE =
  'Both PhotoDew and PhotoDew Agent are permanently 100% free and open-source — there are no paid tiers, no Pro version, no subscriptions, and no activation codes.';

// Allowlist ONLY the 3 real open-source font names containing "Pro" when checking paid/Pro rules.
const ALLOWED_PRO_FONTS_RE = /\b(?:Be Vietnam Pro|Crimson Pro|Source Code Pro)\b/g;

// Paid / Pro / Subscription / Entitlement 0-hit family (English + 35-locale native equivalents).
const PAID_PRO_ENTITLEMENT_FORBIDDEN = [
  { id: 'paid-photodew-pro', re: /\bPhotoDew\s+Pro\b/i, label: 'forbidden paid tier term "PhotoDew Pro"' },
  { id: 'paid-pro-mode', re: /\bPro\s+mode\b/i, label: 'forbidden paid tier term "Pro mode"' },
  { id: 'paid-switch-to-pro', re: /\bswitch\s+to\s+Pro\b/i, label: 'forbidden paid tier term "switch to Pro"' },
  { id: 'paid-open-pro', re: /\bopen\s+Pro\b/i, label: 'forbidden paid tier term "open Pro"' },
  { id: 'paid-in-pro', re: /\bin\s+Pro\b/i, label: 'forbidden paid tier term "in Pro"' },
  { id: 'paid-upgrade-to-pro', re: /\bupgrade\s+to\s+Pro\b/i, label: 'forbidden paid tier term "Upgrade to Pro"' },
  { id: 'paid-subscription', re: /\bsubscriptions?\b/i, label: 'forbidden monetization term "Subscription"' },
  { id: 'paid-pricing', re: /\bpricing\b/i, label: 'forbidden monetization term "Pricing"' },
  { id: 'paid-plan', re: /\bpaid\s+plans?\b/i, label: 'forbidden monetization term "Paid plan"' },
  { id: 'paid-entitlement', re: /\bentitlements?\b/i, label: 'forbidden term "Entitlement"' },
  { id: 'paid-license-key', re: /\blicense\s+keys?\b/i, label: 'forbidden monetization term "License key"' },
  { id: 'paid-free-trial', re: /\bfree\s+trials?\b/i, label: 'forbidden monetization term "Free trial"' },
  { id: 'paid-freemium', re: /\bfreemium\b/i, label: 'forbidden monetization term "Freemium"' },
  { id: 'paid-paywall', re: /\bpaywalls?\b/i, label: 'forbidden monetization term "Paywall"' },
  {
    id: 'paid-pro-intl',
    re: /专业版|專業版|付费版|付費版|付费订阅|付費訂閱|订阅制|訂閱制|授权令牌|授權權杖|授权码|授權碼|Pro\s*で|Pro에서|有料プラン|サブスクリプション|유료\s*플랜|구독|Plan\s+de\s+pago|Suscripción|Abonnement|Kostenpflichtig|Подписка|Платный\s+тариф|Assinatura|Abbonamento|Gói\s+trả\s+phí|Đăng\s+ký\s+trả\s+phí|แพ็กเกจแบบเสียเงิน|การสมัครสมาชิก|خطة\s+مدفوعة|اشتراك|מנוי|اشتراک|सदस्यता|সাবস্ক্রিপশন|Langganan|Abonelik|Subskrypcja|Előfizetés|Συνδρομή|Předplatné|Predplatné|Prenumeration|Pretplata|Subscripció|Абонамент/i,
    label: 'forbidden localized paid/Pro/subscription term',
  },
];

// Universal 0-hit forbidden patterns across all scanned public/UI/spec/worker/workflow files.
const UNIVERSAL_FORBIDDEN = [
  { id: 'deprecated-email-hello', re: /hello@photodew\.com/i, label: 'deprecated hello@photodew.com email' },
  { id: 'non-role-utteria-email', re: /\b(?!support@)[a-z0-9._%+-]+@utteria\.com\b/i, label: 'non-role @utteria.com email (use support@utteria.com)' },
  { id: 'internal-test-domain', re: /mltest\.utteria\.com/i, label: 'internal test domain mltest.utteria.com' },
  { id: 'headless-jargon', re: /\bheadless\b/i, label: 'forbidden term "headless"' },
  {
    id: 'unlimited-rollback-en',
    re: /\bunlimited\s+(?:version\s+)?rollback\b/i,
    label: 'false "unlimited rollback" claim',
  },
  {
    id: 'unlimited-rollback-zh',
    re: /无限(?:级)?(?:版本)?回滚|無限(?:版本)?復原|無限(?:版本)?回溯|無限(?:版本)?還原/,
    label: 'false "无限回滚" claim',
  },
  {
    id: 'unlimited-rollback-cjk-intl',
    re: /無制限の?バージョンロールバック|無制限ロールバック|無制限に復元|무제한\s*(?:버전\s*)?롤백|reversión\s+ilimitada|reversão\s+ilimitada|unbegrenzte[ms]?\s+Versions-Rollback|ripristino\s+illimitato|неограниченн\S*\s+откат|необмежен\S*\s+відкат|неограничено\s+връщане|reversió\s+il·limitada|restauration\s+illimitée|retour\s+en\s+arrière\s+illimité|annulation\s+illimitée|onbeperkt\S*\s+(?:versie)?herstel|nieograniczon\S*\s+cofani|sınırsız\s+sürüm\s+geri\s+alma|sınırsız\s+geri\s+alma|obegränsad\s+versionsåterställning|obegränsad\s+återställning|neomezen\S*\s+vrácení|neobmedzen\S*\s+vráteni|korlátlan\s+verzió-visszaállítás|korlátlan\s+visszaállítás|revenire\s+nelimitată|απεριόριστη\s+επαναφορά|שחזור\s+גרסאות\s+ללא\s+הגבלה|שחזור\s+ללא\s+הגבלה|بازگشت\s+نامحدود|असीमित\s+संस्करण\s+रोलबैक|असीमित\s+रोलबैक|সীমাহীন\s+সংস্করণ\s+রোলব্যাক|সীমাহীন\s+রোলব্যাক|pengembalian\s+versi\s+tanpa\s+batas|gulung\s+balik\s+tanpa\s+batas|pembalikan\s+versi\s+tanpa\s+had|ubegrænset\s+versionsgendannelse|ubegrænset\s+gendannelse|rajoittamaton\s+versionpalautus|rajoittamaton\s+palautus|ubegrenset\s+versjonstilbakestilling|ubegrenset\s+tilbakestilling|neograničeno\s+vraćanje|khôi\s+phục\s+phiên\s+bản\s+không\s+giới\s+hạn|khôi\s+phục\s+không\s+giới\s+hạn|ย้อนกลับเวอร์ชันได้ไม่จำกัด|ย้อนกลับไม่จำกัด|تراجع\s+غير\s+محدود|التراجع\s+غير\s+المحدود/i,
    label: 'false localized "unlimited rollback" claim',
  },
  {
    id: 'non-generative-claim',
    re: /\bnon-generative\b|非生成式|零生成式|zero\s+generative\s+ai|keine\s+generative\s+ki|生成\s*AI\s*不使用|ไม่ใช้\s*Generative|\bgenerative\s+ai\b/i,
    label: 'forbidden generative/non-generative AI claim',
  },
  {
    id: 'zero-bytes-uploaded',
    re: /\b0\s+bytes\s+(?:ever\s+)?uploaded\b|0\s*字节上传|0\s*位元組|0\s*バイト|0바이트\s*업로드|0\s+bytes\s+subidos|0\s+octet\S*\s+envoyé|0\s+Bytes\s+(?:werden\s+)?hochgeladen|0\s+bytes\s+enviados|0\s+байт\S*\s+(?:не\s+)?загружа|0\s+byte\s+caricati|0\s+bytes\s+pujats|0\s+bytes\s+uploadet|0\s+bytes\s+uploades|0\s+качени\s+байта/i,
    label: 'robotic "0 bytes uploaded" phrasing',
  },
];

// GUI, Design System & Tray strict de-jargon 0-hit rules.
const UI_DEJARGON_FORBIDDEN = [
  { id: 'ui-onnx', re: /\bONNX\b/i, label: 'ML jargon "ONNX" in UI/design' },
  { id: 'ui-u2netp', re: /\bu2-?netp\b/i, label: 'internal model codename "U2-Netp" in UI/design' },
  { id: 'ui-silueta', re: /\bsilueta\b/i, label: 'internal model codename "Silueta" in UI/design' },
  { id: 'ui-sha256', re: /\bSHA-?256\b/i, label: 'crypto jargon "SHA-256" in UI/design' },
  {
    id: 'ui-loopback',
    re: /\bLoopback\b|仅本机回环|僅本機迴路|本机回环|ローカルループバック/i,
    label: 'networking jargon "Loopback" in UI/design',
  },
  {
    id: 'ui-telemetry',
    re: /\b0\s+Telemetry\b|0\s*遥测|0\s*遙測|零遥测/i,
    label: 'jargon "0 Telemetry" in UI/design',
  },
  {
    id: 'ui-local-endpoint',
    re: /\bLocal\s+Endpoint\b|http:\/\/127\.0\.0\.1:43123|127\.0\.0\.1:43123|本地端点|本機端點/i,
    label: 'exposed loopback endpoint in UI/design',
  },
  {
    id: 'ui-pairing-token',
    re: /\bPairing\s+Token\b|\bSession\s+Scoped\b|\bToken\s+Protected\b|配对密钥|配對權杖|令牌保护/i,
    label: 'jargon "Pairing Token / Token Protected / Session Scoped" in UI/design',
  },
  {
    id: 'ui-audit-log',
    re: /\bAudit\s+Log\b|\bAccess\s+Audit\b|访问审计|存取稽核/i,
    label: 'jargon "Audit Log / Access Audit" in UI/design',
  },
];

// Contract spec sanitization rules (spec/contract-v1/**).
const SPEC_FORBIDDEN = [
  { id: 'spec-ml-v2', re: /\bml\.v2\b/i, label: 'unpublished future capability teaser "ml.v2"' },
  { id: 'spec-v080', re: /\bv0\.8\.0\b/i, label: 'unpublished future version teaser "v0.8.0"' },
  { id: 'spec-entitlement', re: /\bentitlement\b/i, label: 'unpublished future capability teaser "entitlement"' },
  { id: 'spec-photoia', re: /photoia/i, label: 'internal private repo/header name "photoia" in public spec' },
];

// Leaked English words that MUST NOT appear in the 35 non-English locales in i18n.js.
const NON_EN_LEAK_PATTERNS = [
  { id: 'leak-loopback', re: /\bLoopback\b/i, label: 'leaked English "Loopback"' },
  { id: 'leak-pairing-token', re: /\bPairing\s+Token\b/i, label: 'leaked English "Pairing Token"' },
  { id: 'leak-generative', re: /\bGenerative\b/i, label: 'leaked English "Generative"' },
  { id: 'leak-downloads', re: /\bDownloads\b/, label: 'leaked English "Downloads"' },
  { id: 'leak-endpoint', re: /\bEndpoint\b/i, label: 'leaked English "Endpoint"' },
  { id: 'leak-unlimited', re: /\bUnlimited\b/i, label: 'leaked English "Unlimited"' },
  { id: 'leak-rollback', re: /\bRollback\b/i, label: 'leaked English "Rollback"' },
  { id: 'leak-session-scoped', re: /\bSession\s+Scoped\b/i, label: 'leaked English "Session Scoped"' },
  { id: 'leak-token-protected', re: /\bToken\s+Protected\b/i, label: 'leaked English "Token Protected"' },
];

const NON_LATIN_PARENTHETICAL_EN_RE = /[（(]\s*[A-Z][a-z]+(?:\s+[A-Z]?[a-z]+)+\s*[）)]/;

function decodeHtmlEntities(str) {
  return str
    .replace(/&amp;/g, '&')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'");
}

function collectFiles(root, relTargets) {
  const out = [];
  for (const rel of relTargets) {
    const abs = path.join(root, rel);
    if (!fs.existsSync(abs)) continue;
    const st = fs.statSync(abs);
    if (st.isFile()) {
      out.push(rel);
    } else if (st.isDirectory()) {
      const walk = (dirRel) => {
        const entries = fs.readdirSync(path.join(root, dirRel), { withFileTypes: true });
        for (const e of entries) {
          if (e.name.startsWith('.') || e.name === 'node_modules') continue;
          const childRel = path.posix.join(dirRel.replace(/\\/g, '/'), e.name);
          if (e.isDirectory()) walk(childRel);
          else if (e.isFile()) out.push(childRel);
        }
      };
      walk(rel);
    }
  }
  return out;
}

function findLineNumber(text, index) {
  let line = 1;
  for (let i = 0; i < index; i += 1) {
    if (text.charCodeAt(i) === 10) line += 1;
  }
  return line;
}

function extractPlaceholders(str) {
  return [...String(str).matchAll(/\{([a-zA-Z0-9_]+)\}/g)].map((m) => m[1]).sort();
}

export function runComplianceCheck(root = DEFAULT_ROOT) {
  const lock1Errors = [];
  const lock2Errors = [];

  // =========================================================================
  // LOCK 1: 36-Locale Integrity, Anti-English-Stuffing, HTML Drift & RTL
  // =========================================================================
  const i18nPath = path.join(root, 'internal/gui/assets/i18n.js');
  if (!fs.existsSync(i18nPath)) {
    lock1Errors.push('Missing internal/gui/assets/i18n.js');
  } else {
    const i18nSrc = fs.readFileSync(i18nPath, 'utf8');
    const sandbox = { window: {} };
    vm.runInNewContext(i18nSrc, sandbox);
    const locales = sandbox.window.PHOTODEW_LOCALES || [];
    const messages = sandbox.window.PHOTODEW_MESSAGES || {};
    const en = messages.en || {};
    const enKeys = Object.keys(en);

    if (locales.length !== 36) {
      lock1Errors.push(`Expected 36 locales in i18n.js, found ${locales.length}`);
    }

    const requiredNewKeys = [
      'localFontsLegalNotice',
      'officialCatalogLegalNotice',
      'statConnection',
      'statusConnected',
      'wsInitialBackupLabel',
      'wsKindManual',
      'wsKindAutosave',
      'wsKindRestore',
      'fontStylesCount',
      'fontWeightsCount',
      'activityLocalOrigin',
      'loadingText',
      'ariaLanguage',
      'ariaSource',
      'ariaScript',
      'ariaCategory',
      'ariaStudioModules',
    ];
    for (const rk of requiredNewKeys) {
      if (!en[rk] || !String(en[rk]).trim()) {
        lock1Errors.push(`Missing required compliance i18n key en.${rk}`);
      }
    }

    // Verify honest 30-version / 2 GB cap is disclosed in English workspace copy
    const enWsCombined = `${en.studioDesc || ''} ${en.wsTitle || ''} ${en.wsDesc || ''}`;
    if (!/30/.test(enWsCombined) || !/2\s*GB/i.test(enWsCombined)) {
      lock1Errors.push('English workspace copy must disclose 30-version and 2 GB cap limits');
    }

    for (const loc of locales) {
      const code = loc.code;
      const dict = messages[code];
      if (!dict) {
        lock1Errors.push(`Missing message dictionary for locale "${code}"`);
        continue;
      }

      // Check 100% key coverage & placeholder parity
      for (const key of enKeys) {
        const val = dict[key];
        if (typeof val !== 'string' || !val.trim()) {
          lock1Errors.push(`[${code}.${key}] missing or empty translation`);
          continue;
        }
        const enPh = extractPlaceholders(en[key]);
        const locPh = extractPlaceholders(val);
        if (JSON.stringify(enPh) !== JSON.stringify(locPh)) {
          lock1Errors.push(`[${code}.${key}] placeholder mismatch: expected {${enPh.join(',')}}, got {${locPh.join(',')}}`);
        }

        if (code === 'en') continue;

        // 1) Exact copy of non-trivial English value (anti-fallback / anti-copy-paste)
        // Require >= 2 space-separated English words so universal hyphenated typography terms like "Sans-serif" are not false-flagged.
        const enStripped = String(en[key]).replace(ALLOWLIST_NON_LATIN_RE, '').trim();
        const enSpaceWords = enStripped.split(/\s+/).filter((w) => /^[A-Za-z]{3,}$/.test(w));
        if (val.trim() === en[key].trim() && enSpaceWords.length >= 2) {
          lock1Errors.push(`[${code}.${key}] untranslated verbatim English copy: ${JSON.stringify(val)}`);
        }

        // 2) Specific leaked English words across all 35 non-English locales
        for (const pat of NON_EN_LEAK_PATTERNS) {
          if (pat.re.test(val)) {
            lock1Errors.push(`[${code}.${key}] ${pat.label}: ${JSON.stringify(val)}`);
          }
        }
        if (code === 'da' && /\bDownload\b/.test(val)) {
          lock1Errors.push(`[${code}.${key}] leaked English "Download" in Danish: ${JSON.stringify(val)}`);
        }

        // 3) Strict anti-English-stuffing for non-Latin-script locales
        if (NON_LATIN_LOCALES.has(code)) {
          if (NON_LATIN_PARENTHETICAL_EN_RE.test(val)) {
            lock1Errors.push(`[${code}.${key}] parenthetical English stuffing: ${JSON.stringify(val)}`);
          }
          const stripped = val.replace(ALLOWLIST_NON_LATIN_RE, ' ');
          const englishWords = stripped.match(/[A-Za-z]{3,}/g) || [];
          if (englishWords.length > 0) {
            lock1Errors.push(
              `[${code}.${key}] English stuffing detected in non-Latin locale (${englishWords.join(', ')}): ${JSON.stringify(val)}`,
            );
          }
        }
      }

      // 4) RTL checks for ar, he, fa
      if (RTL_LOCALES.has(code)) {
        if (loc.dir !== 'rtl') {
          lock1Errors.push(`[${code}] must declare dir: "rtl"`);
        }
        if (dict.openWeb && dict.openWeb.includes('→')) {
          lock1Errors.push(`[${code}.openWeb] RTL arrow must point left (←), found →: ${JSON.stringify(dict.openWeb)}`);
        }
        if (dict.officialDownloadBtn && dict.officialDownloadBtn.includes('↗')) {
          lock1Errors.push(`[${code}.officialDownloadBtn] RTL button must not contain LTR ↗ arrow: ${JSON.stringify(dict.officialDownloadBtn)}`);
        }
      }
    }

    // 5) Check index.html vs i18n.js[en] drift
    const htmlPath = path.join(root, 'internal/gui/assets/index.html');
    if (fs.existsSync(htmlPath)) {
      const html = fs.readFileSync(htmlPath, 'utf8');
      for (const m of html.matchAll(/data-i18n="([^"]+)"[^>]*>([^<]*)</g)) {
        const key = m[1];
        const htmlText = decodeHtmlEntities(m[2].replace(/\s+/g, ' ').trim());
        if (en[key] !== htmlText) {
          lock1Errors.push(`index.html drift for data-i18n="${key}": html=${JSON.stringify(htmlText)} vs en=${JSON.stringify(en[key])}`);
        }
      }
      for (const m of html.matchAll(/data-i18n-placeholder="([^"]+)"[^>]*placeholder="([^"]*)"/g)) {
        const key = m[1];
        const htmlText = decodeHtmlEntities(m[2]);
        if (en[key] !== htmlText) {
          lock1Errors.push(`index.html drift for data-i18n-placeholder="${key}": html=${JSON.stringify(htmlText)} vs en=${JSON.stringify(en[key])}`);
        }
      }
      for (const m of html.matchAll(/data-i18n-aria-label="([^"]+)"[^>]*aria-label="([^"]*)"/g)) {
        const key = m[1];
        const htmlText = decodeHtmlEntities(m[2]);
        if (en[key] !== htmlText) {
          lock1Errors.push(`index.html drift for data-i18n-aria-label="${key}": html=${JSON.stringify(htmlText)} vs en=${JSON.stringify(en[key])}`);
        }
      }
      // Ensure no static English aria-label without data-i18n-aria-label (excluding brand "PhotoDew")
      for (const m of html.matchAll(/<([a-z0-9-]+)([^>]*\baria-label="([^"]+)"[^>]*)>/gi)) {
        const [, tag, attrs, label] = m;
        if (label !== 'PhotoDew' && !attrs.includes('data-i18n-aria-label=')) {
          lock1Errors.push(`index.html <${tag}> has hardcoded aria-label="${label}" without data-i18n-aria-label`);
        }
      }
    }

    // 6) Check styles.css RTL fix (object-position: left center must have [dir="rtl"] override or logical handling)
    const cssPath = path.join(root, 'internal/gui/assets/styles.css');
    if (fs.existsSync(cssPath)) {
      const css = fs.readFileSync(cssPath, 'utf8');
      if (/object-position:\s*left\s+center/.test(css) && !/\[dir="rtl"\]\s*\.pd-catalog-card__specimen-img/.test(css)) {
        lock1Errors.push('styles.css uses physical "object-position: left center" without [dir="rtl"] override');
      }
    }
  }

  // =========================================================================
  // LOCK 2: 0-Hit Forbidden Word & Compliance Scan Across Public/UI/Spec Files
  // =========================================================================
  const allScannedTargets = collectFiles(root, [
    'README.md',
    'PRIVACY.md',
    'spec/contract-v1',
    'docs/design',
    'internal/gui/assets',
    'internal/desktop/tray_darwin.go',
    'cmd/photodew-agent/main.go',
    'cloudflare-fonts-mirror/src',
    '.github/workflows/release.yml',
  ]);

  const uiDesignTrayFiles = new Set(
    collectFiles(root, [
      'internal/gui/assets',
      'docs/design',
      'internal/desktop/tray_darwin.go',
    ]),
  );

  const specFiles = new Set(collectFiles(root, ['spec/contract-v1']));

  for (const rel of allScannedTargets) {
    const abs = path.join(root, rel);
    const text = fs.readFileSync(abs, 'utf8');

    for (const rule of UNIVERSAL_FORBIDDEN) {
      const m = rule.re.exec(text);
      if (m) {
        const ln = findLineNumber(text, m.index);
        lock2Errors.push(`${rel}:${ln} [${rule.id}] ${rule.label} (matched: ${JSON.stringify(m[0])})`);
      }
    }

    // Paid / Pro / Subscription / Entitlement 0-hit family (strip ONLY the 3 real open-source font names
    // and the exact verbatim free-forever disclosure sentence in README.md / PRIVACY.md).
    let paidCheckText = text.replace(ALLOWED_PRO_FONTS_RE, (m) => ' '.repeat(m.length));
    if (rel === 'README.md' || rel === 'PRIVACY.md') {
      paidCheckText = paidCheckText.replaceAll(
        VERBATIM_FREE_FOREVER_LINE,
        ' '.repeat(VERBATIM_FREE_FOREVER_LINE.length),
      );
    }
    for (const rule of PAID_PRO_ENTITLEMENT_FORBIDDEN) {
      const m = rule.re.exec(paidCheckText);
      if (m) {
        const ln = findLineNumber(paidCheckText, m.index);
        lock2Errors.push(`${rel}:${ln} [${rule.id}] ${rule.label} (matched: ${JSON.stringify(m[0])})`);
      }
    }

    if (uiDesignTrayFiles.has(rel)) {
      for (const rule of UI_DEJARGON_FORBIDDEN) {
        const m = rule.re.exec(text);
        if (m) {
          const ln = findLineNumber(text, m.index);
          lock2Errors.push(`${rel}:${ln} [${rule.id}] ${rule.label} (matched: ${JSON.stringify(m[0])})`);
        }
      }
    }

    if (specFiles.has(rel)) {
      for (const rule of SPEC_FORBIDDEN) {
        const m = rule.re.exec(text);
        if (m) {
          const ln = findLineNumber(text, m.index);
          lock2Errors.push(`${rel}:${ln} [${rule.id}] ${rule.label} (matched: ${JSON.stringify(m[0])})`);
        }
      }
    }
  }

  // Structural & repository-level compliance assertions
  if (fs.existsSync(path.join(root, 'docs/api-spec-v0.7.0.md'))) {
    lock2Errors.push('docs/api-spec-v0.7.0.md must be deleted (obsolete internal integration doc)');
  }

  const privacyPath = path.join(root, 'PRIVACY.md');
  if (!fs.existsSync(privacyPath)) {
    lock2Errors.push('PRIVACY.md is missing');
  } else {
    const priv = fs.readFileSync(privacyPath, 'utf8');
    for (const required of [
      'Beijing Chaoshuang Technology Co., Ltd.',
      'Room 801, Tower B, 8/F, Building 1, No. 28 Xinxi Road, Haidian District, Beijing, 100085, China',
      'support@utteria.com',
      'https://photodew.com/terms',
      'https://photodew.com/privacy',
      'Haidian District, Beijing',
      VERBATIM_FREE_FOREVER_LINE,
    ]) {
      if (!priv.includes(required)) {
        lock2Errors.push(`PRIVACY.md missing required KYB/legal text: ${JSON.stringify(required)}`);
      }
    }
  }

  const readmePath = path.join(root, 'README.md');
  if (fs.existsSync(readmePath)) {
    const readme = fs.readFileSync(readmePath, 'utf8');
    for (const required of [
      'Beijing Chaoshuang Technology Co., Ltd.',
      'support@utteria.com',
      'https://photodew.com/terms',
      'https://photodew.com/privacy',
      '--daemon',
      VERBATIM_FREE_FOREVER_LINE,
    ]) {
      if (!readme.includes(required)) {
        lock2Errors.push(`README.md missing required attribution/CLI text: ${JSON.stringify(required)}`);
      }
    }
  }

  // Zero "entitlement" across all of spec/ and internal/
  for (const rel of collectFiles(root, ['spec', 'internal'])) {
    const text = fs.readFileSync(path.join(root, rel), 'utf8');
    const m = /entitlement/i.exec(text);
    if (m) {
      const ln = findLineNumber(text, m.index);
      lock2Errors.push(`${rel}:${ln} [zero-entitlement] forbidden "entitlement" reference in spec/ or internal/`);
    }
  }

  const releaseYmlPath = path.join(root, '.github/workflows/release.yml');
  if (fs.existsSync(releaseYmlPath)) {
    const relYml = fs.readFileSync(releaseYmlPath, 'utf8');
    if (!relYml.includes('Maintainer: Beijing Chaoshuang Technology Co., Ltd. <support@utteria.com>')) {
      lock2Errors.push('.github/workflows/release.yml .deb Maintainer must be Beijing Chaoshuang Technology Co., Ltd. <support@utteria.com>');
    }
    if (!relYml.includes('desc "Local font and workspace helper for PhotoDew"')) {
      lock2Errors.push('.github/workflows/release.yml Homebrew Cask desc must be "Local font and workspace helper for PhotoDew"');
    }
  }

  const trayPath = path.join(root, 'internal/desktop/tray_darwin.go');
  if (fs.existsSync(trayPath)) {
    const tray = fs.readFileSync(trayPath, 'utf8');
    if (tray.includes('+ " · " + endpoint')) {
      lock2Errors.push('internal/desktop/tray_darwin.go must not display raw loopback endpoint in tray menu');
    }
  }

  const workerPath = path.join(root, 'cloudflare-fonts-mirror/src/index.js');
  if (fs.existsSync(workerPath)) {
    const workerSrc = fs.readFileSync(workerPath, 'utf8');
    if (/['"]BYPASS['"]/.test(workerSrc)) {
      lock2Errors.push('cloudflare-fonts-mirror/src/index.js must replace internal "BYPASS" X-Cache value with "DIRECT" or "MISS"');
    }
  }

  const extSchemaPath = path.join(root, 'spec/contract-v1/extension-handoff-v1.schema.json');
  if (fs.existsSync(extSchemaPath)) {
    const extSchema = fs.readFileSync(extSchemaPath, 'utf8');
    for (const field of ['"resized"', '"originalWidth"', '"originalHeight"']) {
      if (!extSchema.includes(field)) {
        lock2Errors.push(`spec/contract-v1/extension-handoff-v1.schema.json missing optional metadata field ${field}`);
      }
    }
  }

  // Official font catalog generic homepage ban
  for (const catRel of ['internal/catalog/official.go', 'cloudflare-fonts-mirror/scripts/sync-catalog.mjs']) {
    const catPath = path.join(root, catRel);
    if (!fs.existsSync(catPath)) continue;
    const catSrc = fs.readFileSync(catPath, 'utf8');
    if (/https?:\/\/(?:www\.)?douyin\.com\/?(?:["'\s]|$)/i.test(catSrc)) {
      lock2Errors.push(`${catRel} contains generic douyin.com homepage link`);
    }
    if (/https?:\/\/(?:www\.)?dingtalk\.com\/?(?:["'\s]|$)/i.test(catSrc)) {
      lock2Errors.push(`${catRel} contains generic dingtalk.com homepage link`);
    }
  }

  return {
    ok: lock1Errors.length === 0 && lock2Errors.length === 0,
    lock1Errors,
    lock2Errors,
    scannedFiles: allScannedTargets.length,
  };
}

function main() {
  const args = process.argv.slice(2);
  let root = DEFAULT_ROOT;
  for (let i = 0; i < args.length; i += 1) {
    if (args[i] === '--root' && args[i + 1]) {
      root = path.resolve(args[i + 1]);
      i += 1;
    }
  }

  const res = runComplianceCheck(root);
  if (!res.ok) {
    console.error(`[COPY-COMPLIANCE FAIL] Lock 1 errors: ${res.lock1Errors.length}, Lock 2 errors: ${res.lock2Errors.length} (scanned ${res.scannedFiles} files)`);
    for (const err of res.lock1Errors.slice(0, 40)) {
      console.error(`  [LOCK1] ${err}`);
    }
    if (res.lock1Errors.length > 40) {
      console.error(`  [LOCK1] ... and ${res.lock1Errors.length - 40} more`);
    }
    for (const err of res.lock2Errors.slice(0, 40)) {
      console.error(`  [LOCK2] ${err}`);
    }
    if (res.lock2Errors.length > 40) {
      console.error(`  [LOCK2] ... and ${res.lock2Errors.length - 40} more`);
    }
    process.exit(1);
  }

  console.log(`[COPY-COMPLIANCE PASS] Lock 1 (36-locale anti-stuffing & RTL): 0 errors | Lock 2 (0-hit redlines across ${res.scannedFiles} files): 0 errors`);
}

if (process.argv[1] && path.resolve(process.argv[1]) === __filename) {
  main();
}
