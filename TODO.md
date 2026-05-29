# m-mail Remaining Work

Last reviewed: 2026-05-29

This is the canonical task list for finishing m-mail. Old phase and round planning files were consolidated here, and completed items were removed from the list.

## P0: Completion Blockers

- [ ] Fix mailbox DB scan/select mismatches introduced by `mailboxes.unread_count`.
  - `UpsertMailbox` must return `unread_count` or use a scan path that does not expect it.
  - `ListNotifyMailboxes` must include `unread_count` or use a matching scanner.
  - `GetMailboxByAttribute` must include `unread_count` or use a matching scanner.
  - Add regression tests for mailbox upsert, notify-mailbox listing, and special-folder lookup.
- [ ] Remove, protect, or replace the temporary `POST /api/register` endpoint before public exposure.
  - Decide on first-user bootstrap, invite-only registration, or admin-managed users.
  - Update README quick-start once the registration story is final.
- [ ] Stop live IMAP state when an account is deleted.
  - `DELETE /api/accounts/{accountID}` should call `AccountManager.StopAccount` after ownership is verified and before/after DB deletion.
  - Add a focused handler or manager test if practical.
- [ ] Clean up Go module metadata.
  - Mark directly imported modules such as `golang.org/x/net` as direct dependencies.
  - Run `go mod tidy` and verify no unrelated module churn.
- [ ] Run a real-provider smoke test.
  - Account add and edit with IMAP connection test.
  - Mailbox discovery and unread-count refresh.
  - Message list, message detail, HTML sanitization, attachment download, raw `.eml` download.
  - Flag updates, mark-all-read, folder move, search.
  - Send, outbox retry behavior, draft cleanup, and Sent append.
  - SSE notifications for a notify-enabled mailbox.

## P1: Product Finish

- [ ] Verify and finish inline image handling.
  - Confirm `cid:` images in sanitized HTML actually render through the `/inline/{cid}` endpoint.
  - If they do not, rewrite `cid:` references to API URLs before rendering.
  - Keep SVG and non-raster inline content blocked.
- [ ] Finish compose and draft UX.
  - Add close/discard confirmation when a compose window has unsent changes.
  - Show a clearer send status after `POST /api/send`, including outbox failure states.
  - Decide whether default signatures should apply to replies/forwards and document the behavior.
- [ ] Harden account editing and deletion flows.
  - Show reconnect/sync progress after account updates.
  - Make account deletion errors visible in the UI.
  - Revalidate SMTP settings, not only IMAP, when adding or editing an account.
- [ ] Improve search and sorting scalability.
  - Add pagination for `/api/search` results instead of returning a capped set only.
  - Revisit global `from`/`subject` sorting, which currently requires fetching all envelopes for the mailbox.
- [ ] Decide persistence semantics for folder ordering.
  - Current folder order is localStorage-only.
  - Either document this as a local UI preference or add server-side persistence.
- [ ] Clarify localStorage settings behavior.
  - Layout mode, theme, folder order, collapse state, and remote-image blocking are local browser preferences.
  - Document or move selected settings server-side if cross-device behavior is expected.

## P1: Security And Operations

- [ ] Add a production registration/user-management policy.
  - No unauthenticated public registration in production.
  - Consider a one-time bootstrap token or CLI/admin command for creating users.
- [ ] Add stronger browser security headers.
  - Evaluate a Content-Security-Policy compatible with sanitized email iframes and the SPA.
  - Keep `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, and `Permissions-Policy` covered by tests or review notes.
- [ ] Review HTML email rendering isolation.
  - Confirm iframe sandbox flags are minimal.
  - Confirm remote image blocking strips external `img` sources before render.
  - Add tests for sanitizer policy and remote image handling.
- [ ] Review logging for sensitive data.
  - Avoid logging passwords, message bodies, MIME payloads, and full recipient lists.
  - Decide how much email address data is acceptable in operational logs.
- [ ] Add deployment notes for reverse proxies.
  - HTTPS and `SECURE=true` cookie behavior.
  - Persistent volume for `DB_PATH`.
  - Backup/restore procedure for SQLite.
  - Health check expectations.
- [ ] Add database maintenance guidance.
  - SQLite WAL backup strategy.
  - Migration rollback expectations, especially one-way `ALTER TABLE ADD COLUMN` migrations.

## P2: Tests And Quality

- [ ] Add DB regression tests for mailbox migrations and scanners.
- [ ] Add handler tests for account update/delete, message flags, raw download, and mark-all-read.
- [ ] Add MIME tests for non-UTF-8 headers and filenames.
  - ISO-2022-JP, Shift_JIS, EUC-JP, RFC 2047, and RFC 5987 cases.
- [ ] Add SMTP/outbox tests around retries, failure transitions, and Sent append best-effort behavior.
- [ ] Add frontend tests for auth gating, mailbox URL navigation, compose flows, and settings persistence.
- [ ] Add an end-to-end smoke script or checklist using a disposable IMAP/SMTP test server.
- [ ] Reduce frontend bundle size or document the current Vite chunk-size warning as accepted.

## P2: Documentation Cleanup

- [ ] Keep README and this TODO file in sync after each completion pass.
- [ ] Replace the temporary registration quick-start when production user creation is implemented.
- [ ] Document supported IMAP/SMTP providers and provider-specific caveats after smoke testing.
- [ ] Document current non-goals.
  - OAuth2.
  - Offline cache/full-text indexing.
  - Shared mailboxes or admin delegation.
  - Message body/attachment caching in SQLite.

## Done Baseline

The following areas are implemented enough that they are no longer tracked as open planning tasks:

- Repository scaffold, Dockerfile, docker compose, Makefile, embedded frontend build.
- SQLite schema and automatic embedded migrations.
- Auth/session/CSRF/login/logout/me and login rate limiting.
- Account CRUD, account editing, and IMAP connection test endpoint.
- IMAP operation client, mailbox discovery, message list/detail, flags, move, mark-all-read, raw download, search, and unread-count refresh.
- SMTP outbox worker, retries, draft APIs, and Sent append.
- SSE broker and notification settings.
- React app shell, sidebar, top bar, mailbox page, message list, message view, compose modal, settings, accounts, and search pages.
- Layout modes, dark/system theme, signatures, reply/reply-all/forward, context menus, D&D move, multi-select move, and `.eml`/source view.