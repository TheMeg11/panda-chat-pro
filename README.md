# Panda Chat Pro 🐼

A privacy-first anonymous chat PWA: a **single Go binary** (SQLite, WebSocket
realtime) serving a **React 19 + Vite + Tailwind CSS 4** single-page app.

Live instance: [chat.kanar.ir](https://chat.kanar.ir)

> **v3.1.0** (VIP media policy, sign-up bot protection, push-based realtime) builds on **v3.0.0**, which replaced the v2 stack (Next.js + PostgreSQL). Upgrading an existing
> deploy? See [Migrating from v2](#migrating-from-v2) — your data comes along.

## Features

- ⚡ **Realtime** — one WebSocket per tab pushes new messages, typing indicators,
  read receipts (✓✓ in DMs), presence and chat-list updates. No polling.
- ✈️ **Telegram-style sending** — the bubble appears instantly and is reconciled
  in place with the server copy (`clientId`), so there's no flicker and no duplicates.
- 🔔 **Notifications & sounds** — background notifications through the service
  worker, a choice of sounds, volume control and an optional in-chat sound.
- 🖼️ **Tiny avatars** — square crop and ~256 px WebP in the browser (usually
  6–15 KB). The server re-checks every upload and normalises anything else to
  256×256 JPEG. Peer avatars show in the chat list, the header and the chat intro.
- 🔒 **Private rooms** — 256-bit invite links, optional room passwords, device-gated membership
- 💬 **1:1 direct messages** — find any account by its *exact* username
- 🧩 **End-to-end encryption (DMs)** — opt-in per conversation. Keys stay in the
  browser and the server stores ciphertext only ([details](docs/SECURITY.md)).
- 🔐 **Two-factor authentication** — RFC 6238 TOTP (with replay protection) plus single-use recovery codes
- ⏱️ **Self-destructing messages** — off, 1 h, 24 h or 7 d per conversation
- 🕶️ **Hidden chats vault**, with a decoy PIN and panic mode
- 🧹 **Data minimisation**
  - Media expires after 24 h.
  - Session IP and user agent are blanked after 30 d.
  - Audit logs have a retention limit, and old data is pruned when storage runs low.
- 🧭 **Interactive onboarding tour** (fa/en, RTL)
- 🛡️ **Super-admin console** — users, rooms, moderation, platform settings,
  encrypted backups (download + restore), audit log and system stats
- 📱 **PWA** — installable, offline shell

## Architecture

```
web/      React SPA (Vite 7, TS 5.9, Tailwind 4)  ──build──▶  server/public/
server/   Go 1.24: net/http + gorilla/websocket + go-sqlite3, embeds server/public
scripts/  end-to-end test suites (HTTP API, realtime/avatars, v2 migration)
```

| Concern   | How                                                                     |
| --------- | ----------------------------------------------------------------------- |
| API       | `POST /api/actions/{name}` for mutations, `GET /api/…` JSON for reads    |
| Realtime  | `/ws`: the server pushes small *hints*, and the client fetches the delta over HTTP |
| Storage   | SQLite (WAL) in `DATA_DIR`. Avatars and uploads are files next to it.    |
| Sessions  | HttpOnly cookies, sha256-hashed at rest, "remember me" or ephemeral sessions |
| Routing   | The SPA handles routes client-side. The server injects a boot blob (`lang`, admin flags) into `index.html`. |

## Development

```bash
# terminal 1 — API on :8090
cd server && DATA_DIR=./data PORT=8090 ADMIN_PATH=control-dev ADMIN_USERNAME=admin ADMIN_PASSWORD=admin-pass go run .

# terminal 2 — SPA with hot reload on :5173 (proxies /api and /ws to :8090)
cd web && npm ci && npm run dev
```

Production build (one binary, SPA embedded):

```bash
cd web && npm ci && npm run build     # → server/public
cd ../server && CGO_ENABLED=1 go build -o pandachat .
DATA_DIR=/var/lib/panda APP_SECRET=$(openssl rand -hex 32) ./pandachat
```

## Deploying on Railway

The repo ships a multi-stage `Dockerfile` (node → go/cgo → debian-slim), and
`railway.json` selects it.

1. Create a service from this repo.
2. **Add a Volume mounted at `/data`.** The database, avatars and files live there.
3. Set the variables:
   - `APP_SECRET`: generate it with `openssl rand -hex 32`.
   - Admin console: `ADMIN_PATH`, `ADMIN_USERNAME` and `ADMIN_PASSWORD`.
   - Optional: `APP_URL` and `GIPHY_API_KEY`.
4. Deploy. The health check is `/api/health`.

## Migrating from v2

v3 reads the encrypted backups made by the v2 admin panel directly:

1. **On the old v2 deploy:** open Admin → Backups → **Download**. Keep the same
   `APP_SECRET` (or `BACKUP_ENCRYPTION_KEY`) for the new service, because that key decrypts the file.
2. **Deploy v3** with a volume (see above).
3. **On v3:** open Admin → Backups → **Restore** and upload the `.pcbak.enc` file.

What comes across:
- Users and their passwords.
- Rooms, DMs, members and messages.
- Uploaded files that haven't expired yet.
- Platform settings and the audit log.
- Account-deletion tombstones, so deleted accounts stay deleted.

What doesn't, because v2 backups never contained it: sessions (everyone signs in
again), 2FA enrolment and profile pictures. The Postgres database is no longer used.

## Environment variables

`.env.example` has the full annotated list.

| Variable                | Required | Description                                                       |
| ----------------------- | -------- | ----------------------------------------------------------------- |
| `APP_SECRET`            | ✅ prod  | ≥16 chars. Encrypts secrets at rest. **Production refuses to boot without it.** |
| `DATA_DIR`              | –        | Data directory. Falls back to `RAILWAY_VOLUME_MOUNT_PATH`, then `./data`. The image uses `/data`. |
| `PORT`                  | –        | HTTP port (default 3000)                                          |
| `BACKUP_ENCRYPTION_KEY` | –        | Dedicated backup key (keep a copy offline!)                       |
| `ADMIN_PATH`            | –        | Secret path of the admin console (`/<path>`, 6–128 chars)         |
| `ADMIN_HOST`            | –        | Serve the console on its own hostname instead                     |
| `ADMIN_USERNAME` / `ADMIN_PASSWORD` | – | Admin credentials (or `ADMIN_PASSWORD_HASH`)                 |
| `APP_URL`               | –        | Public URL for invite links (can also be set in the admin panel)  |
| `GIPHY_API_KEY`         | –        | GIF picker (can also be set in the admin panel)                   |
| `FILES_MAX_MB` / `FILES_TTL_HOURS` | – | Upload cap (15) / media retention (24)                       |
| `STORAGE_QUOTA_MB`      | –        | Storage size that triggers pruning (default 800)                  |
| `AUDIT_TTL_DAYS` / `IP_RETENTION_DAYS` | – | Retention windows (90 / 30)                              |
| `E2EE_ENABLED` / `TUTORIAL_ENABLED` | – | Feature flags (default on)                                  |
| `MEDIA_POLICY`          | –        | `vip` (default): only VIP accounts send photos/videos/GIFs/files, everyone else text + voice. `all`: everyone. Overridable in the admin panel. |
| `VOICE_MAX_MB`          | –        | Max voice-note size for non-VIP senders (default 3, ≤ `FILES_MAX_MB`) |
| `POW_BITS`              | –        | Sign-up proof-of-work difficulty (default 18 ≈ 0.1–0.5 s in a browser; 0–24). Rises automatically under load. |
| `REGISTER_MIN_SECONDS`  | –        | Minimum time between loading the form and submitting it (default 3) |
| `REGISTER_IP_HOURLY` / `REGISTER_IP_DAILY` | – | Sign-ups per IP (3 / 10)                              |
| `REGISTER_SUBNET_HOURLY` | –       | Sign-ups per /24 (IPv4) or /48 (IPv6) per hour (default 10)       |
| `REGISTER_GLOBAL_HOURLY` | –       | Breaker: more sign-ups than this per hour closes registration and alerts the admin (default 60, 0 = off) |

## Tests

```bash
cd server && go test ./...       # unit: crypto, TOTP (RFC 4226 vectors), backups, avatars, v2 helpers
cd web && npm run typecheck
./scripts/test-all.sh            # builds everything, then runs the end-to-end suites on fresh servers
```

`test-all.sh` runs these suites:
- **HTTP API smoke:** auth, rooms, DMs, guests, files and admin.
- **Realtime:** WebSocket subscribe, typing, message hints, read receipts and presence, plus avatar normalisation.
- **v2 → v3 migration:** builds a real v2-format encrypted backup, restores it and signs in as a migrated user.
- **Sign-up guard + VIP media:** runs on production defaults. Covers proof-of-work, the honeypot, the too-fast check, token replay, per-IP limits, voice-only uploads for non-VIP users and an admin granting VIP.
- **Attachments** (slow, skipped with `SKIP_SLOW=1`): every media type end to end.

## Security model

The full threat model is in [docs/SECURITY.md](docs/SECURITY.md).

- Passwords: scrypt (N=16384, r=8, p=1), compatible with v2 hashes
- TOTP secrets: AES-256-GCM with a key derived from `APP_SECRET`. A TOTP step is accepted only once.
- Backups: AES-256-GCM (`PCENC1`) encrypted archives, downloaded and restored from the admin panel
- Uploads: magic-byte sniffing, size cap, MIME allow-list, hard delete after 24 h
- Sign-up (Layer 1 bot protection), with no third-party captcha:
  - math question whose answer is sealed with AES-GCM in a single-use token;
  - SHA-256 proof-of-work solved in a Web Worker;
  - honeypot field and minimum fill-in time;
  - per-IP, per-subnet and global hourly limits. The global limit auto-closes registration and alerts the admin.
- WebSocket: same-origin check and cookie auth. Room subscriptions are re-authorised per member.
- Exact-username search only, rate-limited. Rate limits on messages, files, GIFs, typing and vault attempts.
