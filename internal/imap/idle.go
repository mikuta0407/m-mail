package imap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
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
}

// idleState survives reconnects so that messages arriving while the
// connection was down are still reported once it comes back.
type idleState struct {
	initialized bool
	uidValidity uint32
	lastUID     imap.UID // highest UID already seen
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
		err := runIDLE(ctx, cfg, state)
		if state.ready && time.Since(started) >= idleHealthyAfter {
			backoff = idleRetryDelay
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("imap: IDLE loop error, reconnecting",
				"account", cfg.Account.ID, "mailbox", cfg.Mailbox.Name, "error", err, "backoff", backoff)
			cfg.Broker.Publish(cfg.UserID, notify.Event{
				Type: notify.EventSyncStatus,
				Data: notify.SyncStatusData{AccountID: cfg.Account.ID, Status: "error", Message: "connection lost, reconnecting"},
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, idleRetryMax)
	}
}

func runIDLE(ctx context.Context, cfg IDLEConfig, state *idleState) error {
	// Signalled on any unilateral mailbox change: EXISTS (new mail), EXPUNGE
	// (deletions) and FETCH (flag changes by other clients). New messages are
	// detected by UID rather than by message count, so expunges can't mask
	// new arrivals.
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
			Fetch:   func(*imapclient.FetchMessageData) { signal() },
		},
	})
	if err != nil {
		return fmt.Errorf("dial: %w", err)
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

	if int64(selectData.UIDValidity) != cfg.Mailbox.UIDValidity {
		// A change from a previously known value means every UID clients
		// may have cached (list pages, open messages, drafts) now refers to
		// a different message or none: tell them to refetch.
		if cfg.Mailbox.UIDValidity != 0 || (state.initialized && state.uidValidity != selectData.UIDValidity) {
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
		}
		if cfg.Mailbox.UIDValidity != 0 {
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
		} else {
			_ = cfg.Database.UpdateUIDValidity(ctx, cfg.Mailbox.ID, int64(selectData.UIDValidity))
		}
		cfg.Mailbox.UIDValidity = int64(selectData.UIDValidity)
	}

	// First connect, or UIDs were renumbered: take a baseline without
	// notifying. On a reconnect, catch up on mail that arrived meanwhile.
	catchUp := true
	if !state.initialized || state.uidValidity != selectData.UIDValidity {
		var lastUID imap.UID
		if err := cmd(func() error {
			var err error
			lastUID, err = baselineUID(conn, selectData)
			return err
		}); err != nil {
			return fmt.Errorf("baseline: %w", err)
		}
		state.initialized = true
		state.uidValidity = selectData.UIDValidity
		state.lastUID = lastUID
		catchUp = false
	}

	state.ready = true
	cfg.Broker.Publish(cfg.UserID, notify.Event{
		Type: notify.EventSyncStatus,
		Data: notify.SyncStatusData{AccountID: cfg.Account.ID, Status: "idle"},
	})

	if catchUp {
		if err := cmd(func() error { return checkMailbox(ctx, cfg, conn, state) }); err != nil {
			return err
		}
	}

	if conn.Caps().Has(imap.CapIdle) {
		return runWithIDLE(ctx, cfg, conn, state, changedCh, cmd)
	}
	return runWithNOOP(ctx, cfg, conn, state, cmd)
}

func runWithIDLE(
	ctx context.Context,
	cfg IDLEConfig,
	conn *imapclient.Client,
	state *idleState,
	changedCh <-chan struct{},
	cmd func(func() error) error,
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

		select {
		case <-ctx.Done():
			// Don't wait for the server to acknowledge DONE: an
			// unresponsive server would keep this goroutine (and the
			// login) alive after the account was stopped.
			conn.Close()
			<-idleDone
			return nil
		case err := <-idleDone:
			if err == nil {
				err = errors.New("ended unexpectedly")
			}
			return fmt.Errorf("IDLE: %w", err)
		case <-changedCh:
		}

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

		if err := cmd(func() error { return checkMailbox(ctx, cfg, conn, state) }); err != nil {
			return err
		}
	}
}

func runWithNOOP(
	ctx context.Context,
	cfg IDLEConfig,
	conn *imapclient.Client,
	state *idleState,
	cmd func(func() error) error,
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
				return checkMailbox(ctx, cfg, conn, state)
			}); err != nil {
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

// checkMailbox applies mail filters to messages with UID > state.lastUID,
// publishes mail.new for those that stay in the mailbox and then refreshes
// the unread count.
func checkMailbox(ctx context.Context, cfg IDLEConfig, conn *imapclient.Client, state *idleState) error {
	filters, err := cfg.Database.ListEnabledFiltersForAccount(ctx, cfg.Account.ID)
	if err != nil {
		slog.Warn("imap: list filters failed", "account", cfg.Account.ID, "error", err)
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
	}

	var uidSet imap.UIDSet
	uidSet.AddRange(state.lastUID+1, 0) // lastUID+1:*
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

	// Process in UID order so lastUID only ever moves forward.
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].UID < msgs[j].UID })
	startUID := state.lastUID
	for _, msg := range msgs {
		// "n:*" always matches the last message even if its UID < n.
		if msg.UID <= state.lastUID {
			continue
		}
		state.lastUID = msg.UID
		if len(filters) > 0 && cfg.OpClient != nil {
			candidate := candidateFromFetchMessage(msg)
			result, err := ApplyFiltersToCandidate(ctx, cfg.OpClient, cfg.Database, cfg.Broker, cfg.UserID, cfg.Mailbox, state.uidValidity, mailboxByID, filters, candidate)
			if err != nil {
				slog.Warn("imap: apply filter to new message failed", "mailbox", cfg.Mailbox.Name, "uid", candidate.UID, "error", err)
			} else if result.Moved {
				continue
			}
		}
		if msg.Envelope == nil {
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
	// Let the periodic filter pass skip messages already handled here.
	if state.lastUID > startUID {
		_ = cfg.Database.UpdateLastUID(ctx, cfg.Mailbox.ID, int64(state.lastUID))
	}

	return fetchAndPublishUnread(ctx, cfg, conn)
}

func fetchAndPublishUnread(ctx context.Context, cfg IDLEConfig, conn *imapclient.Client) error {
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
