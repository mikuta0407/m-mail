-- +goose Up

-- Recipients the message has already been delivered to while others were
-- refused temporarily (4xx on RCPT TO, e.g. greylisting): JSON array, '' =
-- none. to_addrs then holds only the recipients still to be retried, so a
-- retry never sends the message twice to anyone. Once some recipients got
-- it, a final failure for the rest marks the item 'sent' with those listed
-- in rejected_recipients rather than 'failed'.
ALTER TABLE outbox ADD COLUMN delivered_to TEXT NOT NULL DEFAULT '';

-- +goose Down
-- SQLite does not support DROP COLUMN; the column is left in place on rollback.
