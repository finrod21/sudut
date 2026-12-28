# Sudut

**Your quiet corner of the internet** — a single-binary personal OS and invite-only private chat built in pure Go (`CGO_ENABLED=0`) and SQLite WAL for low-RAM homelabs (STB, OpenWrt, Raspberry Pi), Linux servers, and Docker.

## Why Sudut?

Social media has gone too far. What started as a simple way to keep up with friends turned into algorithmic feeds, engagement traps, and daily noise that feels increasingly invasive.

While homelabbing on a low-RAM STB box, I tried a different approach: *what if staying close to people you actually care about lived in a tiny, quiet corner you own yourself?*

**Sudut** (Indonesian for *corner*) is that experiment:
- **No public feed, no algorithms, no ads, no trackers.**
- **Invite-only by design:** friends don't need an account — just share a private link or QR when you want to chat, send a file, or share a birthday wishlist.
- **Yours stays yours:** your notes, people, files, and chats live in one SQLite file on your own machine.
- **Node-to-node peering:** when two friends each run their own Sudut, pair them directly for signed 1:1 DMs and profile card sync.

## Measured Footprint

| Platform | Binary Size | Live RAM / Instance |
|---|---|---|
| `linux/arm64` (STB) | ~11 MB | **~9.3 MB RSS** |
| `linux/amd64` (x64 Linux / VPS) | 10.93 MB | **~14.3 MB RSS** |

WebRTC voice/video media travels peer-to-peer (or via your own TURN relay), adding ~0 bytes of media load on your server. STUN-only works on LAN/open NATs; bring your own TURN server (e.g., `coturn`) for reliable calls across mobile networks.

## Features at a Glance

- **Personal Workspace:** Today dashboard, People CRM, journal, clips/paste shelf, offline QR saver, tasks & habits, money & subscriptions, bookmarks, calendar, streaming file drop, and atomic daily SQLite backups.
- **Private Chat & Calls:** Multi-room SSE live chat (replies, reactions, voice notes, disappearing TTL, burn-after-reading, media gallery, live wallpapers), self-hosted VAPID Web Push, and 1:1 P2P WebRTC voice/video calls.
- **No-Account Sharing:** All public routes sit under `/r/*` and `/api/public/chat/*` — private room links, Friend Invite QRs, embed file shares (≤20 MB), secret drop boxes, and birthday/wishlist cards.
- **Sudut-to-Sudut Peering:** Pair two independent Sudut instances with one `sudut-pair://` code/QR for HMAC-SHA256 signed DMs and profile card sync.

See **[docs/FEATURES.md](docs/FEATURES.md)** for the full feature breakdown.

## Security

- `bcrypt` password auth (`PORTAL_PASS_HASH` / `PORTAL_PASSWORD`), 32-byte `HttpOnly; SameSite=Lax` session cookies, and per-IP rate limiting (`8 failures / 5 min`).
- 192-bit `crypto/rand` share/invite/drop/card tokens stored only as **SHA-256 hashes**.
- Expose only `^/(r|api/public/chat)/` through your own reverse proxy or tunnel (Caddy, Nginx, Traefik, etc.) to keep the admin UI completely private (`404` publicly).
- `X-Robots-Tag: noindex, nofollow, noarchive` and `Referrer-Policy: no-referrer` on all public routes; host shell integrations are **off by default**.

## Quick Start

### Option 1 — Prebuilt Binary (GitHub Releases)
Download `sudut-linux-amd64` or `sudut-linux-arm64` from Releases:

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
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o sudut-linux-amd64 ./app
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o sudut-linux-arm64 ./app
```

See **[docs/SELF_HOSTING.md](docs/SELF_HOSTING.md)** for HTTPS, reverse proxy path isolation, TURN setup for calls, optional host flags, and peering.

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
