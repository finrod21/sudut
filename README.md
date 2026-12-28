# Sudut

**Your quiet corner of the internet** — a single-binary personal OS, invite-only private chat, and lightweight AI/bot alert gateway built in pure Go (`CGO_ENABLED=0`) and SQLite WAL for low-RAM homelabs (OpenWrt/STB, Raspberry Pi), Linux servers, and Docker.

![Latest Release](https://img.shields.io/github/v/release/finrod21/sudut?style=flat-square&color=34d399)
![License](https://img.shields.io/badge/license-AGPL--3.0-60a5fa?style=flat-square)
![Go](https://img.shields.io/badge/go-single%20binary-0ea5e9?style=flat-square)

## Why Sudut?

Social media has gone too far. What started as a simple way to keep up with friends turned into algorithmic feeds, engagement traps, and daily noise that feels increasingly invasive.

While homelabbing on a low-RAM STB box, I tried a different approach: *what if staying close to people you actually care about — plus your notes, files, and urgent server alerts — lived in one tiny, quiet corner you own yourself?*

**Sudut** (Indonesian for *corner*) is that experiment:
- **No public feed, no algorithms, no ads, no trackers.**
- **Invite-only by design:** friends don't need an account — just share a private link or QR when you want to chat, send a file, or share a birthday wishlist.
- **Yours stays yours:** your notes, people, files, and chats live in one SQLite file on your own machine, with one-click export anytime.
- **Direct node-to-node peering:** when two friends each run their own Sudut, pair them directly for HMAC-signed DMs, media (≤ 20 MB), calls, read receipts, and urgent alerts.

## Measured Footprint

| Platform | Binary Size | Live RAM / Instance |
|---|---|---|
| `linux/arm64` (OpenWrt / STB) | ~11 MB | **~9–14 MB RSS** |
| `linux/amd64` (x64 Linux / VPS) | ~11 MB | **~13–20 MB RSS** |

WebRTC voice/video media travels peer-to-peer (or via your own TURN relay), adding ~0 bytes of media load on your server. STUN-only works on LAN/open NATs; bring your own TURN server (e.g., `coturn`) for reliable calls across mobile networks.

## Features at a Glance

### Personal Workspace
- **Today Dashboard:** quick clip/paste shelf, live stats, upcoming bills & birthdays, catch-up reminders, daily habits, AI reset timers, and a dismissible **Getting started** checklist for new instances.
- **People CRM → Direct Chat & Calls:** profiles, timelines, gifts, debts/IOUs, important dates, relationships, `.vcf` import, clickable `mailto:`/`tel:`/`wa.me/` contacts, and **1-tap Chat / Call / Video** directly from People cards or profile pages.
- **Daily Tools:** journal (Markdown), clips/paste shelf, offline QR saver, tasks & habits, money & subscriptions, bookmarks, calendar, AI limit reset timers (presets for Claude, ChatGPT, Gemini, Cursor, GitHub Copilot, Perplexity, or custom `1–72h` windows), and **Files** with search, type filters, image lightbox, and streaming upload (up to 200 MB).
- **Thoughtful UX:** desktop split-pane chat with thin scrollbars, grouped sidebar (`Daily · Memory · Tools · Finance · System`), fixed 5-tab mobile bottom bar with a **More** sheet, keyboard shortcuts (`/` search, `g r` chat, `g h/p/n/t/m/f/s` navigation), and **Settings** tabs (`General · Security & Tokens · Peers & Sharing · Data & Status · About`).

### Private Chat, Calls & Peering
- **Multi-Room Live Chat (SSE):** replies, reactions, voice notes, disappearing TTL, burn-after-reading, **room archiving**, media gallery, custom wallpapers, **1-tap Share Location (`📍`)** linking to Google Maps, and **persistent sent (`✓`) → blue seen (`✓✓`) read receipts**.
- **Voice & Video Calls:** 1:1 P2P WebRTC calls with smart TURN fallback, self-hosted VAPID Web Push notifications, and desktop-only gentle ring chime (vibration-only on Android for AAudio stability).
- **No-Account Sharing:** all public routes sit under `/r/*` and `/api/public/chat/*` — private room links, Friend Invite QRs, embed file shares (≤ 20 MB), secret drop boxes, and birthday/wishlist cards.
- **Sudut-to-Sudut Peering:** pair two independent Sudut instances with one `sudut-pair://` code/QR for HMAC-SHA256 signed messages, **direct media transfer (≤ 20 MB)**, calls, **read receipt relay**, **urgent alert relay**, and profile card sync.

### Bots, Monitoring & AI Agent Alerts
- Post routine reports to any room with `POST /api/chat/messages` using a Bearer API token (`ptl_...`).
- Trigger urgent wake-up rings with `POST /api/chat/rooms/{id}/alert` (`severity: info|warn|urgent`, per-`(room, sender)` cooldown via `PORTAL_ALERT_RING_COOLDOWN_SEC`, default `30s`). Urgent alerts pop a red banner with **1-tap Ack** (replies `✓ Acknowledged` back to the room) or **Dismiss** — and relay automatically across peered Sudut instances.

```bash
curl -X POST https://your-sudut.example/api/chat/rooms/1/alert \
  -H "Authorization: Bearer ptl_your_token" \
  -H "Content-Type: application/json" \
  -d '{"sender":"Monitor","title":"Disk 95%","body":"Check /mnt/data","severity":"urgent"}'
```

### PWA & Installability
- Ships with `manifest.json`, SVG + PNG icons (`icon-192.png`, `icon-512.png`, `apple-touch-icon.png`), live version display on the login card and sidebar, and `Cache-Control: no-cache, must-revalidate` headers so upgrades sync cleanly on browsers, PWAs, and WebViews.
- Optional **About** tab APK download button via `PORTAL_APK_URL` / `PORTAL_APK_VERSION`.

See **[docs/FEATURES.md](docs/FEATURES.md)** for the full feature breakdown.

## Security

- `bcrypt` password auth (`PORTAL_PASS_HASH` / `PORTAL_PASSWORD`), 32-byte `HttpOnly; SameSite=Lax` session cookies, and per-IP rate limiting (`8 failures / 5 min`).
- 192-bit `crypto/rand` share/invite/drop/card tokens stored only as **SHA-256 hashes**.
- Expose only `^/(r|api/public/chat)/` through your own reverse proxy or tunnel (Caddy, Nginx, Traefik, etc.) to keep the admin UI completely private (`404` publicly).
- `X-Robots-Tag: noindex, nofollow, noarchive` and `Referrer-Policy: no-referrer` on all public routes; host shell integrations are **off by default**.

## Quick Start

### Option 1 — Prebuilt Binary ([GitHub Releases](https://github.com/finrod21/sudut/releases))
Download `sudut-linux-amd64` or `sudut-linux-arm64` (plus `SHA256SUMS.txt`):

```bash
chmod +x sudut-linux-amd64
PORTAL_PASSWORD='your-strong-password' ./sudut-linux-amd64 -hash-password
PORTAL_PASS_HASH='$2a$10$...' ./sudut-linux-amd64 -addr 127.0.0.1:8088 -db ./data/portal.db
```

### Option 2 — Self-Host Installer Script
```bash
./install.sh
```

### Option 3 — Docker Compose
```bash
cp .env.example .env   # fill PORTAL_PASS_HASH and optional PORTAL_PUBLIC_URL
docker compose up -d
```

### Option 4 — Build From Source
```bash
go vet ./...
go test ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o sudut-linux-amd64 ./app
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o sudut-linux-arm64 ./app
```

See **[docs/SELF_HOSTING.md](docs/SELF_HOSTING.md)** for HTTPS, reverse proxy path isolation, TURN setup, CGNAT notes, optional host flags, and peering.

## Configuration (Environment Variables)

See [`.env.example`](.env.example):
- `PORTAL_ADDR` — listen address (default `127.0.0.1:8088`)
- `PORTAL_DB` — SQLite DB path (`uploads/` and `backups/` live next to it)
- `PORTAL_PASS_HASH` / `PORTAL_PASSWORD` — bcrypt hash or initial password
- `PORTAL_OWNER` — initial owner display name (seeded if still `"Me"`)
- `PORTAL_PUBLIC_URL` — public HTTPS base URL for generated share links & QR codes
- `PORTAL_STORAGE_LIMIT_MB` — optional total upload quota per instance (`0` = unlimited)
- `PORTAL_ALERT_RING_COOLDOWN_SEC` — minimum seconds between urgent alert rings per `(room, sender)` (default `30`)
- `PORTAL_APK_URL` / `PORTAL_APK_VERSION` — optional Android APK download button shown in **Settings → About**
- `PORTAL_ENABLE_STB_TOOLS` — `1` to enable OpenWrt/STB tools (`exit-mode`, `dmesg`)
- `PORTAL_ENABLE_RCLONE` — `1` to enable host `rclone` backup sync
- `TURN_URL` / `TURN_SECRET` — optional static TURN server using time-limited HMAC credentials (e.g., `coturn`)
- `CF_TURN_KEY_ID` / `CF_TURN_API_TOKEN` — optional bring-your-own TURN API credentials

## License

Licensed under the **GNU Affero General Public License v3.0 (`AGPL-3.0`)**. See [LICENSE](LICENSE).
