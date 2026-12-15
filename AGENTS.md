# AGENTS.md — PhotoDew Agent development rules

## Mandatory Rules

1. **100% 36-Locale i18n Completeness (Hard Gate)**
   - Every change that adds or modifies any user-facing string (titles, descriptions, buttons, placeholders, badges, feedback messages, error messages, or tray menu labels) MUST provide complete, idiomatic translations for **all 36 PhotoDew locales** in `internal/gui/assets/i18n.js` (and `internal/i18n/i18n.go` for tray labels) in the same commit/release.
   - Never leave partial translations (e.g., `en` / `zh-CN` only) relying on English fallback.
   - All `{placeholder}` tokens and brand/format terms (`PhotoDew`, `photodew.com`, `SIL OFL`, `Apache 2.0`, `MIT`, `TTF`, `OTF`, `WOFF2`, `ZIP`) must be preserved verbatim.
   - Enforced automatically by `e2e/gui-e2e.mjs` (36 locales × 100% keys, non-empty and translated).

2. **UI-Level User-Journey E2E & Geometry Verification (Hard Gate)**
   - Every UI, CSS, or interaction change MUST pass `bash scripts/verify-all.sh` locally before commit/tag:
     - `go test -race` across all Go packages;
     - Real Chromium Playwright user-journey E2E (`e2e/gui-e2e.mjs`), including `assertNoLayoutOverflow` (zero horizontal page/container overflow, all card children strictly within card bounds) and 0 runtime/console/5xx errors;
     - Visual inspection of real screenshots (`E2E_SCREENSHOT_DIR=/tmp/agent-ui-verify bash scripts/verify-all.sh`) whenever layout or styling changes.
   - Never rely on manual-only testing to catch regressions.

3. **Global-First & Commercial-Safe Font Compliance**
   - Design for global users across all writing systems, never single-region-only.
   - **Tier 1 (One-Click Install / Mirror)**: Only `SIL OFL-1.1`, `Apache-2.0`, `MIT`, `UFL-1.0`, or `CC0-1.0` fonts with verified installable `.ttf`/`.otf` binaries.
   - **Tier 2 (Official Commercial-Free)**: Never host, mirror, or proxy binaries or webfont subsets; provide metadata + official HTTPS portal link + local drag-drop / Downloads auto-detect import.
   - Local dashboard `/api/*` endpoints must stay isolated to local GUI origins (`applyLocalGUIOnly`), and external URL opening (`/api/open-url`) must allow `https://` only.
