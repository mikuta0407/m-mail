package imap

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

const maxIDLEConnections = 10

// AccountManager manages IMAP connections and IDLE loops for all accounts.
type AccountManager struct {
	mu     sync.RWMutex
	states map[string]*accountState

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
}

func NewAccountManager(database *db.DB, broker *notify.Broker, crypto *auth.Crypto) *AccountManager {
	return &AccountManager{
		states:   make(map[string]*accountState),
		database: database,
		broker:   broker,
		crypto:   crypto,
	}
}

// StartAll loads all accounts from the DB and starts their IMAP connections.
func (m *AccountManager) StartAll(ctx context.Context) error {
	// We need all accounts regardless of user — use an internal query
	accounts, err := m.database.ListAllAccountsWithSecret(ctx)
	if err != nil {
		return fmt.Errorf("list accounts: %w", err)
	}
	for _, a := range accounts {
		user, err := m.database.GetUserByID(ctx, a.UserID)
		if err != nil {
			slog.Warn("manager: failed to get user for account",
				"account", a.ID, "error", err)
			continue
		}
		if err := m.startAccount(ctx, a, user.ID); err != nil {
			slog.Warn("manager: failed to start account",
				"account", a.ID, "error", err)
		}
	}
	return nil
}

// AddAccount starts IMAP sync for a newly added account.
func (m *AccountManager) AddAccount(ctx context.Context, account db.AccountWithSecret, userID string) error {
	return m.startAccount(ctx, account, userID)
}

// StopAccount stops all connections for an account (e.g. on delete).
func (m *AccountManager) StopAccount(accountID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if state, ok := m.states[accountID]; ok {
		state.cancel()
		delete(m.states, accountID)
	}
}

// AddIDLEMailbox adds a new IDLE loop for a mailbox (called when notify_enabled → true).
func (m *AccountManager) AddIDLEMailbox(ctx context.Context, accountID, mailboxID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	state, ok := m.states[accountID]
	if !ok {
		return fmt.Errorf("account %s not started", accountID)
	}
	if len(state.idleLoops) >= maxIDLEConnections {
		return fmt.Errorf("IDLE connection limit (%d) reached for account %s", maxIDLEConnections, accountID)
	}
	if _, exists := state.idleLoops[mailboxID]; exists {
		return nil // already running
	}

	mailbox, err := m.database.GetMailboxByID(ctx, mailboxID)
	if err != nil {
		return fmt.Errorf("get mailbox: %w", err)
	}

	return m.startIDLELoop(state, mailbox)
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

func (m *AccountManager) startAccount(ctx context.Context, account db.AccountWithSecret, userID string) error {
	password, err := m.crypto.Decrypt(account.EncryptedSecret)
	if err != nil {
		return fmt.Errorf("decrypt password: %w", err)
	}
	m.publishSyncStatus(userID, account.ID, "syncing", "Connecting and syncing account.")

	opClient, err := Connect(
		account.IMAPHost,
		fmt.Sprintf("%d", account.IMAPPort),
		account.IMAPTLS,
		account.Username,
		string(password),
	)
	if err != nil {
		m.publishSyncStatus(userID, account.ID, "error", "Account connection failed.")
		return fmt.Errorf("connect op client: %w", err)
	}

	accCtx, accCancel := context.WithCancel(ctx)

	state := &accountState{
		account:   account,
		userID:    userID,
		opClient:  opClient,
		idleLoops: make(map[string]context.CancelFunc),
		ctx:       accCtx,
		cancel:    accCancel,
	}

	m.mu.Lock()
	m.states[account.ID] = state
	m.mu.Unlock()

	// Init mailboxes (LIST + upsert)
	if err := InitMailboxes(accCtx, opClient, account.ID, m.database); err != nil {
		slog.Warn("manager: init mailboxes failed", "account", account.ID, "error", err)
		m.publishSyncStatus(userID, account.ID, "error", "Mailbox sync failed.")
	}

	// Start IDLE loops for notify-enabled mailboxes
	mailboxes, err := m.database.ListNotifyMailboxes(accCtx, account.ID, maxIDLEConnections)
	if err != nil {
		slog.Warn("manager: list notify mailboxes failed", "account", account.ID, "error", err)
	}
	for _, mb := range mailboxes {
		if err := m.startIDLELoop(state, mb); err != nil {
			slog.Warn("manager: start IDLE failed",
				"account", account.ID, "mailbox", mb.Name, "error", err)
		}
	}

	go RunFilterLoop(accCtx, account.ID, userID, opClient, m.database, m.broker)

	slog.Info("manager: account started",
		"account", account.ID, "idle_loops", len(state.idleLoops))
	m.publishSyncStatus(userID, account.ID, "idle", "Account sync ready.")
	return nil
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

func (m *AccountManager) startIDLELoop(state *accountState, mailbox db.Mailbox) error {
	password, err := m.crypto.Decrypt(state.account.EncryptedSecret)
	if err != nil {
		return fmt.Errorf("decrypt password: %w", err)
	}

	loopCtx, loopCancel := context.WithCancel(state.ctx)
	state.idleLoops[mailbox.ID] = loopCancel

	cfg := IDLEConfig{
		Account:  state.account,
		Mailbox:  mailbox,
		UserID:   state.userID,
		Password: string(password),
		OpClient: state.opClient,
		Broker:   m.broker,
		Database: m.database,
	}

	go func() {
		defer loopCancel()
		IDLELoop(loopCtx, cfg)
	}()

	return nil
}
