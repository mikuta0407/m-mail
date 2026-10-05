-- +goose Up

-- A filter whose target mailbox disappears from the server is disabled and
-- keeps its settings (target_mailbox_id becomes NULL) instead of being
-- cascade-deleted with the mailbox row. SQLite cannot change a constraint in
-- place, so both filter tables are rebuilt. The new tables are created
-- under temporary names and the old ones dropped children first, so that
-- with foreign_keys on no ON DELETE CASCADE fires on the copied rows;
-- RENAME then rewrites the conditions' REFERENCES to the final name.

CREATE TABLE mail_filters_new (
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

CREATE TABLE mail_filter_conditions_new (
  id          TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(4))) || '-' || lower(hex(randomblob(2))) || '-4' || substr(lower(hex(randomblob(2))),2) || '-' || substr('89ab',abs(random()) % 4 + 1, 1) || substr(lower(hex(randomblob(2))),2) || '-' || lower(hex(randomblob(6)))),
  filter_id   TEXT NOT NULL REFERENCES mail_filters_new(id) ON DELETE CASCADE,
  field       TEXT NOT NULL CHECK (field IN ('from', 'to', 'subject', 'header', 'mailbox')),
  header_name TEXT NOT NULL DEFAULT '',
  value       TEXT NOT NULL,
  sort_order  INTEGER NOT NULL DEFAULT 0
);

INSERT INTO mail_filters_new (id, user_id, account_id, name, enabled, match_mode, target_mailbox_id, sort_order, created_at, updated_at)
  SELECT id, user_id, account_id, name, enabled, match_mode, target_mailbox_id, sort_order, created_at, updated_at FROM mail_filters;
INSERT INTO mail_filter_conditions_new (id, filter_id, field, header_name, value, sort_order)
  SELECT id, filter_id, field, header_name, value, sort_order FROM mail_filter_conditions;

DROP TABLE mail_filter_conditions;
DROP TABLE mail_filters;
ALTER TABLE mail_filters_new RENAME TO mail_filters;
ALTER TABLE mail_filter_conditions_new RENAME TO mail_filter_conditions;

CREATE INDEX idx_mail_filters_user ON mail_filters(user_id, sort_order, created_at);
CREATE INDEX idx_mail_filters_account_enabled ON mail_filters(account_id, enabled, sort_order);
CREATE INDEX idx_mail_filter_conditions_filter ON mail_filter_conditions(filter_id, sort_order);

-- +goose Down

-- Filters without a target cannot be represented by the old schema.
DELETE FROM mail_filters WHERE target_mailbox_id IS NULL;
