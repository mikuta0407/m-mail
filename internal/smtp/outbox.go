package smtp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
	maxRetries   = 5

	// maxPostAttempts bounds retries of the post-delivery work (Sent copy,
	// draft deletion); it is given up after that, the mail itself is sent.
	maxPostAttempts = 8
	// postClaimWindow keeps other attempts away from an item whose
	// post-delivery work is in progress; longer than postTimeout.
	postClaimWindow = 5 * time.Minute
	postTimeout     = 60 * time.Second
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
	send func(account db.AccountWithSecret, crypto *auth.Crypto, toAddrs []string, mimeRaw []byte) ([]string, error)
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
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.processPending(ctx); err != nil {
				slog.Error("outbox: processPending failed", "error", err)
			}
			if err := w.processPostDelivery(ctx); err != nil {
				slog.Error("outbox: processPostDelivery failed", "error", err)
			}
		}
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
		return w.handleSendError(ctx, nil, item, err, nil)
	}

	rejected, err := w.send(account, w.crypto, item.ToAddrs, item.MimeRaw)
	if err != nil {
		slog.Warn("outbox: smtp send failed", "id", item.ID, "error", err)
		return w.handleSendError(ctx, &account, item, err, rejected)
	}
	if len(rejected) > 0 {
		slog.Warn("outbox: some recipients were rejected", "id", item.ID, "rejected_count", len(rejected))
	}

	slog.Info("outbox: sent", "id", item.ID, "recipient_count", len(item.ToAddrs)-len(rejected))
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
	item.Status = "sent"
	item.SentCopyPending = true
	item.OriginalFlagPending = item.Original.MailboxID != ""

	w.runPostDeliver(account, item)
	return nil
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
// or, for a permanent error or after maxRetries, a failure. A failed
// message is then saved to the Drafts mailbox (unless its draft is still
// there) so its content is not lost. account is nil if it could not be
// loaded.
func (w *Worker) handleSendError(ctx context.Context, account *db.AccountWithSecret, item db.OutboxItem, sendErr error, rejected []string) error {
	dbCtx := context.WithoutCancel(ctx)
	permanent := isPermanent(sendErr)
	if permanent || item.Retries >= maxRetries-1 {
		if permanent {
			slog.Warn("outbox: permanent failure, not retrying", "id", item.ID, "error", sendErr)
		} else {
			slog.Warn("outbox: max retries reached, marking failed", "id", item.ID)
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
	// Exponential backoff: 30s, 60s, 120s, 240s, ... capped at 1 hour
	delay := time.Duration(1<<uint(item.Retries)) * 30 * time.Second
	if delay > time.Hour {
		delay = time.Hour
	}
	return w.database.ScheduleOutboxRetry(dbCtx, item.ID, item.Retries+1, time.Now().Add(delay), sendErr.Error())
}

// isPermanent reports whether retrying cannot succeed: an SMTP 5xx reply
// (RFC 5321 permanent negative completion) or a blocked destination.
func isPermanent(err error) bool {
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
// backoff. For a delivered item: store the Sent copy, delete the draft and
// flag the original. For a failed item: save the message to Drafts.
func (w *Worker) postDeliver(ctx context.Context, account db.AccountWithSecret, item db.OutboxItem) {
	dbCtx := context.WithoutCancel(ctx)
	failed := false

	if item.Status == "failed" {
		if item.DraftSavePending {
			saved, err := w.saveFailedToDrafts(ctx, account, item)
			if err != nil {
				slog.Warn("outbox: save failed message to Drafts failed", "id", item.ID, "attempt", item.PostAttempts+1, "error", err)
				failed = true
			} else if err := w.database.CompleteOutboxDraftSave(dbCtx, item.ID, saved); err != nil {
				slog.Warn("outbox: record Drafts copy failed", "id", item.ID, "error", err)
				failed = true
			}
		}
		if failed {
			w.schedulePostRetry(ctx, item)
		}
		return
	}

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
		}
	}

	if item.DraftMailboxID != "" {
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
	err = imappkg.DeleteMessage(ctx, client, mailbox.Name, item.DraftUID, item.DraftUIDValidity)
	if errors.Is(err, imappkg.ErrUIDValidityChanged) || errors.Is(err, imappkg.ErrMessageNotFound) {
		// The UID now names another message, or nothing.
		slog.Warn("outbox: draft is gone or the mailbox was renumbered, not deleting", "id", item.ID)
		return nil
	}
	if errors.Is(err, imappkg.ErrNoSafeExpunge) {
		// Without UIDPLUS the draft is left untouched (it can't be expunged
		// alone). Retrying will not change that.
		slog.Warn("outbox: draft left in place (server lacks UIDPLUS)", "id", item.ID)
		return nil
	}
	return err
}

// saveFailedToDrafts makes sure a message that could not be sent is in the
// account's Drafts mailbox: the draft it was composed from if that still
// exists, else a new copy (with Bcc) flagged \Draft. It reports whether the
// message is in Drafts; false with a nil error means it cannot be (no
// Drafts mailbox), which retrying will not change.
func (w *Worker) saveFailedToDrafts(ctx context.Context, account db.AccountWithSecret, item db.OutboxItem) (bool, error) {
	client := w.manager.GetOpClient(account.ID)
	if client == nil {
		return false, fmt.Errorf("account %s not connected", account.ID)
	}
	if item.DraftMailboxID != "" {
		exists, err := w.draftExists(ctx, client, account, item)
		if err != nil {
			return false, err
		}
		if exists {
			return true, nil
		}
	}
	draftsName, err := imappkg.FindSpecialMailbox(ctx, w.database, account.ID, `\Drafts`)
	if errors.Is(err, imappkg.ErrSpecialMailboxNotFound) {
		slog.Warn("outbox: no Drafts mailbox to keep the failed message in", "id", item.ID)
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find Drafts mailbox: %w", err)
	}
	full := item.SentMimeRaw
	if full == nil {
		full = item.MimeRaw
	}
	if _, _, err := imappkg.AppendMessage(ctx, client, draftsName, []imap.Flag{imap.FlagDraft}, time.Now(), full); err != nil {
		return false, err
	}
	return true, nil
}

// draftExists reports whether the draft recorded for item is still in its
// mailbox (and not flagged \Deleted).
func (w *Worker) draftExists(ctx context.Context, client *imappkg.Client, account db.AccountWithSecret, item db.OutboxItem) (bool, error) {
	mailbox, err := w.database.GetMailboxByID(ctx, item.DraftMailboxID)
	if errors.Is(err, db.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if mailbox.AccountID != account.ID {
		return false, nil
	}
	flags, err := imappkg.StoreAndFetchFlags(ctx, client, mailbox.Name, item.DraftUID, item.DraftUIDValidity, nil, nil)
	if errors.Is(err, imappkg.ErrUIDValidityChanged) || errors.Is(err, imappkg.ErrMessageNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, f := range flags {
		if strings.EqualFold(f, string(imap.FlagDeleted)) {
			return false, nil
		}
	}
	return true, nil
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
