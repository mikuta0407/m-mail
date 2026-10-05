package imap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

var listStatusCaps = imap.CapSet{
	imap.CapIMAP4rev1:  {},
	imap.CapIdle:       {},
	imap.CapUIDPlus:    {},
	imap.CapListStatus: {},
}

// The sync records the UIDVALIDITY of every folder (with LIST-STATUS or
// STATUS), without touching filter positions, so a rename is recognised
// for any folder, e.g. a filter target that nothing watches.
func TestSyncMailboxesRecordsUIDValidityForRenames(t *testing.T) {
	for name, caps := range map[string]imap.CapSet{
		"status":      {imap.CapIMAP4rev1: {}, imap.CapIdle: {}, imap.CapUIDPlus: {}},
		"list-status": listStatusCaps,
	} {
		t.Run(name, func(t *testing.T) {
			s := startServerWithCaps(t, caps)
			e := newFilterEnv(t, s)
			c := NewClient(s.host, s.port, "none", testUser, testPass)
			defer c.Close()
			ctx := context.Background()
			f := e.addFilter(t, true, "x")

			if _, err := SyncMailboxes(ctx, c, e.account.ID, e.db); err != nil {
				t.Fatal(err)
			}
			mb, err := e.db.GetMailboxByID(ctx, e.target.ID)
			if err != nil || mb.UIDValidity == 0 || mb.LastUIDSet {
				t.Fatalf("target after first sync: %+v, %v", mb, err)
			}
			if err := s.admin(t).Rename("Target", "Renamed", nil).Wait(); err != nil {
				t.Fatal(err)
			}
			if _, err := SyncMailboxes(ctx, c, e.account.ID, e.db); err != nil {
				t.Fatal(err)
			}
			if mb, err := e.db.GetMailboxByID(ctx, e.target.ID); err != nil || mb.Name != "Renamed" {
				t.Fatalf("mailbox row: %+v, %v", mb, err)
			}
			got, err := e.db.GetFilter(ctx, e.userID, f.ID)
			if err != nil || !got.Enabled || got.TargetMailboxID != e.target.ID {
				t.Fatalf("filter: %+v, %v", got, err)
			}
		})
	}
}

// A folder deleted and recreated under the same name is reported as reset
// and its filter position restarts at its new end.
func TestSyncMailboxesResetsRecreatedMailbox(t *testing.T) {
	s := startServerWithCaps(t, listStatusCaps)
	e := newFilterEnv(t, s)
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	if _, err := syncMailboxes(ctx, c, e.account.ID, e.db); err != nil {
		t.Fatal(err)
	}
	mb, _ := e.db.GetMailboxByID(ctx, e.target.ID)
	if err := e.db.ResetMailboxUIDs(ctx, mb.ID, mb.UIDValidity, 50); err != nil {
		t.Fatal(err)
	}
	a := s.admin(t)
	if err := a.Delete("Target").Wait(); err != nil {
		t.Fatal(err)
	}
	if err := a.Create("Target", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	appendTo(t, a, "Target", "one")
	appendTo(t, a, "Target", "two")

	result, err := syncMailboxes(ctx, c, e.account.ID, e.db)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.reset) != 1 || result.reset[0].ID != mb.ID {
		t.Fatalf("reset = %+v", result.reset)
	}
	got, _ := e.db.GetMailboxByID(ctx, mb.ID)
	if got.UIDValidity == mb.UIDValidity || got.LastUID != 2 || !got.LastUIDSet {
		t.Fatalf("row after recreate: %+v (before %+v)", got, mb)
	}
	// Nothing changed since: no further reset.
	if result, err := syncMailboxes(ctx, c, e.account.ID, e.db); err != nil || len(result.reset) != 0 {
		t.Fatalf("second sync: %+v, %v", result, err)
	}
}

// \Marked / \Unmarked flip with every arrival on Dovecot: they are not
// stored and, like \HasChildren / \HasNoChildren, not a change.
func TestMailboxAttributeComparison(t *testing.T) {
	if got := storedAttributes([]string{`\Marked`, `\HasNoChildren`, `\UNMARKED`}); len(got) != 1 || got[0] != `\HasNoChildren` {
		t.Fatalf("stored = %q", got)
	}
	if got := storedAttributes(nil); got == nil {
		t.Fatal("stored attributes must not be nil")
	}
	if !sameAttributes([]string{`\Marked`, `\HasChildren`, `\Sent`}, []string{`\sent`, `\HasNoChildren`}) {
		t.Fatal("volatile attributes reported as a change")
	}
	if sameAttributes([]string{`\Sent`}, []string{`\Sent`, `\Noselect`}) {
		t.Fatal("a real attribute change was missed")
	}
}

// A connection the server ended after it worked is followed by a short
// wait, however often connecting failed before; only repeated early
// drops and failures to connect back off.
func TestIDLEBackoff(t *testing.T) {
	b := newIDLEBackoff()
	if w := b.next(false, 0); w != idleRetryDelay {
		t.Fatalf("first failure: %s", w)
	}
	b.failed = 8 * idleRetryDelay // after a few failed connects
	if w := b.next(true, time.Second); w != idleRetryDelay {
		t.Fatalf("drop after a working connection: %s", w)
	}
	if b.failed != idleRetryDelay {
		t.Fatal("a working connection must reset the connect backoff")
	}
	if w := b.next(true, time.Second); w != 2*idleRetryDelay {
		t.Fatalf("second early drop in a row: %s", w)
	}
	b.next(false, 0)
	if w := b.next(true, time.Second); w != idleRetryDelay {
		t.Fatalf("early drop after a failed connect: %s", w)
	}
	if w := b.next(true, idleHealthyAfter); w != idleRetryDelay {
		t.Fatalf("drop after a healthy connection: %s", w)
	}
	for range 100 {
		if w := b.next(true, 0); w <= 0 || w > idleRetryMax {
			t.Fatalf("wait out of bounds: %s", w)
		}
	}
}

// refusingSession refuses to move or copy a set containing refuseUID, the
// way a server refuses a message that does not fit the quota.
type refusingSession struct {
	imapserver.Session
	refuseUID imap.UID
}

func (s *refusingSession) refuses(numSet imap.NumSet) bool {
	set, ok := numSet.(imap.UIDSet)
	return ok && set.Contains(s.refuseUID)
}

var errOverQuota = &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeOverQuota, Text: "Quota exceeded"}

func (s *refusingSession) Move(w *imapserver.MoveWriter, numSet imap.NumSet, dest string) error {
	if s.refuses(numSet) {
		return errOverQuota
	}
	return s.Session.(imapserver.SessionMove).Move(w, numSet, dest)
}

func (s *refusingSession) Copy(numSet imap.NumSet, dest string) (*imap.CopyData, error) {
	if s.refuses(numSet) {
		return nil, errOverQuota
	}
	return s.Session.Copy(numSet, dest)
}

func startRefusingServer(t *testing.T, refuseUID imap.UID) *testServer {
	t.Helper()
	mem := imapmemserver.New()
	user := imapmemserver.NewUser(testUser, testPass)
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	mem.AddUser(user)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return &refusingSession{Session: mem.NewSession(), refuseUID: refuseUID}, nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}, imap.CapMove: {}},
		InsecureAuth: true,
		Logger:       nopLogger{},
	})
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := &trackingListener{Listener: raw}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	host, port, _ := net.SplitHostPort(raw.Addr().String())
	return &testServer{host: host, port: port, ln: ln}
}

// A message the server refuses to move is skipped (and counted) instead of
// failing the whole batch on every run.
func TestRunFilterSkipsRefusedMessage(t *testing.T) {
	s := startRefusingServer(t, 2)
	e := newFilterEnv(t, s)
	f := e.addFilter(t, false, "move me")
	a := s.admin(t)
	for i := 0; i < 4; i++ {
		appendMsg(t, a, "move me")
	}
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	broker := notify.NewBroker()
	events, unsub := broker.Subscribe(e.userID)
	defer unsub()

	res, err := RunFilter(ctx, c, e.db, broker, e.userID, f)
	if err != nil {
		t.Fatal(err)
	}
	if res != (FilterRunResult{Scanned: 4, Matched: 4, Moved: 3, Skipped: 1}) {
		t.Fatalf("result = %+v", res)
	}
	if n := mailboxCount(t, a, "Target"); n != 3 {
		t.Fatalf("Target has %d messages, want 3", n)
	}
	h := &idleHarness{events: events}
	ev := h.waitFor(t, func(ev notify.Event) bool { return ev.Type == notify.EventMailMoved }, "mail.moved")
	if d := ev.Data.(notify.MailMovedData); d.Count != 3 {
		t.Fatalf("mail.moved = %+v", d)
	}
	// The next run is not stuck either.
	res, err = RunFilter(ctx, c, e.db, nil, e.userID, f)
	if err != nil || res != (FilterRunResult{Scanned: 1, Matched: 1, Skipped: 1}) {
		t.Fatalf("second run = %+v, %v", res, err)
	}
}

// Only refusals of the MOVE itself are about particular messages.
func TestMessageMoveRefused(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("move: %w", errOverQuota), true},
		{fmt.Errorf("copy: %w", &imap.Error{Type: imap.StatusResponseTypeNo, Text: "nope"}), true},
		{fmt.Errorf("move: %w", &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeTryCreate, Text: "no such mailbox"}), false},
		{fmt.Errorf("store deleted after copy: %w", errOverQuota), false},
		{fmt.Errorf("move: %w", ErrClientClosed), false},
		{ErrNoSafeExpunge, false},
		{errors.New("move: connection reset"), false},
	} {
		if got := messageMoveRefused(tc.err); got != tc.want {
			t.Errorf("messageMoveRefused(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// After a rename the replacing loop announces what arrived after the old
// loop's position; a plain start only announces mail from now on.
func TestIDLEResumeNotifyAnnouncesMailSincePosition(t *testing.T) {
	for _, resume := range []bool{true, false} {
		t.Run(fmt.Sprint("resume=", resume), func(t *testing.T) {
			s := startServer(t)
			a := s.admin(t)
			appendMsg(t, a, "seen by old loop")
			appendMsg(t, a, "during rename")
			c := NewClient(s.host, s.port, "none", testUser, testPass)
			defer c.Close()
			uidValidity, _, err := MailboxEnd(context.Background(), c, "INBOX")
			if err != nil {
				t.Fatal(err)
			}
			h := startIDLEWith(t, s, func(cfg *IDLEConfig) {
				cfg.Mailbox.UIDValidity = int64(uidValidity)
				cfg.Mailbox.LastUID, cfg.Mailbox.LastUIDSet = 1, true
				cfg.ResumeNotify = resume
			})
			appendMsg(t, a, "after start")
			got := false
			h.waitFor(t, func(ev notify.Event) bool {
				d, ok := ev.Data.(notify.MailNewData)
				if ok && d.Subject == "during rename" {
					got = true
				}
				return ok && d.Subject == "after start"
			}, "mail.new after start")
			if got != resume {
				t.Fatalf("mail from the rename window announced = %v, want %v", got, resume)
			}
		})
	}
}

// The periodic filter pass leaves a mailbox to its IDLE loop while the
// loop sets up its first connection, and takes over once it failed.
func TestIDLELoopHandlesMailbox(t *testing.T) {
	loop := &idleLoop{}
	if !loop.handlesMailbox() {
		t.Fatal("starting loop must handle its mailbox")
	}
	loop.failures = 1
	if loop.handlesMailbox() {
		t.Fatal("failing loop must leave its mailbox to the filter pass")
	}
	loop.connected, loop.failures = true, 0
	if !loop.handlesMailbox() {
		t.Fatal("connected loop must handle its mailbox")
	}
}

// A command that works on the op connection ends the "error" status at
// once, not at the next health check.
func TestOpErrorClearedBySuccessfulCommand(t *testing.T) {
	s := startServer(t)
	broker := notify.NewBroker()
	m := NewAccountManager(nil, broker, nil)
	defer m.Shutdown(context.Background())
	events, unsub := broker.Subscribe("u1")
	defer unsub()
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	client := NewClient(s.host, s.port, "none", testUser, testPass)
	defer client.Close()
	state := &accountState{
		account: db.AccountWithSecret{Account: db.Account{ID: "acc1"}},
		userID:  "u1", opClient: client, ctx: ctx, cancel: cancel,
		ready: true, status: "idle", loops: map[string]*idleLoop{},
	}
	client.onSuccess = func() { m.clearOpError(state) }
	m.setOpHealth(state, errors.New("connection refused"))
	if err := client.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	h := &idleHarness{events: events}
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.SyncStatusData)
		return ok && d.Status == "error"
	}, "error status")
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.SyncStatusData)
		return ok && d.Status == "idle"
	}, "idle status after a successful command")
}

// An IDLE loop whose folder was deleted and recreated under the same name
// is restarted by the mailbox sync and announces new mail again.
func TestResyncRestartsIDLELoopOfRecreatedMailbox(t *testing.T) {
	s := startServerWithCaps(t, listStatusCaps)
	e := newFilterEnv(t, s)
	ctx := context.Background()
	broker := notify.NewBroker()
	events, unsub := broker.Subscribe(e.userID)
	defer unsub()
	m := NewAccountManager(e.db, broker, nil)
	defer m.Shutdown(context.Background())
	accCtx, cancel := context.WithCancel(m.ctx)
	op := NewClient(s.host, s.port, "none", testUser, testPass)
	state := &accountState{
		account:   db.AccountWithSecret{Account: e.account},
		userID:    e.userID,
		password:  testPass,
		opClient:  op,
		idleLoops: map[string]context.CancelFunc{},
		loops:     map[string]*idleLoop{},
		ctx:       accCtx,
		cancel:    cancel,
		resync:    make(chan struct{}, 1),
		ready:     true,
		status:    "idle",
	}
	m.mu.Lock()
	m.states[e.account.ID] = state
	m.mu.Unlock()
	if err := e.db.UpsertNotificationPref(ctx, e.userID, e.target.ID, true, false); err != nil {
		t.Fatal(err)
	}
	m.resyncMailboxes(state)

	loopOf := func() *idleLoop {
		m.mu.RLock()
		defer m.mu.RUnlock()
		return state.loops[e.target.ID]
	}
	waitConnected := func(old *idleLoop) *idleLoop {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			m.mu.RLock()
			loop := state.loops[e.target.ID]
			ok := loop != nil && loop != old && loop.connected
			m.mu.RUnlock()
			if ok {
				return loop
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("IDLE loop did not connect")
		return nil
	}
	first := waitConnected(nil)

	a := s.admin(t)
	if err := a.Delete("Target").Wait(); err != nil {
		t.Fatal(err)
	}
	if err := a.Create("Target", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	m.resyncMailboxes(state)
	if loopOf() == first {
		t.Fatal("IDLE loop of the recreated mailbox not restarted")
	}
	h := &idleHarness{events: events}
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.MailboxResetData)
		return ok && d.MailboxID == e.target.ID
	}, "mailbox.reset")
	waitConnected(first)
	appendTo(t, a, "Target", "fresh")
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.MailNewData)
		return ok && d.MailboxID == e.target.ID && d.Subject == "fresh"
	}, "mail.new in the recreated mailbox")
}

func appendTo(t *testing.T, c *imapclient.Client, mailbox, subject string) {
	t.Helper()
	raw := fmt.Sprintf("From: a@example.com\r\nTo: %s\r\nSubject: %s\r\n\r\nbody\r\n", testUser, subject)
	cmd := c.Append(mailbox, int64(len(raw)), nil)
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

// Registrations pending when an IDLE loop takes its baseline (e.g. from a
// catch-up move whose message is already in the mailbox) are dropped:
// they must not hide the next message without a Message-ID.
func TestIDLEBaselineDropsStaleSuppressions(t *testing.T) {
	s := startServer(t)
	arrivals.suppressMessageIDs("mb1", []string{""})
	t.Cleanup(func() { arrivals.forget("mb1", time.Now()) })
	h := startIDLE(t, s)
	appendMsg(t, s.admin(t), "no message-id") // appendMsg sets no Message-ID
	h.waitMailNew(t, "no message-id")
}

// specialUseSession lists INBOX and Sent, the latter with \Sent only when
// the special-use return option asks for it (as Dovecot does for an
// extended LIST).
type specialUseSession struct {
	imapserver.Session
}

func (s *specialUseSession) List(w *imapserver.ListWriter, ref string, patterns []string, options *imap.ListOptions) error {
	for _, name := range []string{"INBOX", "Sent"} {
		data := &imap.ListData{Mailbox: name, Delim: '/'}
		if name == "Sent" && options.ReturnSpecialUse {
			data.Attrs = append(data.Attrs, imap.MailboxAttrSent)
		}
		if options.ReturnStatus != nil {
			status, err := s.Session.Status(name, options.ReturnStatus)
			if err != nil {
				return err
			}
			data.Status = status
		}
		if err := w.WriteList(data); err != nil {
			return err
		}
	}
	return nil
}

// With LIST-STATUS the listing is an extended LIST: special-use attributes
// must still be asked for, or the Sent / Drafts folders lose their role.
func TestListMailboxesKeepsSpecialUseWithListStatus(t *testing.T) {
	mem := imapmemserver.New()
	user := imapmemserver.NewUser(testUser, testPass)
	for _, name := range []string{"INBOX", "Sent"} {
		if err := user.Create(name, nil); err != nil {
			t.Fatal(err)
		}
	}
	mem.AddUser(user)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return &specialUseSession{Session: mem.NewSession()}, nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapListStatus: {}, imap.CapSpecialUse: {}},
		InsecureAuth: true,
		Logger:       nopLogger{},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	host, port, _ := net.SplitHostPort(ln.Addr().String())

	c := NewClient(host, port, "none", testUser, testPass)
	defer c.Close()
	infos, err := ListMailboxes(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if got := FindMailboxByAttr(infos, imap.MailboxAttrSent); got != "Sent" {
		t.Fatalf("Sent folder not found by attribute: %+v", infos)
	}
	for _, info := range infos {
		if info.UIDValidity == 0 {
			t.Fatalf("no UIDVALIDITY for %s", info.Name)
		}
	}
}

// A message that is gone when its filter move runs is nothing to retry
// or report.
func TestApplyFiltersToCandidateMessageGone(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	f := e.addFilter(t, true, "x")
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	mailboxByID := map[string]db.Mailbox{e.inbox.ID: e.inbox, e.target.ID: e.target}
	// UID 0 never exists (MoveMessage reports ErrMessageNotFound).
	res, err := ApplyFiltersToCandidate(context.Background(), c, e.db, nil, e.userID, e.inbox, 0, mailboxByID,
		[]db.MailFilter{f}, FilterCandidate{UID: 0, Subject: "x"}, false)
	if err != nil || !res.Gone || res.Moved {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

// mail.new of a message without a Date header carries its arrival time.
func TestIDLEMailNewDateFallsBackToInternalDate(t *testing.T) {
	s := startServer(t)
	h := startIDLE(t, s)
	appendMsg(t, s.admin(t), "no date") // appendMsg sets no Date header
	ev := h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.MailNewData)
		return ok && d.Subject == "no date"
	}, "mail.new")
	if d := ev.Data.(notify.MailNewData); d.Date.IsZero() {
		t.Fatalf("mail.new date is zero: %+v", d)
	}
}
