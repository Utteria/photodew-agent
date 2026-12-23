# Privacy Notice — PhotoDew Agent

**Last Updated**: December 23, 2026

**PhotoDew Agent** is the optional open-source local font and workspace helper for [PhotoDew](https://photodew.com) (`PhotoDew — Free local browser photo & PSD layer editor.`).

Both PhotoDew and PhotoDew Agent are permanently 100% free and open-source — there are no paid tiers, no Pro version, no subscriptions, and no activation codes.

## 1. Operator & Contact Information

PhotoDew and PhotoDew Agent are developed and maintained by:

- **Legal Entity**: Beijing Chaoshuang Technology Co., Ltd.（北京超爽科技有限公司）
- **Registered Address**: Room 801, Tower B, 8/F, Building 1, No. 28 Xinxi Road, Haidian District, Beijing, 100085, China
- **Support & Privacy Email**: [support@utteria.com](mailto:support@utteria.com)
- **Terms of Service**: [https://photodew.com/terms](https://photodew.com/terms)
- **Privacy Policy**: [https://photodew.com/privacy](https://photodew.com/privacy)

## 2. Local-First Processing & Data Handling

PhotoDew Agent runs locally on your computer to bridge your system fonts, custom font folders, ICC color profiles, local creative assets, and authorized project folders to PhotoDew in your browser.

- **Your files stay on your computer**: PhotoDew Agent does not upload your images, PSD files, local fonts, color profiles, or workspace documents to any remote server.
- **No analytics or behavioral tracking**: PhotoDew Agent does not collect usage telemetry, crash analytics, or advertising identifiers.
- **Local-only network binding**: The local service listens strictly on `127.0.0.1` (your computer only) and enforces strict browser origin checks and a session connection code for write/asset operations.
- **Opaque references**: Local filesystem paths are never exposed to web pages; only opaque reference IDs are shared with `photodew.com`.

## 3. Optional Outbound HTTPS Requests

PhotoDew Agent makes outbound HTTPS requests only when you explicitly use an optional feature or check for updates:

1. **Free Commercial Font Catalog (`fonts.photodew.com`)**: Fetches open-source font catalog metadata, fixed specimen previews, and verified one-click open-source font binaries (`SIL OFL`, `Apache 2.0`, `MIT`, `UFL`, `CC0`) when you browse or install fonts.
2. **Official Foundry Websites**: When you click an official catalog link, PhotoDew Agent opens the foundry's official HTTPS website in your system browser. PhotoDew Agent never hosts, mirrors, or proxies third-party proprietary or redistribution-restricted font binaries.
3. **Optional Cutout Models (`downloads.photodew.com`)**: Only downloaded on demand when you click Download in the Cutout Models tab, verified locally before use.
4. **Software Updates (`downloads.photodew.com` / GitHub Releases)**: Checks release metadata and verifies integrity checksums before applying an update.

## 4. Font Licensing & Workspace Responsibility

- **Imported & Custom Fonts**: Only import or add font files you are legally licensed to use (including commercial rights where needed). You are solely responsible for font licensing compliance in your exported work.
- **Official Catalog Links**: Always review and verify the latest official EULA on each foundry's website before commercial use.
- **Local Workspace History**: Direct-save workspaces retain up to **30 recent local history versions per file** (subject to a **2 GB cap per workspace**), stored locally inside your project folder. Local history is **not** an offsite backup — please regularly back up important original files.

## 5. Governing Law & Jurisdiction

This Privacy Notice and any disputes arising out of or relating to PhotoDew Agent are governed by the laws of the People's Republic of China (excluding conflict-of-law rules), and shall be subject to the exclusive jurisdiction of the competent People's Court of Haidian District, Beijing, China.
