-- +goose Up

CREATE TABLE users (
  id          TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  email       TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  created_at  DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  updated_at  DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE TABLE accounts (
  id               TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  user_id          TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  display_name     TEXT NOT NULL DEFAULT '',
  imap_host        TEXT NOT NULL,
  imap_port        INTEGER NOT NULL,
  imap_tls         TEXT NOT NULL CHECK (imap_tls IN ('tls', 'starttls', 'none')),
  smtp_host        TEXT NOT NULL,
  smtp_port        INTEGER NOT NULL,
  smtp_tls         TEXT NOT NULL CHECK (smtp_tls IN ('tls', 'starttls', 'none')),
  username         TEXT NOT NULL,
  secret_encrypted BLOB NOT NULL,
  created_at       DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  updated_at       DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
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
  UNIQUE(account_id, name)
);

CREATE TABLE outbox (
  id            TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  account_id    TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  status        TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sending', 'sent', 'failed')),
  mime_raw      BLOB NOT NULL,
  to_addrs      TEXT NOT NULL DEFAULT '[]',  -- JSON array
  subject       TEXT NOT NULL DEFAULT '',
  error         TEXT,
  retries       INTEGER NOT NULL DEFAULT 0,
  next_retry_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  created_at    DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
  updated_at    DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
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

-- +goose Down

DROP TABLE IF EXISTS mailbox_notification_prefs;
DROP TABLE IF EXISTS outbox;
DROP TABLE IF EXISTS mailboxes;
DROP TABLE IF EXISTS accounts;
DROP TABLE IF EXISTS users;
