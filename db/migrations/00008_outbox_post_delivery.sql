-- +goose Up

-- Work that must happen after a successful SMTP delivery, tracked per row so
-- it survives restarts and is retried instead of dropped:
--   sent_copy_pending      1 while the Sent-folder APPEND is still to do
--   draft_mailbox_id/uid   draft to delete once delivered (NULL = none)
--   post_attempts          failed attempts at the above (bounded)
-- While status='sent', next_retry_at schedules the next post-delivery attempt.
ALTER TABLE outbox ADD COLUMN sent_copy_pending INTEGER NOT NULL DEFAULT 0;
ALTER TABLE outbox ADD COLUMN draft_mailbox_id TEXT;
ALTER TABLE outbox ADD COLUMN draft_uid INTEGER;
ALTER TABLE outbox ADD COLUMN post_attempts INTEGER NOT NULL DEFAULT 0;

-- +goose Down
-- SQLite does not support DROP COLUMN; the columns are left in place on rollback.
