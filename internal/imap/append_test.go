package imap

import (
	"context"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"
)

// Without UIDPLUS, DeleteMessage expunges when the message it flagged is
// the only \Deleted one.
func TestDeleteMessageWithoutUIDPlusExpungesOwnMessage(t *testing.T) {
	s := startServerWithCaps(t, imap.CapSet{imap.CapIMAP4rev1: {}})
	a := s.admin(t)
	appendMsg(t, a, "keep")
	appendMsg(t, a, "draft")
	a.Unselect().Wait()

	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	if err := DeleteMessage(context.Background(), c, "INBOX", 2, 0); err != nil {
		t.Fatal(err)
	}
	if n := inboxCount(t, a); n != 1 {
		t.Fatalf("INBOX has %d messages, want 1", n)
	}
}

// Without UIDPLUS, a message another client flagged \Deleted is never
// expunged by DeleteMessage: the target is only flagged (and so hidden),
// and expunged by a later DeleteMessage once nothing foreign is flagged.
func TestDeleteMessageWithoutUIDPlusSparesOthers(t *testing.T) {
	s := startServerWithCaps(t, imap.CapSet{imap.CapIMAP4rev1: {}})
	a := s.admin(t)
	appendMsg(t, a, "other")  // UID 1, flagged \Deleted by "another client"
	appendMsg(t, a, "target") // UID 2
	appendMsg(t, a, "next")   // UID 3
	flagDeleted(t, a, 1)
	a.Unselect().Wait()

	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	if err := DeleteMessage(ctx, c, "INBOX", 2, 0); err != nil {
		t.Fatal(err)
	}
	if n := inboxCount(t, a); n != 3 {
		t.Fatalf("INBOX has %d messages, want 3 (nothing expunged)", n)
	}
	headers, total, _, err := FetchHeaders(ctx, c, "INBOX", 1, 50, "date", "desc")
	if err != nil || total != 1 || len(headers) != 1 || headers[0].Subject != "next" {
		t.Fatalf("listed: total %d %+v err %v; want only \"next\"", total, headers, err)
	}

	// The other client changes its mind; the next delete expunges both of
	// ours.
	if _, err := a.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	var set imap.SeqSet
	set.AddNum(1)
	if err := a.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsDel, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		t.Fatal(err)
	}
	a.Unselect().Wait()
	if err := DeleteMessage(ctx, c, "INBOX", 3, 0); err != nil {
		t.Fatal(err)
	}
	if n := inboxCount(t, a); n != 1 {
		t.Fatalf("INBOX has %d messages, want 1 (only \"other\")", n)
	}
}

func TestFindByMessageIDAndFetchHeader(t *testing.T) {
	s := startServerWithCaps(t, imap.CapSet{imap.CapIMAP4rev1: {}})
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	raw := []byte("From: a@example.com\r\nMessage-Id: <d-2@example.com>\r\nX-MMail-Original: mailbox=m; uid=1\r\nSubject: d\r\n\r\nbody\r\n")
	uid, _, err := AppendMessage(ctx, c, "INBOX", nil, time.Now(), raw)
	if err != nil || uid == 0 {
		t.Fatalf("append: uid %d err %v", uid, err)
	}
	uids, v, err := FindByMessageID(ctx, c, "INBOX", "d-2@example.com")
	if err != nil || len(uids) != 1 || uids[0] != uid || v == 0 {
		t.Fatalf("find: %v %d %v", uids, v, err)
	}
	got, err := FetchHeader(ctx, c, "INBOX", uid, v, "X-MMail-Original")
	if err != nil || got != "mailbox=m; uid=1" {
		t.Fatalf("header = %q, %v", got, err)
	}
}
