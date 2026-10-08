package db_test

import (
	"context"
	"errors"
	"testing"

	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

func TestCreateListUpdateDeleteFilter(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	userID, accountID := createMailboxTestAccount(t, database)

	source, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	if err != nil {
		t.Fatalf("UpsertMailbox source: %v", err)
	}
	target, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "Archive", Delimiter: "/"})
	if err != nil {
		t.Fatalf("UpsertMailbox target: %v", err)
	}

	filter, err := database.CreateFilter(ctx, userID, storagedb.FilterParams{
		AccountID:       accountID,
		Name:            "Archive invoices",
		Enabled:         true,
		MatchMode:       "all",
		TargetMailboxID: target.ID,
		Conditions: []storagedb.FilterCondition{
			{Field: "mailbox", Value: source.ID},
			{Field: "header", HeaderName: "X-Project", Value: "billing"},
		},
	})
	if err != nil {
		t.Fatalf("CreateFilter: %v", err)
	}
	if filter.ID == "" || len(filter.Conditions) != 2 || !filter.Enabled {
		t.Fatalf("unexpected filter: %+v", filter)
	}

	enabled, err := database.ListEnabledFiltersForAccount(ctx, accountID)
	if err != nil {
		t.Fatalf("ListEnabledFiltersForAccount: %v", err)
	}
	if len(enabled) != 1 || enabled[0].ID != filter.ID {
		t.Fatalf("enabled filters = %+v, want %s", enabled, filter.ID)
	}

	updated, err := database.UpdateFilter(ctx, userID, filter.ID, storagedb.FilterParams{
		AccountID:       accountID,
		Name:            "Archive receipts",
		Enabled:         false,
		MatchMode:       "any",
		TargetMailboxID: target.ID,
		SortOrder:       filter.SortOrder,
		Conditions: []storagedb.FilterCondition{
			{Field: "mailbox", Value: source.ID},
			{Field: "subject", Value: "receipt"},
		},
	})
	if err != nil {
		t.Fatalf("UpdateFilter: %v", err)
	}
	if updated.Name != "Archive receipts" || updated.Enabled || updated.MatchMode != "any" || len(updated.Conditions) != 2 {
		t.Fatalf("unexpected updated filter: %+v", updated)
	}

	if err := database.DeleteFilter(ctx, userID, filter.ID); err != nil {
		t.Fatalf("DeleteFilter: %v", err)
	}
	filters, err := database.ListFilters(ctx, userID)
	if err != nil {
		t.Fatalf("ListFilters: %v", err)
	}
	if len(filters) != 0 {
		t.Fatalf("filters len = %d, want 0", len(filters))
	}
}

func TestFilterConditionLimit(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	userID, accountID := createMailboxTestAccount(t, database)
	source, _ := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	target, _ := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "Archive", Delimiter: "/"})

	conditions := make([]storagedb.FilterCondition, 0, storagedb.MaxFilterConditions+1)
	conditions = append(conditions, storagedb.FilterCondition{Field: "mailbox", Value: source.ID})
	for i := 0; i < storagedb.MaxFilterConditions; i++ {
		conditions = append(conditions, storagedb.FilterCondition{Field: "subject", Value: "x"})
	}

	_, err := database.CreateFilter(ctx, userID, storagedb.FilterParams{
		AccountID:       accountID,
		Name:            "Too many",
		Enabled:         true,
		MatchMode:       "all",
		TargetMailboxID: target.ID,
		Conditions:      conditions,
	})
	if err == nil {
		t.Fatalf("CreateFilter with %d conditions succeeded, want error", len(conditions))
	}
}

func TestReorderFilters(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	userID, accountID := createMailboxTestAccount(t, database)
	source, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "Archive", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, name := range []string{"a", "b", "c"} {
		f, err := database.CreateFilter(ctx, userID, storagedb.FilterParams{
			AccountID: accountID, Name: name, Enabled: true, TargetMailboxID: target.ID,
			Conditions: []storagedb.FilterCondition{{Field: "mailbox", Value: source.ID}},
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, f.ID)
	}
	names := func(filters []storagedb.MailFilter) string {
		var s string
		for _, f := range filters {
			s += f.Name
		}
		return s
	}

	if err := database.ReorderFilters(ctx, userID, []string{ids[2], ids[0], ids[1]}); err != nil {
		t.Fatal(err)
	}
	if all, _ := database.ListFilters(ctx, userID); names(all) != "cab" {
		t.Fatalf("order after reorder: %s", names(all))
	}
	// Evaluation uses the same order.
	if enabled, _ := database.ListEnabledFiltersForAccount(ctx, accountID); names(enabled) != "cab" {
		t.Fatalf("evaluation order: %s", names(enabled))
	}
	// A new filter goes last.
	if _, err := database.CreateFilter(ctx, userID, storagedb.FilterParams{
		AccountID: accountID, Name: "d", TargetMailboxID: target.ID,
		Conditions: []storagedb.FilterCondition{{Field: "mailbox", Value: source.ID}},
	}); err != nil {
		t.Fatal(err)
	}
	all, _ := database.ListFilters(ctx, userID)
	if names(all) != "cabd" {
		t.Fatalf("order after create: %s", names(all))
	}

	for _, bad := range [][]string{
		{ids[0], ids[1], ids[2]},                 // one missing
		{ids[0], ids[1], ids[2], ids[2]},         // repeated
		{ids[0], ids[1], ids[2], "unknown-id"},   // not the user's
		{ids[0], ids[1], ids[2], all[3].ID, "x"}, // one too many
	} {
		if err := database.ReorderFilters(ctx, userID, bad); !errors.Is(err, storagedb.ErrFilterOrderMismatch) {
			t.Fatalf("ReorderFilters(%v) = %v, want mismatch", bad, err)
		}
	}
	if all, _ := database.ListFilters(ctx, userID); names(all) != "cabd" {
		t.Fatalf("order changed by a rejected reorder: %s", names(all))
	}
}

func TestFilterConditionOperators(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)
	userID, accountID := createMailboxTestAccount(t, database)
	source, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := database.UpsertMailbox(ctx, accountID, storagedb.MailboxUpsertParams{Name: "Lists", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	params := func(conditions ...storagedb.FilterCondition) storagedb.FilterParams {
		return storagedb.FilterParams{
			AccountID: accountID, Name: "lists", TargetMailboxID: target.ID,
			Conditions: append([]storagedb.FilterCondition{{Field: "mailbox", Value: source.ID}}, conditions...),
		}
	}

	f, err := database.CreateFilter(ctx, userID, params(
		storagedb.FilterCondition{Field: "header", HeaderName: "List-Id", Operator: "EXISTS", Value: "ignored"},
		storagedb.FilterCondition{Field: "header", HeaderName: "X-Spam", Operator: "not_exists"},
		storagedb.FilterCondition{Field: "subject", Value: "news"},
	))
	if err != nil {
		t.Fatal(err)
	}
	got := f.Conditions
	if got[0].Operator != storagedb.OperatorContains || got[1].Operator != storagedb.OperatorExists || got[1].Value != "" ||
		got[2].Operator != storagedb.OperatorNotExists || got[3].Operator != storagedb.OperatorContains || got[3].Value != "news" {
		t.Fatalf("stored conditions: %+v", got)
	}

	for _, bad := range []storagedb.FilterCondition{
		{Field: "subject", Operator: storagedb.OperatorExists},
		{Field: "header", HeaderName: "X-A", Operator: "matches", Value: "x"},
		{Field: "header", Operator: storagedb.OperatorExists},      // no header name
		{Field: "header", HeaderName: "X-A", Operator: "contains"}, // no value
	} {
		if _, err := database.CreateFilter(ctx, userID, params(bad)); err == nil {
			t.Fatalf("CreateFilter accepted %+v", bad)
		}
	}
}
