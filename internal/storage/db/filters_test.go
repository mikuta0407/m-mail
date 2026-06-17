package db_test

import (
	"context"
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
