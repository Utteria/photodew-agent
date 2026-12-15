# PhotoDew Agent

Open-source, cross-platform native desktop companion app for [PhotoDew](https://photodew.com) built with **Go + Wails v2**.

**PhotoDew Agent** bridges your local system fonts and custom font folders directly to `photodew.com` over `127.0.0.1:43123` with **zero cloud upload and zero telemetry**, and includes a curated global commercial-free font manager.

## Features

- **Native Desktop App & Menu Bar Tray** — Wails v2 native window + native macOS menu bar status icon (hides to tray on close).
- **Local Font Bridge & Family Preview** — Automatically scans OS font directories plus custom folders, groups styles into family cards with live font-file previews, weight switching, infinite scroll, and instant sync to `photodew.com`.
- **Global Free Commercial Font Library**:
  - **Tier 1 (One-Click Install)**: 2,000+ open-source fonts (`SIL OFL` / `Apache 2.0` / `MIT` / `UFL`) with global mirror acceleration, SHA-256 + SFNT validation, and atomic install/uninstall.
  - **Tier 2 (Official Commercial-Free)**: Curated global foundry links (Fontshare, Alibaba PuHuiTi, HarmonyOS Sans, MiSans, LINE Seed, etc.) with zero third-party binary redistribution.
- **Global Drag-and-Drop / ZIP Import & Downloads Auto-Detect** — Drop any `.ttf`, `.otf`, or `.zip` (streamed up to 1.5 GB with automatic TTF/OTF deduplication) anywhere in the window, or install newly downloaded font packages from `~/Downloads` in one click.
- **100% 36-Locale i18n (GUI + Tray)** — Full native translations across all 36 PhotoDew locales including RTL (`ar`, `he`, `fa`).
- **Privacy & Security by Design**:
  - Binds strictly to `127.0.0.1:43123` (never exposed to LAN).
  - Strict Origin allowlist for `/rpc` & `/fonts/`; `/api/*` local dashboard endpoints isolated strictly to local GUI origins.
  - Filesystem paths are never exposed to web clients (opaque `fontRef` IDs only).

## Install

### macOS (Homebrew)
```bash
brew install --cask utteria/tap/photodew-agent
```

### Direct Installers (macOS / Windows / Linux)
Download signed & notarized installers from [GitHub Releases](https://github.com/Utteria/photodew-agent/releases/latest) or via PhotoDew's **Downloads** page at [photodew.com](https://photodew.com).

### CLI / Headless Mode
```bash
photodew-agent --headless --port 43123
photodew-agent fonts
photodew-agent version
```

## Development & Verification

```bash
# Run full pre-release gate (Go -race unit tests + native build + Playwright UI E2E,
# including 36-locale 100% coverage & zero horizontal overflow layout assertions)
bash scripts/verify-all.sh
```

## License

MIT — see [LICENSE](./LICENSE).
