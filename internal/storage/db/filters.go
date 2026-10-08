package db

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

const MaxFilterConditions = 64

type MailFilter struct {
	ID        string `json:"id"`
	UserID    string `json:"user_id,omitempty"`
	AccountID string `json:"account_id"`
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	MatchMode string `json:"match_mode"`
	// TargetMailboxID is "" when the target mailbox was removed on the
	// server (the filter is then disabled until a new target is set).
	TargetMailboxID string            `json:"target_mailbox_id"`
	SortOrder       int               `json:"sort_order"`
	Conditions      []FilterCondition `json:"conditions"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

type FilterCondition struct {
	ID         string `json:"id,omitempty"`
	FilterID   string `json:"filter_id,omitempty"`
	Field      string `json:"field"`
	HeaderName string `json:"header_name,omitempty"`
	// Operator is how the condition matches: OperatorContains (default),
	// or for header conditions OperatorExists / OperatorNotExists, which
	// test only whether the header is there (Value is then "").
	Operator  string `json:"operator"`
	Value     string `json:"value"`
	SortOrder int    `json:"sort_order"`
}

// Filter condition operators.
const (
	OperatorContains  = "contains"
	OperatorExists    = "exists"
	OperatorNotExists = "not_exists"
)

type FilterParams struct {
	AccountID       string            `json:"account_id"`
	Name            string            `json:"name"`
	Enabled         bool              `json:"enabled"`
	MatchMode       string            `json:"match_mode"`
	TargetMailboxID string            `json:"target_mailbox_id"`
	SortOrder       int               `json:"sort_order"`
	Conditions      []FilterCondition `json:"conditions"`
}

func (p *FilterParams) Normalize() {
	p.AccountID = strings.TrimSpace(p.AccountID)
	p.Name = strings.TrimSpace(p.Name)
	p.MatchMode = strings.TrimSpace(strings.ToLower(p.MatchMode))
	if p.MatchMode == "" {
		p.MatchMode = "all"
	}
	p.TargetMailboxID = strings.TrimSpace(p.TargetMailboxID)
	for i := range p.Conditions {
		p.Conditions[i].Field = strings.TrimSpace(strings.ToLower(p.Conditions[i].Field))
		p.Conditions[i].HeaderName = strings.TrimSpace(p.Conditions[i].HeaderName)
		p.Conditions[i].Operator = strings.TrimSpace(strings.ToLower(p.Conditions[i].Operator))
		if p.Conditions[i].Operator == "" {
			p.Conditions[i].Operator = OperatorContains
		}
		p.Conditions[i].Value = strings.TrimSpace(p.Conditions[i].Value)
		if p.Conditions[i].Operator != OperatorContains {
			p.Conditions[i].Value = ""
		}
		p.Conditions[i].SortOrder = i
	}
}

func (p FilterParams) Validate() error {
	if p.AccountID == "" {
		return fmt.Errorf("account_id is required")
	}
	if p.Name == "" {
		return fmt.Errorf("name is required")
	}
	if p.MatchMode != "all" && p.MatchMode != "any" {
		return fmt.Errorf("match_mode must be all or any")
	}
	if p.TargetMailboxID == "" {
		return fmt.Errorf("target_mailbox_id is required")
	}
	if len(p.Conditions) == 0 {
		return fmt.Errorf("at least one condition is required")
	}
	if len(p.Conditions) > MaxFilterConditions {
		return fmt.Errorf("conditions must be %d or fewer", MaxFilterConditions)
	}

	hasMailboxCondition := false
	for _, c := range p.Conditions {
		switch c.Operator {
		case OperatorContains:
			if c.Value == "" {
				return fmt.Errorf("condition value is required")
			}
		case OperatorExists, OperatorNotExists:
			if c.Field != "header" {
				return fmt.Errorf("operator %s is only supported for header conditions", c.Operator)
			}
		default:
			return fmt.Errorf("unsupported condition operator: %s", c.Operator)
		}
		switch c.Field {
		case "from", "to", "subject":
			// ok
		case "header":
			if c.HeaderName == "" {
				return fmt.Errorf("header_name is required for header conditions")
			}
		case "mailbox":
			hasMailboxCondition = true
		default:
			return fmt.Errorf("unsupported condition field: %s", c.Field)
		}
	}
	if !hasMailboxCondition {
		return fmt.Errorf("at least one mailbox condition is required")
	}
	return nil
}

func (db *DB) ListFilters(ctx context.Context, userID string) ([]MailFilter, error) {
	filters, err := db.listFilters(ctx, `WHERE user_id = ?`, userID)
	if err != nil {
		return nil, fmt.Errorf("list filters: %w", err)
	}
	return filters, nil
}

func (db *DB) ListEnabledFiltersForAccount(ctx context.Context, accountID string) ([]MailFilter, error) {
	filters, err := db.listFilters(ctx, `WHERE account_id = ? AND enabled = 1`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list enabled filters: %w", err)
	}
	return filters, nil
}

func (db *DB) GetFilter(ctx context.Context, userID, filterID string) (MailFilter, error) {
	filters, err := db.listFilters(ctx, `WHERE id = ? AND user_id = ?`, filterID, userID)
	if err != nil {
		return MailFilter{}, fmt.Errorf("get filter: %w", err)
	}
	if len(filters) == 0 {
		return MailFilter{}, ErrNotFound
	}
	return filters[0], nil
}

func (db *DB) CreateFilter(ctx context.Context, userID string, p FilterParams) (MailFilter, error) {
	p.Normalize()
	if err := p.Validate(); err != nil {
		return MailFilter{}, err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return MailFilter{}, fmt.Errorf("begin filter create: %w", err)
	}
	defer tx.Rollback()

	if p.SortOrder == 0 {
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(sort_order), -1) + 1 FROM mail_filters WHERE user_id = ?`,
			userID,
		).Scan(&p.SortOrder); err != nil {
			return MailFilter{}, fmt.Errorf("next filter order: %w", err)
		}
	}
	filterID, err := insertFilter(ctx, tx, userID, p)
	if err != nil {
		return MailFilter{}, err
	}
	if err := tx.Commit(); err != nil {
		return MailFilter{}, fmt.Errorf("commit filter create: %w", err)
	}
	return db.GetFilter(ctx, userID, filterID)
}

// ReplaceFilters replaces all filters of the user by new ones made from
// params, in that order, in one transaction.
func (db *DB) ReplaceFilters(ctx context.Context, userID string, params []FilterParams) ([]MailFilter, error) {
	for i := range params {
		params[i].Normalize()
		if err := params[i].Validate(); err != nil {
			return nil, fmt.Errorf("filter %d: %w", i, err)
		}
		params[i].SortOrder = i
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin filter replace: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM mail_filters WHERE user_id = ?`, userID); err != nil {
		return nil, fmt.Errorf("delete filters: %w", err)
	}
	for _, p := range params {
		if _, err := insertFilter(ctx, tx, userID, p); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit filter replace: %w", err)
	}
	return db.ListFilters(ctx, userID)
}

// insertFilter inserts a filter made from normalized, valid p and returns
// its ID.
func insertFilter(ctx context.Context, tx *sql.Tx, userID string, p FilterParams) (string, error) {
	row := tx.QueryRowContext(ctx, `
		INSERT INTO mail_filters (user_id, account_id, name, enabled, match_mode, target_mailbox_id, sort_order)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		RETURNING id`,
		userID, p.AccountID, p.Name, boolToInt(p.Enabled), p.MatchMode, p.TargetMailboxID, p.SortOrder,
	)
	var filterID string
	if err := row.Scan(&filterID); err != nil {
		return "", fmt.Errorf("insert filter: %w", err)
	}
	if err := insertFilterConditions(ctx, tx, filterID, p.Conditions); err != nil {
		return "", err
	}
	return filterID, nil
}

func (db *DB) UpdateFilter(ctx context.Context, userID, filterID string, p FilterParams) (MailFilter, error) {
	p.Normalize()
	if err := p.Validate(); err != nil {
		return MailFilter{}, err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return MailFilter{}, fmt.Errorf("begin filter update: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		UPDATE mail_filters
		SET account_id = ?, name = ?, enabled = ?, match_mode = ?, target_mailbox_id = ?, sort_order = ?,
		    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
		WHERE id = ? AND user_id = ?`,
		p.AccountID, p.Name, boolToInt(p.Enabled), p.MatchMode, p.TargetMailboxID, p.SortOrder,
		filterID, userID,
	)
	if err != nil {
		return MailFilter{}, fmt.Errorf("update filter: %w", err)
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return MailFilter{}, ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mail_filter_conditions WHERE filter_id = ?`, filterID); err != nil {
		return MailFilter{}, fmt.Errorf("delete filter conditions: %w", err)
	}
	if err := insertFilterConditions(ctx, tx, filterID, p.Conditions); err != nil {
		return MailFilter{}, err
	}
	if err := tx.Commit(); err != nil {
		return MailFilter{}, fmt.Errorf("commit filter update: %w", err)
	}
	return db.GetFilter(ctx, userID, filterID)
}

func (db *DB) DeleteFilter(ctx context.Context, userID, filterID string) error {
	res, err := db.ExecContext(ctx, `DELETE FROM mail_filters WHERE id = ? AND user_id = ?`, filterID, userID)
	if err != nil {
		return fmt.Errorf("delete filter: %w", err)
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

// ReorderFilters sets the evaluation order of the user's filters to the
// order of filterIDs, which must list each of them exactly once.
func (db *DB) ReorderFilters(ctx context.Context, userID string, filterIDs []string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin filter reorder: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT id FROM mail_filters WHERE user_id = ?`, userID)
	if err != nil {
		return fmt.Errorf("list filter ids: %w", err)
	}
	existing := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("scan filter id: %w", err)
		}
		existing[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list filter ids: %w", err)
	}
	if len(filterIDs) != len(existing) {
		return ErrFilterOrderMismatch
	}
	for _, id := range filterIDs {
		if !existing[id] {
			return ErrFilterOrderMismatch
		}
		delete(existing, id) // a repeated ID is then a mismatch
	}

	for i, id := range filterIDs {
		if _, err := tx.ExecContext(ctx, `
			UPDATE mail_filters
			SET sort_order = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
			WHERE id = ? AND user_id = ? AND sort_order != ?`,
			i, id, userID, i); err != nil {
			return fmt.Errorf("reorder filter: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit filter reorder: %w", err)
	}
	return nil
}

// UpdateLastUID records the filter pass position of a mailbox.
func (db *DB) UpdateLastUID(ctx context.Context, mailboxID string, lastUID int64) error {
	_, err := db.ExecContext(ctx, `UPDATE mailboxes SET last_uid = ?, last_uid_set = 1, last_sync_at = strftime('%Y-%m-%dT%H:%M:%SZ','now') WHERE id = ?`, lastUID, mailboxID)
	return err
}

// AdvanceLastUID moves the filter pass position of a mailbox forward to
// lastUID. It never moves a position backwards, does nothing for a mailbox
// without a position (see ClearLastUID) and nothing if the stored
// UIDVALIDITY is not uidValidity (0 = unknown matches any): a filter pass
// that read the mailbox before a re-baseline or a UIDVALIDITY change must
// not undo it.
func (db *DB) AdvanceLastUID(ctx context.Context, mailboxID string, uidValidity, lastUID int64) error {
	_, err := db.ExecContext(ctx, `
		UPDATE mailboxes
		SET last_uid = MAX(last_uid, ?),
		    uid_validity = CASE WHEN uid_validity = 0 THEN ? ELSE uid_validity END,
		    last_sync_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
		WHERE id = ? AND last_uid_set = 1 AND (uid_validity = 0 OR uid_validity = ? OR ? = 0)`,
		lastUID, uidValidity, mailboxID, uidValidity, uidValidity)
	return err
}

// ClearLastUID forgets the filter pass position of a mailbox, so that the
// next filter pass (or InitializeLastUID) baselines it at the mailbox's
// current end: mail that arrived while no enabled filter covered the
// mailbox is then not filtered retroactively. AdvanceLastUID leaves a
// cleared position alone, so a pass already in flight cannot restore it.
func (db *DB) ClearLastUID(ctx context.Context, mailboxID string) error {
	_, err := db.ExecContext(ctx, `UPDATE mailboxes SET last_uid_set = 0 WHERE id = ?`, mailboxID)
	return err
}

// DisableFilter turns a filter off (e.g. its target can no longer receive
// mail). It reports whether the filter was enabled before.
func (db *DB) DisableFilter(ctx context.Context, filterID string) (bool, error) {
	res, err := db.ExecContext(ctx, `
		UPDATE mail_filters
		SET enabled = 0, updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
		WHERE id = ? AND enabled = 1`, filterID)
	if err != nil {
		return false, fmt.Errorf("disable filter: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DisableFiltersWithUnselectableTarget disables the account's filters
// whose target mailbox is gone or is \Noselect / \NonExistent and clears
// that target, as when the target is deleted: every move to it would fail,
// retried forever, and the user has to pick a new one anyway. It returns
// how many filters were changed.
func (db *DB) DisableFiltersWithUnselectableTarget(ctx context.Context, accountID string) (int64, error) {
	res, err := db.ExecContext(ctx, `
		UPDATE mail_filters
		SET enabled = 0, target_mailbox_id = NULL,
		    updated_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
		WHERE account_id = ?
		  AND ((enabled = 1 AND target_mailbox_id IS NULL) OR EXISTS (
		      SELECT 1 FROM mailboxes m, json_each(m.attributes) a
		      WHERE m.id = mail_filters.target_mailbox_id
		        AND lower(a.value) IN ('\noselect', '\nonexistent')
		  ))`, accountID)
	if err != nil {
		return 0, fmt.Errorf("disable filters with unselectable target: %w", err)
	}
	return res.RowsAffected()
}

// InitializeLastUID sets the filter pass position of a mailbox that has
// none yet (a set position, even 0, is never moved). uidValidity is stored
// too if the mailbox's is still unknown.
func (db *DB) InitializeLastUID(ctx context.Context, mailboxID string, uidValidity, lastUID int64) error {
	_, err := db.ExecContext(ctx, `
		UPDATE mailboxes
		SET last_uid = ?, last_uid_set = 1,
		    uid_validity = CASE WHEN uid_validity = 0 THEN ? ELSE uid_validity END,
		    last_sync_at = strftime('%Y-%m-%dT%H:%M:%SZ','now')
		WHERE id = ? AND last_uid_set = 0`,
		lastUID, uidValidity, mailboxID)
	return err
}

type filterRow struct {
	filter  MailFilter
	enabled int
}

func (db *DB) listFilters(ctx context.Context, where string, args ...any) ([]MailFilter, error) {
	query := `
		SELECT id, user_id, account_id, name, enabled, match_mode, target_mailbox_id, sort_order, created_at, updated_at
		FROM mail_filters ` + where + `
		ORDER BY sort_order ASC, created_at ASC`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var filters []MailFilter
	for rows.Next() {
		var f MailFilter
		var enabled int
		var target sql.NullString
		if err := rows.Scan(&f.ID, &f.UserID, &f.AccountID, &f.Name, &enabled, &f.MatchMode, &target, &f.SortOrder, &f.CreatedAt, &f.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan filter: %w", err)
		}
		f.Enabled = enabled == 1
		f.TargetMailboxID = target.String
		filters = append(filters, f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(filters) == 0 {
		return []MailFilter{}, nil
	}

	for i := range filters {
		conditions, err := db.listFilterConditions(ctx, filters[i].ID)
		if err != nil {
			return nil, err
		}
		filters[i].Conditions = conditions
	}
	return filters, nil
}

func (db *DB) listFilterConditions(ctx context.Context, filterID string) ([]FilterCondition, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT id, filter_id, field, header_name, operator, value, sort_order
		FROM mail_filter_conditions
		WHERE filter_id = ?
		ORDER BY sort_order ASC, id ASC`,
		filterID,
	)
	if err != nil {
		return nil, fmt.Errorf("list filter conditions: %w", err)
	}
	defer rows.Close()

	var conditions []FilterCondition
	for rows.Next() {
		var c FilterCondition
		if err := rows.Scan(&c.ID, &c.FilterID, &c.Field, &c.HeaderName, &c.Operator, &c.Value, &c.SortOrder); err != nil {
			return nil, fmt.Errorf("scan filter condition: %w", err)
		}
		conditions = append(conditions, c)
	}
	if conditions == nil {
		conditions = []FilterCondition{}
	}
	return conditions, rows.Err()
}

func insertFilterConditions(ctx context.Context, tx *sql.Tx, filterID string, conditions []FilterCondition) error {
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO mail_filter_conditions (filter_id, field, header_name, operator, value, sort_order)
		VALUES (?, ?, ?, ?, ?, ?)`,
	)
	if err != nil {
		return fmt.Errorf("prepare filter conditions: %w", err)
	}
	defer stmt.Close()

	for i, c := range conditions {
		if _, err := stmt.ExecContext(ctx, filterID, c.Field, c.HeaderName, c.Operator, c.Value, i); err != nil {
			return fmt.Errorf("insert filter condition: %w", err)
		}
	}
	return nil
}

// FindFilterCycle reports a cycle in the "source mailbox → target mailbox"
// graph of the enabled filters, which would make them move matching mail
// back and forth on every pass. It returns the mailbox IDs along the cycle
// (first ID repeated at the end), or nil. A filter whose target is one of
// its own sources is no edge: the move is skipped for that source.
func FindFilterCycle(filters []MailFilter) []string {
	edges := map[string][]string{}
	for _, f := range filters {
		if !f.Enabled {
			continue
		}
		for _, c := range f.Conditions {
			if c.Field == "mailbox" && c.Value != "" && c.Value != f.TargetMailboxID {
				edges[c.Value] = append(edges[c.Value], f.TargetMailboxID)
			}
		}
	}
	nodes := make([]string, 0, len(edges))
	for n := range edges {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes) // deterministic result

	const (
		unvisited = iota
		onStack
		done
	)
	state := map[string]int{}
	var stack []string
	var visit func(n string) []string
	visit = func(n string) []string {
		state[n] = onStack
		stack = append(stack, n)
		for _, next := range edges[n] {
			switch state[next] {
			case onStack:
				i := slices.Index(stack, next)
				return append(slices.Clone(stack[i:]), next)
			case unvisited:
				if cycle := visit(next); cycle != nil {
					return cycle
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[n] = done
		return nil
	}
	for _, n := range nodes {
		if state[n] == unvisited {
			if cycle := visit(n); cycle != nil {
				return cycle
			}
		}
	}
	return nil
}
