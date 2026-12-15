# PhotoDew Agent

Open-source, cross-platform local companion agent for [PhotoDew](https://photodew.com) written in pure Go (inspired by Figma Agent & Magpie).

**PhotoDew Agent** bridges your local operating system resources—starting with **all installed system fonts**—to `photodew.com` over `127.0.0.1` with **zero cloud upload and zero telemetry**.

## Why Open Source?

PhotoDew's core promise is **100% local processing**. By keeping `PhotoDew Agent` 100% MIT-licensed and auditable, anyone can inspect every line of code, verify that it binds strictly to `127.0.0.1`, enforces strict Origin allowlists + pairing tokens, and builds cleanly from source.

## Features

- **Cross-Platform Single Binary** (`CGO_ENABLED=0`): macOS (Apple Silicon & Intel), Windows (x64 & ARM64), Linux (x64 & ARM64).
- **Automatic OS Font Discovery**: Scans macOS, Windows, and Linux system + user font folders, parses TrueType/OpenType metadata (`golang.org/x/image/font/sfnt`), and streams font files safely by opaque `fontRef` (filesystem paths are never exposed).
- **Embedded Local Dashboard**: Built-in PhotoDew Design System UI (`http://127.0.0.1:43123`) showing live pairing token, searchable system font preview, Origin allowlist, and real-time request audit log.
- **Security First**:
  - Loopback-only (`127.0.0.1:43123`), never `0.0.0.0`.
  - Strict Origin allowlist (`photodew.com`, `beta.photodew.com`, `localhost`) + Chrome Private Network Access (`Access-Control-Allow-Private-Network: true`).
  - Per-session random pairing token (`X-Photoia-Token`).

## Installation

### macOS (Homebrew Cask)

```bash
brew install --cask utteria/tap/photodew-agent
```

### Cross-platform CLI / Daemon (mise)

```bash
mise use -g github:Utteria/photodew-agent
```

### Direct Installers

Download signed & notarized installers directly from [GitHub Releases](https://github.com/Utteria/photodew-agent/releases/latest) or [photodew.com/agent](https://photodew.com/agent).

## Quick Start

```bash
go run ./cmd/photodew-agent
```

### CLI Commands

```bash
# Start headless daemon (Linux servers / background)
photodew-agent serve --port 43123

# List all discovered local system fonts
photodew-agent fonts list

# Cross-compile for all platforms
CGO_ENABLED=0 GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o dist/photodew-agent-darwin-arm64 ./cmd/photodew-agent
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/photodew-agent-windows-amd64.exe ./cmd/photodew-agent
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/photodew-agent-linux-amd64 ./cmd/photodew-agent
```

## License

MIT
