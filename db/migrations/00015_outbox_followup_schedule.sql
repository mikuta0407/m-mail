-- +goose Up

-- The follow-up work after delivery (Sent copy, draft deletion, flagging
-- the original) starts as soon as the message has been delivered to some
-- recipients, while others refused temporarily are still being retried
-- (delivered_to != ''). It then needs a schedule of its own:
--   post_retry_at     when the follow-up work (or, for a failed item,
--                     saving it to Drafts) is due next; next_retry_at only
--                     schedules delivery attempts
--   draft_message_id  Message-ID of the draft to delete when its UID is
--                     unknown (server without UIDPLUS; draft_uid NULL)
ALTER TABLE outbox ADD COLUMN post_retry_at DATETIME NOT NULL DEFAULT '1970-01-01T00:00:00Z';
ALTER TABLE outbox ADD COLUMN draft_message_id TEXT;
UPDATE outbox SET post_retry_at = next_retry_at WHERE status IN ('sent', 'failed');
-- A draft is now recorded by draft_mailbox_id (with draft_uid or
-- draft_message_id); clear leftovers without either.
UPDATE outbox SET draft_mailbox_id = NULL WHERE draft_uid IS NULL;
-- Items partially delivered before this change still owe the follow-up
-- work; it runs now instead of after the remaining recipients.
UPDATE outbox SET sent_copy_pending = 1, post_attempts = 0,
       original_flag_pending = CASE WHEN original_mailbox_id IS NOT NULL AND original_uid > 0 THEN 1 ELSE 0 END
 WHERE status IN ('pending', 'sending') AND delivered_to != '';

-- +goose Down
-- SQLite does not support DROP COLUMN; the columns are left in place on rollback.
