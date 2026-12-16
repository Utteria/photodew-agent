# PhotoDew Agent `v0.7.1` — 网站侧（`photodew.com`）完整对接接口规范

> **监听地址**：`http://127.0.0.1:43123`（仅本机回环，零外网暴露，零图片上传）
> **协议版本**：`protocolVersion: 1`
> **鉴权与 CORS 机制**：
> - **严格 Origin 白名单**：仅允许 `https://photodew.com`、`https://www.photodew.com`、`https://beta.photodew.com`、`http://localhost:*`、`http://127.0.0.1:*`（支持 Chrome Private Network Access `Access-Control-Allow-Private-Network: true`）。
> - **CORS 预检（`OPTIONS`）放行 Header**：`Content-Type, Authorization, X-Photoia-Token, X-Photoia-Width, X-Photoia-Height`（`Access-Control-Allow-Methods: GET, POST, PUT, OPTIONS`）。
> - **零摩擦只读接口**（仅需 Origin 白名单，无需 Token）：`agent.hello`、`agent.pair`、`agent.ping`、`agent.fonts.list/refresh`、`agent.icc.list/refresh`、`agent.assets.list/refresh`、`agent.models.list`，以及 `GET /fonts/<ref>`、`GET /icc/<ref>`、`GET /assets/<ref>`、`GET /models/<id>`。
> - **敏感/写入/推理接口**（**强制校验 Pairing Token**，未携带或错误返回 `401`）：`POST /artifacts`、`GET /artifacts/<id>`、`GET /events`、`GET/PUT /workspace/file`，以及 `agent.models.download/remove`、`agent.model.infer/cancel`、`agent.jobs.get`、`agent.workspace.*`。
> - **Token 传递方式**（三选一，全部接口含 `GET /events` 均支持）：Header `X-Photoia-Token: <token>`、`Authorization: Bearer <token>`，或 Query `?token=<token>`。

---

## 1. 握手与能力探测（`POST /rpc`）

### `agent.hello`
```json
// Request
{ "id": "1", "method": "agent.hello", "params": {} }

// Response
{
  "id": "1",
  "result": {
    "agentVersion": "0.7.1",
    "protocolVersion": 1,
    "paired": false,
    "capabilities": [
      { "id": "fonts", "available": true },
      { "id": "icc", "available": true },
      { "id": "assets", "available": true },
      { "id": "workspace", "available": true },
      { "id": "models", "available": true },
      { "id": "ml", "available": true }
    ]
  }
}
```
> - `paired` 字段动态反映当前请求是否携带了有效的 Pairing Token（免 Token 探测返回 `false`，携带有效 Token 返回 `true`）。
> - 配对接口：`POST /rpc` `agent.pair` `params: { "code": "<客户端展示的配对密钥>" }` → 校验通过返回 `{ "token": "<token>" }`，错误返回 `AGENT_UNAUTHORIZED`；`agent.unpair` 返回 `{ "ok": true }`。
> - 网站侧通过检查 `capabilities` 中是否存在 `ml` / `models` / `icc` / `assets` / `workspace` 动态启用对应功能，对旧版 Agent 自动降级。

---

## 2. 本地 ONNX 离线抠图推理全链路（`models` + `ml`，完全兼容 `photoia/apps/v2/src/host/agent-client.ts`）

> 所有模型与 ONNX Runtime `v1.23.1` 均通过 Cloudflare R2（`https://downloads.photodew.com`，$0 流量费，国内直连满速）按需下载至本机磁盘；推理在用户本机原生运行，0 字节图片离开本机。

### 2.1 查询模型清单：`agent.models.list`（免 Token）
```json
// Request
{ "id": "2", "method": "agent.models.list", "params": {} }

// Response
{
  "id": "2",
  "result": {
    "models": [
      {
        "id": "u2netp",
        "tier": "fast",
        "file": "u2netp.onnx",
        "url": "https://downloads.photodew.com/models/u2netp.onnx",
        "bytes": 4574861,
        "sha256": "309c8469258dda742793dce0ebea8e6dd393174f89934733ecc8b14c76f4ddd8",
        "license": "Apache-2.0",
        "input": { "width": 320, "height": 320 },
        "installed": true,
        "installedBytes": 4574861,
        "licenseAccepted": true
      },
      {
        "id": "silueta",
        "tier": "quality",
        "file": "silueta.onnx",
        "url": "https://downloads.photodew.com/models/silueta.onnx",
        "bytes": 44173029,
        "sha256": "75da6c8d2f8096ec743d071951be73b4a8bc7b3e51d9a6625d63644f90ffeedb",
        "license": "Apache-2.0",
        "input": { "width": 320, "height": 320 },
        "installed": false,
        "installedBytes": 0,
        "licenseAccepted": false
      }
    ]
  }
}
```

### 2.2 触发下载 / 删除模型（需 Token）
- **`agent.models.download`**：`params: { "modelId": "u2netp" | "silueta", "licenseAccepted": true }` → 返回 `{ "job": AgentJob }`（异步下载 + 强制 SHA-256 校验，通过 `/events` 推送 `event: job` 进度）。
- **`agent.models.remove`**：`params: { "modelId": "u2netp" }` → 返回 `{ "removed": true }`。
- **可选浏览器直读模型文件**（若网站想自己走 WebGPU/WASM 缓存复用）：`GET /models/<modelId>` → `application/octet-stream`。

### 2.3 上传待抠图 RGBA 像素：`POST /artifacts`（需 Token）
- **Request Headers**：
  - `Content-Type: image/x-rgba`
  - `X-Photoia-Token: <token>`
  - `X-Photoia-Width: <width>`
  - `X-Photoia-Height: <height>`
- **Request Body**：原始 `width * height * 4` 字节 RGBA 像素（`Uint8ClampedArray`，上限 `128 MB`）。
- **Response (`200 OK`)**：
  ```json
  {
    "artifactId": "art_a1b2c3d4e5f6...",
    "sha256": "...",
    "bytes": 16384
  }
  ```

### 2.4 发起本地原生 ONNX 推理：`agent.model.infer`（需 Token）
```json
// Request
{
  "id": "3",
  "method": "agent.model.infer",
  "params": { "modelId": "u2netp", "artifactId": "art_a1b2c3d4e5f6..." }
}

// Response
{
  "id": "3",
  "result": {
    "job": {
      "id": "inf_u2netp_1797...",
      "kind": "model.infer",
      "state": "running",
      "progress": 0.05,
      "modelId": "u2netp"
    }
  }
}
```

### 2.5 获取任务状态 / 取消任务 / SSE 实时推送（需 Token）
- **SSE 事件流**：`GET /events`（带 Token）
  - 建连后发送 `event: ready`
  - 下载/推理任务每次状态变化实时推送：
    ```text
    event: job
    data: {"id":"inf_u2netp_...","kind":"model.infer","state":"completed","progress":1,"result":{"artifactId":"art_mask_...","width":1920,"height":1080},"modelId":"u2netp"}
    ```
- **轮询兜底**：`POST /rpc` `agent.jobs.get` `params: { "jobId": "..." }` → 返回 `AgentJob`。
- **取消任务**：`POST /rpc` `agent.model.cancel` `params: { "jobId": "..." }` → 返回 `{ "cancelled": true, "job": AgentJob }`（同时通过 SSE 推送 `state: "cancelled"` 的 `event: job` 事件）。

### 2.6 下载推理输出的 Alpha 蒙版：`GET /artifacts/<artifactId>`（需 Token）
- 使用 `job.result.artifactId` 请求 `GET /artifacts/<artifactId>`。
- 返回 `application/octet-stream`，长度严格等于 `width * height` 字节（每像素 1 字节 `0..255` 灰度前景透明蒙版，可直接构造 `new Uint8ClampedArray(await blob.arrayBuffer())`）。

---

## 3. 直接保存本地工作区 + 无限级版本回滚（`workspace`，全部需 Token）

| 接口 | 方法与参数 | 返回 |
|---|---|---|
| `agent.workspace.roots` | `POST /rpc` `{}` | `{ roots: [{ rootId, name, path }] }` |
| `agent.workspace.list` | `POST /rpc` `{ rootId }` | `{ files: [{ rootId, relPath, name, sizeBytes, modifiedAt, versionCount }] }` |
| 读取工作区文件 | `GET /workspace/file?rootId=...&relPath=...` | 原始二进制流（`application/octet-stream`） |
| 原子直存 / 自动保存 | `PUT /workspace/file?rootId=...&relPath=...&kind=manual\|autosave&label=...`（Body 为文件二进制，上限 `512 MB`） | `{ ok: true, file, version }`（自动生成 SHA-256 不可变快照，autosave 内容未变自动去重） |
| 查询无限版本历史 | `POST /rpc` `agent.workspace.versions` `{ rootId, relPath }` | `{ versions: [{ versionId, relPath, sha256, sizeBytes, kind, label, savedAt }] }` |
| 一键双向回滚 | `POST /rpc` `agent.workspace.restore` `{ rootId, relPath, versionId }` | `{ ok: true, file, version }`（原子恢复磁盘文件并追加一条可逆 `restore` 快照） |

> 允许扩展名白名单：`.photoia .psd .psb .png .jpg .jpeg .webp .avif .tiff .tif .gif .svg .pdf .json`；自动拦截路径穿越与软链逃逸。

---

## 4. 系统 ICC 色彩配置文件（`icc`，免 Token）

- `POST /rpc` `agent.icc.list` / `agent.icc.refresh` → `{ profiles: [{ profileRef, name, colorSpace, deviceClass, sizeBytes }] }`
- `GET /icc/<profileRef>` → `application/vnd.iccprofile` 原始二进制流（不暴露本机真实路径）。

---

## 5. 本地创意素材库（`assets`，免 Token）

- `POST /rpc` `agent.assets.list` `{ kind?: "all" | "lut" | "brush" | "gradient" | "pattern" | "image" }` / `agent.assets.refresh` → `{ assets: [{ assetRef, name, kind, ext, sizeBytes, folder }] }`
- `GET /assets/<assetRef>` → 对应 MIME 类型原始二进制流（支持 `.cube/.3dl`、`.abr`、`.grd/.pat`、`PNG/SVG/WEBP/JPG/PSD`）。

---

## 6. 官网下载按钮 & R2 国内直连地址（$0 流量费）

- **最新版本号 JSON**：`https://downloads.photodew.com/agent/latest.json`
- **永久最新版跳转（推荐官网按钮直接使用）**：
  - macOS (Apple Silicon)：`https://downloads.photodew.com/agent/latest/PhotoDew-Agent-macos-arm64.dmg`
  - macOS (Intel)：`https://downloads.photodew.com/agent/latest/PhotoDew-Agent-macos-amd64.dmg`
  - Windows (x64 安装包)：`https://downloads.photodew.com/agent/latest/PhotoDew-Agent-windows-amd64-setup.exe`
  - Windows (ARM64 安装包)：`https://downloads.photodew.com/agent/latest/PhotoDew-Agent-windows-arm64-setup.exe`
  - Linux (x64 `.deb` / `.tar.gz`)：`https://downloads.photodew.com/agent/latest/PhotoDew-Agent-linux-amd64.deb`
- **离线模型 R2 直链**：
  - `https://downloads.photodew.com/models/u2netp.onnx`
  - `https://downloads.photodew.com/models/silueta.onnx`
