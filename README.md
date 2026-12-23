# m-mail

Self-hosted web IMAP/SMTP mail client with a Gmail-like UI.

日本語版: [README.ja.md](README.ja.md)

This repository is no longer just a scaffold. The app has a working Go API, SQLite storage, IMAP/SMTP integration, an embedded React frontend, and Docker packaging. It is still pre-production: see [TODO.md](TODO.md) for the remaining work before calling it complete.

## Current Status

As of 2026-06-18:

- Go tests pass with `make test`.
- Frontend production build passes with `cd apps/web && npm run build`.
- The application builds as a single binary with the frontend embedded into `static/dist`.
- Core MVP functionality is implemented, but provider smoke testing and production hardening remain.

## Implemented Features

- Cookie session auth with CSRF protection and login rate limiting
- User registration endpoint for creating login users; the first user becomes admin and can open/close self-registration
- Multi-account IMAP/SMTP CRUD with IMAP and SMTP connection testing
- SQLite database with embedded goose migrations
- Encrypted IMAP/SMTP secrets using AES-256-GCM
- IMAP mailbox discovery and cached unread counts
- Message list, message detail, flag updates, mark-all-read, folder sync
- Server-side message sorting by date/from/subject (`UID SORT` when the server supports it)
- IMAP search across one mailbox or all account mailboxes, or through an optional [notmuch](https://notmuchmail.org/) index
- Automatic mail filters with source mailbox scoping, AND/OR condition matching, IMAP move actions, and on-demand runs over existing mail
- HTML email sanitization with bluemonday
- Attachment download with safe content headers
- Raw `.eml` download and message source view
- SMTP outbox worker with retries and best-effort Sent-folder append
- Draft creation/update/delete via IMAP APPEND
- Reply, reply-all, forward (with attachments), resend unchanged, edit as new, CC/BCC, and default signatures
- File attachments (button, drag and drop, paste), up to 25 MB per message
- SSE-based new-mail, unread-count, flag, and sync-status updates
- Per-folder notification settings and optional desktop notifications
- Compose window floating at the bottom right or full screen (button or double-click on its title bar; the choice is remembered)
- English and Japanese UI (Settings → Appearance → Language; Auto follows the browser)
- React UI with sidebar, mailbox tree, three layout modes, dark/system theme, search, account settings, signatures, filters, context menus, D&D move, and multi-select move
- Docker image and `docker compose` setup with persistent SQLite data

## Known Not-Ready Areas

- `/api/register` allows self-service user creation by default. For internet-facing deployments, close it in Settings → Administration (or set `ALLOW_REGISTRATION=false`), or replace it with a stricter invite flow.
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

Open `http://localhost:8080`. The compose file publishes plain HTTP on all interfaces, so a reverse proxy on another host can reach it. Put an HTTPS reverse proxy in front and firewall port 8080 so it is not reachable directly; if the proxy runs on the same host, change the mapping to `127.0.0.1:8080:8080`. Behind a reverse proxy, set `TRUSTED_PROXIES` to the proxy's IP.

### 3. Create a user

The registration endpoint creates login users. Duplicate emails are rejected with `409 EMAIL_TAKEN`.

Open the app and choose **Create account**. The first user of an instance
can always register and becomes the **administrator**.

After that, self-registration stays **open by default**. The admin can close
or reopen it under **Settings → Administration**, or it can be pinned with the
`ALLOW_REGISTRATION` environment variable (see [Configuration](#configuration)).

You can also register from the command line:

```sh
curl -s -X POST http://localhost:8080/api/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"you@example.com","password":"yourpassword"}'
```

> **Note:** Register the first (admin) user before exposing a fresh instance
> to the internet, since until then anyone who can reach it can claim it.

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

The current Vite build may warn that the main JavaScript chunk is larger than 500 kB. That warning is accepted for the MVP because the app is a self-hosted authenticated tool and code-splitting is not yet a completion blocker.

### Test

```sh
make test   # go test ./...
make vet    # go vet ./...
cd apps/web && npm run build
```

`apps/web` contains an empty `go.mod`, so `./...` skips the stray `.go`
files some npm packages ship in `apps/web/node_modules`.

## Configuration

All runtime configuration comes from environment variables or `.env`.

| Variable | Required | Description |
|----------|----------|-------------|
| `APP_SECRET_KEY` | yes | 32-byte hex key for AES-256-GCM encryption of account passwords. Placeholder keys (a single repeated byte, such as the zeros in `.env.example`) are rejected at startup |
| `SESSION_AUTH_KEY` | yes | 64-byte hex key for session cookie signing and CSRF key derivation (placeholders rejected likewise) |
| `SESSION_ENC_KEY` | no | 32-byte hex key for optional session cookie encryption |
| `DB_PATH` | no | SQLite database path, default `./m-mail.db` |
| `LISTEN_ADDR` | no | HTTP listen address, default `:8080` |
| `LOG_LEVEL` | no | `debug`, `info` (default), `warn` or `error` |
| `MAX_ACCOUNTS_PER_USER` | no | Mail accounts each user can add, default `3`; `0` = unlimited. Every account keeps IMAP connections open on the server |
| `MAX_MESSAGE_SIZE_MB` | no | Largest message the server loads to display it, download it or its attachments, default `50`. Larger messages are refused with `413` |
| `SECURE` | no | Set to `true` whenever the app is reached over HTTPS — including behind a TLS-terminating reverse proxy — so session/CSRF cookies get the `Secure` flag. Leave unset only for local plain-HTTP development; the server logs a warning at startup while it is not `true` |
| `APP_NAME` | no | UI app name, default `m-mail`. An admin can override it under Settings → Administration (reset goes back to this value) |
| `ACCENT_COLOR` | no | Radix UI accent color token, default `blue` |
| `ALLOW_REGISTRATION` | no | `true`/`false`: force self-registration on/off for users after the first. When set, the admin toggle in the UI is locked. Unset (default): the admin decides (initially open) |
| `TRUSTED_PROXIES` | no | Comma-separated IPs/CIDRs of reverse proxies (e.g. `127.0.0.1,10.0.0.0/8`) whose `X-Forwarded-For` / `X-Real-IP` are trusted for the client IP. Unset: these headers are ignored. Set this when running behind a proxy, otherwise all clients share the proxy's login rate-limit bucket |
| `TRUSTED_ORIGINS` | no | Public origins the browser uses, for a reverse proxy that rewrites the `Host` header (comma-separated, `mail.example.com` or `https://mail.example.com`). CSRF protection compares `Origin` with `Host`; without this, a rewritten Host makes every state-changing request, including login, fail with `403 CSRF_ORIGIN_INVALID`. Preferably have the proxy forward `Host` (nginx: `proxy_set_header Host $host;`) |
| `ALLOW_PRIVATE_MAIL_HOSTS` | no | Default `false`: IMAP/SMTP hosts that resolve to loopback, private or link-local addresses are rejected (prevents using the server to reach internal services). Set to `true` if your mail server is on the LAN or localhost |
| `SEARCH_INDEX_URL` | no | URL of a search index server (see [Search Index](#search-index-optional)). Unset (default): searches use IMAP. Must be `https://`, or `http://` on a loopback address. `HTTP_PROXY` is not used for it |
| `SEARCH_INDEX_TOKEN` | with the URL | The server's `SEARCHD_TOKEN` |
| `SEARCH_INDEX_ACCOUNT_ID` | with the URL | ID of the one m-mail account whose mail is in the index: the `<id>` in the address `/mailbox/<id>/...` of its folders. No other account can reach the index |
| `SEARCH_INDEX_CA_FILE` | no | PEM file with the certificate (or CA) to trust for the server instead of the system's CAs, for a self-signed one |

## Architecture

```text
Browser / React SPA
        |
        v
Go API server (chi)
        |-- gorilla/sessions + gorilla/csrf
        |-- SQLite via modernc.org/sqlite + embedded goose migrations
        |-- IMAP operation connections (serialised, auto-reconnect, command timeouts),
        |   notification IDLE loops (reconnect + catch up), and filter polling
        |-- SMTP outbox worker
        |-- SSE broker
        `-- embedded frontend from static/dist
```

The MVP intentionally does not cache received message bodies or attachments in the database. Message lists, bodies, parts, raw `.eml`, and search results are fetched from IMAP on demand. The database stores users, account settings, mailbox metadata, unread counts, notification preferences, signatures, mail filters, files attached to unsent messages, and the SMTP outbox.

## Deployment Notes

- Put the app behind HTTPS and set `SECURE=true` so session cookies use the Secure flag.
- Login sessions stay valid for 7 days after the last use (the cookie is renewed once a day while in use). The CSRF cookie (`_csrf`, `Path=/`) also lasts 7 days and is reissued automatically on the next request after it expires.
- Behind a reverse proxy, forward the `Host` header (nginx: `proxy_set_header Host $host;`), or list the public origin in `TRUSTED_ORIGINS`. `SECURE` accepts boolean values (`true`/`false`/`1`/`0`); anything else is a startup error.
- Persist `DB_PATH`; the Docker setup stores SQLite data in the `m-mail-data` volume at `/data/m-mail.db`.
- Back up the SQLite database and its WAL files together while the app is stopped, or use SQLite's online backup tooling.
- Register the first (admin) user before exposing the instance to the internet, and decide whether self-registration should stay open.
- Behind a reverse proxy, set `TRUSTED_PROXIES` so login rate limiting sees real client IPs.
- Treat `APP_SECRET_KEY`, `SESSION_AUTH_KEY`, and `SESSION_ENC_KEY` as long-lived secrets. Changing `APP_SECRET_KEY` makes stored account passwords undecryptable.
- `/healthz` checks database availability and returns 503 when the DB is unavailable.

## Security Notes

- HTML bodies render in a sandboxed iframe with a Content-Security-Policy; with "Block remote images" on, no remote resource (including CSS `url()`) is loaded.
- Bcc recipients are removed from the delivered message (kept only in the Sent copy).
- Rate limiting on login and registration (10 req/min per IP, IPv6 clients grouped per /64; forwarding headers only honoured from `TRUSTED_PROXIES`), 20 failed logins per email address per 15 minutes, and on connection tests / account create & update (10 req/min per IP); IMAP/SMTP errors are logged server-side and returned to the client only as a generic message.
- IMAP/SMTP connections to loopback, private and link-local addresses are refused unless `ALLOW_PRIVATE_MAIL_HOSTS=true`.
- Changing an account's server, port, TLS mode or username requires re-entering its password, so stored credentials can't be redirected to another host.
- Logging out revokes all of the user's sessions (on every device), including open notification (SSE) streams; sessions also expire server-side after 7 days.
- Operations on a message carry the mailbox's UIDVALIDITY, so a mailbox renumbered on the server can't make them hit a different message. Draft update/delete only work on the account's Drafts mailbox.
- Login emails are case-insensitive; login takes the same time whether or not the email exists.
- Request bodies are limited to 25 MiB; a reverse proxy in front must allow that too for attachments (nginx: `client_max_body_size 26m;`).

## Logging Notes

Runtime logs should avoid passwords, message bodies, MIME payloads, and full recipient lists. Current operational logs use internal IDs, counts, host names, and error summaries; review provider error messages before forwarding logs to third-party systems.

## Local Browser Preferences

These settings are intentionally stored in `localStorage` and are local to each browser:

- Layout mode
- Theme mode
- Folder collapse state
- Folder sort order
- Remote image blocking preference
- Message list sort and density mode

For the current MVP these remain local preferences rather than server-side settings. Revisit this only if cross-browser preference sync becomes a product requirement.

## Deleting Messages

- Delete moves a message to the account's Trash (the `\Trash` special-use mailbox, or a folder named Trash / Deleted Items / ...).
- In Trash, or for accounts without one, Delete removes the message permanently after a confirmation.
- On servers with neither MOVE nor UIDPLUS, a move (including Delete to Trash) copies the message, flags the original `\Deleted` and expunges only when no other message is flagged `\Deleted` (otherwise it stays flagged, hidden from the list).
- Messages that were already moved or deleted elsewhere are dropped from the list instead of being reported as failures.

## Display And Search

- HTML mail is shown after sanitizing. Layout markup such as `<style>` blocks, `class`, `<font>`, `align` and element `style` attributes is kept; scripts, `@import` and relative `url()` are removed. Remote `url()` in `<style>` blocks and `style` attributes follows the remote-image setting: disabled while blocked, shown once remote images are loaded. The `<body>` background and text colours are kept on a wrapper element.
- Mail with an unknown or wrong charset label (`cp932`, `ISO-2022-JP-2`, 8-bit bodies declared `us-ascii`, ...) is decoded by guessing the Japanese charset. `format=flowed` text mail is reflowed for display.
- Search finds mail containing every whitespace-separated term (wrap a phrase in `"..."` to keep it together). The recipient condition matches To and Cc. Date conditions use the date shown in the list (the Date header, else the received time) in the browser's time zone and include both the start and end day.
- If some folders could not be searched, the results found are shown with a warning. Servers that cannot search non-ASCII text (no CHARSET UTF-8) return an error.

## Search Index (Optional)

IMAP searches are only as fast as the mail server. If the mail of an account is also synced to Maildirs that [notmuch](https://notmuchmail.org/) indexes (e.g. with mbsync), m-mail can search that index instead. `cmd/searchd` is a small read-only HTTP server for it that runs on the host of the index, as the user owning it; it needs the `notmuch` command.

```text
Browser -> m-mail --(HTTPS + token)--> searchd -> notmuch index, Maildirs
              `---(IMAP)---> mail server
```

Build it with `make build-searchd` (`bin/searchd`) and configure it with environment variables:

| Variable | Description |
|----------|-------------|
| `SEARCHD_TOKEN` | Required. Shared secret of at least 32 characters |
| `SEARCHD_LISTEN` | Listen address, default `127.0.0.1:8090`. Any address that is not loopback requires TLS and `SEARCHD_ALLOW_FROM` |
| `SEARCHD_TLS_CERT`, `SEARCHD_TLS_KEY` | PEM files. The certificate must be valid for the host name or IP address in `SEARCH_INDEX_URL` |
| `SEARCHD_ALLOW_FROM` | Comma-separated IPs/CIDRs of allowed clients |
| `SEARCHD_IMAP_ROOT` | Folder of the synced IMAP folders, relative to notmuch's mail root. Default: the mail root itself. Mail outside it (e.g. a local archive) is searched too and shown as not being on the server |
| `SEARCHD_NOTMUCH` | The notmuch command, default `notmuch` |
| `NOTMUCH_CONFIG`, `XAPIAN_CJK_NGRAM` | Passed on to notmuch. If the index was built with `XAPIAN_CJK_NGRAM=1` (needed to find Chinese, Japanese and Korean words), set it here as well, or such words are not found |

```sh
# /etc/m-mail-searchd.env (chmod 600)
SEARCHD_LISTEN=:8090
SEARCHD_TOKEN=<openssl rand -hex 32>
SEARCHD_TLS_CERT=/etc/m-mail-searchd/cert.pem
SEARCHD_TLS_KEY=/etc/m-mail-searchd/key.pem
SEARCHD_ALLOW_FROM=192.0.2.10
SEARCHD_IMAP_ROOT=imap
XAPIAN_CJK_NGRAM=1
```

```ini
# /etc/systemd/system/m-mail-searchd.service
[Unit]
After=network-online.target
Wants=network-online.target

[Service]
User=mail-owner
EnvironmentFile=/etc/m-mail-searchd.env
ExecStart=/usr/local/bin/searchd
Restart=on-failure
ProtectSystem=strict
ProtectHome=read-only
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
```

Then set the `SEARCH_INDEX_*` variables of m-mail (see [Configuration](#configuration)).

- Folder paths must match the IMAP folder names with `/` between the levels, as mbsync writes them with `SubFolders Verbatim` and `INBOX` next to the other folders.
- Mail that arrived after the newest indexed message is searched with IMAP and listed first, for up to 5 seconds; a warning says if that was not enough. If the index cannot be reached, the whole search uses IMAP and a warning says so.
- The index finds words, not parts of words: `meeting` also finds `meetings`, but `meet` needs a wildcard (`meet*`, at least 3 letters) to do so. Terms without any letter or digit are searched with IMAP.
- Folder and read/flagged state in results are as of the last sync. An opened result shows the indexed copy at once, and is meanwhile looked up on the mail server by its Message-ID; when found, it can be flagged and opened in its folder. Messages deleted on the server but still in the Maildirs say so.

## Compose Behavior

- Default signatures are inserted automatically for new messages only, exactly as written in Settings (start the signature with a `-- ` line to get the usual delimiter). An untouched new message containing only the signature closes without a prompt and is not saved as a draft.
- Replies and forwards preserve the quoted content without auto-inserting the default signature; any signature can be inserted at the cursor from the compose window's "Signature" menu.
- Once a reply or forward is delivered, the original message is flagged `\Answered` / `$Forwarded`. Reply/forward drafts record the original (an `X-MMail-Original` header), so this also works when the draft is resumed and sent later (the header is never part of the sent message).
- Opening another compose window, or signing out, saves the current one as a draft first (and asks before discarding it if saving fails).
- Files are uploaded when attached and stored in the database until the message is sent or discarded (or for 7 days after the last draft save). Drafts contain their attachments; reopening a draft, forwarding and "Edit as New Message" take the attachments over. Inline images of HTML mail are not taken over. While more than 3 MB are attached, drafts are autosaved every 3 minutes instead of every 30 seconds.
- "Resend unchanged" sends a message to other recipients as it is: sender, To, date, text and attachments stay, only `Resent-*` header fields are added (RFC 5322 3.6.6). SMTP servers that only accept your own address as the sender may refuse it.
- A recipient becomes a chip on a comma, semicolon, Enter, Tab, or a space after an address; click a chip to edit it.
- Recipients are separated by commas or semicolons; quoted display names such as `"Doe, John" <j@example.com>` are kept intact. Drafts keep recipients that are not valid addresses yet (e.g. `yamada@`) exactly as typed and restore them when reopened (stored as the display name of the undeliverable address `incomplete@m-mail.invalid`; sending such a recipient is refused).
- On IMAP servers without UIDPLUS, the UID of a saved draft is looked up by Message-ID; if it cannot be found, the draft is replaced/deleted by Message-ID, so autosaves never pile up copies. A draft whose UID is unknown at send time is also found by Message-ID and deleted after delivery (or after a failed message was saved). Deleting a message flags it `\Deleted` and expunges only when no other message is flagged `\Deleted`; otherwise (another client flagged messages) it stays flagged `\Deleted`, hidden from the list.
- Temporary send failures (SMTP 4xx, connection errors) are retried for up to 48 hours after queueing, with exponential backoff (30 seconds doubling, capped at 1 hour). When only some recipients are refused temporarily (e.g. greylisting), the message is delivered to the accepted ones and only the refused ones are retried later (nobody receives it twice); the Sent copy, draft deletion and original's flags happen once, as soon as any recipient has received it; those still refused when the retry period ends are reported as rejected.
- If the SMTP server permanently rejects some recipients, the message is still delivered to the others and the rejected addresses are reported.
- Failures caused by the account configuration (sending the password without TLS, a server not offering AUTH, a password that cannot be decrypted, an unknown TLS mode) are permanent and not retried.
- A message that fails permanently (or whose retry period ends) is saved to the Drafts folder as it was to be sent (including Bcc), replacing its original draft if any (autosaves may lag behind what was sent).
- After delivery, the original draft is deleted only once the Sent copy has been stored. Storing the Sent copy is retried for about a day; if that is given up, the draft stays.
- Finished outbox entries (including the message content) are deleted 7 days after their last update.

## Mailbox Sync

- The folder list is synced with IMAP LIST when an account starts and every 5 minutes afterwards; folders removed on the server are deleted from the database (an access to a vanished folder triggers an immediate resync). When a vanished folder and a newly listed one have the same UIDVALIDITY (a rename on the server), the folder is renamed in place and keeps its filters and notification settings UIDVALIDITY is fetched for every folder on each sync (one LIST on servers with LIST-STATUS, else STATUS). A folder that keeps its name but changes UIDVALIDITY (deleted and recreated) makes clients reload it and restarts its IDLE watch. Changes of the `\Marked` / `\Unmarked` attributes are not treated as folder changes.
- Folders with notifications enabled are watched with IMAP IDLE, at most 5 IDLE connections per account (6 including the operation connection, below Dovecot's default limit of 10). Enabling notifications for a 6th folder is refused (`IDLE_LIMIT_REACHED`). The IDLE connections left over also watch the source folders of enabled filters (notifications off), so their mail is filtered as it arrives; a folder enabling notifications takes such a connection over. Filters for folders without an IDLE connection run on a 1-minute poll, which also covers a watched folder while its IDLE connection is down.
- New-mail notifications are not sent for messages that are already `\Seen` or that m-mail itself moved or stored there (filter catch-up after a restart, "Run now", ...). When more than 3 messages arrive at once, one "N new messages" notification is sent instead.
- `\Noselect` folders cannot be opened, used as move targets or watched for new mail.
- Folders with a special-use role (`Sent`, `Drafts`, `Trash`, ...) are shown among the special folders at the top of the sidebar even when the server nests them under INBOX (`INBOX.Sent`).
- An IDLE connection closed by the server reconnects after about 10 seconds (10 → 20 → 40 seconds while short-lived disconnects repeat; login/SELECT failures use exponential backoff).
- When the server rejects a login (e.g. wrong password), no connection of that account logs in again for 15 minutes (updating the account's password retries at once). Changing only an account's display name, sender name, address or SMTP settings does not reconnect IMAP.
- A connection error is reported only while the operation connection fails or an IDLE connection failed 3 times in a row, and cleared on recovery.
- On servers without SORT (e.g. Gmail), the first date/from/subject sort of a large folder fetches every envelope; later sorts use a cache.

## Mail Filters

- Filters are configured on the Filters page (Settings → Filter settings) and can be enabled or disabled individually.
- Each filter has one or more source mailbox conditions, one target mailbox, and up to 64 total conditions.
- Conditions can match `from`, `to`, `Subject`, arbitrary header name/value pairs, and source mailboxes. A header condition can also test only whether the header is present or absent, whatever its value.
- A filter can require all non-mailbox conditions to match, or any non-mailbox condition to match.
- Filters are tried from top to bottom in the order shown on the Filters page; the first enabled filter that matches moves the message and later ones are not tried for it. Reorder them by dragging the ⠿ handle or with the ↑ / ↓ buttons (`PUT /api/filters/order`); new and imported filters are added at the end.
- The `to` condition matches the To header only (not Cc).
- Matching messages are moved with the IMAP move path. The UI receives SSE updates for both source and target folders so message lists and unread counts refresh after the move.
- Filters apply automatically to new mail: mail that was already there when a filter was created or enabled (or a source was added) is left alone. Mail that arrived while m-mail was stopped is caught up from the last processed position after a restart (without desktop notifications).
- A message whose move failed is retried on the next pass. Failures that retrying cannot fix (quota exceeded, no permission, ...) at once, and other server refusals after 3 consecutive attempts, leave the message unmoved (announced as new mail if the folder is watched) so the messages after it are still filtered. Connection errors are always retried.
- "Run all" runs every enabled filter like "Run now", one after another from the top of the list (so a message matching an earlier filter is moved by that one first), and reports the totals once all are done.
- With `LOG_LEVEL=debug`, every message moved by automatic filtering is logged (`imap: filter moved message` with the filter name, source and target folder and UID; no addresses or subjects), as is the result of each filter of a "Run all". At the default `info` level only the result of a "Run now" (`filter run done`) and the totals of a "Run all" (`filter run all done`) are logged.
- "Run now" on a filter applies it to all existing messages in its source mailboxes (disabled filters can be run too). It runs in the background and reports the result (scanned / matched / moved / skipped) when done. Messages the server refuses to move (e.g. over quota) are skipped and the run goes on; a run stopped by its 30-minute limit or a connection error continues where it stopped the next time.
- Enabled filters that would move messages around in a loop (e.g. INBOX → X and X → INBOX) are rejected on save. A `\Noselect` folder can be neither a target nor a source, and a filter whose only source is its target is rejected.
- If a source mailbox disappears from the server, that condition is removed from its filters. A filter with other sources left keeps running on them; one left without any source is disabled.
- A filter whose target disappears from the server (or can no longer be opened) is disabled, not deleted, and its target is cleared; pick a new target to enable it again.
- "Export" on the Filters page downloads all filters as a JSON file and "Import…" adds the filters of such a file (`GET /api/filters/export`, `POST /api/filters/import`). The file refers to accounts by address (same IMAP server and username, else same email address) and to folders by name, so it can be imported on another m-mail instance or after an account was re-added. An import can put all filters into one chosen account and can import them disabled. Imported filters are added after the existing ones; filters without a matching account or folder, filters failing the usual checks (loops, ...) and filters identical to an existing one are skipped and reported with the reason.

### Editing Filters as JSON

"Edit as JSON" on the Filters page edits all filters as one document in this format, in the browser (CodeMirror: highlighting, folding, completion of keys, values and folder names with Ctrl+Space, problems list with Ctrl+Shift+M). The structure is checked while typing and the document is validated by the server without saving (`PUT /api/filters?dry_run=1`: accounts, folders, loops); problems are marked where they are. Saving replaces all filters with the document, in its order, in one transaction and only if every filter is valid (`PUT /api/filters`). Unsaved text is kept in the browser as a draft.

### Filter File Format

A filter file can also be written by hand. Exporting an existing filter gives a template with the folder names as the server spells them.

```json
{
  "format": "m-mail-filters",
  "version": 1,
  "filters": [
    {
      "name": "golang-nuts",
      "enabled": true,
      "match_mode": "any",
      "account": { "email_address": "work@example.com" },
      "target_mailbox": "Lists/Go",
      "conditions": [
        { "field": "mailbox", "value": "INBOX" },
        { "field": "header", "header_name": "List-Id", "value": "golang-nuts.googlegroups.com" },
        { "field": "subject", "value": "[golang-nuts]" }
      ]
    },
    {
      "name": "Invoices",
      "enabled": true,
      "match_mode": "all",
      "account": { "email_address": "work@example.com" },
      "target_mailbox": "Billing",
      "conditions": [
        { "field": "mailbox", "value": "INBOX" },
        { "field": "mailbox", "value": "Archive" },
        { "field": "from", "value": "@billing.example.net" },
        { "field": "subject", "value": "invoice" }
      ]
    }
  ]
}
```

- `format` and `version` are required and must be `"m-mail-filters"` and `1`. `exported_at` is optional; when present it must be an RFC 3339 time.
- `name` and `target_mailbox` are required. `enabled` defaults to `false`, `match_mode` (`"all"` = AND, `"any"` = OR over the non-mailbox conditions) to `"all"`.
- `account` is `{"email_address": ...}` or `{"username": ..., "imap_host": ...}`. It may be omitted when all filters are imported into an account chosen in the import dialog.
- Folders (`target_mailbox`, `mailbox` conditions) are full folder names with the server's delimiter (`Lists/Go` or `Lists.Go`); `INBOX` is case-insensitive.
- `conditions`: 1 to 64, at least one `mailbox` condition (a source folder; several are all watched). `field` is one of `mailbox`, `from`, `to`, `subject`, `header` (with `header_name`). `value` must not be empty. Non-mailbox conditions match case-insensitive substrings: `from` / `to` match the display name or address (`to` checks only the To header, not Cc), `header` matches the value of the named header. A `header` condition with `"operator": "exists"` or `"not_exists"` matches when the header is present / absent and needs no `value`; without `operator` (or with `"contains"`) it matches the value. Example: `{ "field": "header", "header_name": "List-Id", "operator": "exists" }`.

## Non-Goals For The Current MVP

- OAuth2 provider login
- Offline mail cache or a built-in full-text index (an external notmuch index can be used)
- Shared mailboxes, delegation, or admin console features
- Caching message bodies or attachments in SQLite

## Documentation

- [TODO.md](TODO.md): the canonical list of remaining tasks before completion.

Older planning files were removed after being consolidated into this README and [TODO.md](TODO.md).
