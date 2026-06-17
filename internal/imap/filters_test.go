package imap

import (
	"net/textproto"
	"testing"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

func TestMatchesFilterAllConditions(t *testing.T) {
	candidate := FilterCandidate{
		Subject: "May invoice",
		From:    []Address{{Name: "Alice", Address: "alice@example.com"}},
		To:      []Address{{Name: "Billing", Address: "billing@example.com"}},
		Headers: textproto.MIMEHeader{"X-Project": []string{"Billing"}},
	}
	filter := db.MailFilter{
		MatchMode: "all",
		Conditions: []db.FilterCondition{
			{Field: "mailbox", Value: "inbox-id"},
			{Field: "from", Value: "alice@example.com"},
			{Field: "to", Value: "billing"},
			{Field: "subject", Value: "invoice"},
			{Field: "header", HeaderName: "X-Project", Value: "billing"},
		},
	}
	if !MatchesFilter("inbox-id", candidate, filter) {
		t.Fatal("MatchesFilter returned false, want true")
	}
}

func TestMatchesFilterAnyCondition(t *testing.T) {
	candidate := FilterCandidate{
		Subject: "Status update",
		From:    []Address{{Name: "Alice", Address: "alice@example.com"}},
		To:      []Address{{Name: "Ops", Address: "ops@example.com"}},
		Headers: textproto.MIMEHeader{},
	}
	filter := db.MailFilter{
		MatchMode: "any",
		Conditions: []db.FilterCondition{
			{Field: "mailbox", Value: "inbox-id"},
			{Field: "subject", Value: "invoice"},
			{Field: "to", Value: "ops@example.com"},
		},
	}
	if !MatchesFilter("inbox-id", candidate, filter) {
		t.Fatal("MatchesFilter returned false, want true")
	}
}

func TestMatchesFilterAnyStillRequiresSourceMailbox(t *testing.T) {
	candidate := FilterCandidate{
		Subject: "Status update",
		From:    []Address{{Address: "alice@example.com"}},
		To:      []Address{{Address: "ops@example.com"}},
		Headers: textproto.MIMEHeader{},
	}
	filter := db.MailFilter{
		MatchMode: "any",
		Conditions: []db.FilterCondition{
			{Field: "mailbox", Value: "other-id"},
			{Field: "to", Value: "ops@example.com"},
		},
	}
	if MatchesFilter("inbox-id", candidate, filter) {
		t.Fatal("MatchesFilter returned true for an unscoped source mailbox")
	}
}

func TestMatchesFilterAnyDoesNotMatchOnlyMailboxCondition(t *testing.T) {
	candidate := FilterCandidate{
		Subject: "Status update",
		From:    []Address{{Address: "alice@example.com"}},
		To:      []Address{{Address: "ops@example.com"}},
		Headers: textproto.MIMEHeader{},
	}
	filter := db.MailFilter{
		MatchMode: "any",
		Conditions: []db.FilterCondition{
			{Field: "mailbox", Value: "inbox-id"},
			{Field: "subject", Value: "invoice"},
		},
	}
	if MatchesFilter("inbox-id", candidate, filter) {
		t.Fatal("MatchesFilter returned true using only the mailbox scope")
	}
}
