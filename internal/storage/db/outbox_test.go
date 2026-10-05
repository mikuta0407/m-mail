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
