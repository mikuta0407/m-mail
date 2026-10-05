package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
)

type Account struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id,omitempty"`
	DisplayName string `json:"display_name"`
	SenderName  string `json:"sender_name"`
	IMAPHost    string `json:"imap_host"`
	IMAPPort    int    `json:"imap_port"`
	IMAPTLS     string `json:"imap_tls"`
	SMTPHost    string `json:"smtp_host"`
	SMTPPort    int    `json:"smtp_port"`
	SMTPTLS     string `json:"smtp_tls"`
	Username    string `json:"username"`
	// EmailAddress is used for From: and SMTP MAIL FROM. Use FromAddress()
	// rather than reading it directly; it may be empty for legacy rows.
	EmailAddress string    `json:"email_address"`
	CreatedAt    time.Time `json:"created_at"`
}

// FromAddress returns the sender address for outgoing mail.
func (a Account) FromAddress() string {
	if a.EmailAddress != "" {
		return a.EmailAddress
	}
	return a.Username
}

// AccountWithSecret includes the encrypted password for internal use only.
// Never serialise this to JSON responses.
type AccountWithSecret struct {
	Account
	EncryptedSecret []byte `json:"-"`
}

type CreateAccountParams struct {
	DisplayName     string `json:"display_name"`
	SenderName      string `json:"sender_name"`
	IMAPHost        string `json:"imap_host"`
	IMAPPort        int    `json:"imap_port"`
	IMAPTLS         string `json:"imap_tls"`
	SMTPHost        string `json:"smtp_host"`
	SMTPPort        int    `json:"smtp_port"`
	SMTPTLS         string `json:"smtp_tls"`
	Username        string `json:"username"`
	EmailAddress    string `json:"email_address"`
	Password        string `json:"password"` // plaintext, only used during creation
	EncryptedSecret []byte `json:"-"`        // set by handler after encryption
}

func (p *CreateAccountParams) Validate() error {
	if p.IMAPHost == "" || p.SMTPHost == "" || p.Username == "" || p.Password == "" {
		return fmt.Errorf("imap_host, smtp_host, username, password are required")
	}
	email, err := normalizeEmailAddress(p.EmailAddress, p.Username)
	if err != nil {
		return err
	}
	p.EmailAddress = email
	if p.IMAPPort <= 0 || p.IMAPPort > 65535 || p.SMTPPort <= 0 || p.SMTPPort > 65535 {
		return fmt.Errorf("imap_port and smtp_port must be between 1 and 65535")
	}
	validTLS := map[string]bool{"tls": true, "starttls": true, "none": true}
	if !validTLS[p.IMAPTLS] || !validTLS[p.SMTPTLS] {
		return fmt.Errorf("tls must be one of: tls, starttls, none")
	}
	return nil
}

func (db *DB) CreateAccount(ctx context.Context, userID string, p CreateAccountParams) (Account, error) {
	return db.CreateAccountLimited(ctx, userID, p, 0)
}

// CreateAccountLimited creates an account unless the user already has
// maxAccounts accounts (ErrAccountLimitReached). The check and the insert
// are one statement, so concurrent requests can't exceed the limit.
// maxAccounts <= 0 means no limit.
func (db *DB) CreateAccountLimited(ctx context.Context, userID string, p CreateAccountParams, maxAccounts int) (Account, error) {
	row := db.QueryRowContext(ctx, `
		INSERT INTO accounts
		  (user_id, display_name, sender_name, imap_host, imap_port, imap_tls,
		   smtp_host, smtp_port, smtp_tls, username, email_address, secret_encrypted)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE ? <= 0 OR (SELECT COUNT(*) FROM accounts WHERE user_id = ?) < ?
		RETURNING id, user_id, display_name, sender_name, imap_host, imap_port, imap_tls,
		          smtp_host, smtp_port, smtp_tls, username, email_address, created_at`,
		userID, p.DisplayName, p.SenderName, p.IMAPHost, p.IMAPPort, p.IMAPTLS,
		p.SMTPHost, p.SMTPPort, p.SMTPTLS, p.Username, p.EmailAddress, p.EncryptedSecret,
		maxAccounts, userID, maxAccounts,
	)
	a, err := scanAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, ErrAccountLimitReached
	}
	return a, err
}

// CountAccounts returns the number of accounts of the user.
func (db *DB) CountAccounts(ctx context.Context, userID string) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts WHERE user_id = ?`, userID).Scan(&n)
	return n, err
}

func (db *DB) ListAccounts(ctx context.Context, userID string) ([]Account, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT id, user_id, display_name, sender_name, imap_host, imap_port, imap_tls,
		       smtp_host, smtp_port, smtp_tls, username, email_address, created_at
		FROM accounts WHERE user_id = ? ORDER BY created_at ASC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	defer rows.Close()

	var accounts []Account
	for rows.Next() {
		var a Account
		if err := rows.Scan(
			&a.ID, &a.UserID, &a.DisplayName, &a.SenderName,
			&a.IMAPHost, &a.IMAPPort, &a.IMAPTLS,
			&a.SMTPHost, &a.SMTPPort, &a.SMTPTLS,
			&a.Username, &a.EmailAddress, &a.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan account: %w", err)
		}
		accounts = append(accounts, a)
	}
	if accounts == nil {
		accounts = []Account{}
	}
	return accounts, rows.Err()
}

func (db *DB) GetAccount(ctx context.Context, userID, accountID string) (Account, error) {
	row := db.QueryRowContext(ctx, `
		SELECT id, user_id, display_name, sender_name, imap_host, imap_port, imap_tls,
		       smtp_host, smtp_port, smtp_tls, username, email_address, created_at
		FROM accounts WHERE id = ? AND user_id = ?`,
		accountID, userID,
	)
	a, err := scanAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	return a, err
}

func (db *DB) GetAccountWithSecret(ctx context.Context, accountID string) (AccountWithSecret, error) {
	row := db.QueryRowContext(ctx, `
		SELECT id, user_id, display_name, sender_name, imap_host, imap_port, imap_tls,
		       smtp_host, smtp_port, smtp_tls, username, email_address, created_at, secret_encrypted
		FROM accounts WHERE id = ?`,
		accountID,
	)
	var a AccountWithSecret
	err := row.Scan(
		&a.ID, &a.UserID, &a.DisplayName, &a.SenderName,
		&a.IMAPHost, &a.IMAPPort, &a.IMAPTLS,
		&a.SMTPHost, &a.SMTPPort, &a.SMTPTLS,
		&a.Username, &a.EmailAddress, &a.CreatedAt, &a.EncryptedSecret,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountWithSecret{}, ErrNotFound
	}
	if err != nil {
		return AccountWithSecret{}, fmt.Errorf("get account with secret: %w", err)
	}
	return a, nil
}

// ListAllAccountsWithSecret returns all accounts (all users) with encrypted secrets.
// Used internally by AccountManager at startup — never expose to API responses.
func (db *DB) ListAllAccountsWithSecret(ctx context.Context) ([]AccountWithSecret, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT id, user_id, display_name, sender_name, imap_host, imap_port, imap_tls,
		       smtp_host, smtp_port, smtp_tls, username, email_address, created_at, secret_encrypted
		FROM accounts ORDER BY created_at ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list all accounts: %w", err)
	}
	defer rows.Close()

	var accounts []AccountWithSecret
	for rows.Next() {
		var a AccountWithSecret
		if err := rows.Scan(
			&a.ID, &a.UserID, &a.DisplayName, &a.SenderName,
			&a.IMAPHost, &a.IMAPPort, &a.IMAPTLS,
			&a.SMTPHost, &a.SMTPPort, &a.SMTPTLS,
			&a.Username, &a.EmailAddress, &a.CreatedAt, &a.EncryptedSecret,
		); err != nil {
			return nil, fmt.Errorf("scan account with secret: %w", err)
		}
		accounts = append(accounts, a)
	}
	return accounts, rows.Err()
}

// UpdateAccountParams holds the fields that can be updated.
// Password is optional — empty means keep existing encrypted secret.
type UpdateAccountParams struct {
	DisplayName     string `json:"display_name"`
	SenderName      string `json:"sender_name"`
	IMAPHost        string `json:"imap_host"`
	IMAPPort        int    `json:"imap_port"`
	IMAPTLS         string `json:"imap_tls"`
	SMTPHost        string `json:"smtp_host"`
	SMTPPort        int    `json:"smtp_port"`
	SMTPTLS         string `json:"smtp_tls"`
	Username        string `json:"username"`
	EmailAddress    string `json:"email_address"`
	Password        string `json:"password"` // plaintext; empty = keep current
	EncryptedSecret []byte `json:"-"`        // set by handler when Password is non-empty
}

func (p *UpdateAccountParams) Validate() error {
	if p.IMAPHost == "" || p.SMTPHost == "" || p.Username == "" {
		return fmt.Errorf("imap_host, smtp_host, username are required")
	}
	email, err := normalizeEmailAddress(p.EmailAddress, p.Username)
	if err != nil {
		return err
	}
	p.EmailAddress = email
	if p.IMAPPort <= 0 || p.IMAPPort > 65535 || p.SMTPPort <= 0 || p.SMTPPort > 65535 {
		return fmt.Errorf("imap_port and smtp_port must be between 1 and 65535")
	}
	validTLS := map[string]bool{"tls": true, "starttls": true, "none": true}
	if !validTLS[p.IMAPTLS] || !validTLS[p.SMTPTLS] {
		return fmt.Errorf("tls must be one of: tls, starttls, none")
	}
	return nil
}

func (db *DB) UpdateAccount(ctx context.Context, userID, accountID string, p UpdateAccountParams) (Account, error) {
	var row *sql.Row
	if p.EncryptedSecret != nil {
		row = db.QueryRowContext(ctx, `
			UPDATE accounts SET
			  display_name = ?, sender_name = ?,
			  imap_host = ?, imap_port = ?, imap_tls = ?,
			  smtp_host = ?, smtp_port = ?, smtp_tls = ?, username = ?, email_address = ?,
			  secret_encrypted = ?,
			  updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
			WHERE id = ? AND user_id = ?
			RETURNING id, user_id, display_name, sender_name, imap_host, imap_port, imap_tls,
			          smtp_host, smtp_port, smtp_tls, username, email_address, created_at`,
			p.DisplayName, p.SenderName, p.IMAPHost, p.IMAPPort, p.IMAPTLS,
			p.SMTPHost, p.SMTPPort, p.SMTPTLS, p.Username, p.EmailAddress, p.EncryptedSecret,
			accountID, userID,
		)
	} else {
		row = db.QueryRowContext(ctx, `
			UPDATE accounts SET
			  display_name = ?, sender_name = ?,
			  imap_host = ?, imap_port = ?, imap_tls = ?,
			  smtp_host = ?, smtp_port = ?, smtp_tls = ?, username = ?, email_address = ?,
			  updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
			WHERE id = ? AND user_id = ?
			RETURNING id, user_id, display_name, sender_name, imap_host, imap_port, imap_tls,
			          smtp_host, smtp_port, smtp_tls, username, email_address, created_at`,
			p.DisplayName, p.SenderName, p.IMAPHost, p.IMAPPort, p.IMAPTLS,
			p.SMTPHost, p.SMTPPort, p.SMTPTLS, p.Username, p.EmailAddress,
			accountID, userID,
		)
	}
	a, err := scanAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	return a, err
}

func (db *DB) DeleteAccount(ctx context.Context, userID, accountID string) error {
	res, err := db.ExecContext(ctx,
		`DELETE FROM accounts WHERE id = ? AND user_id = ?`,
		accountID, userID,
	)
	if err != nil {
		return fmt.Errorf("delete account: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanAccount(row *sql.Row) (Account, error) {
	var a Account
	err := row.Scan(
		&a.ID, &a.UserID, &a.DisplayName, &a.SenderName,
		&a.IMAPHost, &a.IMAPPort, &a.IMAPTLS,
		&a.SMTPHost, &a.SMTPPort, &a.SMTPTLS,
		&a.Username, &a.EmailAddress, &a.CreatedAt,
	)
	if err != nil {
		return Account{}, fmt.Errorf("scan account: %w", err)
	}
	return a, nil
}

// normalizeEmailAddress validates the sender address, defaulting to the
// username when it looks like an email address.
func normalizeEmailAddress(email, username string) (string, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		if !strings.Contains(username, "@") {
			return "", fmt.Errorf("email_address is required when username is not an email address")
		}
		email = username
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return "", fmt.Errorf("email_address is not a valid address")
	}
	return email, nil
}
