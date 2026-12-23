# m-mail Remaining Work

Last reviewed: 2026-10-05

This is the canonical task list for finishing m-mail. Old phase and round planning files were consolidated here, and completed items were removed from the list.

## P0: Completion Blockers

- [ ] Run a real-provider smoke test.
  - Account add and edit with IMAP/SMTP connection test.
  - Mailbox discovery and unread-count refresh.
  - Message list, message detail, HTML sanitization, attachment download, raw `.eml` download.
  - Flag updates, mark-all-read, folder move, search.
  - Send, outbox retry behavior, draft cleanup, and Sent append.
  - SSE notifications for a notify-enabled mailbox.
  - Automatic filters (IDLE and polled folders, catch-up after restart) and filter "Run now".
  - Folder create/delete/rename on the server being picked up by the 5-minute mailbox sync.
  - Servers without MOVE / UIDPLUS / SORT, `.`-delimited namespaces (`INBOX.`), and SMTP servers offering only AUTH LOGIN.
  - Browser checks of the 2026-10-05 second-pass UI fixes (multi-selection across UIDVALIDITY changes, in-message `#` links, Signature menu, session-expiry re-login, sidebar special folders under `INBOX.`); they were type-checked only.
  - Behind a reverse proxy: `Host` forwarding / `TRUSTED_ORIGINS` and the CSRF cookie.

## P1: Product Finish

- [ ] Treat a folder listed without `\Noselect` but returning no STATUS (Dovecot lists a deleted folder that still has children this way) as unselectable, so filters targeting it are disabled instead of retrying TRYCREATE.

- [ ] Improve search and sorting scalability.
  - Date/from/subject sorting uses UID SORT when the server supports it; otherwise sort keys are cached per mailbox/UIDVALIDITY, but the first sort of a large mailbox on such servers (e.g. Gmail) still fetches every envelope.
- [ ] Fetch attachments and inline parts by IMAP section (BODYSTRUCTURE + `BODY.PEEK[n]`) instead of the whole message, so messages above `MAX_MESSAGE_SIZE_MB` can still be downloaded part by part.
- [ ] Forward attachments when forwarding a message (the forward body currently lists the attachment names only).

## P1: Security And Operations

- [ ] Decide whether open self-registration is acceptable for production.
  - The first user becomes admin; after that self-registration is open by default and the admin can close it (Settings → Administration) or pin it with `ALLOW_REGISTRATION`.
  - Consider a one-time bootstrap token, CLI command, or invite-only flow before multi-user deployments.
- [ ] Evaluate a Content-Security-Policy for the SPA itself (the email iframe already gets its own CSP).
- [ ] Add a detailed production operations guide if this grows beyond a self-hosted single-user deployment.
  - README now contains the baseline reverse-proxy, secret, DB, backup, and health-check notes.

## P2: Tests And Quality

- [ ] Fix the flaky `TestIDLEFlagChangeWithFiltersDoesNotHang`: the in-memory go-imap test server does not flush updates queued before IDLE starts, so mail appended between a check and the next IDLE is only reported on the next change (real servers send pending EXISTS when IDLE begins).
- [ ] Smoke-test the 2026-10 functional fixes on real servers: notification suppression for own moves/drafts, IDLE limit errors, rename detection via UIDVALIDITY, auth-failure backoff, outbox partial delivery/48h retry, draft handling without UIDPLUS, lenient MIME decoding, and the wider sanitizer policy.

- [ ] Add handler tests for account update/delete, message flags, raw download, and mark-all-read.
- [ ] Extend SMTP/outbox tests (crash recovery, permanent vs. temporary failures and post-delivery retries are covered; an end-to-end SMTP session test is not).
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
- First user becomes admin; admin-controlled self-registration (`ALLOW_REGISTRATION` override).
- IMAP account state cleanup on account deletion.
- Direct Go module metadata for imported dependencies.
- README deployment notes, local browser preference notes, and MVP non-goals.
- Inline `cid:` image URL rewriting while keeping remote image blocking.
- Compose close saves the draft first, discard asks for confirmation, and a send-queued toast is shown.
- SMTP connection validation during account add/edit and account-test API.
- Visible account deletion errors in the Accounts page.
- MIME regression tests for ISO-2022-JP headers/body and RFC 2047 attachment filenames.
- Documented default signature behavior for compose/reply/forward.
- Optional notmuch search index (`cmd/searchd`, `SEARCH_INDEX_*`) with IMAP fallback, IMAP search for mail not indexed yet, and indexed copies located on the server by Message-ID.
- Paginated `/api/search` results with frontend Previous/Next controls.
- Documented local browser preferences as local-only for the MVP.
- Documented the current Vite chunk-size warning as accepted for the MVP.
- Replaced full-recipient outbox success logging with recipient counts and documented logging expectations.
- Added regression coverage for `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, and `Permissions-Policy` security headers.
- Added queued-send outbox polling so compose surfaces sent and failed delivery states via toasts.
- Added account sync status SSE notifications for reconnect/sync progress and failures.
- Second functional review pass (2026-10-05): CSRF cookie `Path=/` with session lifetime, JSON CSRF errors and `TRUSTED_ORIGINS`, session-expiry re-login, APP_NAME on sign-in, label-only account edits without IMAP restart; UIDVALIDITY recorded for all folders (renames of any folder, recreation resets and IDLE restarts), `\Marked` ignored, Run now skips refused messages, no startup double filtering, suppression leaks, IDLE reconnect delay, filter source validation; detail date fallback, sniffed inline images, 404 for missing UIDs, moves without MOVE/UIDPLUS, unread SSE from list fetches, stable local sort, search term validation and local-time date ranges (`tz`); HTML+plain-footer quoting, mislabelled charsets, quoted encoded-word names, lenient QP/base64/encoded-words, body background, data: images, remote `<style>` url() following the image setting; post-delivery on first partial delivery, draft originals kept on re-create, Message-ID draft deletion without UIDPLUS, follow-up-aware outbox polling, compose kept across in-flight sends, Signature menu; selection tied to UIDVALIDITY, partial bulk failures stay checked, special folders at the sidebar root, filter/list refresh on SSE, search page fixes, filter summary, in-message anchors and 413 message.
- Functional review pass (2026-10-05): filter stalls on permanent move failures, own-move/seen-mail notifications, IDLE limit handling, filter re-enable backlog, rename handling, search error reporting, outbox retry window/partial delivery/cleanup, non-UIDPLUS drafts, MIME charset/param/base64 leniency, sanitizer policy tests, and frontend compose/navigation fixes.
- Added automatic mail filters with AND/OR condition matching, up to 64 conditions per filter, source mailbox scoping, IMAP move actions, and SSE refresh for moved messages.
- IMAP op-client auto-reconnect with command timeouts, account retry/backoff and health checks; IDLE detects new mail by UID and catches up after reconnects.
- Graceful shutdown order (HTTP → outbox worker → IMAP manager → DB).
- Bcc stripped from delivered messages, per-account sender address, and outbox crash recovery / post-delivery retries.
- `TRUSTED_PROXIES`-aware client IP, SSRF guard for IMAP/SMTP hosts (`ALLOW_PRIVATE_MAIL_HOSTS`), request body limit, server-side session revocation and case-insensitive emails.
- Iframe CSP and stripping of remote CSS/srcset content when remote images are blocked.
- Review fixes (2026-10): UID 0 and stale-UIDVALIDITY rejection on every UID-addressed API, Drafts-only draft update/delete, Delete via Trash (permanent delete after confirmation), per-user account limit (`MAX_ACCOUNTS_PER_USER`), message size limit (`MAX_MESSAGE_SIZE_MB`), multipart depth/part limits, search offset cap, SSE revocation on logout plus per-user stream limit and `resync` on dropped events, IDLE reconnect backoff, per-email login failure limit and IPv6 /64 rate-limit keys, per-connection SQLite PRAGMAs, NAT64/6to4 SSRF checks, bidi-safe attachment names with RFC 2231 `filename*`, sender-domain Message-IDs, `.dockerignore`, placeholder key rejection and `LOG_LEVEL`.
- Functional review fixes (2026-10-05): IDLE new-mail check no longer hangs or busy-loops on the `n:*` last-message response, safe COPY/STORE/EXPUNGE fallback for servers without MOVE, UIDVALIDITY tracked across IDLE reconnects, periodic mailbox sync with removal and `mailboxes.changed` SSE, mailbox `role` in the API, at most 5 IDLE connections per account, notify toggle race, real date sorting (UID SORT / cached dates) for lists and search, `\Deleted` messages hidden, filter catch-up after restart, retry of failed filter moves, explicit `last_uid_set` marker, filter cycle rejection, filter "Run now" endpoint and button; MIME attachment/inline classification, default `text/plain`, original bytes for attachment downloads, multi-part bodies, charset detection for unlabeled text; failed sends saved to Drafts, retry error recorded, partial RCPT rejection, AUTH LOGIN and proper EHLO name, `\Answered`/`$Forwarded` on originals, no display-name fallback to the account label, unread-count SSE after flag changes and mark-all-read, account info in notification settings; UI fixes for inverted mark read/unread, compose replacement losing content, pagination, server delimiter, Drafts/Sent role, quoted-address splitting, auto mark-read, stale bulk-action state, `uid_validity` on message/part requests, compose account, outbox polling and failure toasts, `\Noselect`/cross-account move targets, split-pane persistence, search seen state, filter dialog loading/validation/delete confirmation and grouped notification settings.
- Frontend review fixes (2026-10): double-send guard, draft follows a From-account change, re-editing drafts from the Drafts folder, HTML-only reply/forward quoting, bulk move/delete error reporting, stored-password connection test, keyboard/ARIA access for list, compose and sidebar, URL-driven search state, shared CSRF token fetch, remote images blocked by default, and dependency updates (`npm audit` clean).
