-- +goose Up

-- Address used in the From: header and SMTP MAIL FROM. Empty = fall back to username.
ALTER TABLE accounts ADD COLUMN email_address TEXT NOT NULL DEFAULT '';
UPDATE accounts SET email_address = username WHERE email_address = '' AND username LIKE '%@%';

-- +goose Down
-- SQLite does not support DROP COLUMN; the column is left in place on rollback.
