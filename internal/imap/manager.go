package imap

import (
	"context"
	"fmt"
	"log/slog"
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

	// mailboxSyncInterval is how often the mailbox list is re-read, so
	// folders created, deleted or renamed by other clients show up.
	mailboxSyncInterval = 5 * time.Minute

	// healthCheckInterval is how often each account's op connection is
	// NOOP'd so a dead connection is replaced before a user request hits it.
	healthCheckInterval = 2 * time.Minute

	initRetryInitial = 5 * time.Second
	initRetryMax     = 5 * time.Minute
)

// AccountManager manages IMAP connections and IDLE loops for all accounts.
type AccountManager struct {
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
	account   db.AccountWithSecret
	userID    string
	opClient  *Client
	idleLoops map[string]context.CancelFunc // mailboxID -> cancel
	ctx       context.Context
	cancel    context.CancelFunc
	// resync requests an early mailbox list sync (a mailbox was found
	// missing on the server).
	resync chan struct{}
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
// or until ctx is done.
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

// AddIDLEMailbox adds a new IDLE loop for a mailbox (called when notify_enabled → true).
// notify_enabled is re-checked under the manager lock, which
// RemoveIDLEMailbox also takes, so a quick on → off can never leave a loop
// running whatever order the two calls end up in.
func (m *AccountManager) AddIDLEMailbox(ctx context.Context, accountID, mailboxID string) error {
	mailbox, err := m.database.GetMailboxByID(ctx, mailboxID)
	if err != nil {
		return fmt.Errorf("get mailbox: %w", err)
	}
	if mailbox.AccountID != accountID {
		return fmt.Errorf("mailbox %s does not belong to account %s", mailboxID, accountID)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	state, ok := m.states[accountID]
	if !ok {
		return fmt.Errorf("account %s not started", accountID)
	}
	pref, err := m.database.GetNotificationPref(ctx, state.userID, mailboxID)
	if err != nil {
		return fmt.Errorf("get notification pref: %w", err)
	}
	if !pref.NotifyEnabled {
		return nil
	}
	return m.startIDLELoopLocked(state, mailbox)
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

// hasIDLELoop reports whether an IDLE loop runs for the mailbox.
func (m *AccountManager) hasIDLELoop(accountID, mailboxID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	state, ok := m.states[accountID]
	if !ok {
		return false
	}
	_, ok = state.idleLoops[mailboxID]
	return ok
}

// RemoveIDLEMailbox stops the IDLE loop for a mailbox (called when notify_enabled → false).
func (m *AccountManager) RemoveIDLEMailbox(accountID, mailboxID string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	state, ok := m.states[accountID]
	if !ok {
		return
	}
	if cancel, exists := state.idleLoops[mailboxID]; exists {
		cancel()
		delete(state.idleLoops, mailboxID)
	}
}

// --- internal ---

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
	m.publishSyncStatus(userID, account.ID, "syncing", "Connecting and syncing account.")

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
		account: account,
		userID:  userID,
		opClient: NewClient(
			account.IMAPHost,
			fmt.Sprintf("%d", account.IMAPPort),
			account.IMAPTLS,
			account.Username,
			string(password),
		),
		idleLoops: make(map[string]context.CancelFunc),
		ctx:       accCtx,
		cancel:    accCancel,
		resync:    make(chan struct{}, 1),
	}
	m.states[account.ID] = state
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
		changed, err := SyncMailboxes(ctx, state.opClient, accountID, m.database)
		if err == nil {
			if changed {
				m.publishMailboxesChanged(state)
			}
			break
		}
		if ctx.Err() != nil {
			return
		}
		slog.Warn("manager: init mailboxes failed, retrying",
			"account", accountID, "error", err, "backoff", backoff)
		m.publishSyncStatus(state.userID, accountID, "error", "Mailbox sync failed.")
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, initRetryMax)
	}

	m.reconcileIDLELoops(state)
	m.mu.Lock()
	if ctx.Err() == nil && !m.stopped {
		m.goLocked(func() {
			RunFilterLoop(ctx, accountID, state.userID, state.opClient, m.database, m.broker,
				func(mailboxID string) bool { return m.hasIDLELoop(accountID, mailboxID) },
				state.requestResync)
		})
	}
	idleCount := len(state.idleLoops)
	m.mu.Unlock()
	slog.Info("manager: account started", "account", accountID, "idle_loops", idleCount)
	m.publishSyncStatus(state.userID, accountID, "idle", "Account sync ready.")

	ticker := time.NewTicker(healthCheckInterval)
	defer ticker.Stop()
	syncTicker := time.NewTicker(mailboxSyncInterval)
	defer syncTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := state.opClient.Ping(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("manager: health check failed", "account", accountID, "error", err)
			}
		case <-syncTicker.C:
			m.resyncMailboxes(state)
		case <-state.resync:
			m.resyncMailboxes(state)
			syncTicker.Reset(mailboxSyncInterval)
		}
	}
}

// resyncMailboxes re-reads the mailbox list, then stops IDLE loops of
// removed mailboxes and starts missing ones.
func (m *AccountManager) resyncMailboxes(state *accountState) {
	changed, err := SyncMailboxes(state.ctx, state.opClient, state.account.ID, m.database)
	if err != nil {
		if state.ctx.Err() == nil {
			slog.Warn("manager: mailbox resync failed", "account", state.account.ID, "error", err)
		}
		return
	}
	m.reconcileIDLELoops(state)
	if changed {
		m.publishMailboxesChanged(state)
	}
}

// reconcileIDLELoops makes the running IDLE loops match the notify-enabled
// mailboxes in the DB. The DB is read under the lock so a concurrent
// notification setting change (which also takes it) is never undone.
func (m *AccountManager) reconcileIDLELoops(state *accountState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped || state.ctx.Err() != nil {
		return
	}
	accountID := state.account.ID
	mailboxes, err := m.database.ListNotifyMailboxes(state.ctx, accountID, maxIDLEConnections)
	if err != nil {
		slog.Warn("manager: list notify mailboxes failed", "account", accountID, "error", err)
		return
	}
	want := make(map[string]bool, len(mailboxes))
	for _, mb := range mailboxes {
		want[mb.ID] = true
	}
	for id, cancel := range state.idleLoops {
		if !want[id] {
			cancel()
			delete(state.idleLoops, id)
		}
	}
	for _, mb := range mailboxes {
		if err := m.startIDLELoopLocked(state, mb); err != nil {
			slog.Warn("manager: start IDLE failed",
				"account", accountID, "mailbox", mb.Name, "error", err)
		}
	}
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
// It is a no-op if a loop already runs for the mailbox: runAccount's initial
// start and AddIDLEMailbox (notify enabled meanwhile) can both target it.
func (m *AccountManager) startIDLELoopLocked(state *accountState, mailbox db.Mailbox) error {
	if m.stopped || state.ctx.Err() != nil {
		return fmt.Errorf("account %s is stopping", state.account.ID)
	}
	if _, exists := state.idleLoops[mailbox.ID]; exists {
		return nil
	}
	if len(state.idleLoops) >= maxIDLEConnections {
		return fmt.Errorf("IDLE connection limit (%d) reached for account %s", maxIDLEConnections, state.account.ID)
	}
	password, err := m.crypto.Decrypt(state.account.EncryptedSecret)
	if err != nil {
		return fmt.Errorf("decrypt password: %w", err)
	}

	loopCtx, loopCancel := context.WithCancel(state.ctx)
	state.idleLoops[mailbox.ID] = loopCancel

	cfg := IDLEConfig{
		Account:       state.account,
		Mailbox:       mailbox,
		UserID:        state.userID,
		Password:      string(password),
		OpClient:      state.opClient,
		Broker:        m.broker,
		Database:      m.database,
		OnMailboxGone: state.requestResync,
	}

	m.goLocked(func() {
		defer loopCancel()
		IDLELoop(loopCtx, cfg)
	})
	return nil
}
