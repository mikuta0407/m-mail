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
// mailbox for its failure to reset the backoff: a server that accepts the
// login but drops the connection right away must not cause a login storm.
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
	// ready is set once a connection got as far as watching the mailbox;
	// it resets the reconnect backoff.
	ready bool
}

// IDLELoop monitors a mailbox for new messages over a dedicated connection,
// using IDLE when supported and NOOP polling otherwise.
// The function blocks until ctx is cancelled.
func IDLELoop(ctx context.Context, cfg IDLEConfig) {
	state := &idleState{}
	backoff := idleRetryDelay
	for {
		if ctx.Err() != nil {
			return
		}
		state.ready = false
		started := time.Now()
		// cfg by pointer: what a connection learns (UIDVALIDITY, filter
		// position) must survive into the next one.
		err := runIDLE(ctx, &cfg, state)
		if state.ready && time.Since(started) >= idleHealthyAfter {
			backoff = idleRetryDelay
		}
		wait := backoff
		if err != nil && ctx.Err() == nil {
			if errors.Is(err, errIDLEDial) {
				wait = max(wait, idleDialRetryMin)
			}
			if isMailboxGone(err) && cfg.OnMailboxGone != nil {
				cfg.OnMailboxGone()
			}
			slog.Warn("imap: IDLE loop error, reconnecting",
				"account", cfg.Account.ID, "mailbox", cfg.Mailbox.Name, "error", err, "backoff", wait)
			cfg.Broker.Publish(cfg.UserID, notify.Event{
				Type: notify.EventSyncStatus,
				Data: notify.SyncStatusData{AccountID: cfg.Account.ID, Status: "error", Message: "connection lost, reconnecting"},
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = min(wait*2, idleRetryMax)
	}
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
	conn, err := dial(connectParams{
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
	if err != nil {
		return fmt.Errorf("%w: %w", errIDLEDial, err)
	}
	defer conn.Close()

	// Bound every command on this connection; IDLE itself is unbounded but
	// its liveness is watched via idleCmd.Wait / TCP keepalive.
	cmd := func(fn func() error) error {
		timer := time.AfterFunc(commandTimeout, func() { conn.Close() })
		defer timer.Stop()
		return fn()
	}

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
			// mailbox: filter it (without announcing it).
			state.lastUID = imap.UID(cfg.Mailbox.LastUID)
			catchUp = true
		}
		if !cfg.Mailbox.LastUIDSet {
			_ = cfg.Database.InitializeLastUID(ctx, cfg.Mailbox.ID, int64(selectData.UIDValidity), int64(end))
			cfg.Mailbox.LastUID, cfg.Mailbox.LastUIDSet = int64(end), true
		}
		state.initialized = true
		state.uidValidity = selectData.UIDValidity
	}

	state.ready = true
	cfg.Broker.Publish(cfg.UserID, notify.Event{
		Type: notify.EventSyncStatus,
		Data: notify.SyncStatusData{AccountID: cfg.Account.ID, Status: "idle"},
	})

	// check runs checkMailbox until a capped backlog is worked off.
	check := func() error {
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

// checkMailbox applies mail filters to up to maxFilterCandidatesBatch
// messages with UID > state.lastUID, publishes mail.new for those that stay
// in the mailbox (unless part of the startup backlog) and then refreshes the
// unread count.
func checkMailbox(ctx context.Context, cfg *IDLEConfig, conn *imapclient.Client, state *idleState) error {
	state.more, state.retry = false, false

	filters, err := cfg.Database.ListEnabledFiltersForAccount(ctx, cfg.Account.ID)
	if err != nil {
		slog.Warn("imap: list filters failed", "account", cfg.Account.ID, "error", err)
		filters = nil
	}
	if cfg.OpClient == nil {
		filters = nil
	}
	mailboxByID := map[string]db.Mailbox{cfg.Mailbox.ID: cfg.Mailbox}
	if len(filters) > 0 {
		mailboxes, err := cfg.Database.ListMailboxes(ctx, cfg.Account.ID)
		if err != nil {
			slog.Warn("imap: list mailboxes for filters failed", "account", cfg.Account.ID, "error", err)
		} else {
			for _, mailbox := range mailboxes {
				mailboxByID[mailbox.ID] = mailbox
			}
		}
	} else {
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
			UID:      true,
			Flags:    true,
			Envelope: true,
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
				result, err := ApplyFiltersToCandidate(ctx, cfg.OpClient, cfg.Database, cfg.Broker, cfg.UserID, cfg.Mailbox, state.uidValidity, mailboxByID, filters, candidate)
				if err != nil {
					// Stop before this message so it is retried, rather
					// than left unfiltered for good.
					slog.Warn("imap: apply filter to new message failed", "mailbox", cfg.Mailbox.Name, "uid", candidate.UID, "error", err)
					if isMailboxGone(err) && cfg.OnMailboxGone != nil {
						cfg.OnMailboxGone()
					}
					state.retry, state.more = true, false
					break
				}
				if result.Moved {
					state.lastUID = uid
					continue
				}
			}
			state.lastUID = uid
			if uid <= state.notifyAfter || msg.Envelope == nil {
				continue
			}
			event := notify.MailNewData{
				AccountID: cfg.Account.ID,
				MailboxID: cfg.Mailbox.ID,
				UID:       uint32(msg.UID),
				Subject:   decodeHeader(msg.Envelope.Subject),
				Date:      msg.Envelope.Date,
			}
			for _, addr := range convertIMAPAddresses(msg.Envelope.From) {
				event.From = append(event.From, notify.Address{Name: addr.Name, Address: addr.Address})
			}
			cfg.Broker.Publish(cfg.UserID, notify.Event{
				Type: notify.EventMailNew,
				Data: event,
			})
		}
	}
	// Let the periodic filter pass (once this loop stops) continue here.
	if state.lastUID > startUID {
		_ = cfg.Database.UpdateLastUID(ctx, cfg.Mailbox.ID, int64(state.lastUID))
		cfg.Mailbox.LastUID = int64(state.lastUID)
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
