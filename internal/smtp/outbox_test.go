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
		// Configuration problems retrying cannot fix.
		{permanent(errors.New("auth: refusing to send the password over an unencrypted connection")), true},
		{fmt.Errorf("x: %w", permanent(errors.New("decrypt: bad key"))), true},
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
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) (Result, error) {
		return Result{}, fmt.Errorf("RCPT TO: %w", &textproto.Error{Code: 550, Msg: "mailbox unavailable"})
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
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) (Result, error) {
		return Result{}, &textproto.Error{Code: 421, Msg: "busy"}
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
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) (Result, error) {
		return Result{Rejected: []string{"bad@example.com"}}, nil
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
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) (Result, error) {
		return Result{}, nil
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
	res, err := deliver(c, "me@x", []string{"good@x", "bad@x"}, []byte("msg"))
	if err != nil || !c.sent || len(res.Rejected) != 1 || res.Rejected[0] != "bad@x" {
		t.Fatalf("partial: res=%+v err=%v sent=%v", res, err, c.sent)
	}

	c = &fakeSMTP{rcpt: map[string]error{"a@x": reject, "b@x": reject}}
	res, err = deliver(c, "me@x", []string{"a@x", "b@x"}, []byte("msg"))
	if err == nil || !isPermanent(err) || c.sent || len(res.Rejected) != 2 {
		t.Fatalf("all rejected: res=%+v err=%v sent=%v", res, err, c.sent)
	}

	// A temporarily refused recipient (greylisting) doesn't hold up the
	// others: it is reported as deferred.
	later := &textproto.Error{Code: 451, Msg: "later"}
	c = &fakeSMTP{rcpt: map[string]error{"a@x": later}}
	res, err = deliver(c, "me@x", []string{"a@x", "b@x"}, []byte("msg"))
	if err != nil || !c.sent || len(res.Deferred) != 1 || res.Deferred[0] != "a@x" {
		t.Fatalf("deferred: res=%+v err=%v sent=%v", res, err, c.sent)
	}

	// Nobody accepted, one only temporarily: a temporary failure.
	c = &fakeSMTP{rcpt: map[string]error{"a@x": later, "b@x": reject}}
	res, err = deliver(c, "me@x", []string{"a@x", "b@x"}, []byte("msg"))
	if err == nil || isPermanent(err) || c.sent || len(res.Deferred) != 1 || len(res.Rejected) != 1 {
		t.Fatalf("temporary: res=%+v err=%v sent=%v", res, err, c.sent)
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
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) (Result, error) {
		sends++
		return Result{}, nil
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

func TestSendConfigErrorsArePermanent(t *testing.T) {
	crypto, err := auth.NewCrypto(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	// The secret cannot be decrypted.
	_, err = Send(db.AccountWithSecret{EncryptedSecret: []byte("garbage")}, crypto, []string{"a@x"}, []byte("m"))
	if err == nil || !isPermanent(err) {
		t.Fatalf("decrypt failure: err=%v permanent=%v", err, isPermanent(err))
	}
	secret, err := crypto.Encrypt([]byte("pw"))
	if err != nil {
		t.Fatal(err)
	}
	acc := db.AccountWithSecret{EncryptedSecret: secret}
	acc.SMTPTLS = "bogus"
	if _, err := Send(acc, crypto, []string{"a@x"}, []byte("m")); err == nil || !isPermanent(err) {
		t.Fatalf("unknown tls mode: err=%v", err)
	}
}

// A temporary failure is retried for days, not minutes.
func TestRetryDelayAndWindow(t *testing.T) {
	var total time.Duration
	n := 0
	for ; total < maxRetryAge; n++ {
		d := retryDelay(n)
		if d > retryMaxDelay {
			t.Fatalf("delay %d = %v, above cap", n, d)
		}
		total += d
	}
	if n >= maxRetries {
		t.Fatalf("maxRetries (%d) would cut the window short (%d attempts needed)", maxRetries, n)
	}
	if retryDelay(0) != retryBaseDelay || retryDelay(10) != retryMaxDelay || retryDelay(1000) != retryMaxDelay {
		t.Fatalf("delays: %v %v %v", retryDelay(0), retryDelay(10), retryDelay(1000))
	}
}

func TestWorkerFailsAfterRetryWindow(t *testing.T) {
	f := newWorkerFixture(t)
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) (Result, error) {
		return Result{}, &textproto.Error{Code: 421, Msg: "busy"}
	}
	item := f.enqueue(t, "", 0)
	if item.CreatedAt.IsZero() {
		t.Fatal("created_at not read")
	}
	// Still well within the window after several retries.
	item.Retries = 10
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	if got := f.get(t, item.ID); got.Status != "pending" || got.Retries != 11 {
		t.Fatalf("status=%s retries=%d, want pending/11", got.Status, got.Retries)
	}
	if _, err := f.db.ExecContext(context.Background(),
		`UPDATE outbox SET status='pending', created_at=? WHERE id=?`,
		time.Now().Add(-maxRetryAge-time.Minute).UTC().Format("2006-01-02T15:04:05Z"), item.ID); err != nil {
		t.Fatal(err)
	}
	item = f.get(t, item.ID)
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	f.w.bg.Wait()
	if got := f.get(t, item.ID); got.Status != "failed" || !got.DraftSavePending {
		t.Fatalf("status=%s draftSavePending=%v, want failed with a Drafts copy pending", got.Status, got.DraftSavePending)
	}
}

// Deferred recipients are retried alone; those already delivered to are
// never sent the message again, and permanently rejected ones are dropped.
func TestWorkerRetriesOnlyDeferredRecipients(t *testing.T) {
	f := newWorkerFixture(t)
	var calls [][]string
	f.w.send = func(_ db.AccountWithSecret, _ *auth.Crypto, to []string, _ []byte) (Result, error) {
		calls = append(calls, append([]string(nil), to...))
		if len(calls) == 1 {
			return Result{Rejected: []string{"bad@x"}, Deferred: []string{"grey@x"}}, nil
		}
		return Result{}, nil
	}
	item, err := f.db.CreateOutboxItem(context.Background(), f.accID, []byte("mime"), nil,
		[]string{"ok@x", "bad@x", "grey@x"}, "s")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	f.w.bg.Wait()
	got := f.get(t, item.ID)
	if got.Status != "pending" || strings.Join(got.ToAddrs, ",") != "grey@x" ||
		strings.Join(got.DeliveredTo, ",") != "ok@x" || strings.Join(got.RejectedRecipients, ",") != "bad@x" {
		t.Fatalf("after partial delivery: %+v", got)
	}
	if !strings.Contains(got.Error, "grey@x") {
		t.Fatalf("error = %q", got.Error)
	}
	// The post-delivery work started with the first delivery (and stays
	// pending here, IMAP being unavailable) instead of waiting for grey@x.
	if !got.SentCopyPending || got.PostAttempts != 1 || got.FollowUpDone() {
		t.Fatalf("post-delivery after partial delivery: pending=%v attempts=%d", got.SentCopyPending, got.PostAttempts)
	}
	if err := f.db.ScheduleOutboxPostRetry(context.Background(), item.ID, 1, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	due, err := f.db.GetPostDeliveryOutboxItems(context.Background(), maxPostAttempts)
	if err != nil || len(due) != 1 || due[0].ID != item.ID {
		t.Fatalf("follow-up items = %+v %v, want the partially delivered item", due, err)
	}

	if err := f.w.processOne(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	f.w.bg.Wait()
	got = f.get(t, item.ID)
	if len(calls) != 2 || strings.Join(calls[1], ",") != "grey@x" {
		t.Fatalf("calls = %v", calls)
	}
	if got.Status != "sent" || strings.Join(got.RejectedRecipients, ",") != "bad@x" {
		t.Fatalf("after retry: status=%s rejected=%v", got.Status, got.RejectedRecipients)
	}
	// The last delivery neither restarts nor re-runs the follow-up work.
	if !got.SentCopyPending || got.PostAttempts != 1 {
		t.Fatalf("follow-up after final delivery: pending=%v attempts=%d, want left as it was",
			got.SentCopyPending, got.PostAttempts)
	}
}

// A partial delivery starts the post-delivery work once: further partial
// deliveries (another deferred recipient accepting) don't restart it.
func TestWorkerPartialDeliveryStartsFollowUpOnce(t *testing.T) {
	f := newWorkerFixture(t)
	f.w.send = func(_ db.AccountWithSecret, _ *auth.Crypto, to []string, _ []byte) (Result, error) {
		return Result{Deferred: to[1:]}, nil
	}
	item, err := f.db.CreateOutboxItem(context.Background(), f.accID, []byte("mime"), nil, []string{"a@x", "b@x", "c@x"}, "s")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.w.processOne(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	f.w.bg.Wait()
	got := f.get(t, item.ID)
	if got.PostAttempts != 1 || !got.SentCopyPending {
		t.Fatalf("first partial delivery: %+v", got)
	}
	if err := f.db.CompleteOutboxSentCopy(context.Background(), item.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.w.processOne(context.Background(), f.get(t, item.ID)); err != nil {
		t.Fatal(err)
	}
	f.w.bg.Wait()
	got = f.get(t, item.ID)
	if got.Status != "pending" || strings.Join(got.DeliveredTo, ",") != "a@x,b@x" || strings.Join(got.ToAddrs, ",") != "c@x" {
		t.Fatalf("second partial delivery: %+v", got)
	}
	if got.SentCopyPending || got.PostAttempts != 1 || !got.FollowUpDone() {
		t.Fatalf("follow-up restarted: pending=%v attempts=%d", got.SentCopyPending, got.PostAttempts)
	}
}

// Once some recipients got the message, a final failure for the others
// records it as sent (with those as rejected), not as failed.
func TestWorkerPartialDeliveryThenPermanentFailureIsSent(t *testing.T) {
	f := newWorkerFixture(t)
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) (Result, error) {
		return Result{Rejected: []string{"grey@x"}}, fmt.Errorf("all recipients rejected: %w", &textproto.Error{Code: 550, Msg: "no"})
	}
	item, err := f.db.CreateOutboxItem(context.Background(), f.accID, []byte("mime"), nil, []string{"grey@x"}, "s")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.RequeueOutbox(context.Background(), item.ID, db.RequeueOutboxParams{
		Retries: 1, NextRetry: time.Now(), ToAddrs: []string{"grey@x"}, DeliveredTo: []string{"ok@x"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.w.processOne(context.Background(), f.get(t, item.ID)); err != nil {
		t.Fatal(err)
	}
	f.w.bg.Wait()
	got := f.get(t, item.ID)
	if got.Status != "sent" || strings.Join(got.RejectedRecipients, ",") != "grey@x" || got.DraftSavePending {
		t.Fatalf("status=%s rejected=%v draftSavePending=%v", got.Status, got.RejectedRecipients, got.DraftSavePending)
	}
}

// The copy saved to Drafts after a failure is what was to be sent (with
// Bcc), carrying the original so a later send still flags it.
func TestFailedDraftCopy(t *testing.T) {
	item := db.OutboxItem{MimeRaw: []byte("To: a@x\r\n\r\nb"), SentMimeRaw: []byte("To: a@x\r\nBcc: c@x\r\n\r\nb")}
	if got := string(failedDraftCopy(item)); got != string(item.SentMimeRaw) {
		t.Fatalf("copy = %q", got)
	}
	item.Original = db.OutboxOriginal{MailboxID: "mb1", UID: 7, UIDValidity: 3, Action: db.OriginalActionReply}
	got := string(failedDraftCopy(item))
	if !strings.HasPrefix(got, db.OriginalHeader+": mailbox=mb1; uid=7; uidvalidity=3; action=reply\r\n") ||
		!strings.HasSuffix(got, string(item.SentMimeRaw)) {
		t.Fatalf("copy = %q", got)
	}
}

// A failed message is always saved to Drafts, even when the draft it was
// composed from still exists (it may be older than what was sent); the
// draft is deleted only once the copy is stored. With IMAP unavailable both
// stay pending.
func TestWorkerFailedWithDraftKeepsDraftUntilCopySaved(t *testing.T) {
	f := newWorkerFixture(t)
	f.w.send = func(db.AccountWithSecret, *auth.Crypto, []string, []byte) (Result, error) {
		return Result{}, &textproto.Error{Code: 554, Msg: "rejected"}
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
	if got.Status != "failed" || !got.DraftSavePending || got.DraftSaved || got.DraftUID != 42 {
		t.Fatalf("after failure: %+v", got)
	}
}

func TestWorkerCleanupDeletesOldFinishedItems(t *testing.T) {
	f := newWorkerFixture(t)
	ctx := context.Background()
	old := time.Now().Add(-outboxRetention - time.Hour).UTC().Format("2006-01-02T15:04:05Z")

	done := f.enqueue(t, "", 0)
	if err := f.db.MarkOutboxDelivered(ctx, done.ID, false, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	pending := f.enqueue(t, "", 0)
	recent := f.enqueue(t, "", 0)
	if err := f.db.MarkOutboxDelivered(ctx, recent.ID, false, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{done.ID, pending.ID} {
		if _, err := f.db.ExecContext(ctx, `UPDATE outbox SET updated_at=? WHERE id=?`, old, id); err != nil {
			t.Fatal(err)
		}
	}
	f.w.cleanup(ctx)
	if _, err := f.db.GetOutboxItem(ctx, f.userID, done.ID); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("old finished item: err = %v, want deleted", err)
	}
	for _, id := range []string{pending.ID, recent.ID} {
		if _, err := f.db.GetOutboxItem(ctx, f.userID, id); err != nil {
			t.Fatalf("item %s deleted: %v", id, err)
		}
	}
}
