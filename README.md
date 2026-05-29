# m-mail

Self-hosted web IMAP/SMTP mail client with a Gmail-like UI.

This repository is no longer just a scaffold. The app has a working Go API, SQLite storage, IMAP/SMTP integration, an embedded React frontend, and Docker packaging. It is still pre-production: see [TODO.md](TODO.md) for the remaining work before calling it complete.

## Current Status

As of 2026-05-29:

- Go tests pass with `go test ./...`.
- Frontend production build passes with `cd apps/web && npm run build`.
- The application builds as a single binary with the frontend embedded into `static/dist`.
- Core MVP functionality is implemented, but production hardening and several correctness fixes remain.

## Implemented Features

- Cookie session auth with CSRF protection and login rate limiting
- Temporary user registration endpoint for local/MVP setup
- Multi-account IMAP/SMTP CRUD with IMAP connection testing
- SQLite database with embedded goose migrations
- Encrypted IMAP/SMTP secrets using AES-256-GCM
- IMAP mailbox discovery and cached unread counts
- Message list, message detail, flag updates, mark-all-read, folder sync
- Server-side message sorting by date/from/subject
- IMAP search across one mailbox or all account mailboxes
- HTML email sanitization with bluemonday
- Attachment download with safe content headers
- Raw `.eml` download and message source view
- SMTP outbox worker with retries and best-effort Sent-folder append
- Draft creation/update/delete via IMAP APPEND
- Reply, reply-all, forward, CC/BCC, and default signatures
- SSE-based new-mail, unread-count, flag, and sync-status updates
- Per-folder notification settings and optional desktop notifications
- React UI with sidebar, mailbox tree, three layout modes, dark/system theme, search, account settings, signatures, context menus, D&D move, and multi-select move
- Docker image and `docker compose` setup with persistent SQLite data

## Known Not-Ready Areas

- `/api/register` is intentionally temporary and must be removed, protected, or replaced before exposing the app.
- Some mailbox DB queries need cleanup around the newer `unread_count` column; see [TODO.md](TODO.md).
- External IMAP/SMTP compatibility has not been fully smoke-tested across providers.
- Security and operational hardening are incomplete.

## Quick Start

### 1. Create `.env`

```sh
cp .env.example .env
```

Edit `.env` and replace the placeholder keys:

```sh
openssl rand -hex 32   # APP_SECRET_KEY
openssl rand -hex 64   # SESSION_AUTH_KEY
openssl rand -hex 32   # SESSION_ENC_KEY, optional
```

### 2. Start with Docker

```sh
docker compose up -d
```

Open `http://localhost:8080`.

### 3. Create the first user

The current registration endpoint is temporary and intended for local setup only:

```sh
curl -s -X POST http://localhost:8080/api/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"you@example.com","password":"yourpassword"}'
```

Remove or protect this endpoint before public deployment.

## Development

### Prerequisites

- Go 1.26+
- Node.js 22+

### Setup

```sh
cp .env.example .env
cd apps/web && npm install && cd ../..
```

Run the API server:

```sh
make dev-api
```

Run the Vite frontend in another terminal:

```sh
make dev-web
```

Open `http://localhost:5173`. Vite proxies `/api` to `http://localhost:8080`.

### Build

```sh
make build
./bin/m-mail
```

`make build` builds the frontend into `static/dist`, then builds the Go API binary with the frontend embedded.

### Test

```sh
make test
cd apps/web && npm run build
```

## Configuration

All runtime configuration comes from environment variables or `.env`.

| Variable | Required | Description |
|----------|----------|-------------|
| `APP_SECRET_KEY` | yes | 32-byte hex key for AES-256-GCM encryption of account passwords |
| `SESSION_AUTH_KEY` | yes | 64-byte hex key for session cookie signing and CSRF key derivation |
| `SESSION_ENC_KEY` | no | 32-byte hex key for optional session cookie encryption |
| `DB_PATH` | no | SQLite database path, default `./m-mail.db` |
| `LISTEN_ADDR` | no | HTTP listen address, default `:8080` |
| `LOG_LEVEL` | no | Log level value reserved for runtime configuration |
| `SECURE` | no | Set to `true` behind HTTPS to enable Secure cookies |
| `APP_NAME` | no | UI app name, default `m-mail` |
| `ACCENT_COLOR` | no | Radix UI accent color token, default `blue` |

## Architecture

```text
Browser / React SPA
        |
        v
Go API server (chi)
        |-- gorilla/sessions + gorilla/csrf
        |-- SQLite via modernc.org/sqlite + embedded goose migrations
        |-- IMAP operation connections and notification IDLE loops
        |-- SMTP outbox worker
        |-- SSE broker
        `-- embedded frontend from static/dist
```

The MVP intentionally does not cache message bodies or attachments in the database. Message lists, bodies, parts, raw `.eml`, and search results are fetched from IMAP on demand. The database stores users, account settings, mailbox metadata, unread counts, notification preferences, signatures, and the SMTP outbox.

## Documentation

- [TODO.md](TODO.md): the canonical list of remaining tasks before completion.

Older planning files were removed after being consolidated into this README and [TODO.md](TODO.md).