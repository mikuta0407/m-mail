package imap

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	dbpkg "github.com/mikuta0407/m-mail/db"
	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// filterEnv is a DB with one account whose mailboxes mirror the test
// server's INBOX and Target.
type filterEnv struct {
	db      *db.DB
	userID  string
	account db.Account
	inbox   db.Mailbox
	target  db.Mailbox
}

func newFilterEnv(t *testing.T, s *testServer) *filterEnv {
	t.Helper()
	ctx := context.Background()
	database, err := db.New(":memory:", dbpkg.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	user, err := database.CreateUser(ctx, "u@example.com", "x")
	if err != nil {
		t.Fatal(err)
	}
	var port int
	fmt.Sscanf(s.port, "%d", &port)
	acc, err := database.CreateAccount(ctx, user.ID, db.CreateAccountParams{
		IMAPHost: s.host, IMAPPort: port, IMAPTLS: "none", SMTPHost: "h", SMTPPort: 465, SMTPTLS: "tls",
		Username: testUser, EncryptedSecret: []byte("x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	a := s.admin(t)
	if err := a.Create("Target", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	inbox, err := database.UpsertMailbox(ctx, acc.ID, db.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := database.UpsertMailbox(ctx, acc.ID, db.MailboxUpsertParams{Name: "Target", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	return &filterEnv{db: database, userID: user.ID, account: acc, inbox: inbox, target: target}
}

func (e *filterEnv) addFilter(t *testing.T, enabled bool, subject string) db.MailFilter {
	t.Helper()
	f, err := e.db.CreateFilter(context.Background(), e.userID, db.FilterParams{
		AccountID: e.account.ID, Name: "f-" + subject, Enabled: enabled, TargetMailboxID: e.target.ID,
		Conditions: []db.FilterCondition{
			{Field: "mailbox", Value: e.inbox.ID},
			{Field: "subject", Value: subject},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func mailboxCount(t *testing.T, a *imapclient.Client, name string) uint32 {
	t.Helper()
	data, err := a.Status(name, &imap.StatusOptions{NumMessages: true}).Wait()
	if err != nil {
		t.Fatal(err)
	}
	return *data.NumMessages
}

func appendDated(t *testing.T, c *imapclient.Client, subject string, date time.Time) {
	t.Helper()
	raw := fmt.Sprintf("From: a@example.com\r\nTo: %s\r\nDate: %s\r\nSubject: %s\r\n\r\nbody\r\n",
		testUser, date.Format(time.RFC1123Z), subject)
	cmd := c.Append("INBOX", int64(len(raw)), nil)
	if _, err := cmd.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

// startFilterIDLE runs IDLELoop for the env's INBOX with filters active.
// opts adjust the config before the loop starts.
func startFilterIDLE(t *testing.T, s *testServer, e *filterEnv, mailbox db.Mailbox, opts ...func(*IDLEConfig)) *idleHarness {
	t.Helper()
	broker := notify.NewBroker()
	events, unsub := broker.Subscribe("u1")
	t.Cleanup(unsub)
	op := NewClient(s.host, s.port, "none", testUser, testPass)
	t.Cleanup(op.Close)
	cfg := IDLEConfig{
		Account:  db.AccountWithSecret{Account: e.account},
		Mailbox:  mailbox,
		UserID:   "u1",
		Password: testPass,
		OpClient: op,
		Broker:   broker,
		Database: e.db,
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		IDLELoop(ctx, cfg)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	h := &idleHarness{events: events}
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.SyncStatusData)
		return ev.Type == notify.EventSyncStatus && ok && d.Status == "idle"
	}, "initial idle status")
	return h
}

// A flag change by another client makes the server send a unilateral FETCH,
// after which "UID FETCH last+1:*" used to return the last (old) message to
// the unilateral handler, which never read it: with a BODY[HEADER] literal
// (filters active) the connection hung until the command timeout.
func TestIDLEFlagChangeWithFiltersDoesNotHang(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	e.addFilter(t, true, "nomatch-xyz")
	a := s.admin(t)
	appendMsg(t, a, "old")
	h := startFilterIDLE(t, s, e, e.inbox)

	if _, err := a.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	var seq imap.SeqSet
	seq.AddNum(1)
	if err := a.Store(seq, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagSeen}}, nil).Close(); err != nil {
		t.Fatal(err)
	}
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.UnreadCountData)
		return ev.Type == notify.EventUnreadCount && ok && d.UnreadCount == 0
	}, "unread.count 0 after flag change")
	appendMsg(t, a, "fresh")
	h.waitMailNew(t, "fresh")
}

// A loop watching a filter source without notifications filters new mail
// but announces none until Announce says so.
func TestIDLEFilterOnlyLoopDoesNotAnnounce(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	e.addFilter(t, true, "move me")
	a := s.admin(t)
	appendMsg(t, a, "seen before") // UID 1, the stored position
	appendMsg(t, a, "move me")     // UID 2, backlog
	sel, err := a.Select("INBOX", nil).Wait()
	if err != nil {
		t.Fatal(err)
	}
	a.Unselect().Wait()
	ctx := context.Background()
	if err := e.db.ResetMailboxUIDs(ctx, e.inbox.ID, int64(sel.UIDValidity), 1); err != nil {
		t.Fatal(err)
	}
	inbox, _ := e.db.GetMailboxByID(ctx, e.inbox.ID)
	var announce atomic.Bool
	h := startFilterIDLE(t, s, e, inbox, func(cfg *IDLEConfig) { cfg.Announce = announce.Load })
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.MailMovedData)
		return ev.Type == notify.EventMailMoved && ok && d.UID == 2
	}, "mail.moved of UID 2")

	appendMsg(t, a, "stay quiet") // UID 3
	// The loop decides on announcing before it stores its position.
	deadline := time.Now().Add(5 * time.Second)
	for {
		mb, _ := e.db.GetMailboxByID(ctx, e.inbox.ID)
		if mb.LastUID == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("last_uid = %d, want 3", mb.LastUID)
		}
		time.Sleep(20 * time.Millisecond)
	}

	announce.Store(true)
	appendMsg(t, a, "live")
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.MailNewData)
		if ev.Type != notify.EventMailNew || !ok {
			return false
		}
		if d.Subject != "live" {
			t.Errorf("unexpected mail.new: %+v", d)
		}
		return d.Subject == "live"
	}, "mail.new live")
}

// Mail that arrived while nothing watched the mailbox is filtered from the
// stored position on first connect, without mail.new for the backlog.
func TestIDLECatchesUpBacklogFromStoredPosition(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	e.addFilter(t, true, "move me")
	a := s.admin(t)
	appendMsg(t, a, "seen before")  // UID 1, before the stored position
	appendMsg(t, a, "move me")      // UID 2, backlog
	appendMsg(t, a, "stay but new") // UID 3, backlog
	sel, err := a.Select("INBOX", nil).Wait()
	if err != nil {
		t.Fatal(err)
	}
	a.Unselect().Wait()
	ctx := context.Background()
	if err := e.db.ResetMailboxUIDs(ctx, e.inbox.ID, int64(sel.UIDValidity), 1); err != nil {
		t.Fatal(err)
	}
	inbox, _ := e.db.GetMailboxByID(ctx, e.inbox.ID)

	h := startFilterIDLE(t, s, e, inbox)
	h.waitFor(t, func(ev notify.Event) bool {
		if ev.Type == notify.EventMailNew {
			t.Errorf("unexpected mail.new for backlog: %+v", ev.Data)
		}
		d, ok := ev.Data.(notify.MailMovedData)
		return ev.Type == notify.EventMailMoved && ok && d.UID == 2
	}, "mail.moved of UID 2")

	deadline := time.Now().Add(5 * time.Second)
	for {
		mb, _ := e.db.GetMailboxByID(ctx, e.inbox.ID)
		if mb.LastUID == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("last_uid = %d, want 3", mb.LastUID)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := mailboxCount(t, a, "Target"); n != 1 {
		t.Fatalf("Target has %d messages, want 1", n)
	}
	appendMsg(t, a, "live")
	h.waitMailNew(t, "live")
}

// The first message into an empty source mailbox used to be taken as the
// baseline (last_uid 0 = "unset") and never filtered.
func TestFilterPassFiltersFirstMailIntoEmptyMailbox(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	e.addFilter(t, true, "move me")
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()

	// First pass baselines the empty mailbox.
	if err := ApplyAccountFilters(ctx, e.account.ID, e.userID, c, e.db, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	mb, _ := e.db.GetMailboxByID(ctx, e.inbox.ID)
	if !mb.LastUIDSet || mb.LastUID != 0 {
		t.Fatalf("after baseline: set=%v last=%d", mb.LastUIDSet, mb.LastUID)
	}
	a := s.admin(t)
	appendMsg(t, a, "move me")
	if err := ApplyAccountFilters(ctx, e.account.ID, e.userID, c, e.db, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if n := mailboxCount(t, a, "Target"); n != 1 {
		t.Fatalf("Target has %d messages, want 1", n)
	}
}

// A failed move must not advance last_uid past the message.
func TestFilterPassDoesNotSkipFailedMove(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	e.addFilter(t, true, "move me")
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	if err := ApplyAccountFilters(ctx, e.account.ID, e.userID, c, e.db, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	a := s.admin(t)
	appendMsg(t, a, "move me")
	// The target vanishes on the server; the DB doesn't know yet.
	if err := a.Delete("Target").Wait(); err != nil {
		t.Fatal(err)
	}
	gone := false
	if err := ApplyAccountFilters(ctx, e.account.ID, e.userID, c, e.db, nil, nil, func() { gone = true }); err != nil {
		t.Fatal(err)
	}
	mb, _ := e.db.GetMailboxByID(ctx, e.inbox.ID)
	if mb.LastUID != 0 {
		t.Fatalf("last_uid = %d, want 0 (failed message retried)", mb.LastUID)
	}
	if !gone {
		t.Fatal("missing target did not request a mailbox resync")
	}
	if n := inboxCount(t, a); n != 1 {
		t.Fatalf("INBOX has %d messages, want 1", n)
	}
}

// Without MOVE, a failed COPY must leave the message alone; go-imap's own
// fallback pipelined STORE \Deleted + EXPUNGE regardless.
func TestMoveFallbackKeepsMessageWhenCopyFails(t *testing.T) {
	s := startServer(t) // UIDPLUS, no MOVE
	a := s.admin(t)
	appendMsg(t, a, "precious")
	a.Unselect().Wait()
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()

	err := MoveMessage(context.Background(), c, "INBOX", "Missing", 1, 0)
	if err == nil || !isMailboxGone(err) {
		t.Fatalf("err = %v, want a mailbox-does-not-exist error", err)
	}
	if n := inboxCount(t, a); n != 1 {
		t.Fatalf("INBOX has %d messages, want 1", n)
	}
	if _, err := a.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	msgs, err := a.Fetch(imap.SeqSetNum(1), &imap.FetchOptions{Flags: true}).Collect()
	if err != nil || len(msgs) != 1 {
		t.Fatal(err)
	}
	for _, f := range msgs[0].Flags {
		if f == imap.FlagDeleted {
			t.Fatal("message was flagged \\Deleted")
		}
	}
}

func TestRunFilterMovesMatchesInBatches(t *testing.T) {
	old := filterRunBatch
	filterRunBatch = 2
	t.Cleanup(func() { filterRunBatch = old })

	for name, caps := range map[string]imap.CapSet{
		"move":     {imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}, imap.CapMove: {}},
		"fallback": {imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}},
	} {
		t.Run(name, func(t *testing.T) {
			s := startServerWithCaps(t, caps)
			e := newFilterEnv(t, s)
			filter := e.addFilter(t, false, "invoice") // disabled: runs anyway
			a := s.admin(t)
			for _, subj := range []string{"invoice 1", "hello", "Invoice 2", "news", "invoice 3"} {
				appendMsg(t, a, subj)
			}
			c := NewClient(s.host, s.port, "none", testUser, testPass)
			defer c.Close()
			broker := notify.NewBroker()
			events, unsub := broker.Subscribe(e.userID)
			defer unsub()

			res, err := RunFilter(context.Background(), c, e.db, broker, e.userID, filter)
			if err != nil {
				t.Fatal(err)
			}
			if res != (FilterRunResult{Scanned: 5, Matched: 3, Moved: 3}) {
				t.Fatalf("result = %+v", res)
			}
			if n := mailboxCount(t, a, "Target"); n != 3 {
				t.Fatalf("Target has %d messages, want 3", n)
			}
			if n := inboxCount(t, a); n != 2 {
				t.Fatalf("INBOX has %d messages, want 2", n)
			}
			h := &idleHarness{events: events}
			ev := h.waitFor(t, func(ev notify.Event) bool { return ev.Type == notify.EventMailMoved }, "mail.moved")
			if d := ev.Data.(notify.MailMovedData); d.Count != 3 || d.UID != 0 {
				t.Fatalf("mail.moved = %+v", d)
			}
		})
	}
}

func TestFetchHeadersHidesDeletedAndSortsByDate(t *testing.T) {
	s := startServer(t)
	a := s.admin(t)
	base := time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC)
	appendDated(t, a, "middle", base)                   // UID 1
	appendDated(t, a, "newest", base.AddDate(0, 0, 2))  // UID 2
	appendDated(t, a, "oldest", base.AddDate(0, 0, -2)) // UID 3
	appendDated(t, a, "deleted", base.AddDate(0, 0, 5)) // UID 4
	flagDeleted(t, a, 4)
	a.Unselect().Wait()

	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	headers, total, _, err := FetchHeaders(context.Background(), c, "INBOX", 1, 50, "date", "desc")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range headers {
		got = append(got, h.Subject)
	}
	if total != 3 || strings.Join(got, ",") != "newest,middle,oldest" {
		t.Fatalf("got %v (total %d)", got, total)
	}

	results, total, _, err := SearchMessages(context.Background(), c, "INBOX", SearchCriteria{From: "a@example.com"}, SearchOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(results) != 2 || results[0].Subject != "newest" || results[1].Subject != "middle" {
		t.Fatalf("search: total %d, %+v", total, results)
	}
}

// Without UIDPLUS, a message that is the only \Deleted one is expunged
// (no draft copies pile up on autosave).
func TestDeleteMessageWithoutUIDPlusExpungesWhenAlone(t *testing.T) {
	s := startServerWithCaps(t, imap.CapSet{imap.CapIMAP4rev1: {}})
	a := s.admin(t)
	appendMsg(t, a, "draft")
	a.Unselect().Wait()
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	if err := DeleteMessage(context.Background(), c, "INBOX", 1, 0); err != nil {
		t.Fatalf("err = %v", err)
	}
	if n := inboxCount(t, a); n != 0 {
		t.Fatalf("INBOX has %d messages, want 0", n)
	}
}

func TestSyncMailboxesRemovesStaleAndReportsChange(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	ctx := context.Background()
	stale, err := e.db.UpsertMailbox(ctx, e.account.ID, db.MailboxUpsertParams{Name: "Gone", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()

	changed, err := SyncMailboxes(ctx, c, e.account.ID, e.db)
	if err != nil || !changed {
		t.Fatalf("changed = %v, err = %v", changed, err)
	}
	if _, err := e.db.GetMailboxByID(ctx, stale.ID); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("stale mailbox still present: %v", err)
	}
	changed, err = SyncMailboxes(ctx, c, e.account.ID, e.db)
	if err != nil || changed {
		t.Fatalf("second sync: changed = %v, err = %v", changed, err)
	}
}

func TestMailboxRolesMatchFindSpecialMailbox(t *testing.T) {
	mailboxes := []db.Mailbox{
		{ID: "1", Name: "INBOX", Delimiter: "."},
		{ID: "2", Name: "INBOX.Drafts", Delimiter: "."},
		{ID: "3", Name: "Entwürfe", Delimiter: ".", Attributes: []string{`\Drafts`}},
		{ID: "4", Name: "Spam", Delimiter: "."},
		{ID: "5", Name: "Trash", Delimiter: ".", Attributes: []string{`\Noselect`}},
		{ID: "6", Name: "Archive", Delimiter: ".", Attributes: []string{`\archive`}},
		{ID: "7", Name: "Archiv", Delimiter: ".", Attributes: []string{`\Archive`}},
	}
	got := MailboxRoles(mailboxes)
	want := map[string]string{"1": RoleInbox, "3": RoleDrafts, "4": RoleJunk, "7": RoleArchive}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("roles = %v, want %v", got, want)
	}
}
