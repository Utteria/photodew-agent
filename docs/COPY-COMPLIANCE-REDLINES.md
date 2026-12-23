# PhotoDew Copy Compliance Redlines (Permanent Governance)

This document codifies the permanent copy, privacy, legal, i18n, and product-truth redlines enforced across `photodew-agent` (`Utteria/photodew-agent`). All rules below are automatically enforced in CI via `scripts/check-copy-compliance.mjs` and `scripts/check-copy-compliance.test.mjs`.

## Core Product Truths (Zero Deviation)

- **Legal Entity**: `Beijing Chaoshuang Technology Co., Ltd.`（北京超爽科技有限公司）
- **Registered Address**: `Room 801, Tower B, 8/F, Building 1, No. 28 Xinxi Road, Haidian District, Beijing, 100085, China`
- **Unified Support & Privacy Email**: `support@utteria.com` (never `hello@photodew.com` or non-role `@utteria.com` addresses)
- **Product Positioning**: `PhotoDew — Free local browser photo & PSD layer editor.` / PhotoDew Agent is the optional open-source local font and workspace helper for PhotoDew.
- **Homebrew Cask `desc`**: `"Local font and workspace helper for PhotoDew"`
- **Permanently 100% Free Forever**: PhotoDew (`photodew.com`, `photodew-agent`, `photodew-chrome-extension`) is permanently 100% free forever — there is no Pro paid tier, no subscription plan, no entitlement activation wall, and no paid ad removal.
- **Governing Law**: Laws of the People's Republic of China; exclusive jurisdiction of the competent People's Court of Haidian District, Beijing, China.

## Permanent Compliance Redlines

1. **KYB Attribution & Privacy Transparency**: Public README, `PRIVACY.md`, and `.deb` packaging metadata must accurately attribute `Beijing Chaoshuang Technology Co., Ltd.` with the full Haidian address, `support@utteria.com`, `https://photodew.com/terms`, `https://photodew.com/privacy`, and governing law.
2. **No Generative / Non-Generative AI Claims or ML Jargon in UI**: Never expose `Non-Generative`, `零生成式 AI`, `ONNX`, `(U2-Netp)`, `(Silueta)`, or `SHA-256` in user-facing GUI copy or design mockups.
3. **Permanently 100% Free Forever (Zero Paid / Pro / Subscription / Entitlement)**: Never introduce or tease `PhotoDew Pro`, `Pro mode`, `switch to Pro`, `open Pro`, `in Pro`, `Subscription`, `Pricing`, `Paid plan`, `Upgrade to Pro`, `Entitlement`, `License key`, `Free trial`, `Freemium`, `Paywall`, or 35-locale native equivalents (`专业版`, `付费版`, `订阅`, `授权令牌`, `授权码`, `Pro で`, `Pro에서`, etc.). Zero hits of `entitlement` across `spec/` and `internal/`. Only real open-source font names (`Be Vietnam Pro`, `Crimson Pro`, `Source Code Pro`) and the verbatim free-forever disclosure sentence in `README.md`/`PRIVACY.md` are permitted.
4. **No `headless` CLI/UI Jargon**: Use `--daemon` / `serve` (`Background Service Mode`) across CLI flags, help output, README, CI/release workflows, and E2E suites.
5. **Honest Local Workspace History Limits**: Never promise `"Unlimited Rollback"` / `无限版本回滚` in any locale. Always state the real limits enforced by `internal/workspace/workspace.go`: up to **30 recent local history versions per file** (**2 GB cap per workspace**), stored locally in the project folder and **not** an offsite backup — advise users to regularly back up important originals.
6. **Warm, Natural Local-Privacy Phrasing & De-Jargoned Desktop UI**: Replace robotic `"0 bytes ever uploaded"`, `"Loopback Only · 0 Telemetry"`, `"Local Endpoint: http://127.0.0.1:43123"`, `"Pairing Token"`, `"Token Protected"`, `"Session Scoped"`, and `"Audit Log"` with warm, human-friendly desktop copy (`Runs Locally`, `Connection Status: Ready for photodew.com`, `Browser Connection Code`, `Activity` with plain action labels, clean macOS menu bar running status without raw loopback address).
7. **Font Licensing Disclaimers & Dedicated Official Foundry Links**:
   - Local Fonts import / custom-folder UI must include the 36-locale user licensing responsibility notice.
   - Free Fonts catalog header must include the 36-locale official catalog foundry-link & EULA verification notice.
   - Tier-2 official catalog entries (`internal/catalog/official.go` & `cloudflare-fonts-mirror/scripts/sync-catalog.mjs`) must link directly to dedicated official HTTPS font download/license pages — never generic video/office app homepages (`douyin.com`, `dingtalk.com`).
8. **Public Spec & Infrastructure Sanitization**: Never leave obsolete internal docs (`docs/api-spec-v0.7.0.md`), unpublished future capability teasers (`v0.8.0+`, `ml.v2`, `entitlement`), internal private repo names (`photoia`), internal test domains (`mltest.utteria.com`), or internal cache header names (`BYPASS`) in public specs or Worker source.
9. **100% 36-Locale Completeness, Anti-English-Stuffing & RTL Correctness**:
   - Every user-facing string (including `aria-label`s, dynamic JS labels, and version history labels) must be localized across all 36 locales with zero drift between `index.html` and `i18n.js[en]`.
   - Never stuff untranslated English words or parenthetical English glosses into non-English locales.
   - RTL locales (`ar`, `he`, `fa`) must point navigation arrows left (`←`), avoid LTR `↗` on official site buttons, flip directional CSS (`object-position`), and isolate LTR paths/version strings with `dir="ltr"` + `unicode-bidi: isolate`.

## Dual CI Hard Locks

- **Lock 1 (`scripts/check-copy-compliance.mjs`)**: 36-locale completeness, placeholder parity, anti-English-stuffing across 35 non-English locales, `index.html` vs `i18n.js[en]` zero drift, and RTL geometry/arrow enforcement.
- **Lock 2 (`scripts/check-copy-compliance.mjs`)**: 0-hit forbidden-word & paid/Pro/subscription/entitlement scan across `README.md`, `PRIVACY.md`, `spec/contract-v1/**`, `docs/design/**`, `internal/gui/assets/**`, `internal/desktop/tray_darwin.go`, `cmd/photodew-agent/main.go`, `cloudflare-fonts-mirror/src/**`, `.github/workflows/release.yml`, plus `internal/` zero-`entitlement` check and official catalog generic-homepage ban.
- **Fault-Injection Self-Test (`scripts/check-copy-compliance.test.mjs`)**: Proves Lock 1 (English stuffing), Lock 2 (forbidden words), Lock 2 (paid/Pro/entitlement family), and Lock 2 (non-role `@utteria.com` addresses) each fail closed with exit code `1`, while clean compliant fixtures (including `support@utteria.com` and real open-source font names `Be Vietnam Pro`, `Crimson Pro`, `Source Code Pro`) pass with exit code `0`.
