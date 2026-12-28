# Sudut — Self-Hosting Guide

Quick practical guide for running your own Sudut instance cleanly on a Linux server, Raspberry Pi, ARM64 box, or Docker.

## 1. HTTPS Is Required for Calls, Voice Notes & Push

Browsers block `getUserMedia` (microphone, camera, WebRTC calls, voice notes), clipboard copy, and Web Push on plain `http://` (except `localhost`).

- Always put Sudut behind **HTTPS** via your own reverse proxy or tunnel (Caddy, Nginx, Traefik, etc.).
- **Local / VPN-only HTTPS tip:** If you never want Sudut exposed to the public internet, point a DNS-only `A` record at your private VPN/LAN IP and issue a real Let's Encrypt certificate using DNS-01 (no open public ports required).

## 2. Keeping Admin Private While Sharing Rooms

Every guest/public endpoint lives strictly under two prefixes:

- `/r/*` (private room links, Friend Invite QR, file embeds, secret drop box, birthday/wishlist cards)
- `/api/public/chat/*` (guest API, SSE stream, peer inbox, per-link PWA manifest)

Configure your reverse proxy so **only** `^/(r|api/public/chat)/` is reachable publicly, and keep `/` and `/api/*` behind your VPN or own auth layer. That way your personal dashboard returns `404` on the public internet.

Make sure your reverse proxy disables response buffering for Server-Sent Events (SSE):
- **Caddy:** `flush_interval -1`
- **Nginx:** `proxy_buffering off;` and longer `proxy_read_timeout`

## 3. Voice & Video Calls Require Your Own TURN Server

Sudut's Go binary only relays WebRTC **signaling JSON** (`offer`, `answer`, `ice`) — media itself never flows through the server.

- **Default (STUN only):** Works on LAN, home WiFi, or open NATs, **but will often fail on mobile CGNAT, symmetric NAT, or strict firewalls**.
- **For reliable calls everywhere**, configure your own TURN relay (e.g., self-hosted [`coturn`](https://github.com/coturn/coturn) or any TURN provider):
  - **Static TURN (in Sudut `settings` table / Settings API):** set `turn_url` (e.g. `turn:turn.example.com:3478`), `turn_user`, and `turn_pass`.
  - **Ephemeral `coturn` REST secret (env vars, recommended for self-hosted `coturn`):** set `TURN_URL` and `TURN_SECRET` (`use-auth-secret`).
  - **Optional ephemeral API credentials (env vars):** set `CF_TURN_KEY_ID` and `CF_TURN_API_TOKEN` (used to mint short-lived 1-hour ICE credentials).

## 4. Optional Host Integrations (Disabled by Default)

Standard Linux and Docker deployments do **not** need these — leave them unset:

- `PORTAL_ENABLE_STB_TOOLS=1` — enables optional OpenWrt/router host tools (expects a `/usr/sbin/exit-mode` helper for WireGuard/VLESS exit-node switching and `dmesg` system health). When unset (`0`), the UI hides them completely.
- `PORTAL_ENABLE_RCLONE=1` — enables optional host `rclone` offsite backup sync from Settings. When unset (`0`), it stays disabled.

## 5. Storage Quota & Backups

- **Disk quota:** Set `PORTAL_STORAGE_LIMIT_MB` (e.g. `2048` for 2 GB) to cap total uploaded file size per instance. `0` or unset = unlimited.
- **Automatic backups:** Sudut creates an atomic daily `VACUUM INTO` SQLite backup next to your DB (`<db_dir>/backups/`, keeping the latest 14). Also copy `<db_dir>/uploads/` if you want full media backups.
- **Full export:** Use **Settings → Export JSON** anytime to dump your workspace data.

## 6. Sudut-to-Sudut Peering

To pair two independent Sudut instances for signed 1:1 DMs, direct media transfer (up to 20 MB), calls, and profile card sync:

1. Set `PORTAL_PUBLIC_URL` to each node's public HTTPS base URL.
2. Open **Chat → `⋯` → `🌐 Peers`** on Node A, generate a `sudut-pair://` code, and paste it on Node B.
3. Both nodes must allow public `POST` traffic to `/api/public/chat/peer/*` (already covered by `^/(r|api/public/chat)/`).
4. Media up to **20 MB** streams directly between nodes (SHA-256 + HMAC verified, respecting the receiver's storage quota). Larger files or failed transfers fall back cleanly to a text notice; text DMs retry automatically if the other node is temporarily offline.

### Behind CGNAT or No Custom Domain?

Peering requires each node to be reachable over valid **HTTPS** (self-signed certs are rejected by standard TLS verification, and plain `http://` disables browser WebRTC & push):

- **LAN-only (`http://192.168.x.x`):** Full personal hub works locally, but outside friends cannot reach inbound peer webhooks.
- **No domain / CGNAT:** Use any HTTPS tunnel (e.g. a reverse-proxied VPS, Tailscale Funnel, or a quick HTTPS tunnel) and set `PORTAL_PUBLIC_URL` to that URL. *(If a temporary tunnel URL changes, re-pair so peers have the new address.)*
- **Two nodes behind CGNAT:** At least one public HTTPS endpoint per node is required; there is no central message/media relay.
