# PhotoDew Agent

Optional open-source, cross-platform local font and workspace helper for [PhotoDew](https://photodew.com) (`PhotoDew — Free local browser photo & PSD layer editor.`), built with **Go + Wails v2**.

**PhotoDew Agent** runs locally on your computer without uploading your files, bridging your local system fonts, custom font folders, ICC color profiles, creative assets, and authorized direct-save project folders directly to `photodew.com`.

Both PhotoDew and PhotoDew Agent are permanently 100% free and open-source — there are no paid tiers, no Pro version, no subscriptions, and no activation codes.

## Features

- **Native Desktop App & Menu Bar Tray** — Wails v2 native window + native macOS menu bar status icon (hides to tray on close).
- **Local Font Bridge & Family Preview** — Automatically scans OS font directories plus custom folders, groups styles into family cards with live font-file previews, weight switching, infinite scroll, and instant sync to `photodew.com`.
- **Global Free Commercial Font Library**:
  - **Tier 1 (One-Click Install)**: 2,000+ open-source fonts (`SIL OFL` / `Apache 2.0` / `MIT` / `UFL`) with global mirror acceleration, integrity + SFNT validation, and atomic install/uninstall.
  - **Tier 2 (Official Commercial-Free)**: Curated global foundry links (Fontshare, Alibaba PuHuiTi, HarmonyOS Sans, MiSans, LINE Seed, etc.) with zero third-party binary redistribution.
- **Global Drag-and-Drop / ZIP Import & Downloads Auto-Detect** — Drop any `.ttf`, `.otf`, or `.zip` (streamed up to 1.5 GB with automatic TTF/OTF deduplication) anywhere in the window, or install newly downloaded font packages from `~/Downloads` in one click.
- **Direct-Save Local Workspaces** — Authorize local project folders for instant direct saving with up to **30 recent local history versions per file (2 GB cap per workspace)** stored locally inside your project folder (not an offsite backup — regularly save backups of important originals).
- **100% 36-Locale i18n (GUI + Tray)** — Full native translations across all 36 PhotoDew locales including RTL (`ar`, `he`, `fa`).
- **Privacy & Security by Design**:
  - Listens strictly on your local computer (`127.0.0.1:43123`, never exposed to LAN).
  - Strict Origin allowlist for `/rpc` & `/fonts/`; `/api/*` local dashboard endpoints isolated strictly to local GUI origins.
  - Filesystem paths are never exposed to web clients (opaque `fontRef` IDs only).

## Install

### macOS (Homebrew)
```bash
brew install --cask utteria/tap/photodew-agent
```

### Direct Installers (macOS / Windows / Linux)
Download signed & notarized installers from [GitHub Releases](https://github.com/Utteria/photodew-agent/releases/latest) or via PhotoDew's **Downloads** page at [photodew.com](https://photodew.com).

### CLI / Background Service Mode
```bash
photodew-agent --daemon --port 43123
photodew-agent serve --port 43123
photodew-agent fonts
photodew-agent version
```

## Development & Verification

```bash
# Run full pre-release gate (copy compliance dual locks + Go -race unit tests +
# Cloudflare mirror unit tests + native build + Playwright UI E2E across 36 locales)
bash scripts/verify-all.sh
```

## License

MIT — see [LICENSE](./LICENSE).

## Legal, Privacy & Font Licensing

- **Maintained by**: Beijing Chaoshuang Technology Co., Ltd.（北京超爽科技有限公司）
- **Registered Address**: Room 801, Tower B, 8/F, Building 1, No. 28 Xinxi Road, Haidian District, Beijing, 100085, China
- **Support & Privacy Contact**: [support@utteria.com](mailto:support@utteria.com)
- **Privacy Notice**: See [PRIVACY.md](./PRIVACY.md) and [https://photodew.com/privacy](https://photodew.com/privacy)
- **Terms of Service**: [https://photodew.com/terms](https://photodew.com/terms)
- **Font Licensing**: Only import or add font files you are legally licensed to use (including commercial rights where needed); you are solely responsible for font licensing compliance in your exported work. Official catalog entries link directly to foundry websites — always verify the latest official EULA on each foundry site before commercial use.
- **Governing Law**: Laws of the People's Republic of China, with exclusive jurisdiction of the competent People's Court of Haidian District, Beijing, China.
