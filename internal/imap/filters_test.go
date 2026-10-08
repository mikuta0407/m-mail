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

// exists / not_exists test only whether the header is there, whatever its
// value (also empty) and the case of its name.
func TestMatchesFilterHeaderExists(t *testing.T) {
	withList := FilterCandidate{Headers: parseHeader([]byte("List-Id: <go.example.com>\r\nX-Empty:\r\nSubject: hi\r\n\r\n"))}
	without := FilterCandidate{Subject: "hi", Headers: parseHeader([]byte("Subject: hi\r\n\r\n"))}
	filter := func(mode string, conditions ...db.FilterCondition) db.MailFilter {
		return db.MailFilter{MatchMode: mode, Conditions: append([]db.FilterCondition{{Field: "mailbox", Value: "inbox-id"}}, conditions...)}
	}
	cases := []struct {
		name      string
		candidate FilterCandidate
		filter    db.MailFilter
		want      bool
	}{
		{"exists, present", withList, filter("all", db.FilterCondition{Field: "header", HeaderName: "list-id", Operator: db.OperatorExists}), true},
		{"exists, absent", without, filter("all", db.FilterCondition{Field: "header", HeaderName: "List-Id", Operator: db.OperatorExists}), false},
		{"exists, empty value", withList, filter("all", db.FilterCondition{Field: "header", HeaderName: "X-Empty", Operator: db.OperatorExists}), true},
		{"not_exists, present", withList, filter("all", db.FilterCondition{Field: "header", HeaderName: "List-Id", Operator: db.OperatorNotExists}), false},
		{"not_exists, absent", without, filter("all", db.FilterCondition{Field: "header", HeaderName: "List-Id", Operator: db.OperatorNotExists}), true},
		{"contains still matches values", withList, filter("all", db.FilterCondition{Field: "header", HeaderName: "List-Id", Operator: db.OperatorContains, Value: "GO.example"}), true},
		{"any: absent header or subject", without, filter("any",
			db.FilterCondition{Field: "header", HeaderName: "List-Id", Operator: db.OperatorExists},
			db.FilterCondition{Field: "subject", Value: "hi"}), true},
	}
	for _, c := range cases {
		if got := MatchesFilter("inbox-id", c.candidate, c.filter); got != c.want {
			t.Errorf("%s: MatchesFilter = %v, want %v", c.name, got, c.want)
		}
	}
}
