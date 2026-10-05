-- +goose Up

CREATE TABLE users (
  id                 TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  email              TEXT NOT NULL UNIQUE,  -- stored trimmed and lowercased
  password_hash      TEXT NOT NULL,
  created_at         DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  updated_at         DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  -- Admins can toggle instance-wide settings (e.g. registration).
  is_admin           INTEGER NOT NULL DEFAULT 0,  -- BOOLEAN (0/1)
  -- Bumped on logout to revoke every outstanding session cookie of the user.
  session_generation INTEGER NOT NULL DEFAULT 0
);

-- Emails are compared case-insensitively.
CREATE INDEX idx_users_email_nocase ON users (email COLLATE NOCASE);

CREATE TABLE accounts (
  id               TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  user_id          TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  display_name     TEXT NOT NULL DEFAULT '',  -- account label in the UI
  imap_host        TEXT NOT NULL,
  imap_port        INTEGER NOT NULL,
  imap_tls         TEXT NOT NULL CHECK (imap_tls IN ('tls', 'starttls', 'none')),
  smtp_host        TEXT NOT NULL,
  smtp_port        INTEGER NOT NULL,
  smtp_tls         TEXT NOT NULL CHECK (smtp_tls IN ('tls', 'starttls', 'none')),
  username         TEXT NOT NULL,
  secret_encrypted BLOB NOT NULL,
  created_at       DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  updated_at       DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  -- Name shown in the From: header.
  sender_name      TEXT NOT NULL DEFAULT '',
  -- Address used in the From: header and SMTP MAIL FROM. Empty = fall back to username.
  email_address    TEXT NOT NULL DEFAULT ''
);

CREATE TABLE mailboxes (
  id           TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  account_id   TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  name         TEXT NOT NULL,
  delimiter    TEXT NOT NULL DEFAULT '/',
  attributes   TEXT NOT NULL DEFAULT '[]',  -- JSON array, e.g. ["\\Sent","\\NoInferiors"]
  uid_validity INTEGER NOT NULL DEFAULT 0,
  last_uid     INTEGER NOT NULL DEFAULT 0,
  last_sync_at DATETIME,
  -- Cached unread count so the sidebar can show badges without IMAP.
  unread_count INTEGER NOT NULL DEFAULT 0,
  -- Whether last_uid holds a filter pass position (last_uid = 0 alone is
  -- both "never baselined" and "baselined on an empty mailbox").
  last_uid_set INTEGER NOT NULL DEFAULT 0,
  UNIQUE(account_id, name)
);

CREATE TABLE outbox (
  id                    TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  account_id            TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  status                TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sending', 'sent', 'failed')),
  mime_raw              BLOB NOT NULL,  -- the bytes delivered (no Bcc header)
  to_addrs              TEXT NOT NULL DEFAULT '[]',  -- JSON array of recipients still to deliver to
  subject               TEXT NOT NULL DEFAULT '',
  error                 TEXT,
  retries               INTEGER NOT NULL DEFAULT 0,
  -- When the next delivery attempt is due.
  next_retry_at         DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  created_at            DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  updated_at            DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  -- Copy stored in the Sent folder; it keeps the Bcc header.
  sent_mime_raw         BLOB,
  -- Follow-up work after delivery, tracked per row so it survives restarts:
  --   sent_copy_pending      1 while the Sent-folder APPEND is still to do
  --   draft_mailbox_id       draft to delete once delivered (NULL = none),
  --                          identified by draft_uid (+ draft_uid_validity,
  --                          0 = unknown) or, when its UID is unknown (server
  --                          without UIDPLUS), by draft_message_id
  --   post_attempts          failed attempts at the follow-up work (bounded)
  sent_copy_pending     INTEGER NOT NULL DEFAULT 0,
  draft_mailbox_id      TEXT,
  draft_uid             INTEGER,
  post_attempts         INTEGER NOT NULL DEFAULT 0,
  draft_uid_validity    INTEGER NOT NULL DEFAULT 0,
  -- Delivery outcome details shown by GET /api/outbox/{id}:
  --   rejected_recipients    JSON array of recipients refused permanently ('' = none)
  --   draft_saved            1 once a permanently failed message is known to be in Drafts
  --   draft_save_pending     1 while that Drafts copy is still to be made
  rejected_recipients   TEXT NOT NULL DEFAULT '',
  draft_saved           INTEGER NOT NULL DEFAULT 0,
  draft_save_pending    INTEGER NOT NULL DEFAULT 0,
  -- The message this one replies to / forwards, flagged \Answered or
  -- $Forwarded after delivery (original_mailbox_id NULL = none).
  --   original_action        'reply' | 'forward'
  --   original_flag_pending  1 while that flag is still to be stored
  original_mailbox_id   TEXT,
  original_uid          INTEGER NOT NULL DEFAULT 0,
  original_uid_validity INTEGER NOT NULL DEFAULT 0,
  original_action       TEXT NOT NULL DEFAULT '',
  original_flag_pending INTEGER NOT NULL DEFAULT 0,
  -- Recipients already delivered to while others were refused temporarily
  -- (JSON array, '' = none); to_addrs then holds only those to retry, so
  -- nobody receives the message twice.
  delivered_to          TEXT NOT NULL DEFAULT '',
  -- When the follow-up work (or, for a failed item, saving it to Drafts) is
  -- due next; it starts with the first delivery, while refused recipients
  -- may still be retried on next_retry_at.
  post_retry_at         DATETIME NOT NULL DEFAULT '1970-01-01T00:00:00Z',
  draft_message_id      TEXT
);

CREATE TABLE mailbox_notification_prefs (
  id              TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  user_id         TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  mailbox_id      TEXT NOT NULL REFERENCES mailboxes(id) ON DELETE CASCADE,
  notify_enabled  INTEGER NOT NULL DEFAULT 0,   -- BOOLEAN (0/1)
  desktop_enabled INTEGER NOT NULL DEFAULT 0,   -- BOOLEAN (0/1)
  created_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  updated_at      DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  UNIQUE(user_id, mailbox_id)
);

CREATE TABLE signatures (
  id         TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  body       TEXT NOT NULL DEFAULT '',
  is_default INTEGER NOT NULL DEFAULT 0,  -- BOOLEAN (0/1)
  created_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  updated_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

-- A filter whose target mailbox disappears from the server is disabled and
-- keeps its settings (target_mailbox_id becomes NULL).
CREATE TABLE mail_filters (
  id                TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  user_id           TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  account_id        TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  name              TEXT NOT NULL,
  enabled           INTEGER NOT NULL DEFAULT 1,
  match_mode        TEXT NOT NULL DEFAULT 'all' CHECK (match_mode IN ('all', 'any')),
  target_mailbox_id TEXT REFERENCES mailboxes(id) ON DELETE SET NULL,
  sort_order        INTEGER NOT NULL DEFAULT 0,
  created_at        DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  updated_at        DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE mail_filter_conditions (
  id          TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  filter_id   TEXT NOT NULL REFERENCES mail_filters(id) ON DELETE CASCADE,
  field       TEXT NOT NULL CHECK (field IN ('from', 'to', 'subject', 'header', 'mailbox')),
  header_name TEXT NOT NULL DEFAULT '',
  value       TEXT NOT NULL,
  sort_order  INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX idx_mail_filters_user ON mail_filters(user_id, sort_order, created_at);
CREATE INDEX idx_mail_filters_account_enabled ON mail_filters(account_id, enabled, sort_order);
CREATE INDEX idx_mail_filter_conditions_filter ON mail_filter_conditions(filter_id, sort_order);

-- Instance-wide key/value settings.
CREATE TABLE app_settings (
  key        TEXT PRIMARY KEY,
  value      TEXT NOT NULL,
  updated_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

-- +goose Down

DROP TABLE IF EXISTS app_settings;
DROP TABLE IF EXISTS mail_filter_conditions;
DROP TABLE IF EXISTS mail_filters;
DROP TABLE IF EXISTS signatures;
DROP TABLE IF EXISTS mailbox_notification_prefs;
DROP TABLE IF EXISTS outbox;
DROP TABLE IF EXISTS mailboxes;
DROP TABLE IF EXISTS accounts;
DROP TABLE IF EXISTS users;
