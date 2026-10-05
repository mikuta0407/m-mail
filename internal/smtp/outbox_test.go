package smtp

import (
	"context"
	"errors"
	"fmt"
	"net/textproto"
	"testing"

	dbpkg "github.com/mikuta0407/m-mail/db"
	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/netguard"
	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

func TestIsPermanent(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("RCPT TO x: %w", &textproto.Error{Code: 550, Msg: "no such user"}), true},
		{&textproto.Error{Code: 554, Msg: "rejected"}, true},
		{fmt.Errorf("MAIL FROM: %w", &textproto.Error{Code: 451, Msg: "try later"}), false},
		{errors.New("dial: connection refused"), false},
		{fmt.Errorf("dial: %w", netguard.ErrForbiddenAddress), true},
	}
	for _, c := range cases {
		if got := isPermanent(c.err); got != c.want {
			t.Errorf("isPermanent(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

type workerFixture struct {
	w      *Worker
	db     *db.DB
	userID string
	accID  string
}

func newWorkerFixture(t *testing.T) *workerFixture {
	t.Helper()
	database, err := db.New(":memory:", dbpkg.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	crypto, err := auth.NewCrypto(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	user, err := database.CreateUser(ctx, "u@example.com", "pw")
	if err != nil {
		t.Fatal(err)
	}
	acc, err := database.CreateAccount(ctx, user.ID, db.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "u", EncryptedSecret: []byte("enc"),
	})
	if err != nil {
		t.Fatal(err)
	}
	// No accounts are started, so GetOpClient returns nil (IMAP unavailable).
	manager := imappkg.NewAccountManager(database, notify.NewBroker(), crypto)
	t.Cleanup(func() { manager.Shutdown(context.Background()) })
	return &workerFixture{w: NewWorker(database, crypto, manager), db: database, userID: user.ID, accID: acc.ID}
}

func (f *workerFixture) enqueue(t *testing.T, draftMailboxID string, draftUID uint32) db.OutboxItem {
	t.Helper()
	item, err := f.db.CreateOutboxItemWithDraft(context.Background(), f.accID,
		[]byte("mime"), nil, []string{"to@example.com"}, "s", draftMailboxID, draftUID, 0)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func (f *workerFixture) get(t *testing.T, id string) db.OutboxItem {
	t.Helper()
	item, err := f.db.GetOutboxItem(context.Background(), f.userID, id)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestWorkerPermanentErrorFailsWithoutRetry(t *testing.T) {
	f := newWorkerFixture(t)
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) error {
		return fmt.Errorf("RCPT TO: %w", &textproto.Error{Code: 550, Msg: "mailbox unavailable"})
	}
	item := f.enqueue(t, "", 0)
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	got := f.get(t, item.ID)
	if got.Status != "failed" || got.Retries != 0 {
		t.Fatalf("status=%s retries=%d, want failed/0", got.Status, got.Retries)
	}
}

func TestWorkerTransientErrorRetries(t *testing.T) {
	f := newWorkerFixture(t)
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) error {
		return &textproto.Error{Code: 421, Msg: "busy"}
	}
	item := f.enqueue(t, "", 0)
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	got := f.get(t, item.ID)
	if got.Status != "pending" || got.Retries != 1 {
		t.Fatalf("status=%s retries=%d, want pending/1", got.Status, got.Retries)
	}
}

// When IMAP is unavailable after delivery, the Sent copy and the draft
// deletion must stay pending for a later retry instead of being dropped,
// and the message itself must be recorded as sent (never re-sent).
func TestWorkerKeepsPostDeliveryWorkPending(t *testing.T) {
	f := newWorkerFixture(t)
	sends := 0
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) error {
		sends++
		return nil
	}
	drafts, err := f.db.UpsertMailbox(context.Background(), f.accID, db.MailboxUpsertParams{Name: "Drafts"})
	if err != nil {
		t.Fatal(err)
	}
	item := f.enqueue(t, drafts.ID, 42)
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	f.w.bg.Wait()

	got := f.get(t, item.ID)
	if got.Status != "sent" {
		t.Fatalf("status = %s, want sent", got.Status)
	}
	if !got.SentCopyPending || got.DraftMailboxID != drafts.ID || got.DraftUID != 42 {
		t.Fatalf("post-delivery work lost: %+v", got)
	}
	if got.PostAttempts != 1 {
		t.Fatalf("post attempts = %d, want 1", got.PostAttempts)
	}

	// A restart must not re-send it.
	if _, err := f.db.ResetStuckOutboxItems(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := f.w.processPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatalf("sent %d times, want 1", sends)
	}
}
