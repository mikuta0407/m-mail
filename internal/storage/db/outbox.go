package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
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
	// DraftUID is 0 if unknown (server without UIDPLUS): the draft is then
	// found by DraftMessageID.
	DraftUID       uint32 `json:"-"`
	DraftMessageID string `json:"-"`
	// DraftUIDValidity is the UIDVALIDITY DraftUID belongs to (0 = unknown).
	DraftUIDValidity uint32 `json:"-"`
	PostAttempts     int    `json:"-"`

	// Delivery outcome (see migration 00012).
	// RejectedRecipients were refused permanently by the server; the
	// message was still delivered to the other recipients. Never nil.
	RejectedRecipients []string `json:"rejected_recipients"`
	// DraftSaved: after a permanent failure the message is in the Drafts
	// mailbox (a copy was appended, or the original draft was kept).
	DraftSaved       bool `json:"draft_saved"`
	DraftSavePending bool `json:"-"` // Drafts copy after a failure still to do

	// Original is the message replied to / forwarded (MailboxID "" = none);
	// OriginalFlagPending while its \Answered / $Forwarded flag is still to
	// be stored after delivery.
	Original            OutboxOriginal `json:"-"`
	OriginalFlagPending bool           `json:"-"`

	// DeliveredTo lists recipients that already accepted the message while
	// others were refused temporarily; ToAddrs then holds only those still
	// to be retried (see migration 00014). Never nil. The follow-up work
	// is started when it is first set (see migration 00015).
	DeliveredTo []string `json:"-"`
}

// Delivered reports whether the message has reached some recipients: it
// is 'sent', or partially delivered while others are still being retried.
func (i OutboxItem) Delivered() bool {
	return i.Status == "sent" || len(i.DeliveredTo) > 0
}

// FollowUpDone reports whether the work after the outcome is over: for a
// delivered message the Sent copy, draft deletion and flagging of the
// original; for a failed one saving it to Drafts (and deleting the draft
// that copy supersedes). False while the outcome is not known yet.
func (i OutboxItem) FollowUpDone() bool {
	switch {
	case i.Status == "failed":
		return !i.DraftSavePending && !(i.DraftSaved && i.DraftMailboxID != "")
	case i.Delivered():
		return !i.SentCopyPending && i.DraftMailboxID == "" && !i.OriginalFlagPending
	}
	return false
}

// Original actions recorded with an outbox item.
const (
	OriginalActionReply   = "reply"
	OriginalActionForward = "forward"
)

// OutboxOriginal identifies the message an outgoing one replies to or
// forwards.
type OutboxOriginal struct {
	MailboxID   string
	UID         uint32
	UIDValidity uint32 // 0 = unknown
	Action      string // OriginalActionReply | OriginalActionForward
}

// OriginalHeader is the header a draft (or a failed message saved to
// Drafts) records its original in, so sending it later still flags that
// message. Its value is OutboxOriginal.HeaderValue. It is never part of a
// message that is sent.
const OriginalHeader = "X-MMail-Original"

// HeaderValue renders o for OriginalHeader.
func (o OutboxOriginal) HeaderValue() string {
	return fmt.Sprintf("mailbox=%s; uid=%d; uidvalidity=%d; action=%s", o.MailboxID, o.UID, o.UIDValidity, o.Action)
}

// ParseOutboxOriginal parses an OriginalHeader value; ok is false if it is
// malformed. The caller must still check that the mailbox is the user's.
func ParseOutboxOriginal(v string) (o OutboxOriginal, ok bool) {
	for _, field := range strings.Split(v, ";") {
		key, val, found := strings.Cut(strings.TrimSpace(field), "=")
		if !found {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "mailbox":
			o.MailboxID = val
		case "uid":
			n, err := strconv.ParseUint(val, 10, 32)
			if err != nil {
				return OutboxOriginal{}, false
			}
			o.UID = uint32(n)
		case "uidvalidity":
			n, err := strconv.ParseUint(val, 10, 32)
			if err != nil {
				return OutboxOriginal{}, false
			}
			o.UIDValidity = uint32(n)
		case "action":
			o.Action = val
		}
	}
	if o.MailboxID == "" || o.UID == 0 || strings.ContainsAny(o.MailboxID, " \t\r\n") ||
		(o.Action != OriginalActionReply && o.Action != OriginalActionForward) {
		return OutboxOriginal{}, false
	}
	return o, true
}

// outboxColumns is the column list read by scanOutbox.
const outboxColumns = `id, account_id, status, mime_raw, sent_mime_raw, to_addrs, subject, error, retries, next_retry_at, created_at,
		sent_copy_pending, draft_mailbox_id, draft_uid, draft_uid_validity, draft_message_id, post_attempts,
		rejected_recipients, draft_saved, draft_save_pending,
		original_mailbox_id, original_uid, original_uid_validity, original_action, original_flag_pending,
		delivered_to`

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
	return db.CreateOutbox(ctx, CreateOutboxParams{
		AccountID: accountID, MimeRaw: mimeRaw, SentMimeRaw: sentMimeRaw, ToAddrs: toAddrs, Subject: subject,
		DraftMailboxID: draftMailboxID, DraftUID: draftUID, DraftUIDValidity: draftUIDValidity,
	})
}

// CreateOutboxParams describes a message to queue.
type CreateOutboxParams struct {
	AccountID   string
	MimeRaw     []byte // delivered via SMTP
	SentMimeRaw []byte // Sent-folder copy; nil = MimeRaw
	ToAddrs     []string
	Subject     string
	// Draft to delete once delivered ("" = none); the caller must have
	// verified that the mailbox belongs to the account.
	DraftMailboxID   string
	DraftUID         uint32
	DraftUIDValidity uint32
	// DraftMessageID finds the draft when DraftUID is 0 (unknown).
	DraftMessageID string
	// Original to flag once delivered (MailboxID "" = none); the caller must
	// have verified that the mailbox belongs to the account.
	Original OutboxOriginal
}

// CreateOutbox queues a message.
func (db *DB) CreateOutbox(ctx context.Context, p CreateOutboxParams) (OutboxItem, error) {
	toJSON, err := json.Marshal(p.ToAddrs)
	if err != nil {
		return OutboxItem{}, fmt.Errorf("marshal to_addrs: %w", err)
	}
	var draftMB, draftU, draftMsgID any // NULL unless a draft is given
	if p.DraftMailboxID != "" && p.DraftUID > 0 {
		draftMB, draftU = p.DraftMailboxID, int64(p.DraftUID)
	} else if p.DraftMailboxID != "" && p.DraftMessageID != "" {
		draftMB, draftMsgID = p.DraftMailboxID, p.DraftMessageID
	}
	var origMB any // NULL unless an original is given
	var orig OutboxOriginal
	if p.Original.MailboxID != "" && p.Original.UID > 0 &&
		(p.Original.Action == OriginalActionReply || p.Original.Action == OriginalActionForward) {
		orig = p.Original
		origMB = orig.MailboxID
	}
	row := db.QueryRowContext(ctx, `
		INSERT INTO outbox (account_id, mime_raw, sent_mime_raw, to_addrs, subject, draft_mailbox_id, draft_uid, draft_uid_validity,
		                    draft_message_id, original_mailbox_id, original_uid, original_uid_validity, original_action)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		RETURNING `+outboxColumns,
		p.AccountID, p.MimeRaw, p.SentMimeRaw, string(toJSON), p.Subject, draftMB, draftU, int64(p.DraftUIDValidity), draftMsgID,
		origMB, int64(orig.UID), int64(orig.UIDValidity), orig.Action,
	)
	return scanOutboxItem(row)
}

func (db *DB) GetOutboxItem(ctx context.Context, userID, id string) (OutboxItem, error) {
	row := db.QueryRowContext(ctx, `
		SELECT `+prefixedOutboxColumns("o.")+`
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
// copy if sentCopy, draft deletion if one was recorded, flagging the
// original if one was recorded) becomes due at postAt. rejected lists the
// recipients the server refused (nil = none); the error of earlier
// attempts is cleared. If the item was partially delivered before
// (delivered_to set), that work was started then and is left as it is.
func (db *DB) MarkOutboxDelivered(ctx context.Context, id string, sentCopy bool, postAt time.Time, rejected []string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='sent', error=NULL, rejected_recipients=?,
		        sent_copy_pending = CASE WHEN delivered_to != '' THEN sent_copy_pending ELSE ? END,
		        post_attempts = CASE WHEN delivered_to != '' THEN post_attempts ELSE 0 END,
		        post_retry_at = CASE WHEN delivered_to != '' THEN post_retry_at ELSE ? END,
		        original_flag_pending = CASE WHEN delivered_to != '' THEN original_flag_pending
		                                     WHEN original_mailbox_id IS NOT NULL AND original_uid > 0 THEN 1 ELSE 0 END,
		        updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		encodeRecipients(rejected), sentCopy, formatOutboxTime(postAt), id,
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

// MarkOutboxFailedSavingDraft is MarkOutboxFailed that also records the
// rejected recipients and, if saveDraft, schedules storing a copy of the
// message in the Drafts mailbox at saveAt (so its content is not lost).
func (db *DB) MarkOutboxFailedSavingDraft(ctx context.Context, id, errMsg string, rejected []string, saveDraft bool, saveAt time.Time) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='failed', error=?, rejected_recipients=?,
		        draft_save_pending=?, post_attempts=0, post_retry_at=?,
		        updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		errMsg, encodeRecipients(rejected), saveDraft, formatOutboxTime(saveAt), id,
	)
	return err
}

// ScheduleOutboxRetry puts an item back to 'pending' for another delivery
// attempt at nextRetry, recording errMsg (the latest failure) so clients
// can show why it is being retried.
func (db *DB) ScheduleOutboxRetry(ctx context.Context, id string, retries int, nextRetry time.Time, errMsg string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET status='pending', retries=?, next_retry_at=?, error=?, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		retries, formatOutboxTime(nextRetry), errMsg, id,
	)
	return err
}

// RequeueOutboxParams describes another delivery attempt of an item.
type RequeueOutboxParams struct {
	Retries   int
	NextRetry time.Time
	Error     string // latest failure, shown to clients
	// ToAddrs are the recipients still to deliver to.
	ToAddrs []string
	// Rejected are the recipients refused permanently so far.
	Rejected []string
	// DeliveredTo are the recipients that already got the message.
	DeliveredTo []string
	// StartPostDelivery: the message has just reached its first recipients;
	// the post-delivery work (as for MarkOutboxDelivered with a Sent copy)
	// becomes due at PostAt while the others are retried.
	StartPostDelivery bool
	PostAt            time.Time
}

// RequeueOutbox puts an item back to 'pending' for another delivery attempt
// at p.NextRetry, also replacing its recipient lists: used when part of the
// recipients were delivered to or refused, so the retry only goes to the
// rest.
func (db *DB) RequeueOutbox(ctx context.Context, id string, p RequeueOutboxParams) error {
	toJSON, err := json.Marshal(p.ToAddrs)
	if err != nil {
		return fmt.Errorf("marshal to_addrs: %w", err)
	}
	_, err = db.ExecContext(ctx,
		`UPDATE outbox SET status='pending', retries=?, next_retry_at=?, error=?, to_addrs=?,
		        rejected_recipients=?, delivered_to=?,
		        sent_copy_pending = CASE WHEN ? THEN 1 ELSE sent_copy_pending END,
		        post_attempts = CASE WHEN ? THEN 0 ELSE post_attempts END,
		        post_retry_at = CASE WHEN ? THEN ? ELSE post_retry_at END,
		        original_flag_pending = CASE WHEN ? THEN (original_mailbox_id IS NOT NULL AND original_uid > 0)
		                                     ELSE original_flag_pending END,
		        updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		p.Retries, formatOutboxTime(p.NextRetry), p.Error, string(toJSON),
		encodeRecipients(p.Rejected), encodeRecipients(p.DeliveredTo),
		p.StartPostDelivery, p.StartPostDelivery, p.StartPostDelivery, formatOutboxTime(p.PostAt), p.StartPostDelivery, id,
	)
	return err
}

// GetPostDeliveryOutboxItems returns up to 10 items with follow-up work that
// is due and below maxAttempts: for delivered items (also partially
// delivered ones still being retried for other recipients) the Sent copy,
// draft deletion or flagging of the original; for failed items saving the
// message to Drafts and then deleting the draft it was composed from.
func (db *DB) GetPostDeliveryOutboxItems(ctx context.Context, maxAttempts int) ([]OutboxItem, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT `+outboxColumns+`
		FROM outbox
		WHERE (((status = 'sent' OR (status IN ('pending', 'sending') AND delivered_to != ''))
		        AND (sent_copy_pending = 1 OR draft_mailbox_id IS NOT NULL OR original_flag_pending = 1))
		    OR (status = 'failed' AND (draft_save_pending = 1 OR (draft_saved = 1 AND draft_mailbox_id IS NOT NULL))))
		  AND post_attempts < ?
		  AND post_retry_at <= strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		ORDER BY created_at ASC
		LIMIT 10`,
		maxAttempts,
	)
	if err != nil {
		return nil, fmt.Errorf("get post-delivery: %w", err)
	}
	return collectOutboxRows(rows)
}

// ClaimOutboxPostDelivery pushes post_retry_at of a due delivered (or
// failed) item to until, so no other attempt picks it up meanwhile. Returns
// false if the item was not due.
func (db *DB) ClaimOutboxPostDelivery(ctx context.Context, id string, until time.Time) (bool, error) {
	res, err := db.ExecContext(ctx,
		`UPDATE outbox SET post_retry_at=? WHERE id=? AND (status IN ('sent', 'failed') OR delivered_to != '')
		   AND post_retry_at <= strftime('%Y-%m-%dT%H:%M:%SZ','now')`,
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
		`UPDATE outbox SET draft_mailbox_id=NULL, draft_uid=NULL, draft_message_id=NULL, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		id,
	)
	return err
}

// CompleteOutboxOriginalFlag records that the original no longer needs
// flagging.
func (db *DB) CompleteOutboxOriginalFlag(ctx context.Context, id string) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET original_flag_pending=0, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		id,
	)
	return err
}

// CompleteOutboxDraftSave records that saving a failed message to Drafts is
// done; saved reports whether the message is now in Drafts.
func (db *DB) CompleteOutboxDraftSave(ctx context.Context, id string, saved bool) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET draft_save_pending=0, draft_saved=?, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		saved, id,
	)
	return err
}

// ScheduleOutboxPostRetry records a failed post-delivery attempt.
func (db *DB) ScheduleOutboxPostRetry(ctx context.Context, id string, attempts int, next time.Time) error {
	_, err := db.ExecContext(ctx,
		`UPDATE outbox SET post_attempts=?, post_retry_at=?, updated_at=strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id=?`,
		attempts, formatOutboxTime(next), id,
	)
	return err
}

// DeleteFinishedOutboxItems deletes items whose work is over and that were
// last updated before cutoff, so message contents are not kept forever:
// delivered items without pending follow-up work, failed items whose
// content was saved to Drafts (or could not be), and items whose follow-up
// work was given up (post_attempts >= maxAttempts). Pending and sending
// items are never deleted. Returns the number of deleted items.
func (db *DB) DeleteFinishedOutboxItems(ctx context.Context, cutoff time.Time, maxAttempts int) (int64, error) {
	res, err := db.ExecContext(ctx, `
		DELETE FROM outbox
		WHERE updated_at < ?
		  AND ((status = 'sent' AND ((sent_copy_pending = 0 AND draft_mailbox_id IS NULL AND original_flag_pending = 0)
		                             OR post_attempts >= ?))
		    OR (status = 'failed' AND ((draft_save_pending = 0 AND (draft_mailbox_id IS NULL OR draft_saved = 0))
		                             OR post_attempts >= ?)))`,
		formatOutboxTime(cutoff), maxAttempts, maxAttempts,
	)
	if err != nil {
		return 0, fmt.Errorf("delete finished outbox items: %w", err)
	}
	return res.RowsAffected()
}

// prefixedOutboxColumns returns outboxColumns qualified with prefix (e.g. "o.").
func prefixedOutboxColumns(prefix string) string {
	cols := strings.Split(outboxColumns, ",")
	for i, c := range cols {
		cols[i] = prefix + strings.TrimSpace(c)
	}
	return strings.Join(cols, ", ")
}

// encodeRecipients stores a recipient list as a JSON array ("" if empty).
func encodeRecipients(addrs []string) string {
	if len(addrs) == 0 {
		return ""
	}
	b, err := json.Marshal(addrs)
	if err != nil {
		return ""
	}
	return string(b)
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
	var errMsg, draftMB, draftMsgID, origMB sql.NullString
	var draftUID sql.NullInt64
	var draftUIDValidity, origUID, origUIDValidity int64
	var toJSON, rejectedJSON, deliveredJSON string
	err := sc.Scan(
		&item.ID, &item.AccountID, &item.Status, &item.MimeRaw, &item.SentMimeRaw, &toJSON,
		&item.Subject, &errMsg, &item.Retries, &item.NextRetryAt, &item.CreatedAt,
		&item.SentCopyPending, &draftMB, &draftUID, &draftUIDValidity, &draftMsgID, &item.PostAttempts,
		&rejectedJSON, &item.DraftSaved, &item.DraftSavePending,
		&origMB, &origUID, &origUIDValidity, &item.Original.Action, &item.OriginalFlagPending,
		&deliveredJSON,
	)
	if err != nil {
		return OutboxItem{}, fmt.Errorf("scan outbox: %w", err)
	}
	if errMsg.Valid {
		item.Error = errMsg.String
	}
	if draftMB.Valid && (draftUID.Valid || draftMsgID.String != "") {
		item.DraftMailboxID = draftMB.String
		item.DraftUID = uint32(draftUID.Int64)
		item.DraftUIDValidity = uint32(draftUIDValidity)
		if !draftUID.Valid {
			item.DraftMessageID = draftMsgID.String
		}
	}
	if origMB.Valid {
		item.Original.MailboxID = origMB.String
		item.Original.UID = uint32(origUID)
		item.Original.UIDValidity = uint32(origUIDValidity)
	} else {
		item.Original.Action = ""
	}
	if err := json.Unmarshal([]byte(toJSON), &item.ToAddrs); err != nil {
		item.ToAddrs = []string{}
	}
	item.RejectedRecipients = decodeRecipients(rejectedJSON)
	item.DeliveredTo = decodeRecipients(deliveredJSON)
	return item, nil
}

// decodeRecipients reads a list stored by encodeRecipients (never nil).
func decodeRecipients(s string) []string {
	var out []string
	if s != "" {
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			out = nil
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}
