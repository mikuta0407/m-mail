-- +goose Up

-- Delivery outcome details shown by GET /api/outbox/{id}:
--   rejected_recipients    JSON array of recipients the server refused
--                          permanently ('' = none); the others still got it
--   draft_saved            1 once the message is known to be in Drafts after a
--                          permanent failure (copy appended, or the original
--                          draft was still there)
--   draft_save_pending     1 while that Drafts copy is still to be made
-- While status='failed', next_retry_at/post_attempts schedule draft saving.
ALTER TABLE outbox ADD COLUMN rejected_recipients TEXT NOT NULL DEFAULT '';
ALTER TABLE outbox ADD COLUMN draft_saved INTEGER NOT NULL DEFAULT 0;
ALTER TABLE outbox ADD COLUMN draft_save_pending INTEGER NOT NULL DEFAULT 0;

-- The message this one replies to / forwards, flagged \Answered or
-- $Forwarded after delivery (original_mailbox_id NULL = none).
--   original_action        'reply' | 'forward'
--   original_flag_pending  1 while that flag is still to be stored
ALTER TABLE outbox ADD COLUMN original_mailbox_id TEXT;
ALTER TABLE outbox ADD COLUMN original_uid INTEGER NOT NULL DEFAULT 0;
ALTER TABLE outbox ADD COLUMN original_uid_validity INTEGER NOT NULL DEFAULT 0;
ALTER TABLE outbox ADD COLUMN original_action TEXT NOT NULL DEFAULT '';
ALTER TABLE outbox ADD COLUMN original_flag_pending INTEGER NOT NULL DEFAULT 0;

-- +goose Down
-- SQLite does not support DROP COLUMN; the columns are left in place on rollback.
