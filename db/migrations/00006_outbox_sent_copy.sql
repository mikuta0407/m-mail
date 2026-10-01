-- +goose Up

-- Copy of the message stored in the Sent folder. It keeps the Bcc header,
-- which must be stripped from mime_raw (the bytes actually delivered).
ALTER TABLE outbox ADD COLUMN sent_mime_raw BLOB;

-- +goose Down
-- SQLite does not support DROP COLUMN; the column is left in place on rollback.
