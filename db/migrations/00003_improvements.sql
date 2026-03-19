-- +goose Up

-- Separate sender name (shown in From: header) from display_name (account label in UI)
ALTER TABLE accounts ADD COLUMN sender_name TEXT NOT NULL DEFAULT '';

-- Populate sender_name from display_name for existing accounts
UPDATE accounts SET sender_name = display_name WHERE sender_name = '';

-- Cache unread count per mailbox so the sidebar can show badges without IMAP
ALTER TABLE mailboxes ADD COLUMN unread_count INTEGER NOT NULL DEFAULT 0;

-- +goose Down
-- SQLite does not support DROP COLUMN; these columns are left in place on rollback.
