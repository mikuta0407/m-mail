package smtp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"net/textproto"
	"strings"
	"sync"
	"time"

	imap "github.com/emersion/go-imap/v2"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/netguard"
	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

const (
	pollInterval = 10 * time.Second

	// Temporary delivery failures are retried with exponential backoff
	// (retryBaseDelay, doubling, capped at retryMaxDelay) for maxRetryAge
	// after the message was queued, like an MTA's queue lifetime.
	maxRetryAge    = 48 * time.Hour
	retryBaseDelay = 30 * time.Second
	retryMaxDelay  = time.Hour
	// maxRetries is only a safety net (e.g. for a wrong clock): well above
	// the ~54 attempts maxRetryAge allows.
	maxRetries = 100

	// maxPostAttempts bounds retries of the post-delivery work (Sent copy,
	// draft deletion, flags, Drafts copy); with the 1m..1h backoff of
	// schedulePostRetry they span about a day. It is given up after that;
	// the mail itself is sent.
	maxPostAttempts = 30
	// postClaimWindow keeps other attempts away from an item whose
	// post-delivery work is in progress; longer than postTimeout.
	postClaimWindow = 5 * time.Minute
	postTimeout     = 60 * time.Second

	// Finished outbox items (and the message contents they hold) are
	// deleted outboxRetention after their last update, checked every
	// cleanupInterval. Clients poll an item only right after queueing it.
	outboxRetention = 7 * 24 * time.Hour
	cleanupInterval = time.Hour
	// attachmentRetention is how long files of an unsent message are kept
	// after the upload or the last draft save.
	attachmentRetention = 7 * 24 * time.Hour
)

// markDeliveredBackoff is the wait between attempts to record a delivery.
// A variable so tests can shorten it.
var markDeliveredBackoff = []time.Duration{
	time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second, time.Minute,
}

// Worker polls the outbox table and delivers pending messages via SMTP.
type Worker struct {
	database *db.DB
	crypto   *auth.Crypto
	manager  *imappkg.AccountManager
	// send delivers a message and returns the recipients the server
	// rejected; Send unless replaced in tests.
	send func(account db.AccountWithSecret, crypto *auth.Crypto, toAddrs []string, mimeRaw []byte) (Result, error)
	// bg tracks post-delivery work so shutdown can wait for it.
	bg sync.WaitGroup
}

func NewWorker(database *db.DB, crypto *auth.Crypto, manager *imappkg.AccountManager) *Worker {
	return &Worker{database: database, crypto: crypto, manager: manager, send: Send}
}

// Start begins the polling loop. Blocks until ctx is cancelled and all
// in-flight background work (Sent appends) has finished.
func (w *Worker) Start(ctx context.Context) {
	defer w.bg.Wait()

	// Nothing else is sending at startup, so any 'sending' item was
	// interrupted (crash / kill) and would otherwise be stuck forever.
	// Re-queueing may re-send a message whose delivery succeeded just
	// before the interruption; that is preferred over silently losing it.
	if n, err := w.database.ResetStuckOutboxItems(ctx); err != nil {
		slog.Error("outbox: reset stuck items failed", "error", err)
	} else if n > 0 {
		slog.Warn("outbox: re-queued interrupted items", "count", n)
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	var lastCleanup time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if time.Since(lastCleanup) >= cleanupInterval {
				lastCleanup = time.Now()
				w.cleanup(ctx)
			}
			if err := w.processPending(ctx); err != nil {
				slog.Error("outbox: processPending failed", "error", err)
			}
			if err := w.processPostDelivery(ctx); err != nil {
				slog.Error("outbox: processPostDelivery failed", "error", err)
			}
		}
	}
}

// cleanup deletes finished outbox items older than outboxRetention.
func (w *Worker) cleanup(ctx context.Context) {
	n, err := w.database.DeleteFinishedOutboxItems(ctx, time.Now().Add(-outboxRetention), maxPostAttempts)
	if err != nil {
		slog.Error("outbox: cleanup failed", "error", err)
	} else if n > 0 {
		slog.Info("outbox: deleted finished items", "count", n)
	}
	// Files of compose windows that were abandoned without discarding.
	if _, err := w.database.DeleteUnusedAttachments(ctx, time.Now().Add(-attachmentRetention)); err != nil {
		slog.Error("outbox: attachment cleanup failed", "error", err)
	}
}

func (w *Worker) processPending(ctx context.Context) error {
	items, err := w.database.GetPendingOutboxItems(ctx)
	if err != nil {
		return err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return nil
		}
		if err := w.processOne(ctx, item); err != nil {
			slog.Warn("outbox: processOne failed", "id", item.ID, "error", err)
		}
	}
	return nil
}

func (w *Worker) processOne(ctx context.Context, item db.OutboxItem) error {
	claimed, err := w.database.MarkOutboxSending(ctx, item.ID)
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}

	account, err := w.database.GetAccountWithSecret(ctx, item.AccountID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			err = permanent(err)
		}
		return w.handleSendError(ctx, nil, item, err, Result{})
	}

	res, err := w.send(account, w.crypto, item.ToAddrs, item.MimeRaw)
	if err != nil {
		slog.Warn("outbox: smtp send failed", "id", item.ID, "error", err)
		return w.handleSendError(ctx, &account, item, err, res)
	}
	rejected := mergeAddrs(item.RejectedRecipients, res.Rejected)
	if len(res.Rejected) > 0 {
		slog.Warn("outbox: some recipients were rejected", "id", item.ID, "rejected_count", len(res.Rejected))
	}
	delivered := mergeAddrs(item.DeliveredTo, without(item.ToAddrs, mergeAddrs(res.Rejected, res.Deferred)))
	if len(res.Deferred) > 0 {
		if !retryExhausted(item) {
			// Delivered to the others; retry only the deferred recipients.
			slog.Warn("outbox: some recipients were deferred, retrying them", "id", item.ID, "deferred_count", len(res.Deferred))
			return w.requeuePartial(ctx, account, item, db.RequeueOutboxParams{
				Retries:     item.Retries + 1,
				NextRetry:   time.Now().Add(retryDelay(item.Retries)),
				Error:       "temporarily refused, will retry: " + strings.Join(res.Deferred, ", "),
				ToAddrs:     res.Deferred,
				Rejected:    rejected,
				DeliveredTo: delivered,
			})
		}
		slog.Warn("outbox: giving up on deferred recipients", "id", item.ID, "deferred_count", len(res.Deferred))
		rejected = mergeAddrs(rejected, res.Deferred)
	}

	slog.Info("outbox: sent", "id", item.ID, "recipient_count", len(delivered))
	return w.recordDelivered(ctx, account, item, rejected)
}

// requeuePartial records a delivery that reached some recipients while
// others were refused temporarily: those are retried (p), and if this is
// the first delivery of the message the post-delivery work starts right
// away rather than after the last recipient (which can take up to
// maxRetryAge): the Sent copy and draft deletion must not wait, or the
// user may send the message again from the draft.
func (w *Worker) requeuePartial(ctx context.Context, account db.AccountWithSecret, item db.OutboxItem, p db.RequeueOutboxParams) error {
	first := len(item.DeliveredTo) == 0
	if first {
		p.StartPostDelivery = true
		p.PostAt = time.Now().Add(postClaimWindow)
	}
	// Like markDelivered: the message reached someone, so this must be
	// recorded even during shutdown (else the next attempt re-sends it to
	// them).
	if err := w.database.RequeueOutbox(context.WithoutCancel(ctx), item.ID, p); err != nil {
		return err
	}
	if !first {
		// Started with the first delivery; processPostDelivery retries
		// whatever is left of it.
		return nil
	}
	item.Status = "pending"
	item.DeliveredTo = p.DeliveredTo
	item.SentCopyPending = true
	item.OriginalFlagPending = item.Original.MailboxID != ""
	w.runPostDeliver(account, item)
	return nil
}

// recordDelivered records that the message has been delivered (to some
// recipients at least) and starts the post-delivery work, unless that was
// started when it was first partially delivered.
func (w *Worker) recordDelivered(ctx context.Context, account db.AccountWithSecret, item db.OutboxItem, rejected []string) error {
	// The message has been delivered: it must not stay 'sending' and be
	// re-sent on restart, so recording that is retried (surviving shutdown
	// cancellation) before anything else. The Sent copy and draft deletion
	// are claimed for postClaimWindow and run right away below; if they
	// fail, processPostDelivery retries them.
	postAt := time.Now().Add(postClaimWindow)
	if err := w.markDelivered(context.WithoutCancel(ctx), item.ID, postAt, rejected); err != nil {
		slog.Error("outbox: could not record delivery; message may be re-sent after restart",
			"id", item.ID, "error", err)
		return err
	}
	if len(item.DeliveredTo) > 0 {
		// Started by requeuePartial; processPostDelivery retries what is
		// left of it.
		return nil
	}
	item.Status = "sent"
	item.SentCopyPending = true
	item.OriginalFlagPending = item.Original.MailboxID != ""

	w.runPostDeliver(account, item)
	return nil
}

// retryDelay is the wait before delivery attempt retries+2: exponential
// backoff from retryBaseDelay, capped at retryMaxDelay.
func retryDelay(retries int) time.Duration {
	if retries >= 20 {
		return retryMaxDelay
	}
	return min(time.Duration(1<<uint(retries))*retryBaseDelay, retryMaxDelay)
}

// retryExhausted reports whether item must not be retried again: it was
// queued maxRetryAge ago (or has been tried maxRetries times).
func retryExhausted(item db.OutboxItem) bool {
	if item.Retries >= maxRetries-1 {
		return true
	}
	return !item.CreatedAt.IsZero() && time.Since(item.CreatedAt) >= maxRetryAge
}

// mergeAddrs returns a followed by the addresses of b not in a
// (case-insensitively).
func mergeAddrs(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, addr := range b {
		if !containsFold(out, addr) {
			out = append(out, addr)
		}
	}
	return out
}

// without returns the addresses of a not in b (case-insensitively).
func without(a, b []string) []string {
	var out []string
	for _, addr := range a {
		if !containsFold(b, addr) {
			out = append(out, addr)
		}
	}
	return out
}

func containsFold(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}
	return false
}

// runPostDeliver runs postDeliver in the background, tracked for shutdown.
func (w *Worker) runPostDeliver(account db.AccountWithSecret, item db.OutboxItem) {
	w.bg.Add(1)
	go func() {
		defer w.bg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), postTimeout)
		defer cancel()
		w.postDeliver(ctx, account, item)
	}()
}

func (w *Worker) markDelivered(ctx context.Context, id string, postAt time.Time, rejected []string) error {
	err := w.database.MarkOutboxDelivered(ctx, id, true, postAt, rejected)
	for _, d := range markDeliveredBackoff {
		if err == nil {
			return nil
		}
		slog.Warn("outbox: mark delivered failed, retrying", "id", id, "error", err, "backoff", d)
		time.Sleep(d)
		err = w.database.MarkOutboxDelivered(ctx, id, true, postAt, rejected)
	}
	return err
}

// handleSendError records a failed delivery attempt: a retry with backoff,
// or, for a permanent error or once retrying is exhausted, a failure. A
// failed message is then saved to the Drafts mailbox so its content is
// not lost. If some recipients already got the message (others were
// deferred before), it is recorded as delivered instead, with the
// remaining recipients as rejected. account is nil if it could not be
// loaded.
func (w *Worker) handleSendError(ctx context.Context, account *db.AccountWithSecret, item db.OutboxItem, sendErr error, res Result) error {
	dbCtx := context.WithoutCancel(ctx)
	rejected := mergeAddrs(item.RejectedRecipients, res.Rejected)
	permanent := isPermanent(sendErr)
	if permanent || retryExhausted(item) {
		if permanent {
			slog.Warn("outbox: permanent failure, not retrying", "id", item.ID, "error", sendErr)
		} else {
			slog.Warn("outbox: retry period over, marking failed", "id", item.ID)
		}
		if len(item.DeliveredTo) > 0 && account != nil {
			return w.recordDelivered(ctx, *account, item, mergeAddrs(rejected, item.ToAddrs))
		}
		if err := w.database.MarkOutboxFailedSavingDraft(dbCtx, item.ID, sendErr.Error(), rejected,
			true, time.Now().Add(postClaimWindow)); err != nil {
			return err
		}
		item.Status = "failed"
		item.DraftSavePending = true
		if account != nil {
			w.runPostDeliver(*account, item)
		}
		// Without the account, processPostDelivery retries the draft save.
		return nil
	}
	// Recipients refused permanently are not retried.
	return w.database.RequeueOutbox(dbCtx, item.ID, db.RequeueOutboxParams{
		Retries:     item.Retries + 1,
		NextRetry:   time.Now().Add(retryDelay(item.Retries)),
		Error:       sendErr.Error(),
		ToAddrs:     without(item.ToAddrs, res.Rejected),
		Rejected:    rejected,
		DeliveredTo: item.DeliveredTo,
	})
}

// isPermanent reports whether retrying cannot succeed: an SMTP 5xx reply
// (RFC 5321 permanent negative completion), a blocked destination, or an
// error marked permanent (a configuration problem, see Send).
func isPermanent(err error) bool {
	var permErr *permanentError
	if errors.As(err, &permErr) {
		return true
	}
	var tpErr *textproto.Error
	if errors.As(err, &tpErr) {
		return tpErr.Code >= 500 && tpErr.Code < 600
	}
	return errors.Is(err, netguard.ErrForbiddenAddress)
}

// processPostDelivery retries Sent copies, draft deletions and flagging of
// originals that failed right after delivery (or were interrupted by a
// restart), and saving failed messages to Drafts.
func (w *Worker) processPostDelivery(ctx context.Context) error {
	items, err := w.database.GetPostDeliveryOutboxItems(ctx, maxPostAttempts)
	if err != nil {
		return err
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return nil
		}
		claimed, err := w.database.ClaimOutboxPostDelivery(ctx, item.ID, time.Now().Add(postClaimWindow))
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		account, err := w.database.GetAccountWithSecret(ctx, item.AccountID)
		if err != nil {
			slog.Warn("outbox: post-delivery: get account failed", "id", item.ID, "error", err)
			w.schedulePostRetry(ctx, item)
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, postTimeout)
		w.postDeliver(pctx, account, item)
		cancel()
	}
	return nil
}

// postDeliver runs the follow-up work of an item, recording each step that
// succeeded; if any step failed, the remaining ones are retried later with
// backoff. For a delivered item: store the Sent copy, then delete the draft
// (only once the Sent copy exists, so the content is always in one of the
// two) and flag the original. For a failed item: save the message as sent
// to Drafts, then delete the (older) draft it was composed from.
func (w *Worker) postDeliver(ctx context.Context, account db.AccountWithSecret, item db.OutboxItem) {
	dbCtx := context.WithoutCancel(ctx)
	failed := false

	if item.Status == "failed" {
		saved := item.DraftSaved
		if item.DraftSavePending {
			ok, err := w.saveFailedToDrafts(ctx, account, item)
			if err != nil {
				slog.Warn("outbox: save failed message to Drafts failed", "id", item.ID, "attempt", item.PostAttempts+1, "error", err)
				failed = true
			} else if err := w.database.CompleteOutboxDraftSave(dbCtx, item.ID, ok); err != nil {
				slog.Warn("outbox: record Drafts copy failed", "id", item.ID, "error", err)
				failed = true
			} else {
				saved = ok
			}
		}
		// The copy just saved supersedes the draft (which may be older:
		// autosaves lag behind the compose window).
		if !failed && saved && item.DraftMailboxID != "" {
			if err := w.deleteDraft(ctx, account, item); err != nil {
				slog.Warn("outbox: delete superseded draft failed", "id", item.ID, "attempt", item.PostAttempts+1, "error", err)
				failed = true
			} else if err := w.database.CompleteOutboxDraftDeletion(dbCtx, item.ID); err != nil {
				slog.Warn("outbox: record draft deletion failed", "id", item.ID, "error", err)
				failed = true
			}
		}
		if failed {
			w.schedulePostRetry(ctx, item)
		}
		return
	}

	sentDone := !item.SentCopyPending
	if item.SentCopyPending {
		sentCopy := item.SentMimeRaw
		if sentCopy == nil {
			sentCopy = item.MimeRaw
		}
		// A failed APPEND may still have stored the message (e.g. the
		// connection dropped before the reply); a retry can then leave a
		// duplicate Sent copy, which is preferred over losing it.
		if err := w.appendToSent(ctx, account, sentCopy); err != nil {
			slog.Warn("outbox: append to Sent failed", "id", item.ID, "attempt", item.PostAttempts+1, "error", err)
			failed = true
		} else if err := w.database.CompleteOutboxSentCopy(dbCtx, item.ID); err != nil {
			slog.Warn("outbox: record Sent copy failed", "id", item.ID, "error", err)
			failed = true
		} else {
			sentDone = true
		}
	}

	// The draft is kept until the Sent copy exists. If storing the Sent copy
	// is given up (maxPostAttempts), the draft stays in Drafts.
	if item.DraftMailboxID != "" && sentDone {
		if err := w.deleteDraft(ctx, account, item); err != nil {
			slog.Warn("outbox: delete draft failed", "id", item.ID, "attempt", item.PostAttempts+1, "error", err)
			failed = true
		} else if err := w.database.CompleteOutboxDraftDeletion(dbCtx, item.ID); err != nil {
			slog.Warn("outbox: record draft deletion failed", "id", item.ID, "error", err)
			failed = true
		}
	}

	if item.OriginalFlagPending {
		if err := w.flagOriginal(ctx, account, item); err != nil {
			slog.Warn("outbox: flag original failed", "id", item.ID, "attempt", item.PostAttempts+1, "error", err)
			failed = true
		} else if err := w.database.CompleteOutboxOriginalFlag(dbCtx, item.ID); err != nil {
			slog.Warn("outbox: record original flag failed", "id", item.ID, "error", err)
			failed = true
		}
	}

	if failed {
		w.schedulePostRetry(ctx, item)
	}
}

func (w *Worker) schedulePostRetry(ctx context.Context, item db.OutboxItem) {
	attempts := item.PostAttempts + 1
	if attempts >= maxPostAttempts {
		// A Sent copy that is given up leaves the draft (if any) in Drafts.
		slog.Error("outbox: giving up on follow-up work (Sent copy / draft deletion / flags / Drafts copy)", "id", item.ID)
	}
	// 1m, 2m, 4m, ... capped at 1 hour.
	delay := min(time.Duration(1<<uint(item.PostAttempts))*time.Minute, time.Hour)
	if err := w.database.ScheduleOutboxPostRetry(context.WithoutCancel(ctx), item.ID, attempts, time.Now().Add(delay)); err != nil {
		slog.Warn("outbox: schedule post-delivery retry failed", "id", item.ID, "error", err)
	}
}

func (w *Worker) appendToSent(ctx context.Context, account db.AccountWithSecret, mimeRaw []byte) error {
	client := w.manager.GetOpClient(account.ID)
	if client == nil {
		return fmt.Errorf("account %s not connected", account.ID)
	}
	mailboxName, err := imappkg.FindSpecialMailbox(ctx, w.database, account.ID, `\Sent`)
	if err != nil {
		return fmt.Errorf("find Sent mailbox: %w", err)
	}
	_, _, err = imappkg.AppendMessage(ctx, client, mailboxName, []imap.Flag{imap.FlagSeen}, time.Now(), mimeRaw)
	return err
}

// deleteDraft deletes the draft the message was composed from. A draft that
// is gone or no longer belongs to the account counts as done.
func (w *Worker) deleteDraft(ctx context.Context, account db.AccountWithSecret, item db.OutboxItem) error {
	mailbox, err := w.database.GetMailboxByID(ctx, item.DraftMailboxID)
	if errors.Is(err, db.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if mailbox.AccountID != account.ID {
		slog.Warn("outbox: draft mailbox belongs to another account, not deleting", "id", item.ID)
		return nil
	}
	client := w.manager.GetOpClient(account.ID)
	if client == nil {
		return fmt.Errorf("account %s not connected", account.ID)
	}
	uids, uidValidity := []uint32{item.DraftUID}, item.DraftUIDValidity
	if item.DraftUID == 0 {
		// The UID was unknown when the message was queued (no UIDPLUS):
		// find the draft by its Message-ID now.
		if item.DraftMessageID == "" {
			return nil
		}
		uids, uidValidity, err = imappkg.FindByMessageID(ctx, client, mailbox.Name, item.DraftMessageID)
		if err != nil {
			return fmt.Errorf("find draft by Message-ID: %w", err)
		}
		if len(uids) == 0 {
			slog.Warn("outbox: draft not found by Message-ID, not deleting", "id", item.ID)
		}
	}
	for _, uid := range uids {
		err := imappkg.DeleteMessage(ctx, client, mailbox.Name, uid, uidValidity)
		if errors.Is(err, imappkg.ErrUIDValidityChanged) || errors.Is(err, imappkg.ErrMessageNotFound) {
			// The UID now names another message, or nothing.
			slog.Warn("outbox: draft is gone or the mailbox was renumbered, not deleting", "id", item.ID)
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// saveFailedToDrafts stores a message that could not be sent in the
// account's Drafts mailbox: the copy that was to be sent (with Bcc), flagged
// \Draft and carrying the original it replies to / forwards (so sending it
// later still flags that). It is always appended, even if the draft the
// message was composed from still exists: that draft may be older than what
// was sent. It reports whether the message is in Drafts; false with a nil
// error means it cannot be (no Drafts mailbox), which retrying will not
// change.
func (w *Worker) saveFailedToDrafts(ctx context.Context, account db.AccountWithSecret, item db.OutboxItem) (bool, error) {
	client := w.manager.GetOpClient(account.ID)
	if client == nil {
		return false, fmt.Errorf("account %s not connected", account.ID)
	}
	draftsName, err := imappkg.FindSpecialMailbox(ctx, w.database, account.ID, `\Drafts`)
	if errors.Is(err, imappkg.ErrSpecialMailboxNotFound) {
		slog.Warn("outbox: no Drafts mailbox to keep the failed message in", "id", item.ID)
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find Drafts mailbox: %w", err)
	}
	copyRaw := failedDraftCopy(item)
	// Our own copy: not new mail for a notification-enabled Drafts folder.
	if drafts, err := w.database.GetMailboxByName(ctx, account.ID, draftsName); err == nil {
		w.manager.SuppressNewMailNotifications(drafts.ID, messageIDOf(copyRaw))
	}
	if _, _, err := imappkg.AppendMessage(ctx, client, draftsName, []imap.Flag{imap.FlagDraft}, time.Now(), copyRaw); err != nil {
		return false, err
	}
	return true, nil
}

// messageIDOf returns the Message-ID header of raw ("" if unreadable).
func messageIDOf(raw []byte) string {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	return msg.Header.Get("Message-Id")
}

// failedDraftCopy is the message of item as saved to Drafts after a failure:
// the full copy (with Bcc), plus the X-MMail-Original header if it replies
// to or forwards a message.
func failedDraftCopy(item db.OutboxItem) []byte {
	full := item.SentMimeRaw
	if full == nil {
		full = item.MimeRaw
	}
	if item.Original.MailboxID == "" {
		return full
	}
	line := db.OriginalHeader + ": " + item.Original.HeaderValue() + "\r\n"
	return append([]byte(line), full...)
}

// flagOriginal flags the message replied to (\Answered) or forwarded
// ($Forwarded) and notifies the user's clients. An original that is gone,
// renumbered (UIDVALIDITY changed) or not the user's counts as done.
func (w *Worker) flagOriginal(ctx context.Context, account db.AccountWithSecret, item db.OutboxItem) error {
	var flag imap.Flag
	switch item.Original.Action {
	case db.OriginalActionReply:
		flag = imap.FlagAnswered
	case db.OriginalActionForward:
		flag = imap.FlagForwarded
	default:
		return nil
	}
	mailbox, err := w.database.GetMailboxByID(ctx, item.Original.MailboxID)
	if errors.Is(err, db.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// The original may be in another account of the same user.
	if _, err := w.database.GetAccount(ctx, account.UserID, mailbox.AccountID); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			slog.Warn("outbox: original belongs to another user, not flagging", "id", item.ID)
			return nil
		}
		return err
	}
	client := w.manager.GetOpClient(mailbox.AccountID)
	if client == nil {
		return fmt.Errorf("account %s not connected", mailbox.AccountID)
	}
	flags, err := imappkg.StoreAndFetchFlags(ctx, client, mailbox.Name, item.Original.UID, item.Original.UIDValidity, []imap.Flag{flag}, nil)
	if errors.Is(err, imappkg.ErrUIDValidityChanged) || errors.Is(err, imappkg.ErrMessageNotFound) {
		slog.Warn("outbox: original is gone or the mailbox was renumbered, not flagging", "id", item.ID)
		return nil
	}
	if err != nil {
		return err
	}
	if broker := w.manager.Broker(); broker != nil {
		broker.Publish(account.UserID, notify.Event{
			Type: notify.EventFlagsUpdate,
			Data: notify.FlagsUpdatedData{MailboxID: mailbox.ID, UID: item.Original.UID, Flags: flags},
		})
	}
	return nil
}
