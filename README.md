# m-mail

A self-hosted web-based IMAP/SMTP mail client with a Gmail-like UI.

## Features

- Multi-account IMAP/SMTP support (Gmail, Fastmail, any standard server)
- Gmail-style 3-pane layout (sidebar / message list / message view)
- HTML email rendering (server-side sanitized via bluemonday)
- Attachment downloads and inline image support
- Compose, reply, draft auto-save
- Realtime new-mail notifications via Server-Sent Events (SSE)
- Browser desktop notifications (opt-in per mailbox)
- Flags / read-status sync back to IMAP
- Single self-contained binary with embedded frontend

## Quick start (Docker)

### 1. Create `.env`

```sh
cp .env.example .env
```

Edit `.env` and fill in secure random keys:

```sh
# Generate keys
openssl rand -hex 32   # APP_SECRET_KEY
openssl rand -hex 64   # SESSION_AUTH_KEY
```

### 2. Start

```sh
docker compose up -d
```

Open **http://localhost:8080** in your browser.

### 3. Create your account

```sh
curl -s -X POST http://localhost:8080/api/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"you@example.com","password":"yourpassword"}'
```

> **Note:** The `/api/register` endpoint is a temporary MVP endpoint. Remove it or protect it before exposing to the internet.

## Development

### Prerequisites

- Go 1.22+
- Node.js 22+

### Setup

```sh
cp .env.example .env
# Edit .env with real key values

# Install frontend deps
cd apps/web && npm install && cd ../..

# Start API server (port 8080)
make dev-api

# In another terminal: start Vite dev server with HMR (port 5173)
make dev-web
```

Open **http://localhost:5173** (Vite proxies `/api` to `:8080`).

### Build single binary

```sh
make build          # builds frontend → static/dist, then go binary → bin/m-mail
./bin/m-mail        # requires environment variables
```

### Tests

```sh
make test
```

## Configuration

All configuration is via environment variables (or `.env` file):

| Variable | Required | Description |
|----------|----------|-------------|
| `APP_SECRET_KEY` | ✅ | 32-byte hex key for AES-256-GCM encryption of IMAP passwords |
| `SESSION_AUTH_KEY` | ✅ | 64-byte hex key for session cookie signing (gorilla/sessions) |
| `SESSION_ENC_KEY` | – | 32-byte hex key for session cookie encryption (optional but recommended) |
| `DB_PATH` | – | SQLite file path (default: `./m-mail.db`) |
| `LISTEN_ADDR` | – | HTTP listen address (default: `:8080`) |
| `LOG_LEVEL` | – | Log level: `debug`, `info`, `warn`, `error` (default: `info`) |
| `SECURE` | – | Set to `true` in production (HTTPS) to enable `Secure` cookie flag |

## Architecture

```
Browser ←→ Go API server (chi router)
                ├── gorilla/sessions (cookie-based auth)
                ├── gorilla/csrf (CSRF protection)
                ├── IMAP connections (go-imap v2)
                │   ├── 1 op-client per account (mutex-protected)
                │   └── 1 IDLE client per notify-enabled mailbox
                ├── SMTP sender (net/smtp)
                ├── SSE broker (per-user channels)
                └── SQLite (modernc.org/sqlite, embedded via goose migrations)

Frontend: React 19 + TypeScript + Vite
  TanStack Query v5 · Radix UI Themes · react-router-dom v7
  Embedded into Go binary via go:embed (static/dist)
```

## Security notes

- IMAP passwords are encrypted with AES-256-GCM before storage
- HTML email bodies are sanitized with bluemonday (strips `<script>`, `javascript:` hrefs, `data:` hrefs, event handlers)
- Attachments are served with `Content-Type: application/octet-stream` to prevent MIME sniffing
- Only `image/*` CID inline parts are served; all other types return 404
- Security headers: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy`
- CSRF protection on all state-changing endpoints
- Rate limiting on login endpoint (10 req/min per IP)
