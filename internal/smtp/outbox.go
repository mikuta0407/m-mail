package smtp

import (
	"context"
	"log/slog"
	"sync"
	"time"

	imap "github.com/emersion/go-imap/v2"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

const (
	pollInterval = 10 * time.Second
	maxRetries   = 5
)

// Worker polls the outbox table and delivers pending messages via SMTP.
type Worker struct {
	database *db.DB
	crypto   *auth.Crypto
	manager  *imappkg.AccountManager
	// bg tracks Sent-folder appends so shutdown can wait for them.
	bg sync.WaitGroup
}

func NewWorker(database *db.DB, crypto *auth.Crypto, manager *imappkg.AccountManager) *Worker {
	return &Worker{database: database, crypto: crypto, manager: manager}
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
		return w.handleSendError(ctx, item, err)
	}

	if err := Send(account, w.crypto, item.ToAddrs, item.MimeRaw); err != nil {
		slog.Warn("outbox: smtp send failed", "id", item.ID, "error", err)
		return w.handleSendError(ctx, item, err)
	}

	slog.Info("outbox: sent", "id", item.ID, "recipient_count", len(item.ToAddrs))
	// Use a context that survives shutdown cancellation: the message has
	// been delivered, so it must not stay 'sending' and be re-sent on restart.
	if err := w.database.MarkOutboxSent(context.WithoutCancel(ctx), item.ID); err != nil {
		slog.Warn("outbox: mark sent failed", "id", item.ID, "error", err)
	}

	sentCopy := item.SentMimeRaw
	if sentCopy == nil {
		sentCopy = item.MimeRaw
	}
	// Append to Sent mailbox (best effort, async — 60s timeout to prevent goroutine leak)
	w.bg.Add(1)
	go func() {
		defer w.bg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		w.appendToSent(ctx, account, sentCopy)
	}()

	return nil
}

func (w *Worker) handleSendError(ctx context.Context, item db.OutboxItem, sendErr error) error {
	if item.Retries >= maxRetries-1 {
		slog.Warn("outbox: max retries reached, marking failed", "id", item.ID)
		return w.database.MarkOutboxFailed(context.WithoutCancel(ctx), item.ID, sendErr.Error())
	}
	// Exponential backoff: 30s, 60s, 120s, 240s, ... capped at 1 hour
	delay := time.Duration(1<<uint(item.Retries)) * 30 * time.Second
	if delay > time.Hour {
		delay = time.Hour
	}
	return w.database.ScheduleOutboxRetry(context.WithoutCancel(ctx), item.ID, item.Retries+1, time.Now().Add(delay))
}

func (w *Worker) appendToSent(ctx context.Context, account db.AccountWithSecret, mimeRaw []byte) {
	client := w.manager.GetOpClient(account.ID)
	if client == nil {
		slog.Warn("outbox: no op client for Sent append", "account", account.ID)
		return
	}
	mailboxName, _ := imappkg.FindSpecialMailbox(ctx, client, w.database, account.ID, `\Sent`, "Sent")
	if _, err := imappkg.AppendMessage(ctx, client, mailboxName,
		[]imap.Flag{imap.FlagSeen}, time.Now(), mimeRaw); err != nil {
		slog.Warn("outbox: append to Sent failed", "account", account.ID, "error", err)
	}
}
