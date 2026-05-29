# m-mail Remaining Work

Last reviewed: 2026-05-29

This is the canonical task list for finishing m-mail. Old phase and round planning files were consolidated here, and completed items were removed from the list.

## P0: Completion Blockers

- [ ] Run a real-provider smoke test.
  - Account add and edit with IMAP/SMTP connection test.
  - Mailbox discovery and unread-count refresh.
  - Message list, message detail, HTML sanitization, attachment download, raw `.eml` download.
  - Flag updates, mark-all-read, folder move, search.
  - Send, outbox retry behavior, draft cleanup, and Sent append.
  - SSE notifications for a notify-enabled mailbox.

## P1: Product Finish

- [ ] Finish compose and draft UX.
  - Decide whether default signatures should apply to replies/forwards and document the behavior.
  - Surface outbox failure states after a queued send fails asynchronously.
- [ ] Harden account editing and deletion flows.
  - Show reconnect/sync progress after account updates.
- [ ] Improve search and sorting scalability.
  - Add pagination for `/api/search` results instead of returning a capped set only.
  - Revisit global `from`/`subject` sorting, which currently requires fetching all envelopes for the mailbox.
- [ ] Decide whether any local browser preferences should become server-side settings.
  - README documents the current localStorage behavior.
  - Folder order, theme, layout mode, and remote-image blocking are currently per-browser.

## P1: Security And Operations

- [ ] Decide whether first-user bootstrap registration is enough for production.
  - Current behavior allows only the first user to self-register.
  - Consider a one-time bootstrap token, CLI command, or invite-only flow before multi-user deployments.
- [ ] Add stronger browser security headers.
  - Evaluate a Content-Security-Policy compatible with sanitized email iframes and the SPA.
  - Keep `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, and `Permissions-Policy` covered by tests or review notes.
- [ ] Review HTML email rendering isolation.
  - Confirm iframe sandbox flags are minimal.
  - Add tests for sanitizer policy and remote image handling.
- [ ] Review logging for sensitive data.
  - Avoid logging passwords, message bodies, MIME payloads, and full recipient lists.
  - Decide how much email address data is acceptable in operational logs.
- [ ] Add a detailed production operations guide if this grows beyond a self-hosted single-user deployment.
  - README now contains the baseline reverse-proxy, secret, DB, backup, and health-check notes.

## P2: Tests And Quality

- [ ] Add handler tests for account update/delete, message flags, raw download, and mark-all-read.
- [ ] Add SMTP/outbox tests around retries, failure transitions, and Sent append best-effort behavior.
- [ ] Add frontend tests for auth gating, mailbox URL navigation, compose flows, and settings persistence.
- [ ] Add an end-to-end smoke script or checklist using a disposable IMAP/SMTP test server.
- [ ] Reduce frontend bundle size or document the current Vite chunk-size warning as accepted.

## P2: Documentation Cleanup

- [ ] Keep README and this TODO file in sync after each completion pass.
- [ ] Document supported IMAP/SMTP providers and provider-specific caveats after smoke testing.

## Done Baseline

The following areas are implemented enough that they are no longer tracked as open planning tasks:

- Repository scaffold, Dockerfile, docker compose, Makefile, embedded frontend build.
- SQLite schema and automatic embedded migrations.
- Auth/session/CSRF/login/logout/me and login rate limiting.
- Account CRUD, account editing, and IMAP/SMTP connection test endpoint.
- IMAP operation client, mailbox discovery, message list/detail, flags, move, mark-all-read, raw download, search, and unread-count refresh.
- SMTP outbox worker, retries, draft APIs, and Sent append.
- SSE broker and notification settings.
- React app shell, sidebar, top bar, mailbox page, message list, message view, compose modal, settings, accounts, and search pages.
- Layout modes, dark/system theme, signatures, reply/reply-all/forward, context menus, D&D move, multi-select move, and `.eml`/source view.
- Mailbox scanner regression coverage for `unread_count` queries.
- First-user-only bootstrap registration.
- IMAP account state cleanup on account deletion.
- Direct Go module metadata for imported dependencies.
- README deployment notes, local browser preference notes, and MVP non-goals.
- Inline `cid:` image URL rewriting while keeping remote image blocking.
- Compose close/discard confirmation and send-queued toast.
- SMTP connection validation during account add/edit and account-test API.
- Visible account deletion errors in the Accounts page.
- MIME regression tests for ISO-2022-JP headers/body and RFC 2047 attachment filenames.