package handler

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// Filter export documents refer to accounts and mailboxes by address and
// folder name rather than by ID, so they can be imported on another m-mail
// instance or after an account was re-added.
const (
	filterExportFormat  = "m-mail-filters"
	filterExportVersion = 1
	// maxImportFilters bounds the filters of one import.
	maxImportFilters = 500
)

type filterExport struct {
	Format     string           `json:"format"`
	Version    int              `json:"version"`
	ExportedAt time.Time        `json:"exported_at"`
	Filters    []exportedFilter `json:"filters"`
}

type exportedFilter struct {
	Name      string          `json:"name"`
	Enabled   bool            `json:"enabled"`
	MatchMode string          `json:"match_mode"`
	Account   exportedAccount `json:"account"`
	// TargetMailbox is the folder name, "" when the target was removed on
	// the server.
	TargetMailbox string              `json:"target_mailbox"`
	Conditions    []exportedCondition `json:"conditions"`
}

// exportedAccount identifies the account a filter belongs to.
type exportedAccount struct {
	EmailAddress string `json:"email_address"`
	Username     string `json:"username"`
	IMAPHost     string `json:"imap_host"`
}

// exportedCondition is a db.FilterCondition whose mailbox condition value
// is the folder name.
type exportedCondition struct {
	Field      string `json:"field"`
	HeaderName string `json:"header_name,omitempty"`
	// Operator is omitted for "contains" (files of older versions).
	Operator string `json:"operator,omitempty"`
	Value    string `json:"value"`
}

type filterImportResult struct {
	Imported []db.MailFilter `json:"imported"`
	Skipped  []skippedFilter `json:"skipped"`
}

// skippedFilter is a filter of the document that was not imported.
type skippedFilter struct {
	// Index is the position of the filter in the document's filters.
	Index int    `json:"index"`
	Name  string `json:"name"`
	Error string `json:"error"`
	Code  string `json:"code"`
}

// GET /api/filters/export
// Returns all filters of the user as a filter export document.
func (h *FilterHandler) Export(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	ctx := r.Context()
	filters, err := h.db.ListFilters(ctx, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	accounts, err := h.db.ListAccounts(ctx, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	accountByID := make(map[string]db.Account, len(accounts))
	mailboxNames := map[string]string{}
	for _, acc := range accounts {
		accountByID[acc.ID] = acc
		mailboxes, err := h.db.ListMailboxes(ctx, acc.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		for _, mb := range mailboxes {
			mailboxNames[mb.ID] = mb.Name
		}
	}

	doc := filterExport{
		Format:     filterExportFormat,
		Version:    filterExportVersion,
		ExportedAt: time.Now().UTC().Truncate(time.Second),
		Filters:    make([]exportedFilter, 0, len(filters)),
	}
	for _, f := range filters {
		acc := accountByID[f.AccountID]
		out := exportedFilter{
			Name:      f.Name,
			Enabled:   f.Enabled,
			MatchMode: f.MatchMode,
			Account: exportedAccount{
				EmailAddress: acc.FromAddress(),
				Username:     acc.Username,
				IMAPHost:     acc.IMAPHost,
			},
			TargetMailbox: mailboxNames[f.TargetMailboxID],
			Conditions:    make([]exportedCondition, 0, len(f.Conditions)),
		}
		for _, c := range f.Conditions {
			value := c.Value
			if c.Field == "mailbox" {
				value = mailboxNames[c.Value]
			}
			operator := c.Operator
			if operator == db.OperatorContains {
				operator = ""
			}
			out.Conditions = append(out.Conditions, exportedCondition{Field: c.Field, HeaderName: c.HeaderName, Operator: operator, Value: value})
		}
		doc.Filters = append(doc.Filters, out)
	}
	w.Header().Set("Content-Disposition", `attachment; filename="m-mail-filters.json"`)
	writeJSON(w, http.StatusOK, doc)
}

// POST /api/filters/import[?account_id=...][&disable=1]
// Adds the filters of a filter export document after the existing ones.
// Each filter goes to the account with the same login on the same IMAP
// server, else to the only account with the same address; account_id puts
// all of them into that account instead. disable=1 imports them disabled.
// Folders are matched by name. Filters that cannot be imported (no such
// account or folder, failed validation, an identical filter exists) are
// skipped and listed with the reason; the others are imported.
func (h *FilterHandler) Import(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	ctx := r.Context()
	var doc filterExport
	if err := json.NewDecoder(r.Body).Decode(&doc); err != nil {
		writeError(w, http.StatusBadRequest, "invalid filter file: not valid JSON", "BAD_REQUEST")
		return
	}
	if doc.Format != filterExportFormat {
		writeError(w, http.StatusBadRequest, "invalid filter file: not an m-mail filter export", "BAD_REQUEST")
		return
	}
	if doc.Version < 1 || doc.Version > filterExportVersion {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported filter file version %d", doc.Version), "BAD_REQUEST")
		return
	}
	if len(doc.Filters) > maxImportFilters {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("a filter file can hold at most %d filters", maxImportFilters), "BAD_REQUEST")
		return
	}
	disable := r.URL.Query().Get("disable") == "1" || r.URL.Query().Get("disable") == "true"

	accounts, err := h.db.ListAccounts(ctx, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	var forced *db.Account
	if id := r.URL.Query().Get("account_id"); id != "" {
		i := slices.IndexFunc(accounts, func(a db.Account) bool { return a.ID == id })
		if i < 0 {
			writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
			return
		}
		forced = &accounts[i]
	}
	existing, err := h.db.ListFilters(ctx, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	mailboxCache := map[string][]db.Mailbox{}
	result := filterImportResult{Imported: []db.MailFilter{}, Skipped: []skippedFilter{}}
	for i, f := range doc.Filters {
		skip := func(message, code string) {
			result.Skipped = append(result.Skipped, skippedFilter{Index: i, Name: f.Name, Error: message, Code: code})
		}
		if f.TargetMailbox == "" {
			skip("the filter has no target folder", "BAD_REQUEST")
			continue
		}
		acc, ok := importAccount(accounts, f.Account)
		if forced != nil {
			acc, ok = *forced, true
		}
		if !ok {
			skip("no matching account for "+cmp.Or(f.Account.EmailAddress, f.Account.Username, "(unknown)"), "ACCOUNT_NOT_FOUND")
			continue
		}
		mailboxes, ok := mailboxCache[acc.ID]
		if !ok {
			if mailboxes, err = h.db.ListMailboxes(ctx, acc.ID); err != nil {
				writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
				return
			}
			mailboxCache[acc.ID] = mailboxes
		}
		req, missing := importFilterParams(f, acc.ID, mailboxes)
		if missing != "" {
			skip("folder "+missing+" not found in account "+acc.FromAddress(), "MAILBOX_NOT_FOUND")
			continue
		}
		if disable {
			req.Enabled = false
		}
		if perr := h.checkFilterParams(ctx, userID, "", &req); perr != nil {
			if perr.status == http.StatusInternalServerError {
				writeError(w, perr.status, perr.message, perr.code)
				return
			}
			skip(perr.message, perr.code)
			continue
		}
		if slices.ContainsFunc(existing, func(e db.MailFilter) bool { return sameFilter(e, req) }) {
			skip("an identical filter already exists", "DUPLICATE")
			continue
		}
		filter, err := h.createFilter(ctx, userID, req)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		existing = append(existing, filter)
		result.Imported = append(result.Imported, filter)
	}
	writeJSON(w, http.StatusOK, result)
}

// importAccount returns the account of accounts an exported filter goes to:
// the one with the same login on the same IMAP server, else the only one
// with the same address.
func importAccount(accounts []db.Account, a exportedAccount) (db.Account, bool) {
	for _, acc := range accounts {
		if a.Username != "" && acc.Username == a.Username && strings.EqualFold(acc.IMAPHost, a.IMAPHost) {
			return acc, true
		}
	}
	var found []db.Account
	for _, acc := range accounts {
		if a.EmailAddress != "" && strings.EqualFold(acc.FromAddress(), a.EmailAddress) {
			found = append(found, acc)
		}
	}
	if len(found) == 1 {
		return found[0], true
	}
	return db.Account{}, false
}

// importFilterParams converts an exported filter into the params of a new
// filter of accountID, resolving folder names among mailboxes. It returns
// the first folder name that has no mailbox.
func importFilterParams(f exportedFilter, accountID string, mailboxes []db.Mailbox) (db.FilterParams, string) {
	req := db.FilterParams{
		AccountID: accountID,
		Name:      f.Name,
		Enabled:   f.Enabled,
		MatchMode: f.MatchMode,
	}
	id, ok := mailboxIDByName(mailboxes, f.TargetMailbox)
	if !ok {
		return req, f.TargetMailbox
	}
	req.TargetMailboxID = id
	for _, c := range f.Conditions {
		value := c.Value
		if strings.EqualFold(strings.TrimSpace(c.Field), "mailbox") {
			id, ok := mailboxIDByName(mailboxes, c.Value)
			if !ok {
				return req, c.Value
			}
			value = id
		}
		req.Conditions = append(req.Conditions, db.FilterCondition{Field: c.Field, HeaderName: c.HeaderName, Operator: c.Operator, Value: value})
	}
	return req, ""
}

// mailboxIDByName finds a mailbox by name; INBOX is case-insensitive.
func mailboxIDByName(mailboxes []db.Mailbox, name string) (string, bool) {
	for _, mb := range mailboxes {
		if mb.Name == name || (strings.EqualFold(name, "INBOX") && strings.EqualFold(mb.Name, "INBOX")) {
			return mb.ID, true
		}
	}
	return "", false
}

// sameFilter reports whether f does what the normalized req would do
// (enabled state and order aside).
func sameFilter(f db.MailFilter, req db.FilterParams) bool {
	if f.AccountID != req.AccountID || f.Name != req.Name || f.MatchMode != req.MatchMode ||
		f.TargetMailboxID != req.TargetMailboxID || len(f.Conditions) != len(req.Conditions) {
		return false
	}
	for i, c := range f.Conditions {
		r := req.Conditions[i]
		if c.Field != r.Field || c.HeaderName != r.HeaderName || c.Operator != r.Operator || c.Value != r.Value {
			return false
		}
	}
	return true
}

// createFilter stores a checked new filter (see checkFilterParams).
func (h *FilterHandler) createFilter(ctx context.Context, userID string, req db.FilterParams) (db.MailFilter, error) {
	if req.Enabled {
		if err := h.resetStaleSourcePositions(ctx, "", req.AccountID, filterSources(req.Conditions)); err != nil {
			return db.MailFilter{}, err
		}
	}
	filter, err := h.db.CreateFilter(ctx, userID, req)
	if err != nil {
		return db.MailFilter{}, err
	}
	h.baselineSourceMailboxes(filter)
	return filter, nil
}
