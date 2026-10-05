package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type OutboxItem struct {
	ID          string    `json:"id"`
	AccountID   string    `json:"account_id"`
	Status      string    `json:"status"` // pending | sending | sent | failed
	MimeRaw     []byte    `json:"-"`      // bytes delivered via SMTP (no Bcc header)
	SentMimeRaw []byte    `json:"-"`      // copy for the Sent folder (keeps Bcc); nil = use MimeRaw
	ToAddrs     []string  `json:"to_addrs"`
	Subject     string    `json:"subject"`
	Error       string    `json:"error,omitempty"`
	Retries     int       `json:"retries"`
	NextRetryAt time.Time `json:"next_retry_at"`
	CreatedAt   time.Time `json:"created_at"`

	// Post-delivery work (see migration 00008).
	SentCopyPending bool   `json:"-"` // Sent-folder APPEND still to do
	DraftMailboxID  string `json:"-"` // draft to delete after delivery ("" = none)
	DraftUID        uint32 `json:"-"`
	// DraftUIDValidity is the UIDVALIDITY DraftUID belongs to (0 = unknown).
	DraftUIDValidity uint32 `json:"-"`
	PostAttempts     int    `json:"-"`
}

// outboxColumns is the column list read by scanOutbox.
const outboxColumns = `id, account_id, status, mime_raw, sent_mime_raw, to_addrs, subject, error, retries, next_retry_at, created_at,
		sent_copy_pending, draft_mailbox_id, draft_uid, draft_uid_validity, post_attempts`

// CreateOutboxItem queues a message. sentMimeRaw is the copy appended to the
// Sent folder after delivery; pass nil to reuse mimeRaw.
func (db *DB) CreateOutboxItem(ctx context.Context, accountID string, mimeRaw, sentMimeRaw []byte, toAddrs []string, subject string) (OutboxItem, error) {
	return db.CreateOutboxItemWithDraft(ctx, accountID, mimeRaw, sentMimeRaw, toAddrs, subject, "", 0, 0)
}

// CreateOutboxItemWithDraft is CreateOutboxItem that also records a draft
// (mailbox ID + UID, and the UIDVALIDITY the UID belongs to, 0 if unknown)
// to delete once the message has been delivered. Pass draftMailboxID "" for
// none. The caller must have verified that the draft mailbox belongs to the
// account.
func (db *DB) CreateOutboxItemWithDraft(ctx context.Context, accountID string, mimeRaw, sentMimeRaw []byte, toAddrs []string, subject, draftMailboxID string, draftUID, draftUIDValidity uint32) (OutboxItem, error) {
	toJSON, err := json.Marshal(toAddrs)
	if err != nil {
		return OutboxItem{}, fmt.Errorf("marshal to_addrs: %w", err)
	}
	var draftMB, draftU any // NULL unless a draft is given
	if draftMailboxID != "" && draftUID > 0 {
		draftMB, draftU = draftMailboxID, int64(draftUID)
	}
	row := db.QueryRowContext(ctx, `
		INSERT INTO outbox (account_id, mime_raw, sent_mime_raw, to_addrs, subject, draft_mailbox_id, draft_uid, draft_uid_validity)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING `+outboxColumns,
		accountID, mimeRaw, sentMimeRaw, string(toJSON), subject, draftMB, draftU, int64(draftUIDValidity),
	)
	return scanOutboxItem(row)
}

func (db *DB) GetOutboxItem(ctx context.Context, userID, id string) (OutboxItem, error) {
	row := db.QueryRowContext(ctx, `
		SELECT o.id, o.account_id, o.status, o.mime_raw, o.sent_mime_raw, o.to_addrs, o.subject, o.error, o.retries, o.next_retry_at, o.created_at,
		       o.sent_copy_pending, o.draft_mailbox_id, o.draft_uid, o.draft_uid_validity, o.post_attempts
		FROM outbox o
		JOIN accounts a ON a.id = o.account_id
		WHERE o.id = ? AND a.user_id = ?`,
		id, userID,
	)
	item, err := scanOutboxItem(row)
	if errors.Is(err, sql.ErrNoRows) {
		return OutboxItem{}, ErrNotFound
	}
	return item, err
}

// GetPendingOutboxItems returns up to 10 items ready to send.
func (db *DB) GetPendingOutboxItems(ctx context.Context) ([]OutboxItem, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT `+outboxColumns+`
		FROM outbox
		WHERE status = 'pending' AND next_retry_at <= strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		ORDER BY created_at ASC
		LIMIT 10`,
	)
	if err != nil {
		return nil, fmt.Errorf("get pending: %w", err)
	}
	return collectOutboxRows(rows)
}

// ResetStuckOutboxItems puts items left in 'sending' (e.g. by a crash or
// kill mid-delivery) back to 'pending' so they are retried. Must only be
// called at startup, before the outbox worker begins.
func (db *DB) ResetStuckOutboxItems(ctx context.Context) (int64, error) {
	res, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='pending', updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE status='sending'`,
	)
	if err != nil {
		return 0, fmt.Errorf("reset stuck outbox items: %w", err)
	}
	return res.RowsAffected()
}

// MarkOutboxSending claims a pending item. It returns false if the item was
// not pending anymore (already claimed elsewhere).
func (db *DB) MarkOutboxSending(ctx context.Context, id string) (bool, error) {
	res, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='sending', updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=? AND status='pending'`,
		id,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (db *DB) MarkOutboxSent(ctx context.Context, id string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='sent', updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		id,
	)
	return err
}

// MarkOutboxDelivered records a successful SMTP delivery: status becomes
// 'sent' (so the message is never re-sent) and the post-delivery work (Sent
// copy if sentCopy, draft deletion if one was recorded) becomes due at postAt.
func (db *DB) MarkOutboxDelivered(ctx context.Context, id string, sentCopy bool, postAt time.Time) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='sent', sent_copy_pending=?, post_attempts=0, next_retry_at=?,
		        updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		sentCopy, formatOutboxTime(postAt), id,
	)
	return err
}

func (db *DB) MarkOutboxFailed(ctx context.Context, id, errMsg string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='failed', error=?, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		errMsg, id,
	)
	return err
}

func (db *DB) ScheduleOutboxRetry(ctx context.Context, id string, retries int, nextRetry time.Time) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='pending', retries=?, next_retry_at=?, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		retries, formatOutboxTime(nextRetry), id,
	)
	return err
}

// GetPostDeliveryOutboxItems returns up to 10 delivered items whose Sent copy
// or draft deletion is still pending, due, and below maxAttempts.
func (db *DB) GetPostDeliveryOutboxItems(ctx context.Context, maxAttempts int) ([]OutboxItem, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT `+outboxColumns+`
		FROM outbox
		WHERE status = 'sent'
		  AND (sent_copy_pending = 1 OR draft_uid IS NOT NULL)
		  AND post_attempts < ?
		  AND next_retry_at <= strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		ORDER BY created_at ASC
		LIMIT 10`,
		maxAttempts,
	)
	if err != nil {
		return nil, fmt.Errorf("get post-delivery: %w", err)
	}
	return collectOutboxRows(rows)
}

// ClaimOutboxPostDelivery pushes next_retry_at of a due delivered item to
// until, so no other attempt picks it up meanwhile. Returns false if the
// item was not due.
func (db *DB) ClaimOutboxPostDelivery(ctx context.Context, id string, until time.Time) (bool, error) {
	res, err := db.ExecContext(ctx,
		`UPDATE outbox SET next_retry_at=? WHERE id=? AND status='sent'
		   AND next_retry_at <= strftime('%Y-%m-%dT%H:%M:%SZ','now')`,
		formatOutboxTime(until), id,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// CompleteOutboxSentCopy records that the Sent-folder copy has been stored.
func (db *DB) CompleteOutboxSentCopy(ctx context.Context, id string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET sent_copy_pending=0, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		id,
	)
	return err
}

// CompleteOutboxDraftDeletion records that the draft no longer needs deleting.
func (db *DB) CompleteOutboxDraftDeletion(ctx context.Context, id string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET draft_mailbox_id=NULL, draft_uid=NULL, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		id,
	)
	return err
}

// ScheduleOutboxPostRetry records a failed post-delivery attempt.
func (db *DB) ScheduleOutboxPostRetry(ctx context.Context, id string, attempts int, next time.Time) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET post_attempts=?, next_retry_at=?, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		attempts, formatOutboxTime(next), id,
	)
	return err
}

func formatOutboxTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

func collectOutboxRows(rows *sql.Rows) ([]OutboxItem, error) {
	defer rows.Close()
	var items []OutboxItem
	for rows.Next() {
		item, err := scanOutboxItemRow(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// outboxScanner is implemented by *sql.Row and *sql.Rows.
type outboxScanner interface {
	Scan(dest ...any) error
}

func scanOutboxItem(row *sql.Row) (OutboxItem, error) {
	return scanOutbox(row)
}

func scanOutboxItemRow(rows *sql.Rows) (OutboxItem, error) {
	return scanOutbox(rows)
}

func scanOutbox(sc outboxScanner) (OutboxItem, error) {
	var item OutboxItem
	var errMsg, draftMB sql.NullString
	var draftUID sql.NullInt64
	var draftUIDValidity int64
	var toJSON string
	err := sc.Scan(
		&item.ID, &item.AccountID, &item.Status, &item.MimeRaw, &item.SentMimeRaw, &toJSON,
		&item.Subject, &errMsg, &item.Retries, &item.NextRetryAt, &item.CreatedAt,
		&item.SentCopyPending, &draftMB, &draftUID, &draftUIDValidity, &item.PostAttempts,
	)
	if err != nil {
		return OutboxItem{}, fmt.Errorf("scan outbox: %w", err)
	}
	if errMsg.Valid {
		item.Error = errMsg.String
	}
	if draftMB.Valid && draftUID.Valid {
		item.DraftMailboxID = draftMB.String
		item.DraftUID = uint32(draftUID.Int64)
		item.DraftUIDValidity = uint32(draftUIDValidity)
	}
	if err := json.Unmarshal([]byte(toJSON), &item.ToAddrs); err != nil {
		item.ToAddrs = []string{}
	}
	return item, nil
}
