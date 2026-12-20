# PhotoDew Shared Cross-Repository Contract (`contract-v1`)

> **License**: MIT (`SPDX-License-Identifier: MIT`)
> Copyright (c) 2026 Utteria. Permission is hereby granted, free of charge, to any person obtaining a copy of these contract specifications and associated documentation files (the "Software"), to deal in the Software without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is furnished to do so, subject to the following conditions:
>
> The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.
>
> THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.

## Overview

`spec/contract-v1/` is the MIT-licensed single source of truth for cross-repository wire protocols shared across:

1. **`photodew-agent`** (Go Local Agent daemon + desktop GUI, MIT)
2. **`photodew`** (PhotoDew Web application)
3. **`photodew-chrome-extension`** (Chrome Extension MV3 v0.2.0, MIT)

### Specifications in this directory

| File | Scope |
|---|---|
| `agent-rpc-v1.schema.json` | Local Agent HTTP routes (`/api/*`, `/rpc`, `/events`, `/workspace/file`, `/artifacts`, `/fonts/*`, `/icc/*`, `/assets/*`, `/models/*`), JSON-RPC methods, auth/security headers, unified structured HTTP error envelope, capabilities, and SSE payloads. |
| `extension-handoff-v1.schema.json` | Chrome Extension v0.2.0 ↔ PhotoDew Web zero-upload local image handoff protocol (`#ext-handoff=<id>`, `window.postMessage`, `chrome.runtime` messages, allowed origins, 8 MiB quota cap, structured error codes). |

## Versioning & Capability Negotiation Rules

- **Protocol version**: `protocolVersion` is `1` for all schemas in `contract-v1`.
  - Additive optional fields, new optional RPC methods gated behind a new capability ID, and additional error codes remain backward-compatible within `v1`.
  - Breaking wire changes require a new `spec/contract-v2/` directory and `protocolVersion: 2`.
- **Agent version**: Go Agent `v0.7.5` implements `protocolVersion: 1`.
- **Strict Capability Gating (Q1)**:
  - Go Agent `v0.7.5` advertises **only** its implemented capabilities in `agent.hello`:
    - `fonts`
    - `icc`
    - `assets`
    - `workspace`
    - `models`
    - `ml`
  - Go Agent `v0.7.5` explicitly does **NOT** advertise v0.8.0+ capabilities:
    - `ml.v2` (8-model catalog, `Content-Type: image/x-mask-u8` mask upload, extended inference parameters)
    - `fonts.metrics`
    - `fonts.preview`
    - `entitlement`
  - Clients MUST inspect `result.capabilities` from `agent.hello` (requiring `available === true`) before invoking capability-specific RPC methods or binary endpoints. Clients MUST NOT call unadvertised methods or send unsupported artifact MIME types.

## Security & Wire Conventions

### Loopback Host & Origin Isolation
- Every HTTP request to the Local Agent MUST carry a loopback `Host` matching the bound address (`127.0.0.1:<port>`, `[::1]:<port>`, or `localhost:<port>`); any other `Host` is rejected with HTTP `403` (`HOST_NOT_ALLOWED`).
- Production CORS allowlist: `https://photodew.com`, `https://www.photodew.com`, `https://beta.photodew.com`. Local dev origins (`http://localhost`, `http://127.0.0.1`) are disabled by default and opt-in via `--allow-dev-origins`.
- Local dashboard routes (`/api/*`) are restricted strictly to local GUI origins (empty `Origin`, `http://<bound-addr>`, `wails://wails.localhost`).

### Authentication & Headers
- Token headers accepted by the Agent:
  - `Authorization: Bearer <token>`
  - `X-PhotoDew-Token: <token>`
  - `X-Photoia-Token: <token>` (legacy alias)
  - `?token=<token>` query parameter (supported for browser `EventSource` SSE `/events`)
- Unauthenticated read-only RPC methods: `agent.hello`, `agent.pair`, `agent.ping`, `agent.fonts.list`, `agent.fonts.refresh`, `agent.icc.list`, `agent.icc.refresh`, `agent.models.list`.
- Token-authenticated RPC methods: `agent.unpair`, `agent.assets.list`, `agent.assets.refresh`, `agent.workspace.{roots,list,read,write,versions,restore}`, `agent.models.{download,remove}`, `agent.model.{infer,cancel}`, `agent.jobs.get`.
- Binary routes (`/fonts/{fontRef}`, `/icc/{profileRef}`, `/assets/{assetRef}` [token required], `/models/{modelId}`) accept `GET`/`HEAD` only and MUST return:
  - `Content-Security-Policy: default-src 'none'; sandbox`
  - `X-Content-Type-Options: nosniff`
  - `Content-Disposition: attachment`
- Font mirror downloads require `X-Font-SHA256` (64 lowercase hex characters) and fail closed if missing or mismatched.

### Unified Structured HTTP Error Envelope
All HTTP error responses across `/workspace/file`, `/artifacts`, `/api/*`, `/events`, binary routes (`/fonts/`, `/icc/`, `/assets/`, `/models/`), and HTTP-level rejections (`403`/`405`) MUST return `Content-Type: application/json; charset=utf-8` with:

```json
{
  "error": {
    "code": "UPPER_SNAKE_CODE",
    "message": "Human-readable error description"
  }
}
```

`/rpc` preserves the JSON-RPC envelope:

```json
{
  "id": "1",
  "error": {
    "code": "AGENT_UNAUTHORIZED",
    "message": "Invalid or missing pairing token"
  }
}
```
