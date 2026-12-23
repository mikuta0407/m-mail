-- +goose Up

-- Files attached in a compose window, kept until the message is sent (or
-- they were not used for a while). Drafts hold their own copy.
CREATE TABLE attachments (
  id           TEXT PRIMARY KEY DEFAULT (lower(hex(randomblob(16)))),
  user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  filename     TEXT NOT NULL,
  content_type TEXT NOT NULL,
  size         INTEGER NOT NULL,
  last_used_at INTEGER NOT NULL,  -- Unix time of the upload or last draft save
  data         BLOB NOT NULL
);

CREATE INDEX idx_attachments_user ON attachments(user_id);

-- +goose Down

DROP TABLE IF EXISTS attachments;
