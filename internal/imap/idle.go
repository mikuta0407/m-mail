package imap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// noopPollInterval is used for servers without IDLE support.
const noopPollInterval = 2 * time.Minute

// idleRetryDelay is the initial wait before reconnecting after an IDLE loop
// error; it doubles on consecutive failures up to idleRetryMax, so a
// persistent failure (wrong password, deleted folder) doesn't trigger a login
// every few seconds, which providers may treat as an attack. Variables so
// tests can shorten them.
var (
	idleRetryDelay = 10 * time.Second
	idleRetryMax   = 10 * time.Minute
)

// idleDialRetryMin is the least wait after a failed connect or login of an
// IDLE connection. Servers limit connections per user and IP (Dovecot's
// mail_max_userip_connections defaults to 10); hammering a full server
// with IDLE logins could take the slot the op connection needs to
// reconnect, which every user request depends on.
var idleDialRetryMin = time.Minute

// errIDLEDial marks errors from connecting or logging in.
var errIDLEDial = errors.New("imap: IDLE connect")

// idleHealthyAfter is how long a connection must have been watching the
// mailbox for its end to count as routine: the loop then reconnects after
// idleRetryDelay. A connection that was dropped sooner (a server closing
// idle sessions, a restart) also reconnects quickly, but repeated early
// drops back off exponentially, so a server that accepts the login but
// drops the connection right away cannot cause a login storm.
const idleHealthyAfter = time.Minute

// IDLEConfig holds the parameters needed to run an IDLE loop for one mailbox.
type IDLEConfig struct {
	Account  db.AccountWithSecret
	Mailbox  db.Mailbox
	UserID   string
	Password string // decrypted IMAP password
	OpClient *Client
	Broker   *notify.Broker
	Database *db.DB
	// OnMailboxGone, if set, is called when the server says the mailbox
	// (or a filter's target) does not exist, so the mailbox list gets
	// resynced instead of the loop retrying forever.
	OnMailboxGone func()
	// OnReady, if set, is called whenever a connection starts watching the
	// mailbox, and OnError after each failed connection, so the manager
	// can track the loop's health. Without them (a loop run on its own)
	// the loop publishes sync.status "idle" / "error" itself.
	// OnReady gets the mailbox's UIDVALIDITY.
	OnReady func(uidValidity uint32)
	OnError func(err error)
	// Announce, if set, says whether new mail is announced (mail.new)
	// right now; a loop that only filters the mailbox (a filter source
	// without notifications) returns false. Nil announces always.
	Announce func() bool
	// Gate, if set, is the account's login gate shared with its other
	// connections (see authGate).
	Gate *authGate
	// ResumeNotify makes the first connection announce the mail after the
	// stored filter position (Mailbox.LastUID, if valid) instead of only
	// mail arriving from now on: the loop replaces one that watched the
	// mailbox up to there (it was restarted after a rename).
	ResumeNotify bool
}

// idleState survives reconnects so that messages arriving while the
// connection was down are still reported once it comes back.
type idleState struct {
	initialized bool
	uidValidity uint32
	lastUID     imap.UID // highest UID already handled
	// notifyAfter is the end of the mailbox when the loop first connected.
	// mail.new is only published for UIDs above it: older messages are a
	// backlog from while nothing watched the mailbox, filtered but not
	// announced (a desktop notification flood helps nobody).
	notifyAfter imap.UID
	// more is set when checkMailbox stopped at maxFilterCandidatesBatch
	// and should run again right away.
	more bool
	// retry is set when a filter move failed: lastUID stays before the
	// message, which is retried after filterPollInterval.
	retry bool
	// failures counts consecutive failed moves of the same message.
	failures moveFailures
	// pending collects the mail.new events of one check, published
	// together (or as one mail.new_batch) when it ends.
	pending []notify.MailNewData
	// ready is set once a connection got as far as watching the mailbox;
	// it resets the reconnect backoff.
	ready bool
}

// IDLELoop monitors a mailbox for new messages over a dedicated connection,
// using IDLE when supported and NOOP polling otherwise.
// The function blocks until ctx is cancelled.
func IDLELoop(ctx context.Context, cfg IDLEConfig) {
	state := &idleState{}
	backoff := newIDLEBackoff()
	for {
		if ctx.Err() != nil {
			return
		}
		state.ready = false
		started := time.Now()
		// cfg by pointer: what a connection learns (UIDVALIDITY, filter
		// position) must survive into the next one.
		err := runIDLE(ctx, &cfg, state)
		if ctx.Err() != nil {
			return
		}
		wait := backoff.next(state.ready, time.Since(started))
		if err != nil {
			if errors.Is(err, errIDLEDial) {
				wait = max(wait, idleDialRetryMin)
			}
			// After a rejected login, wait as long as the whole account.
			wait = max(wait, cfg.Gate.remaining())
			if isMailboxGone(err) && cfg.OnMailboxGone != nil {
				cfg.OnMailboxGone()
			}
			slog.Warn("imap: IDLE loop error, reconnecting",
				"account", cfg.Account.ID, "mailbox", cfg.Mailbox.Name, "error", err, "backoff", wait)
			if cfg.OnError != nil {
				cfg.OnError(err)
			} else {
				cfg.Broker.Publish(cfg.UserID, notify.Event{
					Type: notify.EventSyncStatus,
					Data: notify.SyncStatusData{AccountID: cfg.Account.ID, Status: "error", Message: "connection lost, reconnecting"},
				})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if !state.ready {
			backoff.failed = min(wait*2, idleRetryMax)
		}
	}
}

// idleBackoff computes the waits between the connections of an IDLE loop.
type idleBackoff struct {
	// failed is the wait after a connection that failed before it watched
	// the mailbox (connect, login, SELECT); it doubles on each such
	// failure.
	failed time.Duration
	// drops counts the connections in a row that watched the mailbox but
	// ended before idleHealthyAfter (a failed connection in between ends
	// the streak; it backs off by itself).
	drops int
}

func newIDLEBackoff() *idleBackoff {
	return &idleBackoff{failed: idleRetryDelay}
}

// next returns the wait before reconnecting after a connection that lasted
// lasted and got as far as watching the mailbox (ready) or not. A
// connection that worked and was then ended by the server (or the
// network) is followed by a short wait, so new mail is not announced
// late; only repeated early drops back off.
func (b *idleBackoff) next(ready bool, lasted time.Duration) time.Duration {
	if !ready {
		b.drops = 0
		return b.failed
	}
	b.failed = idleRetryDelay
	if lasted >= idleHealthyAfter {
		b.drops = 0
	} else {
		b.drops++
	}
	return min(idleRetryDelay<<min(max(b.drops-1, 0), 16), idleRetryMax)
}

func runIDLE(ctx context.Context, cfg *IDLEConfig, state *idleState) error {
	// Signalled on any unilateral mailbox change: EXISTS (new mail), EXPUNGE
	// (deletions) and FETCH FLAGS (flag changes by other clients). New
	// messages are detected by UID rather than by message count, so
	// expunges can't mask new arrivals.
	changedCh := make(chan struct{}, 1)
	signal := func() {
		select {
		case changedCh <- struct{}{}:
		default:
		}
	}

	a := cfg.Account
	if err := cfg.Gate.check(); err != nil {
		return fmt.Errorf("%w: %w", errIDLEDial, err)
	}
	conn, err := dialUntil(ctx.Done(), connectParams{
		host:     a.IMAPHost,
		port:     fmt.Sprintf("%d", a.IMAPPort),
		tlsMode:  a.IMAPTLS,
		username: a.Username,
		password: cfg.Password,
	}, &imapclient.Options{
		UnilateralDataHandler: &imapclient.UnilateralDataHandler{
			Mailbox: func(data *imapclient.UnilateralDataMailbox) {
				if data.NumMessages != nil {
					signal()
				}
			},
			Expunge: func(uint32) { signal() },
			Fetch: func(msg *imapclient.FetchMessageData) {
				// The message must be consumed: the decoder hands items
				// (and literals) over one by one and blocks until they
				// are read, so an unread message would hang the
				// connection.
				changed := false
				for item := msg.Next(); item != nil; item = msg.Next() {
					if _, ok := item.(imapclient.FetchItemDataFlags); ok {
						changed = true
					}
				}
				if changed {
					signal()
				}
			},
		},
	})
	if !errors.Is(err, ErrClientClosed) {
		cfg.Gate.report(err)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("%w: %w", errIDLEDial, err)
	}
	defer conn.Close()
	// Cancellation (account stopped, shutdown) closes the connection, which
	// makes whatever command is in flight (SELECT, a check) fail at once
	// instead of running to its timeout.
	stopClose := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopClose()

	// Bound every command on this connection; IDLE itself is unbounded but
	// its liveness is watched via idleCmd.Wait / TCP keepalive.
	cmd := func(fn func() error) error {
		timer := time.AfterFunc(commandTimeout, func() { conn.Close() })
		defer timer.Stop()
		return fn()
	}

	selectStart := time.Now()
	var selectData *imap.SelectData
	if err := cmd(func() error {
		var err error
		selectData, err = conn.Select(cfg.Mailbox.Name, nil).Wait()
		return err
	}); err != nil {
		return fmt.Errorf("select %s: %w", cfg.Mailbox.Name, err)
	}

	// The stored filter position is only meaningful under the UIDVALIDITY
	// it was recorded with.
	positionValid := cfg.Mailbox.LastUIDSet && cfg.Mailbox.UIDValidity == int64(selectData.UIDValidity)
	if int64(selectData.UIDValidity) != cfg.Mailbox.UIDValidity {
		if cfg.Mailbox.UIDValidity != 0 {
			// A change from a previously known value means every UID
			// clients may have cached (list pages, open messages,
			// drafts) now refers to a different message or none: tell
			// them to refetch.
			slog.Warn("imap: UIDVALIDITY changed",
				"account", cfg.Account.ID, "mailbox", cfg.Mailbox.Name,
				"old", cfg.Mailbox.UIDValidity, "new", selectData.UIDValidity)
			cfg.Broker.Publish(cfg.UserID, notify.Event{
				Type: notify.EventMailboxReset,
				Data: notify.MailboxResetData{
					AccountID:   cfg.Account.ID,
					MailboxID:   cfg.Mailbox.ID,
					UIDValidity: selectData.UIDValidity,
				},
			})
			// The filter pass position refers to the old UIDs; restart it
			// from the current end of the mailbox.
			var lastUID imap.UID
			if err := cmd(func() error {
				var err error
				lastUID, err = baselineUID(conn, selectData)
				return err
			}); err != nil {
				return fmt.Errorf("baseline: %w", err)
			}
			_ = cfg.Database.ResetMailboxUIDs(ctx, cfg.Mailbox.ID, int64(selectData.UIDValidity), int64(lastUID))
			cfg.Mailbox.LastUID, cfg.Mailbox.LastUIDSet = int64(lastUID), true
		} else {
			_ = cfg.Database.UpdateUIDValidity(ctx, cfg.Mailbox.ID, int64(selectData.UIDValidity))
		}
		cfg.Mailbox.UIDValidity = int64(selectData.UIDValidity)
	}

	// First connect, or UIDs were renumbered: take a baseline. On a
	// reconnect, catch up on mail that arrived meanwhile.
	catchUp := true
	if !state.initialized || state.uidValidity != selectData.UIDValidity {
		var end imap.UID
		if err := cmd(func() error {
			var err error
			end, err = baselineUID(conn, selectData)
			return err
		}); err != nil {
			return fmt.Errorf("baseline: %w", err)
		}
		state.lastUID, state.notifyAfter = end, end
		catchUp = false
		if !state.initialized && positionValid && imap.UID(cfg.Mailbox.LastUID) < end {
			// Mail arrived while m-mail was down or nothing watched the
			// mailbox: filter it (without announcing it). After a
			// restart under a new name, it arrived while the old loop
			// was being replaced: announce it too.
			state.lastUID = imap.UID(cfg.Mailbox.LastUID)
			if cfg.ResumeNotify {
				state.notifyAfter = state.lastUID
			}
			catchUp = true
		}
		if state.notifyAfter == end {
			// Messages up to the baseline are never announced: pending
			// registrations for them would only hide later arrivals.
			arrivals.forget(cfg.Mailbox.ID, selectStart)
		}
		if !cfg.Mailbox.LastUIDSet {
			_ = cfg.Database.InitializeLastUID(ctx, cfg.Mailbox.ID, int64(selectData.UIDValidity), int64(end))
			cfg.Mailbox.LastUID, cfg.Mailbox.LastUIDSet = int64(end), true
		}
		state.initialized = true
		state.uidValidity = selectData.UIDValidity
	}

	if !catchUp {
		// First connect or new UIDVALIDITY: the stored unread count may
		// be stale, and no check runs until something changes.
		if err := cmd(func() error { return fetchAndPublishUnread(ctx, cfg, conn) }); err != nil {
			return err
		}
	}

	state.ready = true
	if cfg.OnReady != nil {
		cfg.OnReady(selectData.UIDValidity)
	} else {
		cfg.Broker.Publish(cfg.UserID, notify.Event{
			Type: notify.EventSyncStatus,
			Data: notify.SyncStatusData{AccountID: cfg.Account.ID, Status: "idle"},
		})
	}

	// check runs checkMailbox until a capped backlog is worked off, then
	// announces the new mail it found.
	check := func() error {
		defer publishNewMail(cfg, state)
		for {
			if err := cmd(func() error { return checkMailbox(ctx, cfg, conn, state) }); err != nil {
				return err
			}
			if !state.more || ctx.Err() != nil {
				return nil
			}
		}
	}
	if catchUp {
		if err := check(); err != nil {
			return err
		}
	}

	if conn.Caps().Has(imap.CapIdle) {
		return runWithIDLE(ctx, conn, state, changedCh, cmd, check)
	}
	return runWithNOOP(ctx, conn, cmd, check)
}

func runWithIDLE(
	ctx context.Context,
	conn *imapclient.Client,
	state *idleState,
	changedCh <-chan struct{},
	cmd func(func() error) error,
	check func() error,
) error {
	for {
		var idleCmd *imapclient.IdleCommand
		if err := cmd(func() error {
			var err error
			idleCmd, err = conn.Idle()
			return err
		}); err != nil {
			return fmt.Errorf("IDLE: %w", err)
		}
		// Idle() re-issues IDLE every ~28 minutes by itself. Wait only
		// returns early if the command fails, e.g. the connection dropped;
		// watching it keeps a dead connection from hanging this loop forever.
		idleDone := make(chan error, 1)
		go func() { idleDone <- idleCmd.Wait() }()

		// A failed filter move is retried on the filter pass cadence even
		// if the mailbox stays quiet.
		var retryC <-chan time.Time
		var retryTimer *time.Timer
		if state.retry {
			retryTimer = time.NewTimer(filterPollInterval)
			retryC = retryTimer.C
		}
		stopRetry := func() {
			if retryTimer != nil {
				retryTimer.Stop()
			}
		}

		select {
		case <-ctx.Done():
			stopRetry()
			// Don't wait for the server to acknowledge DONE: an
			// unresponsive server would keep this goroutine (and the
			// login) alive after the account was stopped.
			conn.Close()
			<-idleDone
			return nil
		case err := <-idleDone:
			stopRetry()
			if err == nil {
				err = errors.New("ended unexpectedly")
			}
			return fmt.Errorf("IDLE: %w", err)
		case <-changedCh:
		case <-retryC:
		}
		stopRetry()

		if err := cmd(func() error {
			if err := idleCmd.Close(); err != nil {
				return fmt.Errorf("IDLE close: %w", err)
			}
			if err := <-idleDone; err != nil {
				return fmt.Errorf("IDLE done: %w", err)
			}
			return nil
		}); err != nil {
			return err
		}

		if err := check(); err != nil {
			return err
		}
	}
}

func runWithNOOP(
	ctx context.Context,
	conn *imapclient.Client,
	cmd func(func() error) error,
	check func() error,
) error {
	ticker := time.NewTicker(noopPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := cmd(func() error {
				if err := conn.Noop().Wait(); err != nil {
					return fmt.Errorf("NOOP: %w", err)
				}
				return nil
			}); err != nil {
				return err
			}
			if err := check(); err != nil {
				return err
			}
		}
	}
}

// baselineUID returns the highest UID currently in the selected mailbox.
func baselineUID(conn *imapclient.Client, selectData *imap.SelectData) (imap.UID, error) {
	if selectData.UIDNext > 0 {
		return selectData.UIDNext - 1, nil
	}
	// UIDNEXT is optional in old servers; fall back to searching.
	data, err := conn.UIDSearch(&imap.SearchCriteria{}, nil).Wait()
	if err != nil {
		return 0, err
	}
	var maxUID imap.UID
	for _, uid := range data.AllUIDs() {
		maxUID = max(maxUID, uid)
	}
	return maxUID, nil
}

// newMailBatchThreshold is the most mail.new events one check publishes
// for a mailbox; more new messages are announced by one mail.new_batch.
const newMailBatchThreshold = 3

// publishNewMail publishes the mail.new events collected by a check.
func publishNewMail(cfg *IDLEConfig, state *idleState) {
	events := state.pending
	state.pending = nil
	if len(events) == 0 || cfg.Broker == nil {
		return
	}
	if len(events) > newMailBatchThreshold {
		cfg.Broker.Publish(cfg.UserID, notify.Event{
			Type: notify.EventMailNewBatch,
			Data: notify.MailNewBatchData{AccountID: cfg.Account.ID, MailboxID: cfg.Mailbox.ID, Count: len(events)},
		})
		return
	}
	for _, event := range events {
		cfg.Broker.Publish(cfg.UserID, notify.Event{Type: notify.EventMailNew, Data: event})
	}
}

// loadFilterContext returns the account's enabled filters and the mailboxes
// they refer to, by ID.
func loadFilterContext(ctx context.Context, cfg *IDLEConfig) ([]db.MailFilter, map[string]db.Mailbox, error) {
	mailboxByID := map[string]db.Mailbox{cfg.Mailbox.ID: cfg.Mailbox}
	if cfg.OpClient == nil {
		return nil, mailboxByID, nil
	}
	filters, err := cfg.Database.ListEnabledFiltersForAccount(ctx, cfg.Account.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("list filters: %w", err)
	}
	if len(filters) == 0 {
		return nil, mailboxByID, nil
	}
	mailboxes, err := cfg.Database.ListMailboxes(ctx, cfg.Account.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("list mailboxes for filters: %w", err)
	}
	for _, mailbox := range mailboxes {
		mailboxByID[mailbox.ID] = mailbox
	}
	return filters, mailboxByID, nil
}

// checkMailbox applies mail filters to up to maxFilterCandidatesBatch
// messages with UID > state.lastUID, queues mail.new for those that stay
// in the mailbox (unless part of the startup backlog, already \Seen or
// put there by m-mail itself) and then refreshes the unread count.
func checkMailbox(ctx context.Context, cfg *IDLEConfig, conn *imapclient.Client, state *idleState) error {
	state.more, state.retry = false, false

	filters, mailboxByID, err := loadFilterContext(ctx, cfg)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Without the filter list, new mail must not be passed over
		// unfiltered: keep the position and look again shortly.
		slog.Warn("imap: load filters failed, retrying", "account", cfg.Account.ID, "error", err)
		state.retry = true
		return fetchAndPublishUnread(ctx, cfg, conn)
	}
	if len(filters) == 0 {
		// Nothing to filter: the backlog needs no look.
		state.lastUID = max(state.lastUID, state.notifyAfter)
	}

	// Search first and fetch an explicit UID set: "UID FETCH n:*" always
	// returns the last message even if its UID < n, and go-imap hands such
	// a response to the unilateral handler instead of the command.
	var uidRange imap.UIDSet
	uidRange.AddRange(state.lastUID+1, 0) // lastUID+1:*
	searchData, err := conn.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{uidRange}}, nil).Wait()
	if err != nil {
		return fmt.Errorf("search new: %w", err)
	}
	startUID := state.lastUID
	movedAny := false
	uids := slices.DeleteFunc(searchData.AllUIDs(), func(uid imap.UID) bool { return uid <= startUID })
	slices.Sort(uids)
	if len(uids) > maxFilterCandidatesBatch {
		uids = uids[:maxFilterCandidatesBatch]
		state.more = true
	}

	if len(uids) > 0 {
		var uidSet imap.UIDSet
		for _, uid := range uids {
			uidSet.AddNum(uid)
		}
		fetchOptions := &imap.FetchOptions{
			UID:          true,
			Flags:        true,
			Envelope:     true,
			InternalDate: true,
		}
		if len(filters) > 0 {
			fetchOptions.BodySection = []*imap.FetchItemBodySection{
				{Specifier: imap.PartSpecifierHeader, Peek: true},
			}
		}
		msgs, err := conn.Fetch(uidSet, fetchOptions).Collect()
		if err != nil {
			return fmt.Errorf("fetch new: %w", err)
		}
		byUID := make(map[imap.UID]*imapclient.FetchMessageBuffer, len(msgs))
		for _, msg := range msgs {
			byUID[msg.UID] = msg
		}

		// Process in UID order so lastUID only ever moves forward.
		for _, uid := range uids {
			msg, ok := byUID[uid]
			if !ok {
				state.lastUID = uid // expunged meanwhile
				continue
			}
			if len(filters) > 0 {
				candidate := candidateFromFetchMessage(msg)
				catchUp := uid <= state.notifyAfter
				result, err := ApplyFiltersToCandidate(ctx, cfg.OpClient, cfg.Database, cfg.Broker, cfg.UserID, cfg.Mailbox, state.uidValidity, mailboxByID, filters, candidate, catchUp)
				if err != nil {
					if isMailboxGone(err) && cfg.OnMailboxGone != nil {
						cfg.OnMailboxGone()
					}
					if !state.failures.skip(uid, err) {
						// Stop before this message so it is retried,
						// rather than left unfiltered for good.
						slog.Warn("imap: apply filter to new message failed, retrying", "mailbox", cfg.Mailbox.Name, "uid", candidate.UID, "error", err)
						state.retry, state.more = true, false
						break
					}
					// The server keeps refusing: leave the message here
					// (and announce it) instead of holding up the
					// mailbox.
					slog.Warn("imap: apply filter to new message failed, leaving it unfiltered", "mailbox", cfg.Mailbox.Name, "uid", candidate.UID, "error", err)
				} else if result.Moved || result.Gone {
					movedAny = movedAny || result.Moved
					state.lastUID = uid
					continue
				}
			}
			state.lastUID = uid
			if msg.Envelope == nil {
				continue
			}
			// Consume a registration even for mail that is not announced
			// anyway (\Seen, backlog): left over, it would hide the next
			// unrelated arrival.
			ownArrival := arrivals.take(cfg.Mailbox.ID, msg.Envelope.MessageID)
			if ownArrival || uid <= state.notifyAfter || slices.Contains(msg.Flags, imap.FlagSeen) {
				continue // moved or saved here by m-mail itself, backlog, or already read
			}
			if cfg.Announce != nil && !cfg.Announce() {
				continue // notifications are off: the loop only filters
			}
			event := notify.MailNewData{
				AccountID: cfg.Account.ID,
				MailboxID: cfg.Mailbox.ID,
				UID:       uint32(msg.UID),
				Subject:   decodeHeader(msg.Envelope.Subject),
				Date:      msg.Envelope.Date,
			}
			if event.Date.IsZero() {
				// No (parsable) Date header: the arrival time, as in the
				// message list.
				event.Date = msg.InternalDate
			}
			for _, addr := range convertIMAPAddresses(msg.Envelope.From) {
				event.From = append(event.From, notify.Address{Name: addr.Name, Address: addr.Address})
			}
			state.pending = append(state.pending, event)
		}
	}
	// Let the periodic filter pass (once this loop stops) continue here.
	if state.lastUID > startUID {
		_ = cfg.Database.AdvanceLastUID(ctx, cfg.Mailbox.ID, int64(state.uidValidity), int64(state.lastUID))
		cfg.Mailbox.LastUID = int64(state.lastUID)
	}

	if movedAny {
		// The moves ran on the op connection. This session may not have
		// been told of the expunges yet (some servers hold them back
		// until a NOOP rather than sending them during IDLE), and its
		// SEARCH would then still count the moved mail: that pre-filter
		// count, published last, would stay on the badge. NOOP collects
		// the pending expunges first.
		if err := conn.Noop().Wait(); err != nil {
			return fmt.Errorf("NOOP: %w", err)
		}
	}
	return fetchAndPublishUnread(ctx, cfg, conn)
}

func fetchAndPublishUnread(ctx context.Context, cfg *IDLEConfig, conn *imapclient.Client) error {
	// The mailbox is selected on this connection: unseenCount uses SEARCH.
	count, err := unseenCount(conn, cfg.Mailbox.Name)
	if err != nil {
		return fmt.Errorf("unseen count: %w", err)
	}
	// Persist to DB so ListMailboxes can return fresh unread counts.
	if dbErr := cfg.Database.UpdateUnreadCount(ctx, cfg.Mailbox.ID, count); dbErr != nil {
		slog.Warn("imap: update unread count failed", "mailbox", cfg.Mailbox.ID, "error", dbErr)
	}
	cfg.Broker.Publish(cfg.UserID, notify.Event{
		Type: notify.EventUnreadCount,
		Data: notify.UnreadCountData{
			MailboxID:   cfg.Mailbox.ID,
			UnreadCount: uint32(count),
		},
	})
	return nil
}
