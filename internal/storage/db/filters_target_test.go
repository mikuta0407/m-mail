package db_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/pressly/goose/v3"

	dbpkg "github.com/mikuta0407/m-mail/db"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

// Migration 00013 rebuilds the filter tables (nullable target, ON DELETE
// SET NULL) with foreign keys on, without losing filters or conditions.
func TestMigrationFilterTargetSetNullKeepsRows(t *testing.T) {
	sqlDB, err := sql.Open("sqlite", ":memory:?_pragma=foreign_keys(1)")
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
	if err := goose.UpTo(sqlDB, "migrations", 12); err != nil {
		t.Fatalf("migrate to 12: %v", err)
	}
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO users (id, email, password_hash) VALUES ('u', 'u@x', 'x')`)
	mustExec(`INSERT INTO accounts (id, user_id, imap_host, imap_port, imap_tls, smtp_host, smtp_port, smtp_tls, username, secret_encrypted)
		VALUES ('a', 'u', 'h', 993, 'tls', 'h', 465, 'tls', 'u', x'00')`)
	mustExec(`INSERT INTO mailboxes (id, account_id, name) VALUES ('in', 'a', 'INBOX'), ('t', 'a', 'Target')`)
	mustExec(`INSERT INTO mail_filters (id, user_id, account_id, name, target_mailbox_id) VALUES ('f', 'u', 'a', 'f', 't')`)
	mustExec(`INSERT INTO mail_filter_conditions (filter_id, field, value) VALUES ('f', 'mailbox', 'in'), ('f', 'subject', 's')`)

	if err := goose.Up(sqlDB, "migrations"); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	var n int
	if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM mail_filter_conditions WHERE filter_id = 'f'`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("conditions after migration = %d, %v", n, err)
	}
	mustExec(`DELETE FROM mailboxes WHERE id = 't'`)
	var target sql.NullString
	if err := sqlDB.QueryRow(`SELECT target_mailbox_id FROM mail_filters WHERE id = 'f'`).Scan(&target); err != nil || target.Valid {
		t.Fatalf("target after mailbox delete = %v, %v (want NULL, filter kept)", target, err)
	}
	// Deleting a filter still cascades to its conditions.
	mustExec(`DELETE FROM mail_filters WHERE id = 'f'`)
	if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM mail_filter_conditions`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("conditions after filter delete = %d, %v", n, err)
	}
}

func TestNotifyMailboxesSkipUnselectable(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	userID, accountID := createMailboxTestAccount(t, database)
	inbox, _ := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	parent, _ := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "Parent", Delimiter: "/", Attributes: []string{`\Noselect`}})
	for _, mb := range []storagedb.Mailbox{inbox, parent} {
		if err := database.UpsertNotificationPref(ctx, userID, mb.ID, true, false); err != nil {
			t.Fatal(err)
		}
	}
	got, err := database.ListNotifyMailboxes(ctx, accountID, 0)
	if err != nil || len(got) != 1 || got[0].ID != inbox.ID {
		t.Fatalf("ListNotifyMailboxes = %+v, %v", got, err)
	}
	if n, err := database.CountNotifyMailboxes(ctx, accountID, ""); err != nil || n != 1 {
		t.Fatalf("CountNotifyMailboxes = %d, %v", n, err)
	}
	if n, err := database.CountNotifyMailboxes(ctx, accountID, inbox.ID); err != nil || n != 0 {
		t.Fatalf("CountNotifyMailboxes excluding INBOX = %d, %v", n, err)
	}
	if parent.Selectable() || !inbox.Selectable() {
		t.Fatal("Selectable wrong")
	}
}

func TestAdvanceLastUIDIsMonotonicAndGuarded(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	_, accountID := createMailboxTestAccount(t, database)
	mb, _ := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	get := func() storagedb.Mailbox {
		m, err := database.GetMailboxByID(ctx, mb.ID)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	// No position yet: advancing does nothing (the pass baselines it).
	if err := database.AdvanceLastUID(ctx, mb.ID, 7, 10); err != nil {
		t.Fatal(err)
	}
	if m := get(); m.LastUIDSet {
		t.Fatalf("unset position was advanced: %+v", m)
	}
	if err := database.ResetMailboxUIDs(ctx, mb.ID, 7, 10); err != nil {
		t.Fatal(err)
	}
	_ = database.AdvanceLastUID(ctx, mb.ID, 7, 5)  // backwards: ignored
	_ = database.AdvanceLastUID(ctx, mb.ID, 8, 50) // other UIDVALIDITY: ignored
	if m := get(); m.LastUID != 10 {
		t.Fatalf("last_uid = %d, want 10", m.LastUID)
	}
	_ = database.AdvanceLastUID(ctx, mb.ID, 7, 12)
	if m := get(); m.LastUID != 12 {
		t.Fatalf("last_uid = %d, want 12", m.LastUID)
	}
	if err := database.ClearLastUID(ctx, mb.ID); err != nil {
		t.Fatal(err)
	}
	_ = database.AdvanceLastUID(ctx, mb.ID, 7, 13) // stale pass after clear
	if m := get(); m.LastUIDSet {
		t.Fatalf("cleared position restored: %+v", m)
	}
}

func TestDisableFiltersWithUnselectableTarget(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	userID, accountID := createMailboxTestAccount(t, database)
	inbox, _ := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	target, _ := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "T", Delimiter: "/"})
	f, err := database.CreateFilter(ctx, userID, storagedb.FilterParams{
		AccountID: accountID, Name: "f", Enabled: true, TargetMailboxID: target.ID,
		Conditions: []storagedb.FilterCondition{{Field: "mailbox", Value: inbox.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := database.DisableFiltersWithUnselectableTarget(ctx, accountID); err != nil || n != 0 {
		t.Fatalf("selectable target: n = %d, %v", n, err)
	}
	if _, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "T", Delimiter: "/", Attributes: []string{`\NoSelect`}}); err != nil {
		t.Fatal(err)
	}
	if n, err := database.DisableFiltersWithUnselectableTarget(ctx, accountID); err != nil || n != 1 {
		t.Fatalf("noselect target: n = %d, %v", n, err)
	}
	got, _ := database.GetFilter(ctx, userID, f.ID)
	if got.Enabled || got.TargetMailboxID != "" {
		t.Fatalf("filter not disabled and cleared: %+v", got)
	}
	if n, err := database.DisableFiltersWithUnselectableTarget(ctx, accountID); err != nil || n != 0 {
		t.Fatalf("second run: n = %d, %v", n, err)
	}
	if err := database.RenameMailbox(ctx, accountID, target.ID, "T2"); err != nil {
		t.Fatal(err)
	}
	if m, _ := database.GetMailboxByID(ctx, target.ID); m.Name != "T2" {
		t.Fatalf("rename: %+v", m)
	}
}

// Recording a UIDVALIDITY fills in an unknown one without touching the
// filter position; a changed one restarts a set position at the new end
// (or clears it when the end is unknown), only if nobody changed it first.
func TestRecordUIDValidity(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	_, accountID := createMailboxTestAccount(t, database)
	mb, _ := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "A", Delimiter: "/"})
	get := func() storagedb.Mailbox {
		m, err := database.GetMailboxByID(ctx, mb.ID)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	// Unknown before, no position: only the UIDVALIDITY is stored.
	if reset, err := database.RecordUIDValidity(ctx, mb.ID, 0, 7, 20); err != nil || reset {
		t.Fatalf("record: %v, %v", reset, err)
	}
	if m := get(); m.UIDValidity != 7 || m.LastUIDSet {
		t.Fatalf("after record: %+v", m)
	}
	// A position under the same UIDVALIDITY is not moved by a stale CAS.
	if err := database.ResetMailboxUIDs(ctx, mb.ID, 7, 10); err != nil {
		t.Fatal(err)
	}
	if reset, err := database.RecordUIDValidity(ctx, mb.ID, 6, 8, 30); err != nil || reset {
		t.Fatalf("stale record: %v, %v", reset, err)
	}
	if m := get(); m.UIDValidity != 7 || m.LastUID != 10 {
		t.Fatalf("stale record changed the row: %+v", m)
	}
	// Recreated folder: the position restarts at the new end.
	if reset, err := database.RecordUIDValidity(ctx, mb.ID, 7, 8, 3); err != nil || !reset {
		t.Fatalf("reset: %v, %v", reset, err)
	}
	if m := get(); m.UIDValidity != 8 || m.LastUID != 3 || !m.LastUIDSet {
		t.Fatalf("after reset: %+v", m)
	}
	// End unknown: the position is cleared.
	if reset, err := database.RecordUIDValidity(ctx, mb.ID, 8, 9, -1); err != nil || !reset {
		t.Fatalf("reset without end: %v, %v", reset, err)
	}
	if m := get(); m.UIDValidity != 9 || m.LastUIDSet {
		t.Fatalf("after reset without end: %+v", m)
	}
}
