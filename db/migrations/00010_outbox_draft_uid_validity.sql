-- +goose Up

-- UIDVALIDITY of the draft mailbox when the draft UID was recorded. The
-- draft is only deleted after delivery while the mailbox still has it, so a
-- renumbered mailbox never loses an unrelated message. 0 = unknown.
ALTER TABLE outbox ADD COLUMN draft_uid_validity INTEGER NOT NULL DEFAULT 0;

-- +goose Down
-- SQLite does not support DROP COLUMN; the column is left in place on rollback.
