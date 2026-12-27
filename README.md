# Sudut

**Your quiet corner of the internet** — a single-binary personal OS and invite-only private chat designed for low-RAM homelabs (STB, OpenWrt, Raspberry Pi), Linux servers, and Docker.

Built with pure Go (`CGO_ENABLED=0`, zero runtime dependencies, embedded mobile-first PWA frontend) and SQLite WAL mode. No ads, no trackers, no algorithmic feed, no build step.

## Measured Footprint

| Platform | Binary Size | Live RAM / Instance |
|---|---|---|
| `linux/arm64` (STB) | ~11 MB | **~9.3 MB RSS** |
| `linux/amd64` (x64 Linux / VPS) | 10.93 MB | **~14.3 MB RSS** |

WebRTC voice/video media travels peer-to-peer (or via your own optional TURN relay), so calls add ~0 bytes of media load on your server.

## Features

### Personal Workspace & CRM
- **Today Dashboard:** Quick clip capture, summary stats, daily habits strip (14-day dots), upcoming birthdays/dates, catch-up reminders, open tasks, and today's journal.
- **People (Personal CRM):** Profiles (nickname, company, role, location, how we met, likes, dislikes, allergies, tags, birthday, catch-up cadence, avatar), full-page profile with Timeline, Gifts, Debts/IOUs, Dates, Contacts & Links, Tasks, Files, and `.vcf` vCard importer.
- **Journal:** Date-grouped daily entries with mood/energy tracking, streak counter, tags, pinning, and XSS-safe Markdown renderer.
- **Clips / Paste Shelf:** Auto-detected kinds (`text`, `link`, `cmd`, `code`, `secret`), secret masking, copy counter, clipboard copy, and instant QR preview.
- **QR Saver:** Save and generate offline QR codes (parking tickets, passes, vouchers, WiFi QRs) via `go-qrcode`, fullscreen white scan modal, PNG download, Used/Restore state.
- **Tasks & Habits:** Priorities, due dates, recurrence (`daily`, `weekly`, `monthly`), daily check-in strip, and streak tracking.
- **Money & Subscriptions:** Income/expense tracking, smart quick-entry (`POST /api/money/quick`), budget bar, 6-month cashflow chart, account balances, CSV export, recurring bills, and auto-debet.
- **Bookmarks & Calendar:** SSRF-safe read-later shelf with metadata fetching + unified month grid calendar.
- **Files Drop (Zero-RAM Streaming):** Drag-and-drop uploads (up to 200 MB/file) streamed directly to disk via `MultipartReader` — zero tmpfs buffering — with optional per-instance total quota (`PORTAL_STORAGE_LIMIT_MB`).
- **API Tokens, Health & Backups:** SHA-256 Bearer tokens (`ptl_...`), live RSS/heap/disk metrics, atomic daily `VACUUM INTO` SQLite backups (14 kept), and full JSON export.

### Private Relay Chat & Sharing
All public share endpoints live strictly under `/r/*` and `/api/public/chat/*` — so behind your own reverse proxy or tunnel (Caddy, Nginx, Traefik, etc.) you can expose **only** `^/(r|api/public/chat)/` while keeping your admin dashboard completely private (`404` publicly).

- **Relay Chat:** Multi-room SSE live chat with streaming media, **reply/quote**, **emoji reactions**, **voice notes** (`MediaRecorder`), **typing indicator**, **`✓✓` seen receipts**, **room media gallery**, **live host-dictated wallpapers** (per-room or global), **disappearing messages TTL** (`1h`/`24h`/`7d`), and **burn-after-reading** (`🔥`).
- **Self-Hosted Web Push (VAPID):** Real phone/desktop lock-screen notifications straight from your node via `webpush-go` (zero Telegram or third-party push bots).
- **1:1 P2P Voice & Video Calls:** Browser WebRTC calls with floating call UI, ringtone, mute/cam toggle, and bring-your-own TURN relay support (`coturn` or any TURN provider) for strict mobile CGNAT.
- **Private Room Links (`/r/<token>`):** Single-room isolated chat with optional passcode, expiry, `allow_media`, required guest name prompt **or** verified `People`-bound identity, live edit (`PATCH`), and 1-click revoke.
- **Friend Invite QR (`/r/join/<token>`):** Friends scan your fullscreen QR, enter name/nickname/birthday/contact/where you met → auto-added to **People** + gets a unique 1:1 `DM: <Name>` room with a verified permanent personal link.
- **Embed File Shares (`/r/f/<token>`):** Stream ≤20 MB files straight from disk with inline preview (image, video, audio, PDF `SAMEORIGIN`, text), download limit, passcode, expiry, and revoke.
- **Secret Drop Box (`/r/drop/<token>`):** One-way link/QR letting others drop text clips (into **Clips**) or files ≤20 MB (into **Files**) without login.
- **Birthday & Gift Wishlist Card (`/r/card/<token>`):** Shareable profile card with birthday countdown, likes/dislikes/allergies, and gift wishlist with **surprise mode** reservation masking.
- **Sudut-to-Sudut Peering (`/api/public/chat/peer/`):** Pair two independent Sudut nodes (VPS ↔ VPS, or VPS ↔ home STB) with one `sudut-pair://` code/QR for HMAC-SHA256 signed cross-node 1:1 DMs (idempotent offline retry queue) and profile card sync.

## Security

- Passwords hashed with `bcrypt` (`PORTAL_PASS_HASH` or `PORTAL_PASSWORD`; in-app changes override via SQLite `settings`).
- Random 32-byte `HttpOnly; SameSite=Lax` session cookies, per-IP rate limiting (`8 failures / 5 min`, trusting `CF-Connecting-IP` only from loopback).
- Share/invite/drop/card tokens are 192-bit `crypto/rand` values stored only as **SHA-256 hashes**.
- Public routes send `X-Robots-Tag: noindex, nofollow, noarchive` and `Referrer-Policy: no-referrer`; `X-Frame-Options: DENY` globally (`SAMEORIGIN` only on `/api/public/chat/f/*/raw` for PDF embeds).
- Host shell integrations (`exit-mode`, `dmesg`, `rclone`) are **disabled by default** — opt in with `PORTAL_ENABLE_STB_TOOLS=1` / `PORTAL_ENABLE_RCLONE=1`.

## Quick Start

### Option 1 — Prebuilt Binary (GitHub Releases)
Download `sudut-linux-amd64` (x64 VPS / Linux) or `sudut-linux-arm64` (STB / Raspberry Pi) from Releases:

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
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o sudut-linux-amd64 .
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o sudut-linux-arm64 .
```

## Configuration (Environment Variables)

See [`.env.example`](.env.example):
- `PORTAL_ADDR` — listen address (default `127.0.0.1:8088`)
- `PORTAL_DB` — SQLite DB path (`uploads/` and `backups/` live next to it)
- `PORTAL_PASS_HASH` / `PORTAL_PASSWORD` — bcrypt hash or initial password
- `PORTAL_OWNER` — initial owner display name (seeded if still `"Me"`)
- `PORTAL_PUBLIC_URL` — public HTTPS base URL for generated share links & QR codes
- `PORTAL_STORAGE_LIMIT_MB` — optional total upload quota per instance (`0` = unlimited)
- `PORTAL_ENABLE_STB_TOOLS` — `1` to enable OpenWrt/STB tools (`exit-mode`, `dmesg`)
- `PORTAL_ENABLE_RCLONE` — `1` to enable host `rclone` backup sync
- `CF_TURN_KEY_ID` / `CF_TURN_API_TOKEN` — optional bring-your-own TURN API credentials for WebRTC calls (static `turn_url` / `turn_user` / `turn_pass` settings are also supported)

## License

Licensed under the **GNU Affero General Public License v3.0 (`AGPL-3.0`)**. See [LICENSE](LICENSE).
