package imap

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

func createMailbox(t *testing.T, a *imapclient.Client, name string) {
	t.Helper()
	if err := a.Create(name, nil).Wait(); err != nil {
		t.Fatal(err)
	}
}

// inboxFlags returns the flags of every INBOX message, by UID, read on a
// connection of its own.
func inboxFlags(t *testing.T, s *testServer) map[imap.UID][]imap.Flag {
	t.Helper()
	a := s.admin(t)
	if _, err := a.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal("select:", err)
	}
	msgs, err := a.Fetch(imap.SeqSet{{Start: 1, Stop: 0}}, &imap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil {
		t.Fatal("fetch:", err)
	}
	out := map[imap.UID][]imap.Flag{}
	for _, m := range msgs {
		out[m.UID] = m.Flags
	}
	return out
}

// Moving a UID that is not (any more) in the mailbox is an error, with
// MOVE as with the COPY fallback, and touches nothing.
func TestMoveMissingUIDIsNotFound(t *testing.T) {
	for _, caps := range []imap.CapSet{
		{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}, imap.CapMove: {}},
		{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}},
		{imap.CapIMAP4rev1: {}},
	} {
		s := startServerWithCaps(t, caps)
		a := s.admin(t)
		createMailbox(t, a, "Archive")
		appendMsg(t, a, "keep")
		c := NewClient(s.host, s.port, "none", testUser, testPass)
		ctx := context.Background()
		if err := MoveMessage(ctx, c, "INBOX", "Archive", 99, 0); !errors.Is(err, ErrMessageNotFound) {
			t.Errorf("caps %v: move of missing UID = %v, want ErrMessageNotFound", caps, err)
		}
		if err := MoveMessage(ctx, c, "INBOX", "Archive", 1, 0); err != nil {
			t.Fatalf("caps %v: move: %v", caps, err)
		}
		// Moved already: the second move finds nothing.
		if err := MoveMessage(ctx, c, "INBOX", "Archive", 1, 0); !errors.Is(err, ErrMessageNotFound) {
			t.Errorf("caps %v: second move = %v, want ErrMessageNotFound", caps, err)
		}
		if n := mailboxCount(t, a, "Archive"); n != 1 {
			t.Errorf("caps %v: Archive has %d messages, want 1", caps, n)
		}
		c.Close()
	}
}

// Without MOVE and UIDPLUS, a move copies the message, flags the original
// \Deleted and expunges it only if no other message is flagged \Deleted.
func TestMoveWithoutMoveOrUIDPlus(t *testing.T) {
	s := startServerWithCaps(t, imap.CapSet{imap.CapIMAP4rev1: {}})
	a := s.admin(t)
	createMailbox(t, a, "Trash")
	appendMsg(t, a, "first")  // UID 1
	appendMsg(t, a, "other")  // UID 2, flagged \Deleted by "another client" below
	appendMsg(t, a, "second") // UID 3
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()

	// Alone: expunged.
	if err := MoveMessage(ctx, c, "INBOX", "Trash", 1, 0); err != nil {
		t.Fatalf("move: %v", err)
	}
	if n := inboxCount(t, a); n != 2 {
		t.Fatalf("INBOX has %d messages, want 2", n)
	}

	// Another client's \Deleted message: nothing is expunged, the moved
	// message stays flagged \Deleted (hidden from lists).
	other := s.admin(t)
	if _, err := other.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if err := other.Store(imap.UIDSetNum(2), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		t.Fatal(err)
	}
	if err := MoveMessage(ctx, c, "INBOX", "Trash", 3, 0); err != nil {
		t.Fatalf("move: %v", err)
	}
	if n := inboxCount(t, a); n != 2 {
		t.Fatalf("INBOX has %d messages, want 2 (nothing expunged)", n)
	}
	if !slices.Contains(inboxFlags(t, s)[3], imap.FlagDeleted) {
		t.Error("moved message not flagged \\Deleted")
	}
	if n := mailboxCount(t, a, "Trash"); n != 2 {
		t.Fatalf("Trash has %d messages, want 2", n)
	}
	headers, total, _, err := FetchHeaders(ctx, c, "INBOX", 1, 50, "date", "desc")
	if err != nil || total != 0 || len(headers) != 0 {
		t.Fatalf("list = %v, %d, %v; want nothing (all \\Deleted)", headers, total, err)
	}
}

// FetchRaw reports INTERNALDATE, used when the Date header is missing.
func TestFetchRawInternalDate(t *testing.T) {
	s := startServer(t)
	a := s.admin(t)
	appendMsg(t, a, "no date header")
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	msg, err := FetchRaw(context.Background(), c, "INBOX", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if msg.InternalDate.IsZero() || time.Since(msg.InternalDate) > time.Hour {
		t.Fatalf("InternalDate = %v", msg.InternalDate)
	}
}

// With Location, the date range compares the reader's calendar date, and
// totals/pages only count messages in it.
func TestSearchMessagesLocalDates(t *testing.T) {
	for _, caps := range []imap.CapSet{
		{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}},
		{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}, imap.CapSort: {}},
	} {
		s := startServerWithCaps(t, caps)
		a := s.admin(t)
		tokyo, _ := time.LoadLocation("Asia/Tokyo")
		la, _ := time.LoadLocation("America/Los_Angeles")
		// Mar 10 23:30 in Los Angeles is Mar 11 16:30 in Tokyo.
		appendDated(t, a, "la-late", time.Date(2024, 3, 10, 23, 30, 0, 0, la))
		// Mar 12 01:00 in Tokyo is Mar 11 16:00 UTC.
		appendDated(t, a, "tokyo-early", time.Date(2024, 3, 12, 1, 0, 0, 0, tokyo))
		appendDated(t, a, "inside", time.Date(2024, 3, 11, 12, 0, 0, 0, tokyo))
		appendDated(t, a, "before", time.Date(2024, 3, 5, 12, 0, 0, 0, time.UTC))
		appendDated(t, a, "after", time.Date(2024, 3, 20, 12, 0, 0, 0, time.UTC))
		// No Date header: dated by INTERNALDATE (now).
		appendMsg(t, a, "undated")
		for i := range 3 {
			appendDated(t, a, fmt.Sprintf("utc-%d", i), time.Date(2024, 3, 11, 20, 0, i, 0, time.UTC))
		}

		c := NewClient(s.host, s.port, "none", testUser, testPass)
		ctx := context.Background()
		search := func(crit SearchCriteria, opts SearchOptions) ([]string, int) {
			t.Helper()
			headers, total, _, err := SearchMessages(ctx, c, "INBOX", crit, opts)
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, h := range headers {
				out = append(out, h.Subject)
			}
			return out, total
		}
		day := time.Date(2024, 3, 11, 0, 0, 0, 0, time.UTC)
		next := day.AddDate(0, 0, 1)

		// Sender's dates: la-late is Mar 10, tokyo-early Mar 12.
		got, total := search(SearchCriteria{Since: day, Before: next}, SearchOptions{Limit: 10})
		if total != 4 || strings.Join(got, "|") != "utc-2|utc-1|utc-0|inside" {
			t.Errorf("caps %v: sender dates = %q (%d)", caps, got, total)
		}
		// Tokyo: la-late is Mar 11; tokyo-early and the 20:00 UTC ones
		// are Mar 12.
		got, total = search(SearchCriteria{Since: day, Before: next, Location: tokyo}, SearchOptions{Limit: 10})
		if total != 2 || strings.Join(got, "|") != "la-late|inside" {
			t.Errorf("caps %v: Tokyo dates = %q (%d)", caps, got, total)
		}
		// UTC: tokyo-early (16:00 UTC) and la-late (07:30 UTC Mar 11).
		got, total = search(SearchCriteria{Since: day, Before: next, Location: time.UTC}, SearchOptions{Limit: 2})
		if total != 6 || strings.Join(got, "|") != "utc-2|utc-1" {
			t.Errorf("caps %v: UTC page 1 = %q (%d)", caps, got, total)
		}
		got, total = search(SearchCriteria{Since: day, Before: next, Location: time.UTC}, SearchOptions{Offset: 4, Limit: 2})
		if total != 6 || strings.Join(got, "|") != "la-late|inside" {
			t.Errorf("caps %v: UTC page 3 = %q (%d)", caps, got, total)
		}
		// Open-ended ranges.
		got, total = search(SearchCriteria{Before: day, Location: tokyo}, SearchOptions{Limit: 10})
		if total != 1 || strings.Join(got, "|") != "before" {
			t.Errorf("caps %v: before only = %q (%d)", caps, got, total)
		}
		got, total = search(SearchCriteria{Since: next, Location: tokyo}, SearchOptions{Limit: 10})
		if total != 6 || got[0] != "undated" || got[1] != "after" {
			t.Errorf("caps %v: since only = %q (%d)", caps, got, total)
		}
		c.Close()
	}
}
