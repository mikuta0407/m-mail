-- +goose Up

-- Whether last_uid holds a filter pass position. last_uid = 0 alone is
-- ambiguous: it is both "never baselined" and "baselined on an empty
-- mailbox", and treating the latter as the former swallowed the first
-- message delivered to an empty source mailbox. Existing non-zero positions
-- are real; rows at 0 stay unset and are baselined at the mailbox end on the
-- next pass, which is what happened for them before.
ALTER TABLE mailboxes ADD COLUMN last_uid_set INTEGER NOT NULL DEFAULT 0;
UPDATE mailboxes SET last_uid_set = 1 WHERE last_uid > 0;

-- +goose Down
-- SQLite does not support DROP COLUMN; last_uid_set is left in place.
