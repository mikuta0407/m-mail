package db_test

import (
	"context"
	"testing"

	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

func createMailboxTestAccount(t *testing.T, database *storagedb.DB) (string, string) {
	t.Helper()
	ctx := context.Background()
	user, err := database.CreateUser(ctx, "mailbox-owner@example.com", "pw")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	account, err := database.CreateAccount(ctx, user.ID, storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "mailbox-owner@example.com", EncryptedSecret: []byte("enc"),
	})
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	return user.ID, account.ID
}

func TestUpsertMailboxScansUnreadCount(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	_, accountID := createMailboxTestAccount(t, database)

	mailbox, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{
		Name: "INBOX", Delimiter: "/", Attributes: []string{`\HasNoChildren`},
	})
	if err != nil {
		t.Fatalf("UpsertMailbox insert: %v", err)
	}
	if err := database.UpdateUnreadCount(ctx, mailbox.ID, 7); err != nil {
		t.Fatalf("UpdateUnreadCount: %v", err)
	}

	updated, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{
		Name: "INBOX", Delimiter: "/", Attributes: []string{`\HasNoChildren`, `\Inbox`},
	})
	if err != nil {
		t.Fatalf("UpsertMailbox update: %v", err)
	}
	if updated.UnreadCount != 7 {
		t.Fatalf("UnreadCount = %d, want 7", updated.UnreadCount)
	}
}

func TestListNotifyMailboxesScansUnreadCount(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	userID, accountID := createMailboxTestAccount(t, database)

	mailbox, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{
		Name: "INBOX", Delimiter: "/", Attributes: []string{`\Inbox`},
	})
	if err != nil {
		t.Fatalf("UpsertMailbox: %v", err)
	}
	if err := database.UpdateUnreadCount(ctx, mailbox.ID, 3); err != nil {
		t.Fatalf("UpdateUnreadCount: %v", err)
	}
	if err := database.UpsertNotificationPref(ctx, userID, mailbox.ID, true, false); err != nil {
		t.Fatalf("UpsertNotificationPref: %v", err)
	}

	mailboxes, err := database.ListNotifyMailboxes(ctx, accountID, 10)
	if err != nil {
		t.Fatalf("ListNotifyMailboxes: %v", err)
	}
	if len(mailboxes) != 1 {
		t.Fatalf("len(mailboxes) = %d, want 1", len(mailboxes))
	}
	if mailboxes[0].UnreadCount != 3 {
		t.Fatalf("UnreadCount = %d, want 3", mailboxes[0].UnreadCount)
	}
}

func TestGetMailboxByAttributeScansUnreadCount(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	_, accountID := createMailboxTestAccount(t, database)

	mailbox, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{
		Name: "Sent", Delimiter: "/", Attributes: []string{`\Sent`},
	})
	if err != nil {
		t.Fatalf("UpsertMailbox: %v", err)
	}
	if err := database.UpdateUnreadCount(ctx, mailbox.ID, 1); err != nil {
		t.Fatalf("UpdateUnreadCount: %v", err)
	}

	found, err := database.GetMailboxByAttribute(ctx, accountID, `\Sent`)
	if err != nil {
		t.Fatalf("GetMailboxByAttribute: %v", err)
	}
	if found.ID != mailbox.ID {
		t.Fatalf("ID = %q, want %q", found.ID, mailbox.ID)
	}
	if found.UnreadCount != 1 {
		t.Fatalf("UnreadCount = %d, want 1", found.UnreadCount)
	}
}
