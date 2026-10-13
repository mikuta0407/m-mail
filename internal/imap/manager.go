package imap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

const (
	// maxIDLEConnections bounds the IDLE connections per account. With the
	// op connection that makes 6 logins, below Dovecot's default
	// mail_max_userip_connections of 10, leaving room for the user's other
	// mail clients and for reconnects that overlap a dying connection.
	maxIDLEConnections = 5
	// MaxIDLEConnections is maxIDLEConnections for the API: at most this
	// many mailboxes per account can have notifications enabled.
	MaxIDLEConnections = maxIDLEConnections

	// mailboxSyncInterval is how often the mailbox list is re-read, so
	// folders created, deleted or renamed by other clients show up.
	mailboxSyncInterval = 5 * time.Minute

	// healthCheckInterval is how often each account's op connection is
	// NOOP'd so a dead connection is replaced before a user request hits it.
	healthCheckInterval = 2 * time.Minute

	initRetryInitial = 5 * time.Second
	initRetryMax     = 5 * time.Minute
)

// idleErrorThreshold is how many consecutive failed connections of one
// IDLE loop make the account's sync status "error": a single reconnect
// (server restart, network blip) is routine and not worth a toast.
const idleErrorThreshold = 3

// filterRunTimeout bounds one asynchronous filter run (StartFilterRun).
// An interrupted run continues where it stopped when started again.
const filterRunTimeout = 30 * time.Minute

// ErrAccountNotStarted means the manager has no running account with the
// given ID.
var ErrAccountNotStarted = errors.New("imap: account not started")

// AccountManager manages IMAP connections and IDLE loops for all accounts.
type AccountManager struct {
	// mu guards states and everything in them. It is never held across
	// a DB query or network I/O, so API requests never wait on those.
	mu      sync.RWMutex
	states  map[string]*accountState
	stopped bool

	// ctx is the parent of every account context; cancelled by Shutdown.
	ctx    context.Context
	cancel context.CancelFunc
	// wg tracks every goroutine started by the manager.
	wg sync.WaitGroup

	database *db.DB
	broker   *notify.Broker
	crypto   *auth.Crypto
}

type accountState struct {
	account  db.AccountWithSecret
	userID   string
	password string // decrypted IMAP password
	opClient *Client
	// gate pauses every login of the account after one was rejected.
	gate      *authGate
	idleLoops map[string]context.CancelFunc // mailboxID -> cancel
	// loops holds what is known about each running IDLE loop (same keys
	// as idleLoops).
	loops  map[string]*idleLoop
	ctx    context.Context
	cancel context.CancelFunc
	// resync requests an early mailbox list sync (a mailbox was found
	// missing on the server).
	resync chan struct{}
	// reconcileMu serialises reconcileIDLELoops (DB read + apply), so the
	// last reconcile to run always applies the latest settings.
	reconcileMu sync.Mutex

	// Health, guarded by AccountManager.mu: opErr is the op connection's
	// last error (nil once it works again); ready is set once the initial
	// mailbox sync succeeded; status is the sync.status last published.
	opErr  error
	ready  bool
	status string
}

// idleLoop is the manager's view of one IDLE loop.
type idleLoop struct {
	name string // mailbox name the loop SELECTs
	// connected is set while a connection is watching the mailbox.
	connected bool
	// failures counts consecutive failed connections.
	failures int
	// uidValidity is the mailbox's UIDVALIDITY when the loop last started
	// watching it (0 = not yet).
	uidValidity uint32
	// notify is set while the mailbox has notifications enabled: the loop
	// then announces new mail. Without, it only filters it (the mailbox
	// is a filter source).
	notify bool
}

// handlesMailbox reports whether the loop is in charge of filtering its
// mailbox's new mail: while it is watching it and while its first
// connection is still being set up. Once a connection failed, until one
// works again, the periodic filter pass covers the mailbox.
func (l *idleLoop) handlesMailbox() bool {
	return l.connected || l.failures == 0
}

// requestResync asks runAccount to resync the mailbox list soon.
func (s *accountState) requestResync() {
	select {
	case s.resync <- struct{}{}:
	default:
	}
}

func NewAccountManager(database *db.DB, broker *notify.Broker, crypto *auth.Crypto) *AccountManager {
	ctx, cancel := context.WithCancel(context.Background())
	return &AccountManager{
		states:   make(map[string]*accountState),
		ctx:      ctx,
		cancel:   cancel,
		database: database,
		broker:   broker,
		crypto:   crypto,
	}
}

// StartAll loads all accounts from the DB and starts their IMAP connections.
// ctx only bounds the DB queries; account lifetimes are tied to the manager.
func (m *AccountManager) StartAll(ctx context.Context) error {
	accounts, err := m.database.ListAllAccountsWithSecret(ctx)
	if err != nil {
		return fmt.Errorf("list accounts: %w", err)
	}
	for _, a := range accounts {
		if err := m.startAccount(a, a.UserID); err != nil {
			slog.Warn("manager: failed to start account",
				"account", a.ID, "error", err)
		}
	}
	return nil
}

// AddAccount starts (or restarts) IMAP sync for an account.
func (m *AccountManager) AddAccount(_ context.Context, account db.AccountWithSecret, userID string) error {
	return m.startAccount(account, userID)
}

// StopAccount stops all connections for an account (e.g. on delete).
func (m *AccountManager) StopAccount(accountID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if state, ok := m.states[accountID]; ok {
		stopState(state)
		delete(m.states, accountID)
	}
}

// Shutdown stops every account and waits for all manager goroutines to exit,
// or until ctx is done. Cancelling closes their connections, so in-flight
// IMAP commands end promptly.
func (m *AccountManager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	m.stopped = true
	m.cancel()
	for id, state := range m.states {
		stopState(state)
		delete(m.states, id)
	}
	m.mu.Unlock()

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// AddIDLEMailbox starts monitoring a mailbox whose notify_enabled was just
// turned on, if the account has an IDLE connection left (see
// reconcileIDLELoops). The stored setting is what counts, so quick on/off
// toggles always end with the loops matching the last stored value.
func (m *AccountManager) AddIDLEMailbox(ctx context.Context, accountID, mailboxID string) error {
	mailbox, err := m.database.GetMailboxByID(ctx, mailboxID)
	if err != nil {
		return fmt.Errorf("get mailbox: %w", err)
	}
	if mailbox.AccountID != accountID {
		return fmt.Errorf("mailbox %s does not belong to account %s", mailboxID, accountID)
	}
	state := m.state(accountID)
	if state == nil {
		return fmt.Errorf("account %s not started", accountID)
	}
	m.reconcileIDLELoops(state)
	return nil
}

// RemoveIDLEMailbox stops announcing new mail of a mailbox (called when
// notify_enabled → false) at once, then stops its IDLE loop unless the
// mailbox is a filter source, giving the freed connection to an enabled
// mailbox that was waiting for one.
func (m *AccountManager) RemoveIDLEMailbox(accountID, mailboxID string) {
	m.mu.Lock()
	state, ok := m.states[accountID]
	if ok {
		if loop := state.loops[mailboxID]; loop != nil {
			loop.notify = false
		}
	}
	m.mu.Unlock()
	if ok {
		m.reconcileIDLELoops(state)
	}
}

// RefreshFilterSources makes the IDLE loops of the user's accounts follow
// the source mailboxes of their enabled filters (see reconcileIDLELoops).
// Call it after the user's filters were changed.
func (m *AccountManager) RefreshFilterSources(userID string) {
	m.mu.RLock()
	var states []*accountState
	for _, state := range m.states {
		if state.userID == userID {
			states = append(states, state)
		}
	}
	m.mu.RUnlock()
	for _, state := range states {
		m.reconcileIDLELoops(state)
	}
}

// GetOpClient returns the operational IMAP client for an account, or nil if not started.
func (m *AccountManager) GetOpClient(accountID string) *Client {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if state, ok := m.states[accountID]; ok {
		return state.opClient
	}
	return nil
}

// RequestResync asks the account's background loop to re-read the mailbox
// list soon (e.g. the server reported a mailbox as nonexistent). It never
// blocks; repeated requests before the resync runs are coalesced.
func (m *AccountManager) RequestResync(accountID string) {
	if state := m.state(accountID); state != nil {
		state.requestResync()
	}
}

// SuppressNewMailNotifications tells the IDLE loop of mailboxID (if any)
// not to announce the messages with these Message-IDs (angle brackets
// optional) when they arrive: m-mail itself is about to move or append
// them there (manual move, Sent copy, draft save). Registrations expire
// after a few minutes. IDs that are "" stand for messages without a
// Message-ID and count as with SuppressNextNewMail.
func (m *AccountManager) SuppressNewMailNotifications(mailboxID string, messageIDs ...string) {
	arrivals.suppressMessageIDs(mailboxID, messageIDs)
}

// SuppressNextNewMail is SuppressNewMailNotifications for n messages
// without a Message-ID: the next n arrivals in mailboxID that have no
// Message-ID are not announced (within a few minutes).
func (m *AccountManager) SuppressNextNewMail(mailboxID string, n int) {
	arrivals.suppressCount(mailboxID, n)
}

// StartFilterRun runs filter (see RunFilter) in the background, detached
// from the caller and bounded by filterRunTimeout and the account's
// lifetime, then publishes filter.run_done to userID. done, if set, is
// called when the run has ended (also when it could not start: then an
// error is returned and nothing is published).
func (m *AccountManager) StartFilterRun(userID string, filter db.MailFilter, done func()) error {
	finish := func() {
		if done != nil {
			done()
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.states[filter.AccountID]
	if m.stopped || !ok || state.ctx.Err() != nil {
		finish()
		return ErrAccountNotStarted
	}
	m.goLocked(func() {
		defer finish()
		data := m.runFilterOnce(userID, filter, slog.LevelInfo)
		if m.broker != nil {
			m.broker.Publish(userID, notify.Event{Type: notify.EventFilterRunDone, Data: data})
		}
	})
	return nil
}

// StartFilterRunAll runs filters one after another in the given order in
// the background, each as StartFilterRun does (a filter.run_done event
// with RunAll set), then publishes one filter.run_all_done event with the
// totals. A filter whose account is not connected fails without a run.
// done, if set, is called for each filter when its run has ended (for
// all of them, without events, when nothing could start: then an error is
// returned).
func (m *AccountManager) StartFilterRunAll(userID string, filters []db.MailFilter, done func(filterID string)) error {
	finish := func(filterID string) {
		if done != nil {
			done(filterID)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		for _, filter := range filters {
			finish(filter.ID)
		}
		return ErrAccountNotStarted
	}
	m.goLocked(func() {
		total := notify.FilterRunAllDoneData{Filters: len(filters)}
		for i, filter := range filters {
			m.mu.RLock()
			stopped := m.stopped
			m.mu.RUnlock()
			if stopped {
				// Shutting down: the rest is not run (nobody would get
				// the events anyway).
				for _, rest := range filters[i:] {
					finish(rest.ID)
				}
				return
			}
			// The totals are logged at info below.
			data := m.runFilterOnce(userID, filter, slog.LevelDebug)
			data.RunAll = true
			finish(filter.ID)
			total.Scanned += data.Scanned
			total.Matched += data.Matched
			total.Moved += data.Moved
			total.Skipped += data.Skipped
			if data.Error != "" {
				total.Failed++
			}
			if m.broker != nil {
				m.broker.Publish(userID, notify.Event{Type: notify.EventFilterRunDone, Data: data})
			}
		}
		slog.Info("filter run all done", "filters", total.Filters, "moved", total.Moved, "failed", total.Failed)
		if m.broker != nil {
			m.broker.Publish(userID, notify.Event{Type: notify.EventFilterRunAllDone, Data: total})
		}
	})
	return nil
}

// runFilterOnce runs filter (see RunFilter) bounded by filterRunTimeout
// and the account's lifetime and describes the result. A completed run is
// logged at level, a failed one as a warning.
func (m *AccountManager) runFilterOnce(userID string, filter db.MailFilter, level slog.Level) notify.FilterRunDoneData {
	data := notify.FilterRunDoneData{FilterID: filter.ID}
	m.mu.RLock()
	state, ok := m.states[filter.AccountID]
	m.mu.RUnlock()
	if !ok || state.ctx.Err() != nil {
		data.Error = "the account is not connected"
		return data
	}
	ctx, cancel := context.WithTimeout(state.ctx, filterRunTimeout)
	defer cancel()
	result, err := RunFilter(ctx, state.opClient, m.database, m.broker, userID, filter)
	data.Scanned, data.Matched, data.Moved, data.Skipped = result.Scanned, result.Matched, result.Moved, result.Skipped
	switch {
	case err == nil:
	case errors.Is(err, ErrFilterTargetMissing):
		data.Error = "the target mailbox no longer exists or cannot receive mail"
	case errors.Is(err, context.DeadlineExceeded):
		data.Error = fmt.Sprintf("the run took too long and was stopped after moving %d of %d matching messages; run it again to continue",
			result.Moved, result.Matched)
	default:
		data.Error = fmt.Sprintf("the mail server could not complete the run; %d of %d matching messages were moved",
			result.Moved, result.Matched)
	}
	if err != nil {
		slog.Warn("filter run failed", "filter", filter.ID, "moved", result.Moved, "error", err)
	} else {
		slog.Log(context.Background(), level, "filter run done", "filter", filter.ID, "name", filter.Name,
			"scanned", result.Scanned, "matched", result.Matched, "moved", result.Moved, "skipped", result.Skipped)
	}
	return data
}

// IsIDLEWatching reports whether an IDLE loop is connected and watching
// the mailbox right now (see idleWatching).
func (m *AccountManager) IsIDLEWatching(accountID, mailboxID string) bool {
	return m.idleWatching(accountID, mailboxID)
}

// idleWatching reports whether an IDLE loop is currently connected and
// watching the mailbox (and so filters its new mail). A loop that is
// reconnecting or backing off does not count: the filter pass covers the
// mailbox meanwhile.
func (m *AccountManager) idleWatching(accountID, mailboxID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.states[accountID]
	if !ok {
		return false
	}
	loop, ok := state.loops[mailboxID]
	return ok && loop.connected
}

// idleHandles reports whether an IDLE loop filters the mailbox's new mail,
// so the periodic filter pass must leave it alone (see
// idleLoop.handlesMailbox): a loop just started catches up by itself, and
// the pass processing the same messages at the same time would move (and
// report) them twice.
func (m *AccountManager) idleHandles(accountID, mailboxID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.states[accountID]
	if !ok {
		return false
	}
	loop, ok := state.loops[mailboxID]
	return ok && loop.handlesMailbox()
}

// --- internal ---

func (m *AccountManager) state(accountID string) *accountState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.states[accountID]
}

func stopState(state *accountState) {
	state.cancel()
	state.opClient.Close()
}

// goLocked starts fn as a tracked goroutine. Caller must hold m.mu and have
// checked !m.stopped, so wg.Add never races with Shutdown's wg.Wait.
func (m *AccountManager) goLocked(fn func()) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		fn()
	}()
}

// startAccount registers the account and starts its background sync. It
// does not need the IMAP server to be reachable: the op client connects
// lazily and mailbox initialisation is retried until it succeeds.
func (m *AccountManager) startAccount(account db.AccountWithSecret, userID string) error {
	password, err := m.crypto.Decrypt(account.EncryptedSecret)
	if err != nil {
		return fmt.Errorf("decrypt password: %w", err)
	}

	gate := &authGate{}
	opClient := NewClient(
		account.IMAPHost,
		fmt.Sprintf("%d", account.IMAPPort),
		account.IMAPTLS,
		account.Username,
		string(password),
	)
	opClient.gate = gate

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return fmt.Errorf("manager is shut down")
	}
	if old, ok := m.states[account.ID]; ok {
		stopState(old)
	}

	accCtx, accCancel := context.WithCancel(m.ctx)
	state := &accountState{
		account:   account,
		userID:    userID,
		password:  string(password),
		opClient:  opClient,
		gate:      gate,
		idleLoops: make(map[string]context.CancelFunc),
		loops:     make(map[string]*idleLoop),
		ctx:       accCtx,
		cancel:    accCancel,
		resync:    make(chan struct{}, 1),
		status:    "syncing",
	}
	m.states[account.ID] = state
	// Any command that works proves the connection is back: the account
	// leaves "error" at once instead of at the next health check.
	opClient.onSuccess = func() { m.clearOpError(state) }
	m.publishSyncStatus(userID, account.ID, "syncing", "Connecting and syncing account.")
	m.goLocked(func() { m.runAccount(state) })
	return nil
}

// runAccount initialises mailboxes (retrying with backoff until the server
// is reachable), starts IDLE loops, then health-checks the op connection
// and periodically resyncs the mailbox list.
func (m *AccountManager) runAccount(state *accountState) {
	ctx := state.ctx
	accountID := state.account.ID

	backoff := initRetryInitial
	for {
		result, err := syncMailboxes(ctx, state.opClient, accountID, m.database)
		if err == nil {
			m.publishSyncResult(state, result)
			break
		}
		if ctx.Err() != nil {
			return
		}
		wait := max(backoff, state.gate.remaining())
		slog.Warn("manager: init mailboxes failed, retrying",
			"account", accountID, "error", err, "backoff", wait)
		m.setOpHealth(state, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		backoff = min(backoff*2, initRetryMax)
	}

	m.mu.Lock()
	state.ready = true
	m.mu.Unlock()
	m.setOpHealth(state, nil)

	m.reconcileIDLELoops(state)
	m.mu.Lock()
	if ctx.Err() == nil && !m.stopped {
		m.goLocked(func() {
			RunFilterLoop(ctx, accountID, state.userID, state.opClient, m.database, m.broker,
				func(mailboxID string) bool { return m.idleHandles(accountID, mailboxID) },
				state.requestResync)
		})
	}
	idleCount := len(state.idleLoops)
	m.mu.Unlock()
	slog.Info("manager: account started", "account", accountID, "idle_loops", idleCount)

	ticker := time.NewTicker(healthCheckInterval)
	defer ticker.Stop()
	syncTicker := time.NewTicker(mailboxSyncInterval)
	defer syncTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			err := state.opClient.Ping(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				slog.Warn("manager: health check failed", "account", accountID, "error", err)
			}
			m.setOpHealth(state, err)
		case <-syncTicker.C:
			m.resyncMailboxes(state)
		case <-state.resync:
			m.resyncMailboxes(state)
			syncTicker.Reset(mailboxSyncInterval)
		}
	}
}

// resyncMailboxes re-reads the mailbox list, then stops IDLE loops of
// removed mailboxes and starts missing ones (and restarts those of renamed
// or recreated mailboxes).
func (m *AccountManager) resyncMailboxes(state *accountState) {
	result, err := syncMailboxes(state.ctx, state.opClient, state.account.ID, m.database)
	if err != nil {
		if state.ctx.Err() == nil {
			slog.Warn("manager: mailbox resync failed", "account", state.account.ID, "error", err)
		}
		return
	}
	m.reconcileIDLELoops(state)
	m.publishSyncResult(state, result)
}

// publishSyncResult tells clients what a mailbox list sync changed.
func (m *AccountManager) publishSyncResult(state *accountState, result mailboxSyncResult) {
	if m.broker == nil {
		return
	}
	for _, mb := range result.reset {
		// Every UID clients cached for the mailbox is void.
		m.broker.Publish(state.userID, notify.Event{
			Type: notify.EventMailboxReset,
			Data: notify.MailboxResetData{
				AccountID:   state.account.ID,
				MailboxID:   mb.ID,
				UIDValidity: uint32(mb.UIDValidity),
			},
		})
	}
	if result.changed {
		m.publishMailboxesChanged(state)
	}
}

// reconcileIDLELoops makes the running IDLE loops match the notify-enabled
// selectable mailboxes in the DB, plus the source mailboxes of enabled
// filters as far as connections are left: those are then filtered as mail
// arrives instead of on the periodic filter pass, without announcing it.
// A notify-enabled mailbox always gets a connection before a filter source
// (stopping a source's loop if need be), so the notify limit the API
// enforces still holds. Loops already running are kept (a
// mailbox enabled later never displaces one that works); free connections
// go to waiting mailboxes in name order. A loop whose mailbox was renamed
// is restarted under the new name, announcing what arrived meanwhile; one
// whose mailbox has a different UIDVALIDITY than the loop saw (the folder
// was deleted and recreated: the old connection may keep watching the
// deleted one without ever hearing of new mail) is restarted too. The DB
// is read without the manager
// lock; reconcileMu makes sure an older read is never applied after a
// newer one.
func (m *AccountManager) reconcileIDLELoops(state *accountState) {
	state.reconcileMu.Lock()
	defer state.reconcileMu.Unlock()
	if state.ctx.Err() != nil {
		return
	}
	accountID := state.account.ID
	mailboxes, err := m.database.ListNotifyMailboxes(state.ctx, accountID, 0)
	if err != nil {
		if state.ctx.Err() == nil {
			slog.Warn("manager: list notify mailboxes failed", "account", accountID, "error", err)
		}
		return
	}
	notifying := make(map[string]bool, len(mailboxes))
	for _, mb := range mailboxes {
		notifying[mb.ID] = true
	}
	sources, err := m.filterSourceMailboxes(state.ctx, accountID)
	if err != nil {
		if state.ctx.Err() == nil {
			slog.Warn("manager: list filter sources failed", "account", accountID, "error", err)
		}
		return
	}
	free := maxIDLEConnections - len(mailboxes)
	for _, mb := range sources {
		if free <= 0 {
			break
		}
		if !notifying[mb.ID] {
			mailboxes = append(mailboxes, mb)
			free--
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped || state.ctx.Err() != nil {
		return
	}
	want := make(map[string]db.Mailbox, len(mailboxes))
	for _, mb := range mailboxes {
		want[mb.ID] = mb
	}
	resume := map[string]bool{}
	for id := range state.idleLoops {
		mb, ok := want[id]
		loop := state.loops[id]
		if !ok || loop == nil {
			m.stopIDLELoopLocked(state, id)
			continue
		}
		loop.notify = notifying[id]
		recreated := loop.uidValidity != 0 && mb.UIDValidity != 0 && int64(loop.uidValidity) != mb.UIDValidity
		if recreated || loop.name != mb.Name {
			slog.Info("manager: restarting IDLE loop",
				"account", accountID, "mailbox", mb.Name, "old_name", loop.name, "recreated", recreated)
			// Renamed: the new loop takes over where this one stopped.
			resume[id] = !recreated && loop.uidValidity != 0
			m.stopIDLELoopLocked(state, id)
		}
	}
	var waiting []string
	for _, mb := range mailboxes {
		if _, running := state.idleLoops[mb.ID]; running {
			continue
		}
		if len(state.idleLoops) >= maxIDLEConnections {
			if notifying[mb.ID] {
				waiting = append(waiting, mb.Name)
			}
			continue
		}
		if err := m.startIDLELoopLocked(state, mb, notifying[mb.ID], resume[mb.ID]); err != nil {
			slog.Warn("manager: start IDLE failed",
				"account", accountID, "mailbox", mb.Name, "error", err)
		}
	}
	if len(waiting) > 0 {
		slog.Warn("manager: IDLE connection limit reached, mailboxes not monitored",
			"account", accountID, "limit", maxIDLEConnections, "mailboxes", waiting)
	}
	m.refreshHealthLocked(state)
}

// filterSourceMailboxes returns the selectable source mailboxes of the
// account's enabled filters, in name order.
func (m *AccountManager) filterSourceMailboxes(ctx context.Context, accountID string) ([]db.Mailbox, error) {
	filters, err := m.database.ListEnabledFiltersForAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	ids := sourceMailboxIDs(filters)
	if len(ids) == 0 {
		return nil, nil
	}
	all, err := m.database.ListMailboxes(ctx, accountID)
	if err != nil {
		return nil, err
	}
	isSource := make(map[string]bool, len(ids))
	for _, id := range ids {
		isSource[id] = true
	}
	var sources []db.Mailbox
	for _, mb := range all {
		if isSource[mb.ID] && mb.Selectable() {
			sources = append(sources, mb)
		}
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Name < sources[j].Name })
	return sources, nil
}

// stopIDLELoopLocked stops the IDLE loop of a mailbox. Caller must hold m.mu.
func (m *AccountManager) stopIDLELoopLocked(state *accountState, mailboxID string) {
	if cancel, ok := state.idleLoops[mailboxID]; ok {
		cancel()
		delete(state.idleLoops, mailboxID)
	}
	delete(state.loops, mailboxID)
}

// setOpHealth records the outcome of an op connection health check (or
// mailbox sync) and publishes a status change.
func (m *AccountManager) setOpHealth(state *accountState, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if state.ctx.Err() != nil {
		return
	}
	state.opErr = err
	m.refreshHealthLocked(state)
}

// clearOpError forgets the op connection's error after a command on it
// succeeded.
func (m *AccountManager) clearOpError(state *accountState) {
	m.mu.RLock()
	failing := state.opErr != nil
	m.mu.RUnlock()
	if failing {
		m.setOpHealth(state, nil)
	}
}

// refreshHealthLocked publishes sync.status when the account's overall
// state changed: "error" while the op connection fails or an IDLE loop
// failed idleErrorThreshold times in a row, "idle" once all is well again.
// One event per change, not one per reconnect attempt. Caller holds m.mu.
func (m *AccountManager) refreshHealthLocked(state *accountState) {
	status, message := "idle", "Account sync ready."
	switch {
	case state.gate.remaining() > 0 || (state.opErr != nil && errors.Is(state.opErr, ErrAuthFailed)):
		status = "error"
		message = fmt.Sprintf("The mail server rejected the login. m-mail tries again in %d minutes, or as soon as the password is updated.",
			int(authBackoff.Minutes()))
	case state.opErr != nil:
		status, message = "error", "Cannot reach the mail server."
	case !state.ready:
		return // still "syncing"
	default:
		for _, loop := range state.loops {
			if loop.failures >= idleErrorThreshold {
				status, message = "error", "Watching mailboxes for new mail keeps failing."
				break
			}
		}
	}
	if status == state.status {
		return
	}
	state.status = status
	m.publishSyncStatus(state.userID, state.account.ID, status, message)
}

func (m *AccountManager) publishMailboxesChanged(state *accountState) {
	if m.broker == nil {
		return
	}
	m.broker.Publish(state.userID, notify.Event{
		Type: notify.EventMailboxesChanged,
		Data: notify.MailboxesChangedData{AccountID: state.account.ID},
	})
}

func (m *AccountManager) publishSyncStatus(userID, accountID, status, message string) {
	if m.broker == nil {
		return
	}
	m.broker.Publish(userID, notify.Event{
		Type: notify.EventSyncStatus,
		Data: notify.SyncStatusData{AccountID: accountID, Status: status, Message: message},
	})
}

// startIDLELoopLocked starts an IDLE loop goroutine. Caller must hold m.mu.
// It is a no-op if a loop already runs for the mailbox. notify: see
// idleLoop.notify; resume: see IDLEConfig.ResumeNotify.
func (m *AccountManager) startIDLELoopLocked(state *accountState, mailbox db.Mailbox, notify, resume bool) error {
	if m.stopped || state.ctx.Err() != nil {
		return fmt.Errorf("account %s is stopping", state.account.ID)
	}
	if _, exists := state.idleLoops[mailbox.ID]; exists {
		return nil
	}
	if len(state.idleLoops) >= maxIDLEConnections {
		return fmt.Errorf("IDLE connection limit (%d) reached for account %s", maxIDLEConnections, state.account.ID)
	}
	password := state.password
	if password == "" {
		decrypted, err := m.crypto.Decrypt(state.account.EncryptedSecret)
		if err != nil {
			return fmt.Errorf("decrypt password: %w", err)
		}
		password = string(decrypted)
	}
	if state.loops == nil {
		state.loops = make(map[string]*idleLoop)
	}

	loopCtx, loopCancel := context.WithCancel(state.ctx)
	loop := &idleLoop{name: mailbox.Name, notify: notify}
	state.idleLoops[mailbox.ID] = loopCancel
	state.loops[mailbox.ID] = loop

	// The callbacks only touch this loop's record while it is still the
	// registered one (a stopped loop may report after its replacement
	// started).
	update := func(fn func()) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if state.loops[mailbox.ID] != loop || loopCtx.Err() != nil {
			return
		}
		fn()
		m.refreshHealthLocked(state)
	}
	cfg := IDLEConfig{
		Account:       state.account,
		Mailbox:       mailbox,
		UserID:        state.userID,
		Password:      password,
		OpClient:      state.opClient,
		Broker:        m.broker,
		Database:      m.database,
		OnMailboxGone: state.requestResync,
		OnReady: func(uidValidity uint32) {
			update(func() { loop.connected, loop.failures, loop.uidValidity = true, 0, uidValidity })
		},
		OnError: func(error) { update(func() { loop.connected = false; loop.failures++ }) },
		Announce: func() bool {
			m.mu.RLock()
			defer m.mu.RUnlock()
			return loop.notify
		},
		Gate:         state.gate,
		ResumeNotify: resume,
	}

	m.goLocked(func() {
		defer loopCancel()
		IDLELoop(loopCtx, cfg)
	})
	return nil
}
