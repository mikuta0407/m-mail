package db_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	dbpkg "github.com/mikuta0407/m-mail/db"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

// openTestDB opens an in-memory SQLite DB with migrations applied.
func openTestDB(t *testing.T) *storagedb.DB {
	t.Helper()
	db, err := storagedb.New(":memory:", dbpkg.Migrations)
	if err != nil {
		t.Fatalf("openTestDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestCreateAndGetUser(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	user, err := db.CreateUser(ctx, "alice@example.com", "hashed-pw")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if user.ID == "" {
		t.Error("user.ID is empty")
	}
	if user.Email != "alice@example.com" {
		t.Errorf("Email = %q, want %q", user.Email, "alice@example.com")
	}

	got, err := db.GetUserByEmail(ctx, "alice@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if got.ID != user.ID {
		t.Errorf("GetUserByEmail ID mismatch: %q != %q", got.ID, user.ID)
	}
}

func TestRegisterUserBootstrapOnly(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	first, err := db.RegisterUser(ctx, "first@example.com", "hashed-pw", false)
	if err != nil {
		t.Fatalf("RegisterUser first: %v", err)
	}
	if first.Email != "first@example.com" || !first.IsAdmin {
		t.Fatalf("first user = %+v, want first@example.com as admin", first)
	}

	_, err = db.RegisterUser(ctx, "second@example.com", "hashed-pw", false)
	if !errors.Is(err, storagedb.ErrRegistrationClosed) {
		t.Fatalf("expected ErrRegistrationClosed, got %v", err)
	}
}

func TestGetUserByEmail_NotFound(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	_, err := db.GetUserByEmail(ctx, "nobody@example.com")
	if !errors.Is(err, storagedb.ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestCreateAndListAccounts(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	user, _ := db.CreateUser(ctx, "bob@example.com", "pw")

	params := storagedb.CreateAccountParams{
		DisplayName:     "Test Gmail",
		IMAPHost:        "imap.gmail.com",
		IMAPPort:        993,
		IMAPTLS:         "tls",
		SMTPHost:        "smtp.gmail.com",
		SMTPPort:        587,
		SMTPTLS:         "starttls",
		Username:        "bob@example.com",
		EncryptedSecret: []byte("fake-encrypted"),
	}

	account, err := db.CreateAccount(ctx, user.ID, params)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	if account.ID == "" {
		t.Error("account.ID is empty")
	}
	if account.IMAPHost != "imap.gmail.com" {
		t.Errorf("IMAPHost = %q", account.IMAPHost)
	}

	accounts, err := db.ListAccounts(ctx, user.ID)
	if err != nil {
		t.Fatalf("ListAccounts: %v", err)
	}
	if len(accounts) != 1 {
		t.Errorf("ListAccounts len = %d, want 1", len(accounts))
	}
	if accounts[0].ID != account.ID {
		t.Errorf("account ID mismatch")
	}
}

func TestDeleteAccount(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	user, _ := db.CreateUser(ctx, "charlie@example.com", "pw")
	params := storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "charlie", EncryptedSecret: []byte("enc"),
	}
	acc, _ := db.CreateAccount(ctx, user.ID, params)

	if err := db.DeleteAccount(ctx, user.ID, acc.ID); err != nil {
		t.Fatalf("DeleteAccount: %v", err)
	}

	accounts, _ := db.ListAccounts(ctx, user.ID)
	if len(accounts) != 0 {
		t.Errorf("expected 0 accounts after delete, got %d", len(accounts))
	}
}

func TestCreateOutboxItem(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	user, _ := db.CreateUser(ctx, "dave@example.com", "pw")
	acc, _ := db.CreateAccount(ctx, user.ID, storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "dave", EncryptedSecret: []byte("enc"),
	})

	item, err := db.CreateOutboxItem(ctx, acc.ID, []byte("raw mime"), nil, []string{"to@example.com"}, "Hello")
	if err != nil {
		t.Fatalf("CreateOutboxItem: %v", err)
	}
	if item.Status != "pending" {
		t.Errorf("Status = %q, want pending", item.Status)
	}
	if item.Subject != "Hello" {
		t.Errorf("Subject = %q, want Hello", item.Subject)
	}
}

func TestMarkOutboxSentAndFailed(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	user, _ := db.CreateUser(ctx, "eve@example.com", "pw")
	acc, _ := db.CreateAccount(ctx, user.ID, storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "eve", EncryptedSecret: []byte("enc"),
	})

	item, _ := db.CreateOutboxItem(ctx, acc.ID, []byte("mime"), nil, []string{"to@example.com"}, "Subj")

	if _, err := db.MarkOutboxSending(ctx, item.ID); err != nil {
		t.Fatalf("MarkOutboxSending: %v", err)
	}
	if err := db.MarkOutboxSent(ctx, item.ID); err != nil {
		t.Fatalf("MarkOutboxSent: %v", err)
	}

	got, err := db.GetOutboxItem(ctx, user.ID, item.ID)
	if err != nil {
		t.Fatalf("GetOutboxItem: %v", err)
	}
	if got.Status != "sent" {
		t.Errorf("Status = %q, want sent", got.Status)
	}
}

func TestUpsertMailboxAndGetByAttribute(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	user, _ := db.CreateUser(ctx, "frank@example.com", "pw")
	acc, err := db.CreateAccount(ctx, user.ID, storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "frank@example.com", EncryptedSecret: []byte("x"),
	})
	if err != nil {
		t.Fatal(err)
	}

	mb, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{
		Name: "[Gmail]/Sent Mail", Delimiter: "/", Attributes: []string{`\Sent`, `\HasNoChildren`},
	})
	if err != nil {
		t.Fatalf("UpsertMailbox: %v", err)
	}
	got, err := db.GetMailboxByAttribute(ctx, acc.ID, `\Sent`)
	if err != nil {
		t.Fatalf("GetMailboxByAttribute: %v", err)
	}
	if got.ID != mb.ID || got.Name != "[Gmail]/Sent Mail" {
		t.Errorf("got %+v, want %s", got, mb.Name)
	}
}

func TestGetUserByEmail_CaseInsensitive(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	user, err := db.CreateUser(ctx, "  Alice@Example.COM ", "pw")
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != "alice@example.com" {
		t.Errorf("stored email = %q, want normalised", user.Email)
	}
	got, err := db.GetUserByEmail(ctx, "ALICE@example.com")
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	if got.ID != user.ID {
		t.Errorf("ID mismatch")
	}
	if _, err := db.CreateUser(ctx, "alice@EXAMPLE.com", "pw"); err == nil {
		t.Error("expected duplicate (case-only) email to be rejected")
	}
}

func TestSessionGeneration(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	user, _ := db.CreateUser(ctx, "gen@example.com", "pw")
	if user.SessionGeneration != 0 {
		t.Fatalf("initial generation = %d", user.SessionGeneration)
	}
	if err := db.IncrementSessionGeneration(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	gen, err := db.GetSessionGeneration(ctx, user.ID)
	if err != nil || gen != 1 {
		t.Fatalf("generation = %d, %v; want 1", gen, err)
	}
	if _, err := db.GetSessionGeneration(ctx, "missing"); !errors.Is(err, storagedb.ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestListNotifyMailboxes_OnlyOwnerPrefs(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	owner, _ := db.CreateUser(ctx, "owner@example.com", "pw")
	other, _ := db.CreateUser(ctx, "other@example.com", "pw")
	acc, _ := db.CreateAccount(ctx, owner.ID, storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "owner", EncryptedSecret: []byte("x"),
	})
	inbox, _ := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	work, _ := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "Work", Delimiter: "/"})

	// A pref row written by another user must not enable IDLE.
	if err := db.UpsertNotificationPref(ctx, other.ID, work.ID, true, false); err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertNotificationPref(ctx, owner.ID, inbox.ID, true, false); err != nil {
		t.Fatal(err)
	}

	got, err := db.ListNotifyMailboxes(ctx, acc.ID, 10)
	if err != nil {
		t.Fatalf("ListNotifyMailboxes: %v", err)
	}
	if len(got) != 1 || got[0].ID != inbox.ID {
		t.Errorf("got %+v, want only INBOX", got)
	}

	if _, err := db.GetNotificationPref(ctx, other.ID, inbox.ID); !errors.Is(err, storagedb.ErrNotFound) {
		t.Errorf("GetNotificationPref for non-owner: expected ErrNotFound, got %v", err)
	}
}

// Migration 00009 lowercases existing emails, except rows that would collide.
func TestMigration_LowercasesEmails(t *testing.T) {
	sqlDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()

	goose.SetBaseFS(dbpkg.Migrations)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpTo(sqlDB, "migrations", 6); err != nil {
		t.Fatalf("migrate to 6: %v", err)
	}
	for _, email := range []string{"Solo@Example.com", "Dup@example.com", "dup@example.com"} {
		if _, err := sqlDB.Exec(`INSERT INTO users (email, password_hash) VALUES (?, 'x')`, email); err != nil {
			t.Fatal(err)
		}
	}
	if err := goose.Up(sqlDB, "migrations"); err != nil {
		t.Fatalf("migrate up: %v", err)
	}

	rows, err := sqlDB.Query(`SELECT email FROM users ORDER BY email`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			t.Fatal(err)
		}
		got = append(got, e)
	}
	rows.Close()
	want := []string{"Dup@example.com", "dup@example.com", "solo@example.com"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("emails = %v, want %v", got, want)
	}

	// Of legacy rows differing only in case, the exact match wins.
	db := &storagedb.DB{DB: sqlDB}
	u, err := db.GetUserByEmail(context.Background(), "DUP@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "dup@example.com" {
		t.Errorf("lookup returned %q", u.Email)
	}
	// Each legacy spelling stays reachable when typed exactly.
	for _, typed := range []string{"Dup@example.com", " dup@example.com "} {
		u, err := db.GetUserByEmail(context.Background(), typed)
		if err != nil {
			t.Fatal(err)
		}
		if u.Email != strings.TrimSpace(typed) {
			t.Errorf("lookup %q returned %q", typed, u.Email)
		}
	}
}
