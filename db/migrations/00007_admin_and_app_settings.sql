-- +goose Up

-- Admin flag: admins can toggle instance-wide settings (e.g. registration).
ALTER TABLE users ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0;  -- BOOLEAN (0/1)

-- Promote the oldest existing user so upgraded instances have an admin.
UPDATE users SET is_admin = 1
WHERE id = (SELECT id FROM users ORDER BY created_at ASC, rowid ASC LIMIT 1);

-- Instance-wide key/value settings.
CREATE TABLE app_settings (
  key        TEXT PRIMARY KEY,
  value      TEXT NOT NULL,
  updated_at DATETIME NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

-- +goose Down

DROP TABLE IF EXISTS app_settings;
-- SQLite does not support DROP COLUMN; is_admin is left in place on rollback.
