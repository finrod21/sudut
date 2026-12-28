# Sudut — Features

Detailed breakdown of everything inside a single Sudut instance.

## Personal Workspace & CRM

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

## Private Relay Chat & Sharing

All public share endpoints live strictly under `/r/*` and `/api/public/chat/*` — so behind your own reverse proxy or tunnel (Caddy, Nginx, Traefik, etc.) you can expose **only** `^/(r|api/public/chat)/` while keeping your admin dashboard completely private (`404` publicly).

- **Relay Chat:** Multi-room SSE live chat with streaming media, **reply/quote**, **emoji reactions**, **voice notes** (`MediaRecorder`), **typing indicator**, **`✓✓` seen receipts**, **room media gallery**, **live host-dictated wallpapers** (per-room or global), **disappearing messages TTL** (`1h`/`24h`/`7d`), and **burn-after-reading** (`🔥`).
- **Self-Hosted Web Push (VAPID):** Real phone/desktop lock-screen notifications straight from your node via `webpush-go` (zero Telegram or third-party push bots).
- **1:1 P2P Voice & Video Calls:** Browser WebRTC calls with floating call UI, ringtone, mute/cam toggle, and bring-your-own TURN relay support (`coturn` or any TURN provider) for strict mobile CGNAT.
- **Private Room Links (`/r/<token>`):** Single-room isolated chat with optional passcode, expiry, `allow_media`, required guest name prompt **or** verified `People`-bound identity, live edit (`PATCH`), and 1-click revoke.
- **Friend Invite QR (`/r/join/<token>`):** Friends scan your fullscreen QR, enter name/nickname/birthday/contact/where you met → auto-added to **People** + gets a unique 1:1 `DM: <Name>` room with a verified permanent personal link.
- **Embed File Shares (`/r/f/<token>`):** Stream ≤20 MB files straight from disk with inline preview (image, video, audio, PDF `SAMEORIGIN`, text), download limit, passcode, expiry, and revoke.
- **Secret Drop Box (`/r/drop/<token>`):** One-way link/QR letting others drop text clips (into **Clips**) or files ≤20 MB (into **Files**) without login.
- **Birthday & Gift Wishlist Card (`/r/card/<token>`):** Shareable profile card with birthday countdown, likes/dislikes/allergies, and gift wishlist with **surprise mode** reservation masking.
- **Sudut-to-Sudut Peering (`/api/public/chat/peer/`):** Pair two independent Sudut nodes (server ↔ server, or server ↔ home STB) with one `sudut-pair://` code/QR for HMAC-SHA256 signed cross-node 1:1 DMs (idempotent offline retry queue) and profile card sync.
