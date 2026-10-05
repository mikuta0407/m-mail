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
		Rejected: []string{"b@x"}, DeliveredTo: []string{"a@x"}, StartPostDelivery: true, PostAt: time.Now(),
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

// A draft whose UID is unknown is recorded by Message-ID and counts as
// follow-up work like one with a UID.
func TestOutboxDraftByMessageID(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	user, _ := db.CreateUser(ctx, "dm@example.com", "pw")
	acc, _ := db.CreateAccount(ctx, user.ID, storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "dm", EncryptedSecret: []byte("enc"),
	})
	drafts, _ := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "Drafts"})
	item, err := db.CreateOutbox(ctx, storagedb.CreateOutboxParams{
		AccountID: acc.ID, MimeRaw: []byte("m"), ToAddrs: []string{"a@x"}, Subject: "s",
		DraftMailboxID: drafts.ID, DraftMessageID: "<d@x>",
	})
	if err != nil {
		t.Fatal(err)
	}
	if item.DraftMailboxID != drafts.ID || item.DraftUID != 0 || item.DraftMessageID != "<d@x>" {
		t.Fatalf("draft = %q/%d/%q", item.DraftMailboxID, item.DraftUID, item.DraftMessageID)
	}
	if err := db.MarkOutboxDelivered(ctx, item.ID, false, time.Now().Add(-time.Second), nil); err != nil {
		t.Fatal(err)
	}
	due, err := db.GetPostDeliveryOutboxItems(ctx, 30)
	if err != nil || len(due) != 1 || due[0].DraftMessageID != "<d@x>" {
		t.Fatalf("due = %+v %v", due, err)
	}
	if due[0].FollowUpDone() {
		t.Fatal("follow-up done with the draft still to delete")
	}
	if err := db.CompleteOutboxDraftDeletion(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := db.GetOutboxItem(ctx, user.ID, item.ID)
	if got.DraftMailboxID != "" || got.DraftMessageID != "" || !got.FollowUpDone() {
		t.Fatalf("after deletion: %+v", got)
	}
}

// Recording the final delivery of a partially delivered item keeps the
// state of the post-delivery work started with the first delivery.
func TestOutboxDeliveredAfterPartialKeepsFollowUp(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	user, _ := db.CreateUser(ctx, "pd@example.com", "pw")
	acc, _ := db.CreateAccount(ctx, user.ID, storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "pd", EncryptedSecret: []byte("enc"),
	})
	inbox, _ := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "INBOX"})
	item, err := db.CreateOutbox(ctx, storagedb.CreateOutboxParams{
		AccountID: acc.ID, MimeRaw: []byte("m"), ToAddrs: []string{"a@x", "b@x"}, Subject: "s",
		Original: storagedb.OutboxOriginal{MailboxID: inbox.ID, UID: 3, Action: storagedb.OriginalActionReply},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.RequeueOutbox(ctx, item.ID, storagedb.RequeueOutboxParams{
		Retries: 1, NextRetry: time.Now().Add(time.Hour), ToAddrs: []string{"b@x"}, DeliveredTo: []string{"a@x"},
		StartPostDelivery: true, PostAt: time.Now().Add(-time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := db.GetOutboxItem(ctx, user.ID, item.ID)
	if got.Status != "pending" || !got.Delivered() || !got.SentCopyPending || !got.OriginalFlagPending {
		t.Fatalf("after partial delivery: %+v", got)
	}
	// Due for follow-up work although the delivery retry is an hour away.
	due, err := db.GetPostDeliveryOutboxItems(ctx, 30)
	if err != nil || len(due) != 1 {
		t.Fatalf("due = %+v %v", due, err)
	}
	if ok, err := db.ClaimOutboxPostDelivery(ctx, item.ID, time.Now().Add(time.Minute)); err != nil || !ok {
		t.Fatalf("claim = %v %v", ok, err)
	}
	if err := db.CompleteOutboxSentCopy(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.CompleteOutboxOriginalFlag(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkOutboxDelivered(ctx, item.ID, true, time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	got, _ = db.GetOutboxItem(ctx, user.ID, item.ID)
	if got.Status != "sent" || got.SentCopyPending || got.OriginalFlagPending || !got.FollowUpDone() {
		t.Fatalf("after final delivery: %+v", got)
	}
}
