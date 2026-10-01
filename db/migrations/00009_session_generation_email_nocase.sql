-- +goose Up

-- Bumped on logout to revoke every outstanding session cookie of the user.
ALTER TABLE users ADD COLUMN session_generation INTEGER NOT NULL DEFAULT 0;

-- Emails are compared case-insensitively. Normalise existing rows to
-- trimmed lowercase, except where that would collide with another user
-- (those rows are left as-is; lookups prefer the exact match).
UPDATE users SET email = lower(trim(email))
WHERE email <> lower(trim(email))
  AND NOT EXISTS (
      SELECT 1 FROM users u2
      WHERE u2.id <> users.id AND lower(trim(u2.email)) = lower(trim(users.email))
  );

-- Not UNIQUE: legacy case-only duplicates may exist. New registrations are
-- normalised, so the existing UNIQUE(email) prevents new duplicates.
CREATE INDEX idx_users_email_nocase ON users (email COLLATE NOCASE);

-- +goose Down

DROP INDEX IF EXISTS idx_users_email_nocase;
-- SQLite does not support DROP COLUMN; session_generation is left in place.
