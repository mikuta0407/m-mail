package imap

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// A malformed header line used to make textproto discard the whole header,
// so no header condition could ever match.
func TestParseHeaderIsLenient(t *testing.T) {
	raw := []byte("X-Good: one\r\nthis line has no colon\r\nX-Folded: a\r\n b\r\nBad Name: x\r\nX-Late: two\r\n\r\nbody: no\r\n")
	h := parseHeader(raw)
	for key, want := range map[string]string{"X-Good": "one", "X-Folded": "a b", "X-Late": "two"} {
		if got := h.Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if h.Get("Body") != "" || h.Get("Bad Name") != "" {
		t.Errorf("unexpected fields: %v", h)
	}
}

func TestMoveFailuresSkipPolicy(t *testing.T) {
	refused := &imap.Error{Type: imap.StatusResponseTypeNo, Text: "nope"}
	quota := &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeOverQuota}
	var f moveFailures

	if !f.skip(1, ErrNoSafeExpunge) || !f.skip(1, fmt.Errorf("move: %w", quota)) {
		t.Fatal("permanent errors must skip at once")
	}
	if f.skip(6, refused) || !f.skip(6, ErrMessageNotFound) || f.count != 0 {
		t.Fatal("a message gone must be skipped at once without counting")
	}
	for i := 0; i < 10; i++ {
		if f.skip(2, errors.New("connection reset")) {
			t.Fatal("connection errors must never skip")
		}
	}
	if f.skip(3, refused) || f.skip(3, refused) {
		t.Fatal("refusal skipped too early")
	}
	if !f.skip(3, refused) {
		t.Fatalf("refusal not skipped after %d attempts", maxMoveAttempts)
	}
	// A different UID starts counting afresh.
	if f.skip(4, refused) || f.skip(5, refused) || f.skip(4, refused) {
		t.Fatal("count must restart for another UID")
	}
}

func TestArrivalSuppressor(t *testing.T) {
	s := &arrivalSuppressor{byMailbox: map[string]map[string]time.Time{}, counts: map[string]*suppressCount{}}
	s.suppressMessageIDs("mb", []string{"<a@x>"})
	if s.take("other", "a@x") {
		t.Fatal("other mailbox suppressed")
	}
	if !s.take("mb", "a@x") || s.take("mb", "a@x") {
		t.Fatal("registration must be consumed exactly once")
	}
	s.suppressCount("mb", 1)
	if s.take("mb", "b@x") {
		t.Fatal("a message with a Message-ID consumed a counted registration")
	}
	if !s.take("mb", "") || s.take("mb", "") {
		t.Fatal("count suppression must cover exactly one arrival without Message-ID")
	}

	// A baseline drops older registrations, not later ones.
	s.suppressMessageIDs("mb", []string{"old@x", ""})
	time.Sleep(2 * time.Millisecond)
	cut := time.Now()
	time.Sleep(2 * time.Millisecond)
	s.suppressMessageIDs("mb", []string{"new@x"})
	s.forget("mb", cut)
	if s.take("mb", "old@x") || s.take("mb", "") {
		t.Fatal("registrations from before the baseline kept")
	}
	if !s.take("mb", "new@x") {
		t.Fatal("registration from after the baseline dropped")
	}
}

// A rejected login closes the account's gate: no further login attempt
// until it opens, and the error says it was an authentication failure.
func TestAuthFailureClosesGate(t *testing.T) {
	s := startServer(t)
	gate := &authGate{}
	c := NewClient(s.host, s.port, "none", testUser, "wrong")
	c.gate = gate
	defer c.Close()
	ctx := context.Background()

	if err := c.Ping(ctx); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("err = %v, want ErrAuthFailed", err)
	}
	if gate.remaining() <= 0 {
		t.Fatal("gate not closed after rejected login")
	}
	// Even with the right password now, nothing logs in while closed.
	c2 := NewClient(s.host, s.port, "none", testUser, testPass)
	c2.gate = gate
	defer c2.Close()
	if err := c2.Ping(ctx); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("second client err = %v, want paused ErrAuthFailed", err)
	}
	gate.report(nil)
	if err := c2.Ping(ctx); err != nil {
		t.Fatalf("after gate opened: %v", err)
	}
}

// Close abandons a dial in progress instead of waiting for its timeouts.
func TestCloseInterruptsDial(t *testing.T) {
	stop := make(chan struct{})
	close(stop)
	// 192.0.2.1 (TEST-NET-1) never answers; dialUntil must return at once.
	start := time.Now()
	_, err := dialUntil(stop, connectParams{host: "192.0.2.1", port: "143", tlsMode: "none"}, nil)
	if !errors.Is(err, ErrClientClosed) && err == nil {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("dialUntil did not return promptly")
	}
}

// Messages already \Seen are not announced, and more than
// newMailBatchThreshold new messages in one check become one batch event.
func TestIDLESkipsSeenAndBatches(t *testing.T) {
	s := startServer(t)
	h := startIDLE(t, s)
	a := s.admin(t)

	appendFlagged(t, a, "already read", []imap.Flag{imap.FlagSeen})
	appendMsg(t, a, "unread one")
	h.waitFor(t, func(ev notify.Event) bool {
		if d, ok := ev.Data.(notify.MailNewData); ok && d.Subject == "already read" {
			t.Fatal("mail.new for a \\Seen message")
		}
		d, ok := ev.Data.(notify.MailNewData)
		return ok && d.Subject == "unread one"
	}, "mail.new for the unread message")

	// Append several messages while the IDLE loop cannot look (one
	// pipeline, then a single check sees them all).
	if _, err := a.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		appendMsg(t, a, fmt.Sprintf("bulk %d", i))
	}
	total := 0
	deadline := time.After(10 * time.Second)
	for total < 6 {
		select {
		case ev := <-h.events:
			switch d := ev.Data.(type) {
			case notify.MailNewBatchData:
				if d.Count <= newMailBatchThreshold {
					t.Fatalf("batch of %d", d.Count)
				}
				total += d.Count
			case notify.MailNewData:
				total++
			}
		case <-deadline:
			t.Fatalf("got %d of 6 announcements", total)
		}
	}
}

// Messages m-mail registered as its own arrivals are not announced.
func TestIDLESuppressesRegisteredArrivals(t *testing.T) {
	s := startServer(t)
	h := startIDLE(t, s)
	a := s.admin(t)
	arrivals.suppressMessageIDs("mb1", []string{"<mine@example.com>"})
	appendRaw(t, a, "Message-ID: <mine@example.com>\r\nSubject: mine\r\n\r\nx\r\n")
	appendMsg(t, a, "theirs")
	h.waitFor(t, func(ev notify.Event) bool {
		d, ok := ev.Data.(notify.MailNewData)
		if ok && d.Subject == "mine" {
			t.Fatal("mail.new for a registered arrival")
		}
		return ok && d.Subject == "theirs"
	}, "mail.new for the other message")
}

// A folder renamed on the server keeps its row (and so its filters and
// notification settings) when its UIDVALIDITY is known.
func TestSyncMailboxesDetectsRename(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	f := e.addFilter(t, true, "x")

	uidValidity, _, err := MailboxEnd(ctx, c, "Target")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.db.UpdateUIDValidity(ctx, e.target.ID, int64(uidValidity)); err != nil {
		t.Fatal(err)
	}
	a := s.admin(t)
	if err := a.Rename("Target", "Renamed", nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncMailboxes(ctx, c, e.account.ID, e.db); err != nil {
		t.Fatal(err)
	}
	mb, err := e.db.GetMailboxByID(ctx, e.target.ID)
	if err != nil || mb.Name != "Renamed" {
		t.Fatalf("mailbox row: %+v, %v", mb, err)
	}
	got, err := e.db.GetFilter(ctx, e.userID, f.ID)
	if err != nil || !got.Enabled || got.TargetMailboxID != e.target.ID {
		t.Fatalf("filter: %+v, %v", got, err)
	}
}

// A filter whose target vanished without a detectable rename is disabled
// and loses its target instead of being deleted.
func TestSyncMailboxesDisablesFilterOfRemovedTarget(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	f := e.addFilter(t, true, "x")
	if err := s.admin(t).Delete("Target").Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncMailboxes(ctx, c, e.account.ID, e.db); err != nil {
		t.Fatal(err)
	}
	got, err := e.db.GetFilter(ctx, e.userID, f.ID)
	if err != nil || got.Enabled || got.TargetMailboxID != "" {
		t.Fatalf("filter: %+v, %v", got, err)
	}
}

// An interrupted RunFilter continues after the last UID it got through.
func TestRunFilterResumesFromProgress(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	f := e.addFilter(t, false, "move me")
	a := s.admin(t)
	for i := 0; i < 4; i++ {
		appendMsg(t, a, "move me")
	}
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	uidValidity, _, err := MailboxEnd(ctx, c, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	key := filterRunKey{filterID: f.ID, version: f.UpdatedAt, sourceID: e.inbox.ID, uidValidity: uidValidity}
	filterRunProgress.Store(key, imap.UID(2)) // a previous run got through UID 2
	res, err := RunFilter(ctx, c, e.db, nil, e.userID, f)
	if err != nil {
		t.Fatal(err)
	}
	if res.Scanned != 2 || res.Moved != 2 {
		t.Fatalf("result = %+v, want 2 scanned and moved", res)
	}
	if _, ok := filterRunProgress.Load(key); ok {
		t.Fatal("progress kept after a complete run")
	}
	// A complete run forgets its progress: the next one examines everything.
	res, err = RunFilter(ctx, c, e.db, nil, e.userID, f)
	if err != nil || res.Scanned != 2 || res.Moved != 2 {
		t.Fatalf("second run = %+v, %v", res, err)
	}
}

// A polled source whose UIDVALIDITY changed is announced with mailbox.reset.
func TestFilterPassPublishesMailboxReset(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	e.addFilter(t, true, "x")
	ctx := context.Background()
	if err := e.db.ResetMailboxUIDs(ctx, e.inbox.ID, 999999, 5); err != nil {
		t.Fatal(err)
	}
	broker := notify.NewBroker()
	events, unsub := broker.Subscribe(e.userID)
	defer unsub()
	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	if err := ApplyAccountFilters(ctx, e.account.ID, e.userID, c, e.db, broker, nil, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if d, ok := ev.Data.(notify.MailboxResetData); !ok || d.MailboxID != e.inbox.ID {
			t.Fatalf("event = %+v", ev)
		}
	default:
		t.Fatal("no mailbox.reset published")
	}
}

// Notify-enabled mailboxes beyond the IDLE limit wait; removing a running
// one promotes a waiting one, and running loops are never displaced.
func TestReconcileIDLELoopsKeepsRunningAndPromotes(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	ctx := context.Background()
	m, state := newReconcileManager(t, s, e)
	ids := addFolders(t, e, maxIDLEConnections+1)
	// Enable F1..F5 first, then F0 (sorts first by name).
	for _, id := range ids[1:] {
		if err := e.db.UpsertNotificationPref(ctx, e.userID, id, true, false); err != nil {
			t.Fatal(err)
		}
	}
	m.reconcileIDLELoops(state)
	if err := e.db.UpsertNotificationPref(ctx, e.userID, ids[0], true, false); err != nil {
		t.Fatal(err)
	}
	m.reconcileIDLELoops(state)
	running := func(id string) bool {
		m.mu.RLock()
		defer m.mu.RUnlock()
		_, ok := state.idleLoops[id]
		return ok
	}
	if running(ids[0]) {
		t.Fatal("a later-enabled mailbox displaced a running loop")
	}
	if err := e.db.UpsertNotificationPref(ctx, e.userID, ids[3], false, false); err != nil {
		t.Fatal(err)
	}
	m.RemoveIDLEMailbox(e.account.ID, ids[3])
	if running(ids[3]) || !running(ids[0]) {
		t.Fatal("waiting mailbox not promoted after a loop was removed")
	}
}

// newReconcileManager returns a manager with a started-looking account
// state for e's account, for driving reconcileIDLELoops directly.
func newReconcileManager(t *testing.T, s *testServer, e *filterEnv) (*AccountManager, *accountState) {
	t.Helper()
	m := NewAccountManager(e.db, notify.NewBroker(), nil)
	t.Cleanup(func() { m.Shutdown(context.Background()) })
	accCtx, cancel := context.WithCancel(m.ctx)
	op := NewClient(s.host, s.port, "none", testUser, testPass)
	t.Cleanup(op.Close)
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
	}
	m.mu.Lock()
	m.states[e.account.ID] = state
	m.mu.Unlock()
	return m, state
}

// addFolders adds n mailboxes F0, F1, ... to e's account and returns their
// IDs.
func addFolders(t *testing.T, e *filterEnv, n int) []string {
	t.Helper()
	var ids []string
	for i := 0; i < n; i++ {
		mb, err := e.db.UpsertMailbox(context.Background(), e.account.ID, db.MailboxUpsertParams{Name: fmt.Sprintf("F%d", i), Delimiter: "/"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, mb.ID)
	}
	return ids
}

// A filter source gets an IDLE loop that does not announce mail, from the
// connections notify-enabled mailboxes leave; one that needs it takes it
// over. Toggling the source's own notifications keeps its loop.
func TestReconcileIDLELoopsWatchesFilterSources(t *testing.T) {
	s := startServer(t)
	e := newFilterEnv(t, s)
	ctx := context.Background()
	m, state := newReconcileManager(t, s, e)
	loopOf := func(id string) *idleLoop {
		m.mu.RLock()
		defer m.mu.RUnlock()
		return state.loops[id]
	}
	setNotify := func(id string, on bool) {
		t.Helper()
		if err := e.db.UpsertNotificationPref(ctx, e.userID, id, on, false); err != nil {
			t.Fatal(err)
		}
	}
	notifyOf := func(l *idleLoop) bool {
		m.mu.RLock()
		defer m.mu.RUnlock()
		return l.notify
	}

	f := e.addFilter(t, true, "x")
	m.RefreshFilterSources(e.userID)
	inboxLoop := loopOf(e.inbox.ID)
	if inboxLoop == nil || notifyOf(inboxLoop) {
		t.Fatalf("filter source loop = %+v, want running without notify", inboxLoop)
	}

	ids := addFolders(t, e, maxIDLEConnections)
	for _, id := range ids[:maxIDLEConnections-1] {
		setNotify(id, true)
	}
	m.reconcileIDLELoops(state)
	if loopOf(e.inbox.ID) != inboxLoop {
		t.Fatal("filter source loop replaced while connections were left")
	}
	setNotify(ids[maxIDLEConnections-1], true)
	if err := m.AddIDLEMailbox(ctx, e.account.ID, ids[maxIDLEConnections-1]); err != nil {
		t.Fatal(err)
	}
	if loopOf(e.inbox.ID) != nil || loopOf(ids[maxIDLEConnections-1]) == nil {
		t.Fatal("notify-enabled mailbox did not take the filter source's connection")
	}
	setNotify(ids[0], false)
	m.RemoveIDLEMailbox(e.account.ID, ids[0])
	if loopOf(ids[0]) != nil || loopOf(e.inbox.ID) == nil {
		t.Fatal("filter source not watched again after a connection was freed")
	}

	inboxLoop = loopOf(e.inbox.ID)
	setNotify(e.inbox.ID, true)
	if err := m.AddIDLEMailbox(ctx, e.account.ID, e.inbox.ID); err != nil {
		t.Fatal(err)
	}
	if loopOf(e.inbox.ID) != inboxLoop || !notifyOf(inboxLoop) {
		t.Fatal("enabling notifications did not switch the running loop to announcing")
	}
	setNotify(e.inbox.ID, false)
	m.RemoveIDLEMailbox(e.account.ID, e.inbox.ID)
	if loopOf(e.inbox.ID) != inboxLoop || notifyOf(inboxLoop) {
		t.Fatal("disabling notifications stopped the filter source loop or kept announcing")
	}

	if err := e.db.DeleteFilter(ctx, e.userID, f.ID); err != nil {
		t.Fatal(err)
	}
	m.RefreshFilterSources(e.userID)
	if loopOf(e.inbox.ID) != nil {
		t.Fatal("loop kept after the mailbox stopped being a filter source")
	}
}

func appendRaw(t *testing.T, c *imapclient.Client, raw string) {
	t.Helper()
	appendWith(t, c, raw, nil)
}

func appendFlagged(t *testing.T, c *imapclient.Client, subject string, flags []imap.Flag) {
	t.Helper()
	raw := fmt.Sprintf("From: a@example.com\r\nTo: %s\r\nSubject: %s\r\n\r\nbody\r\n", testUser, subject)
	appendWith(t, c, raw, &imap.AppendOptions{Flags: flags})
}

func appendWith(t *testing.T, c *imapclient.Client, raw string, opts *imap.AppendOptions) {
	t.Helper()
	cmd := c.Append("INBOX", int64(len(raw)), opts)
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
