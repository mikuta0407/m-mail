package db_test

import (
	"context"
	"testing"
	"time"

	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

func TestOutboxOutcomeFields(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	user, _ := db.CreateUser(ctx, "ob@example.com", "pw")
	acc, _ := db.CreateAccount(ctx, user.ID, storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "ob", EncryptedSecret: []byte("enc"),
	})
	item, err := db.CreateOutboxItem(ctx, acc.ID, []byte("mime"), nil, []string{"a@x", "b@x"}, "s")
	if err != nil {
		t.Fatal(err)
	}
	if item.RejectedRecipients == nil || len(item.RejectedRecipients) != 0 || item.DraftSaved {
		t.Fatalf("new item: rejected=%#v draft_saved=%v", item.RejectedRecipients, item.DraftSaved)
	}

	if err := db.ScheduleOutboxRetry(ctx, item.ID, 1, time.Now(), "421 busy"); err != nil {
		t.Fatal(err)
	}
	got, _ := db.GetOutboxItem(ctx, user.ID, item.ID)
	if got.Status != "pending" || got.Error != "421 busy" {
		t.Fatalf("after retry: status=%s error=%q", got.Status, got.Error)
	}

	if err := db.MarkOutboxDelivered(ctx, item.ID, true, time.Now(), []string{"b@x"}); err != nil {
		t.Fatal(err)
	}
	got, _ = db.GetOutboxItem(ctx, user.ID, item.ID)
	if got.Status != "sent" || got.Error != "" || len(got.RejectedRecipients) != 1 || got.RejectedRecipients[0] != "b@x" {
		t.Fatalf("after delivery: %+v", got)
	}
	if got.OriginalFlagPending {
		t.Fatal("original flag pending without an original")
	}

	if err := db.MarkOutboxFailedSavingDraft(ctx, item.ID, "550 no", []string{"a@x", "b@x"}, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.CompleteOutboxDraftSave(ctx, item.ID, true); err != nil {
		t.Fatal(err)
	}
	got, _ = db.GetOutboxItem(ctx, user.ID, item.ID)
	if got.Status != "failed" || !got.DraftSaved || got.DraftSavePending || len(got.RejectedRecipients) != 2 {
		t.Fatalf("after failure: %+v", got)
	}
}

func TestOutboxOriginalHeaderRoundTrip(t *testing.T) {
	o := storagedb.OutboxOriginal{MailboxID: "01HX-abc", UID: 42, UIDValidity: 7, Action: storagedb.OriginalActionReply}
	got, ok := storagedb.ParseOutboxOriginal(o.HeaderValue())
	if !ok || got != o {
		t.Fatalf("round trip = %+v, %v", got, ok)
	}
	for _, bad := range []string{"", "mailbox=x; uid=0; action=reply", "mailbox=x; uid=1; action=delete", "uid=1; action=reply", "mailbox=x; uid=abc; action=reply"} {
		if _, ok := storagedb.ParseOutboxOriginal(bad); ok {
			t.Errorf("ParseOutboxOriginal(%q) accepted", bad)
		}
	}
}

func TestOutboxRequeueAndCleanup(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	user, _ := db.CreateUser(ctx, "rq@example.com", "pw")
	acc, _ := db.CreateAccount(ctx, user.ID, storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "rq", EncryptedSecret: []byte("enc"),
	})
	item, err := db.CreateOutboxItem(ctx, acc.ID, []byte("mime"), nil, []string{"a@x", "b@x", "c@x"}, "s")
	if err != nil {
		t.Fatal(err)
	}
	if item.DeliveredTo == nil || len(item.DeliveredTo) != 0 {
		t.Fatalf("new item delivered_to = %#v", item.DeliveredTo)
	}
	if err := db.RequeueOutbox(ctx, item.ID, storagedb.RequeueOutboxParams{
		Retries: 2, NextRetry: time.Now(), Error: "451 later", ToAddrs: []string{"c@x"},
		Rejected: []string{"b@x"}, DeliveredTo: []string{"a@x"},
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := db.GetOutboxItem(ctx, user.ID, item.ID)
	if got.Status != "pending" || got.Retries != 2 || len(got.ToAddrs) != 1 || got.ToAddrs[0] != "c@x" ||
		len(got.DeliveredTo) != 1 || got.DeliveredTo[0] != "a@x" || len(got.RejectedRecipients) != 1 {
		t.Fatalf("after requeue: %+v", got)
	}

	// Pending items are never cleaned up; delivered ones without follow-up
	// work are, once old enough.
	future := time.Now().Add(time.Hour)
	if n, err := db.DeleteFinishedOutboxItems(ctx, future, 30); err != nil || n != 0 {
		t.Fatalf("pending item cleaned: n=%d err=%v", n, err)
	}
	if err := db.MarkOutboxDelivered(ctx, item.ID, true, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.DeleteFinishedOutboxItems(ctx, future, 30); n != 0 {
		t.Fatal("item with a pending Sent copy cleaned")
	}
	if err := db.CompleteOutboxSentCopy(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := db.DeleteFinishedOutboxItems(ctx, time.Now().Add(-time.Hour), 30); n != 0 {
		t.Fatal("recent item cleaned")
	}
	if n, err := db.DeleteFinishedOutboxItems(ctx, future, 30); err != nil || n != 1 {
		t.Fatalf("finished item not cleaned: n=%d err=%v", n, err)
	}
}
