package db_test

import (
	"context"
	"testing"

	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

func TestNotificationPrefsIncludeAccount(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	user, _ := db.CreateUser(ctx, "np@example.com", "pw")
	newAccount := func(displayName, email, username, createdAt string) storagedb.Account {
		acc, err := db.CreateAccount(ctx, user.ID, storagedb.CreateAccountParams{
			DisplayName: displayName, EmailAddress: email,
			IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
			SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
			Username: username, EncryptedSecret: []byte("enc"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE accounts SET created_at=? WHERE id=?`, createdAt, acc.ID); err != nil {
			t.Fatal(err)
		}
		return acc
	}
	// Created later but listed second: ordering is by account age.
	work := newAccount("仕事用", "work@example.com", "work", "2024-02-01T00:00:00Z")
	home := newAccount("", "home@example.com", "home", "2024-01-01T00:00:00Z")
	for _, mb := range []struct {
		acc  storagedb.Account
		name string
	}{{work, "INBOX"}, {home, "Zeta"}, {home, "INBOX"}} {
		if _, err := db.UpsertMailbox(ctx, mb.acc.ID, storagedb.MailboxUpsertParams{Name: mb.name}); err != nil {
			t.Fatal(err)
		}
	}

	prefs, err := db.GetNotificationPrefs(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ accountID, accountName, mailbox string }{
		{home.ID, "home@example.com", "INBOX"},
		{home.ID, "home@example.com", "Zeta"},
		{work.ID, "仕事用", "INBOX"},
	}
	if len(prefs) != len(want) {
		t.Fatalf("prefs = %+v", prefs)
	}
	for i, w := range want {
		p := prefs[i]
		if p.AccountID != w.accountID || p.AccountName != w.accountName || p.MailboxName != w.mailbox {
			t.Errorf("prefs[%d] = %+v, want %+v", i, p, w)
		}
	}

	one, err := db.GetNotificationPref(ctx, user.ID, prefs[2].MailboxID)
	if err != nil || one.AccountID != work.ID || one.AccountName != "仕事用" {
		t.Fatalf("GetNotificationPref = %+v, %v", one, err)
	}
}
