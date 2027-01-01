<div align="center">

# ◈ Sudut

**Your quiet corner of the internet.**  
A single-binary personal OS, invite-only private chat, and scoped alert gateway built in pure Go (`CGO_ENABLED=0`) and SQLite WAL for low-RAM homelabs, Linux servers, and Docker.

[![Latest Release](https://img.shields.io/github/v/release/finrod21/sudut?style=flat-square&color=34d399)](https://github.com/finrod21/sudut/releases)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-60a5fa?style=flat-square)](LICENSE)
[![Go](https://img.shields.io/badge/go-single%20binary-0ea5e9?style=flat-square)](go.mod)
[![Zero External DB](https://img.shields.io/badge/storage-SQLite%20WAL-a78bfa?style=flat-square)](#measured-footprint)

[Why Sudut?](#why-sudut) · [Features](#features) · [Architecture](#architecture) · [Quick Start](#quick-start) · [Scoped Tokens & Alerts](#scoped-tokens--alerts) · [Security](#security) · [Configuration](#configuration)

</div>

---

## Why Sudut?

Modern social and chat apps are noisy, algorithm-driven, and built around harvesting attention. **Sudut** (*Indonesian for "corner"*) takes the opposite approach: one tiny, self-hosted personal space that runs comfortably on a low-RAM ARM64 box or small VPS.

- **No public feed, no algorithms, no ads, no trackers.**
- **Zero-account sharing:** invite friends with a private room link, Friend Invite QR, file embed, drop box, or birthday wishlist — they open it in any browser and pin it to their home screen.
- **Single-file ownership:** everything lives in one SQLite database and an `uploads/` folder on your own machine, with one-click JSON export and automatic daily backups.
- **Direct node-to-node peering:** pair two independent Sudut instances with one `sudut-pair://` code for HMAC-SHA256 signed messages, media transfer (≤ 20 MB), 1:1 calls, read receipts, and urgent alert relays.

## Measured Footprint

| Platform | Binary Size | Live RAM / Instance | External Dependencies |
| --- | --- | --- | --- |
| `linux/arm64` (OpenWrt / STB / Pi) | ~11 MB | **~9–14 MB RSS** | None (`CGO_ENABLED=0`) |
| `linux/amd64` (Linux / VPS / Docker) | ~12 MB | **~13–20 MB RSS** | None (`CGO_ENABLED=0`) |

WebRTC voice and video calls travel peer-to-peer (or via your own TURN relay), adding ~0 bytes of media load on the Sudut server. STUN works on LAN/open NATs; bring your own TURN server (such as `coturn`) for reliable calls across strict mobile NATs.

## Architecture

```text
                       ┌──────────────────────────────────────┐
  Owner (Browser/PWA) ─┤  Sudut Single Binary (~11–12 MB Go)  ├─► SQLite WAL + uploads/ + backups/
                       │  ├─ Private UI & API (/api/*)        │
  Scoped Bot / Cron  ──┤  ├─ Scoped Bearer Tokens + Audit Log │
  (ptl_... token)      │  └─ Isolated Public Routes (/r/*)    │
                       └──────────────┬───────────────────────┘
                                      │ HMAC-SHA256 (sudut-pair://)
                                      ▼
                       ┌──────────────────────────────────────┐
                       │  Another Sudut Instance (Optional)   │
                       │  Messages · Media ≤20MB · Calls · ✓✓ │
                       └──────────────────────────────────────┘
```

## Features

### Personal Workspace
- **Today Dashboard:** summarized quick clip/paste shelf, live counters, upcoming bills & birthdays, catch-up reminders, daily habit streaks, AI reset timers, and a dismissible **Getting started** checklist.
- **People CRM → Direct Chat & Calls:** contact profiles, timelines, gifts, debts/IOUs, important dates, relationships, `.vcf` vCard import, clickable `mailto:`/`tel:`/`wa.me/` links, and **1-tap Chat / Voice / Video** from People cards and profiles.
- **Files with Virtual Folders:** streaming uploads up to 200 MB, immutable browser caching, search across name/folder/notes, type filters, lightbox zoom, **auto-grouped `Chat/<Room>` folders**, custom slash-path folders (`Work/2026`), and **Move / Rename / Notes** organization without touching disk paths or breaking chat links.
- **Structured Journal & Utilities:** Markdown journal with **`[[wikilinks]]`**, **backlinks** (`GET /api/notes/{id}/backlinks`), and **`All · My Notes · AI Logs · Pinned`** filters; clips/paste shelf (with secret masking, named **`@handle`** references, and optional AES-256-GCM at-rest vault encryption); offline QR saver; tasks with `HH:MM` due times & habits; money & recurring subscriptions with CSV export; bookmarks; calendar; and configurable AI limit reset timers (`1–72h` windows with presets).
- **Ergonomic UI:** clean `/page` URL routing (`/chat`, `/chat/1`, `/tasks`, etc.) with phone Back-button support, desktop split-pane chat with thin scrollbars, grouped sidebar (`Daily · Memory · Tools · Finance · System`), fixed 5-tab mobile bottom bar with a **More** sheet, keyboard shortcuts (`/` search, `g r` chat, `g h/p/n/t/m/f/s` navigation), and light/dark themes.

### Private Chat, Calls & Peering
- **Live Multi-Room Chat (SSE):** replies, emoji reactions, voice notes, 1-tap **Share Location (`📍`)** opening in Google Maps, disappearing TTL timers, burn-after-reading bubbles, **room archiving with live unread badges** (`Archived [1] (7)`), media gallery, custom wallpapers, and **persistent sent (`✓`) → blue seen (`✓✓`) read receipts**.
- **1:1 Voice & Video Calls:** P2P WebRTC with TURN fallback, 6-second disconnect grace period, self-hosted VAPID Web Push, and distinct synthesized ringtones (`ring-call.mp3` & `ring-alert.mp3` with preview & mute toggle in Settings).
- **No-Account & Consent-Editable Links (`/r/*`):** room shares, Friend Invite QRs, embed file shares (≤ 20 MB), secret drop boxes, birthday/wishlist cards, plus shareable tasks (`/r/t/{token}` with `.ics` export) and notes/IOUs (`/r/s/{token}`) with opt-in **Allow Editing** consent (default view-only).
- **Sudut-to-Sudut Peering:** link two self-hosted instances via `sudut-pair://` for signed messages, direct media (≤ 20 MB), calls, read receipt relay, urgent alert relay, and profile card sync.

### PWA & Installability
- Ships with `manifest.json`, vector & PNG icons (`192px`, `512px`, Apple Touch), live version badges on the login screen and sidebar, and `Cache-Control: no-cache, must-revalidate` app-shell headers so upgrades refresh cleanly across browsers and PWAs.
- Optional APK download card in **Settings → About** when `PORTAL_APK_URL` / `PORTAL_APK_VERSION` are configured.

See **[docs/FEATURES.md](docs/FEATURES.md)** for the full feature breakdown.

## Scoped Tokens & Alerts

Create least-privilege Bearer tokens (`ptl_...`) in **Settings → Security & Tokens** with one-click presets (**Full access · Alert bot · AI assistant · Read-only**), granular scopes, optional **chat room ID allowlists**, **`BOT` message badges**, and a built-in **Recent Activity** audit log (metadata only — never logs request bodies or secrets).

| Scope | Grants |
| --- | --- |
| `full` | Full API access (default for backwards compatibility) |
| `chat:read`, `chat:write` | Read or post chat messages (further bounded by `allowed_room_ids`) |
| `alert:send` | Trigger urgent wake-up alerts via `POST /api/chat/rooms/{id}/alert` |
| `notes:read`, `notes:write` | Read or write journal entries |
| `tasks:read`, `tasks:write` | Read or write tasks |
| `money:read`, `money:write` | Read or log finance transactions & summaries |
| `people:read`, `people:write` | Read or edit People CRM records |
| `clips:read`, `clips:write` | Read or save clips (secret clip values remain blank without `secrets:read`) |
| `secrets:read` | Explicitly allow reading secret clip values |

Urgent alerts (`severity: "urgent"`) ring the receiver continuously with `ring-alert.mp3`, Screen WakeLock, flashing tab title, pinned high-priority Web Push, and a **1-tap Ack** button — and relay across peered Sudut instances automatically:

```bash
curl -X POST https://your-sudut.example/api/chat/rooms/1/alert \
  -H "Authorization: Bearer ptl_your_scoped_token" \
  -H "Content-Type: application/json" \
  -d '{"sender":"Monitor","title":"Disk 95%","body":"Check /mnt/data","severity":"urgent"}'
```

### Automation-Friendly Endpoints (`v4.0.0`)

- **Compact daily briefing:** `GET /api/briefing` returns a single scope-filtered JSON snapshot (`date`, `time`, `tasks_open`, `tasks_due`, `unread_rooms`, `notes_today`, `debts_open`, `bills_due_7d`, `dates_7d`) so automations check everything in one call.
- **Loop-safe polling:** `GET /api/chat/messages?room_id=1&since_id=42&exclude_bots=1` fetches only newer non-bot messages in ascending order.
- **Outbound HMAC-signed room webhooks:** configure `PUT /api/chat/rooms/{id}/webhook` (or **Chat → `⋯` → Webhook**) with a target URL and optional `webhook_mention` trigger (e.g., `@bot`). Sudut sends `POST` with `X-Sudut-Signature-256: sha256=...` only on **non-bot** messages (including incoming peer messages) — zero polling, loop-safe.
- **Structured memory:** `GET /api/notes?author=human|bot|pinned`, `GET /api/notes/{id}`, and `GET /api/notes/{id}/backlinks` for `[[wikilink]]` knowledge graphs.
- **Zero-leak secret handles & encrypted media at rest:** save secrets as clips with a `handle` (encrypted at rest with AES-256-GCM when `PORTAL_VAULT_KEY` is set). `GET /api/secrets` returns metadata only; `GET /api/secrets/{handle}` requires `secrets:read` (audit-logged); `POST /api/secrets/{handle}/reveal` posts a burn-after-reading chat bubble when `room_id` is provided; and any accidental secret value posted by a bot token is auto-redacted to `[REDACTED:<handle>]`. With `PORTAL_VAULT_KEY` configured, **all uploaded media & files** (`uploads/`) are also streamed straight to disk as chunked AES-256-GCM (`SUDENC1`, 64 KiB chunks, per-file salt + AAD, full HTTP `Range` seeking, zero plaintext written to disk). Existing plaintext files remain readable and can be migrated idempotently with `-encrypt-uploads`.

## Security

- `bcrypt` password auth (`PORTAL_PASS_HASH` / `PORTAL_PASSWORD`), 32-byte `HttpOnly; SameSite=Lax` session cookies, and per-IP login rate limiting (`8 failures / 5 min`).
- 192-bit `crypto/rand` tokens for API keys, room shares, invites, file shares, drop boxes, and cards stored strictly as **SHA-256 hashes**.
- Expose only `^/(r|api/public/chat)/` through your reverse proxy or tunnel to keep the owner UI completely private (`404` publicly).
- `X-Robots-Tag: noindex, nofollow, noarchive` and `Referrer-Policy: no-referrer` on all public routes; optional host shell integrations (`rclone`, STB tools) are **disabled by default**.

## Quick Start

### Option 1 — Prebuilt Binary ([GitHub Releases](https://github.com/finrod21/sudut/releases))
Download `sudut-linux-amd64` or `sudut-linux-arm64` (verified with `SHA256SUMS.txt`):

```bash
chmod +x sudut-linux-amd64
PORTAL_PASSWORD='your-strong-password' ./sudut-linux-amd64 -hash-password
PORTAL_PASS_HASH='$2a$10$...' ./sudut-linux-amd64 -addr 127.0.0.1:8088 -db ./data/portal.db
```

### Option 2 — Installer Script
```bash
./install.sh
```

### Option 3 — Docker Compose
```bash
cp .env.example .env   # set PORTAL_PASS_HASH and optional PORTAL_PUBLIC_URL
docker compose up -d
```

### Option 4 — Build From Source
```bash
go vet ./...
go test ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o sudut-linux-amd64 ./app
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o sudut-linux-arm64 ./app
```

See **[docs/SELF_HOSTING.md](docs/SELF_HOSTING.md)** for HTTPS reverse-proxy isolation, TURN setup, CGNAT notes, optional host flags, and peering.

## Configuration

All settings are optional except `PORTAL_PASS_HASH` (or `PORTAL_PASSWORD`). See [`.env.example`](.env.example):

| Variable | Description | Default |
| --- | --- | --- |
| `PORTAL_ADDR` | HTTP listen address | `127.0.0.1:8088` |
| `PORTAL_DB` | SQLite database path (`uploads/` and `backups/` sit alongside it) | `./portal.db` |
| `PORTAL_PASS_HASH` | `bcrypt` password hash (generate with `-hash-password`) | — |
| `PORTAL_PASSWORD` | Plaintext fallback hashed on startup if `PORTAL_PASS_HASH` is unset | — |
| `PORTAL_OWNER` | Initial display name seeded when still `"Me"` | `Me` |
| `PORTAL_PUBLIC_URL` | Public HTTPS origin used for generated share links & QR codes | — |
| `PORTAL_STORAGE_LIMIT_MB` | Optional total upload quota per instance (`0` = unlimited) | `0` |
| `PORTAL_VAULT_KEY` | Optional passphrase enabling AES-256-GCM encryption at rest for secret clips **and** all uploaded media/files (`uploads/`, streaming chunked `SUDENC1` with HTTP `Range` seeking) | — |
| `PORTAL_S3_ENDPOINT` / `PORTAL_S3_BUCKET` / `PORTAL_S3_PREFIX` / `PORTAL_S3_REGION` / `PORTAL_S3_ACCESS_KEY` / `PORTAL_S3_SECRET_KEY` | Optional S3/R2-compatible backend for encrypted media (requires `PORTAL_VAULT_KEY`; zero plaintext leaves the server; supports `-migrate-uploads-s3 [-delete-local]`) | — |
| `PORTAL_ALERT_RING_COOLDOWN_SEC` | Minimum seconds between urgent alert rings per `(room, sender)` | `30` |
| `PORTAL_APK_URL` / `PORTAL_APK_VERSION` | Optional Android APK download card shown in **Settings → About** | — |
| `PORTAL_ENABLE_STB_TOOLS` | Set `1` to enable OpenWrt/STB host tools | `0` |
| `PORTAL_ENABLE_RCLONE` | Set `1` to enable host `rclone` backup sync | `0` |
| `TURN_URL` / `TURN_SECRET` | Optional static TURN relay with HMAC credentials (e.g., `coturn`) | — |
| `CF_TURN_KEY_ID` / `CF_TURN_API_TOKEN` | Optional bring-your-own TURN API credentials | — |

## License

Licensed under the **GNU Affero General Public License v3.0 (`AGPL-3.0`)**. See [LICENSE](LICENSE).
