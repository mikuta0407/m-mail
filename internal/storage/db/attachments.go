package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Attachment is a file attached in a compose window.
type Attachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Data        []byte `json:"-"`
}

// ErrAttachmentQuota means the user has too much data in unsent attachments.
var ErrAttachmentQuota = errors.New("attachment quota exceeded")

// CreateAttachments stores files for the user (all or none) and returns
// them with their IDs. quota bounds the total size of the user's
// attachments.
func (db *DB) CreateAttachments(ctx context.Context, userID string, files []Attachment, quota int64) ([]Attachment, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	var used int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0) FROM attachments WHERE user_id = ?`, userID).Scan(&used); err != nil {
		return nil, fmt.Errorf("attachment usage: %w", err)
	}
	now := time.Now().Unix()
	out := make([]Attachment, 0, len(files))
	for _, f := range files {
		f.Size = int64(len(f.Data))
		if used += f.Size; used > quota {
			return nil, ErrAttachmentQuota
		}
		if f.Data == nil {
			f.Data = []byte{} // NULL is not allowed; empty files are
		}
		err := tx.QueryRowContext(ctx, `
			INSERT INTO attachments (user_id, filename, content_type, size, last_used_at, data)
			VALUES (?, ?, ?, ?, ?, ?) RETURNING id`,
			userID, f.Filename, f.ContentType, f.Size, now, f.Data).Scan(&f.ID)
		if err != nil {
			return nil, fmt.Errorf("insert attachment: %w", err)
		}
		f.Data = nil
		out = append(out, f)
	}
	return out, tx.Commit()
}

// UseAttachments returns the user's attachments ids with their data, in
// that order, and marks them used. ErrNotFound if one does not exist (any
// more).
func (db *DB) UseAttachments(ctx context.Context, userID string, ids []string) ([]Attachment, error) {
	out := make([]Attachment, 0, len(ids))
	for _, id := range ids {
		var a Attachment
		err := db.QueryRowContext(ctx, `
			UPDATE attachments SET last_used_at = ? WHERE id = ? AND user_id = ?
			RETURNING id, filename, content_type, size, data`,
			time.Now().Unix(), id, userID).Scan(&a.ID, &a.Filename, &a.ContentType, &a.Size, &a.Data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("get attachment: %w", err)
		}
		out = append(out, a)
	}
	return out, nil
}

// DeleteAttachments deletes the user's attachments ids; missing ones are
// ignored.
func (db *DB) DeleteAttachments(ctx context.Context, userID string, ids []string) error {
	for _, id := range ids {
		if _, err := db.ExecContext(ctx, `DELETE FROM attachments WHERE id = ? AND user_id = ?`, id, userID); err != nil {
			return fmt.Errorf("delete attachment: %w", err)
		}
	}
	return nil
}

// DeleteUnusedAttachments deletes attachments last used before t.
func (db *DB) DeleteUnusedAttachments(ctx context.Context, t time.Time) (int64, error) {
	res, err := db.ExecContext(ctx, `DELETE FROM attachments WHERE last_used_at < ?`, t.Unix())
	if err != nil {
		return 0, fmt.Errorf("delete unused attachments: %w", err)
	}
	return res.RowsAffected()
}
