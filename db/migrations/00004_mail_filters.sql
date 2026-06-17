-- +goose Up

CREATE TABLE mail_filters (
  id                TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  user_id           TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  account_id        TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  name              TEXT NOT NULL,
  enabled           INTEGER NOT NULL DEFAULT 1,
  match_mode        TEXT NOT NULL DEFAULT 'all' CHECK (match_mode IN ('all', 'any')),
  target_mailbox_id TEXT NOT NULL REFERENCES mailboxes(id) ON DELETE CASCADE,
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

-- +goose Down

DROP TABLE IF EXISTS mail_filter_conditions;
DROP TABLE IF EXISTS mail_filters;