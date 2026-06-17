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

- [ ] Improve search and sorting scalability.
  - Revisit global `from`/`subject` sorting, which currently requires fetching all envelopes for the mailbox.

## P1: Security And Operations

- [ ] Decide whether first-user bootstrap registration is enough for production.
  - Current behavior allows only the first user to self-register.
  - Consider a one-time bootstrap token, CLI command, or invite-only flow before multi-user deployments.
- [ ] Evaluate a Content-Security-Policy compatible with sanitized email iframes and the SPA.
- [ ] Review HTML email rendering isolation.
  - Confirm iframe sandbox flags are minimal.
  - Add tests for sanitizer policy and remote image handling.
- [ ] Add a detailed production operations guide if this grows beyond a self-hosted single-user deployment.
  - README now contains the baseline reverse-proxy, secret, DB, backup, and health-check notes.

## P2: Tests And Quality

- [ ] Add handler tests for account update/delete, message flags, raw download, and mark-all-read.
- [ ] Add SMTP/outbox tests around retries, failure transitions, and Sent append best-effort behavior.
- [ ] Add frontend tests for auth gating, mailbox URL navigation, compose flows, and settings persistence.
- [ ] Add an end-to-end smoke script or checklist using a disposable IMAP/SMTP test server.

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
- Documented default signature behavior for compose/reply/forward.
- Paginated `/api/search` results with frontend Previous/Next controls.
- Documented local browser preferences as local-only for the MVP.
- Documented the current Vite chunk-size warning as accepted for the MVP.
- Replaced full-recipient outbox success logging with recipient counts and documented logging expectations.
- Added regression coverage for `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, and `Permissions-Policy` security headers.
- Added queued-send outbox polling so compose surfaces sent and failed delivery states via toasts.
- Added account sync status SSE notifications for reconnect/sync progress and failures.
- Added automatic mail filters with AND/OR condition matching, up to 64 conditions per filter, source mailbox scoping, IMAP move actions, and SSE refresh for moved messages.