package smtp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	netsmtp "net/smtp"
	"net/textproto"
	"strings"
	"testing"
	"time"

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
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) ([]string, error) {
		return nil, fmt.Errorf("RCPT TO: %w", &textproto.Error{Code: 550, Msg: "mailbox unavailable"})
	}
	item := f.enqueue(t, "", 0)
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	f.w.bg.Wait()
	got := f.get(t, item.ID)
	if got.Status != "failed" || got.Retries != 0 {
		t.Fatalf("status=%s retries=%d, want failed/0", got.Status, got.Retries)
	}
	if got.Error == "" {
		t.Error("error not recorded")
	}
	// IMAP is unavailable: saving the message to Drafts stays pending and
	// is picked up again by the follow-up work.
	if !got.DraftSavePending || got.DraftSaved || got.PostAttempts != 1 {
		t.Fatalf("draft save: pending=%v saved=%v attempts=%d, want pending/1 attempt",
			got.DraftSavePending, got.DraftSaved, got.PostAttempts)
	}
	if err := f.db.ScheduleOutboxPostRetry(context.Background(), item.ID, 1, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	due, err := f.db.GetPostDeliveryOutboxItems(context.Background(), maxPostAttempts)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != item.ID {
		t.Fatalf("follow-up items = %+v, want the failed item", due)
	}
}

func TestWorkerTransientErrorRetries(t *testing.T) {
	f := newWorkerFixture(t)
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) ([]string, error) {
		return nil, &textproto.Error{Code: 421, Msg: "busy"}
	}
	item := f.enqueue(t, "", 0)
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	got := f.get(t, item.ID)
	if got.Status != "pending" || got.Retries != 1 {
		t.Fatalf("status=%s retries=%d, want pending/1", got.Status, got.Retries)
	}
	if !strings.Contains(got.Error, "busy") {
		t.Fatalf("error = %q, want the latest failure recorded", got.Error)
	}
	if got.DraftSavePending {
		t.Fatal("a retried message must not be saved to Drafts")
	}
}

// Recipients rejected individually don't stop delivery to the others.
func TestWorkerPartialRejectionIsSent(t *testing.T) {
	f := newWorkerFixture(t)
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) ([]string, error) {
		return []string{"bad@example.com"}, nil
	}
	item := f.enqueue(t, "", 0)
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	f.w.bg.Wait()
	got := f.get(t, item.ID)
	if got.Status != "sent" || len(got.RejectedRecipients) != 1 || got.RejectedRecipients[0] != "bad@example.com" {
		t.Fatalf("status=%s rejected=%v", got.Status, got.RejectedRecipients)
	}
}

func TestWorkerRecordsOriginalFlagWork(t *testing.T) {
	f := newWorkerFixture(t)
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) ([]string, error) {
		return nil, nil
	}
	inbox, err := f.db.UpsertMailbox(context.Background(), f.accID, db.MailboxUpsertParams{Name: "INBOX"})
	if err != nil {
		t.Fatal(err)
	}
	item, err := f.db.CreateOutbox(context.Background(), db.CreateOutboxParams{
		AccountID: f.accID, MimeRaw: []byte("mime"), ToAddrs: []string{"to@example.com"}, Subject: "re",
		Original: db.OutboxOriginal{MailboxID: inbox.ID, UID: 7, UIDValidity: 3, Action: db.OriginalActionReply},
	})
	if err != nil {
		t.Fatal(err)
	}
	if item.OriginalFlagPending {
		t.Fatal("original flagged before delivery")
	}
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	f.w.bg.Wait()
	got := f.get(t, item.ID)
	if !got.OriginalFlagPending || got.Original != (db.OutboxOriginal{MailboxID: inbox.ID, UID: 7, UIDValidity: 3, Action: "reply"}) {
		t.Fatalf("original = %+v pending=%v, want flag work kept for retry", got.Original, got.OriginalFlagPending)
	}
}

// fakeSMTP scripts RCPT replies for deliver.
type fakeSMTP struct {
	rcpt map[string]error
	data bytes.Buffer
	sent bool
}

func (f *fakeSMTP) Mail(string) error             { return nil }
func (f *fakeSMTP) Rcpt(to string) error          { return f.rcpt[to] }
func (f *fakeSMTP) Close() error                  { f.sent = true; return nil }
func (f *fakeSMTP) Write(p []byte) (int, error)   { return f.data.Write(p) }
func (f *fakeSMTP) Data() (io.WriteCloser, error) { return f, nil }

func TestDeliverRecipientRejections(t *testing.T) {
	reject := &textproto.Error{Code: 550, Msg: "no such user"}
	c := &fakeSMTP{rcpt: map[string]error{"bad@x": reject}}
	rejected, err := deliver(c, "me@x", []string{"good@x", "bad@x"}, []byte("msg"))
	if err != nil || !c.sent || len(rejected) != 1 || rejected[0] != "bad@x" {
		t.Fatalf("partial: rejected=%v err=%v sent=%v", rejected, err, c.sent)
	}

	c = &fakeSMTP{rcpt: map[string]error{"a@x": reject, "b@x": reject}}
	rejected, err = deliver(c, "me@x", []string{"a@x", "b@x"}, []byte("msg"))
	if err == nil || !isPermanent(err) || c.sent || len(rejected) != 2 {
		t.Fatalf("all rejected: rejected=%v err=%v sent=%v", rejected, err, c.sent)
	}

	c = &fakeSMTP{rcpt: map[string]error{"a@x": &textproto.Error{Code: 451, Msg: "later"}}}
	_, err = deliver(c, "me@x", []string{"a@x", "b@x"}, []byte("msg"))
	if err == nil || isPermanent(err) || c.sent {
		t.Fatalf("temporary: err=%v sent=%v", err, c.sent)
	}
}

func TestHelloName(t *testing.T) {
	if got := helloName("me@Mail.Example.COM"); got != "mail.example.com" {
		t.Errorf("helloName = %q", got)
	}
	got := helloName("plainuser")
	if got != "localhost" && !isFQDN(got) {
		t.Errorf("helloName(plainuser) = %q, want localhost or an FQDN", got)
	}
	for _, bad := range []string{"localhost", "a..b", "-a.b", "a b.c", "[1.2.3.4]"} {
		if isFQDN(bad) {
			t.Errorf("isFQDN(%q) = true", bad)
		}
	}
}

func TestLoginAuth(t *testing.T) {
	a := &loginAuth{username: "user", password: "secret", host: "smtp.example.com"}
	if _, _, err := a.Start(&netsmtp.ServerInfo{Name: "smtp.example.com", TLS: false}); err == nil {
		t.Fatal("LOGIN over an unencrypted connection must be refused")
	}
	mech, _, err := a.Start(&netsmtp.ServerInfo{Name: "smtp.example.com", TLS: true})
	if err != nil || mech != "LOGIN" {
		t.Fatalf("Start = %q, %v", mech, err)
	}
	if r, _ := a.Next([]byte("Username:"), true); string(r) != "user" {
		t.Fatalf("username reply = %q", r)
	}
	if r, _ := a.Next([]byte("Password:"), true); string(r) != "secret" {
		t.Fatalf("password reply = %q", r)
	}
	if r, err := a.Next(nil, false); r != nil || err != nil {
		t.Fatalf("final = %q, %v", r, err)
	}
}

// When IMAP is unavailable after delivery, the Sent copy and the draft
// deletion must stay pending for a later retry instead of being dropped,
// and the message itself must be recorded as sent (never re-sent).
func TestWorkerKeepsPostDeliveryWorkPending(t *testing.T) {
	f := newWorkerFixture(t)
	sends := 0
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) ([]string, error) {
		sends++
		return nil, nil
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
