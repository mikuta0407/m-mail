package db_test

import (
	"context"
	"slices"
	"testing"

	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

func mailboxFilter(enabled bool, target string, sources ...string) storagedb.MailFilter {
	f := storagedb.MailFilter{Enabled: enabled, TargetMailboxID: target}
	for _, s := range sources {
		f.Conditions = append(f.Conditions, storagedb.FilterCondition{Field: "mailbox", Value: s})
	}
	return f
}

func TestFindFilterCycle(t *testing.T) {
	tests := []struct {
		name    string
		filters []storagedb.MailFilter
		want    []string
	}{
		{"chain", []storagedb.MailFilter{mailboxFilter(true, "B", "A"), mailboxFilter(true, "C", "B")}, nil},
		{"self target ignored", []storagedb.MailFilter{mailboxFilter(true, "A", "A", "B")}, nil},
		{"disabled ignored", []storagedb.MailFilter{mailboxFilter(true, "B", "A"), mailboxFilter(false, "A", "B")}, nil},
		{"two-cycle", []storagedb.MailFilter{mailboxFilter(true, "B", "A"), mailboxFilter(true, "A", "B")}, []string{"A", "B", "A"}},
		{"three-cycle", []storagedb.MailFilter{
			mailboxFilter(true, "B", "A"), mailboxFilter(true, "C", "B"), mailboxFilter(true, "A", "C", "X"),
		}, []string{"A", "B", "C", "A"}},
	}
	for _, tt := range tests {
		if got := storagedb.FindFilterCycle(tt.filters); !slices.Equal(got, tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestDeleteMailboxesExceptHandlesFilters(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	userID, accountID := createMailboxTestAccount(t, database)
	mk := func(name string) storagedb.Mailbox {
		mb, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: name, Delimiter: "/"})
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	inbox, gone, other, target := mk("INBOX"), mk("Gone"), mk("Other"), mk("Target")
	create := func(name, targetID string, sources ...string) storagedb.MailFilter {
		p := storagedb.FilterParams{AccountID: accountID, Name: name, Enabled: true, TargetMailboxID: targetID}
		for _, s := range sources {
			p.Conditions = append(p.Conditions, storagedb.FilterCondition{Field: "mailbox", Value: s})
		}
		f, err := database.CreateFilter(ctx, userID, p)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	keepsSource := create("keeps", target.ID, inbox.ID, gone.ID)
	losesSource := create("loses", target.ID, gone.ID)
	losesTarget := create("target", gone.ID, other.ID)

	removed, err := database.DeleteMailboxesExcept(ctx, accountID, []string{"INBOX", "Other", "Target"})
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || removed[0].ID != gone.ID {
		t.Fatalf("removed = %+v", removed)
	}
	f, err := database.GetFilter(ctx, userID, keepsSource.ID)
	if err != nil || !f.Enabled || len(f.Conditions) != 1 || f.Conditions[0].Value != inbox.ID {
		t.Fatalf("keeps: %+v, %v", f, err)
	}
	f, err = database.GetFilter(ctx, userID, losesSource.ID)
	if err != nil || f.Enabled || len(f.Conditions) != 0 {
		t.Fatalf("loses: %+v, %v", f, err)
	}
	// A filter targeting the removed mailbox is kept, disabled and without
	// a target, so the user can pick a new one.
	f, err = database.GetFilter(ctx, userID, losesTarget.ID)
	if err != nil || f.Enabled || f.TargetMailboxID != "" || len(f.Conditions) != 1 {
		t.Fatalf("filter targeting removed mailbox: %+v, %v", f, err)
	}
}

func TestInitializeLastUIDDistinguishesEmptyFromUnset(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	_, accountID := createMailboxTestAccount(t, database)
	mb, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "INBOX"})
	if err != nil {
		t.Fatal(err)
	}
	if mb.LastUIDSet {
		t.Fatal("new mailbox has a position")
	}
	if err := database.InitializeLastUID(ctx, mb.ID, 7, 0); err != nil {
		t.Fatal(err)
	}
	if err := database.InitializeLastUID(ctx, mb.ID, 7, 42); err != nil {
		t.Fatal(err)
	}
	mb, _ = database.GetMailboxByID(ctx, mb.ID)
	if !mb.LastUIDSet || mb.LastUID != 0 || mb.UIDValidity != 7 {
		t.Fatalf("got set=%v last=%d validity=%d; want set, 0, 7", mb.LastUIDSet, mb.LastUID, mb.UIDValidity)
	}
}

func TestGetMailboxByAttributeIsDeterministic(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	_, accountID := createMailboxTestAccount(t, database)
	for _, p := range []storagedb.MailboxUpsertParams{
		{Name: "A-lower", Attributes: []string{`\sent`}},
		{Name: "Z-exact", Attributes: []string{`\Sent`}},
		{Name: "B-lower", Attributes: []string{`\SENT`}},
	} {
		if _, err := database.UpsertMailbox(ctx, accountID, p); err != nil {
			t.Fatal(err)
		}
	}
	mb, err := database.GetMailboxByAttribute(ctx, accountID, `\Sent`)
	if err != nil || mb.Name != "Z-exact" {
		t.Fatalf("got %q, %v; want Z-exact", mb.Name, err)
	}
}
