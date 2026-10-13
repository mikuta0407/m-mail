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
	Skipped  []filterIssue   `json:"skipped"`
}

// filterIssue is why a filter of a document cannot be imported (or the
// document cannot replace the filters).
type filterIssue struct {
	// Index is the position of the filter in the document's filters, -1
	// for the document as a whole (e.g. filters forming a loop).
	Index int    `json:"index"`
	Name  string `json:"name"`
	// Path is the field of the filter the issue is about ("account",
	// "target_mailbox", "conditions[2].value"), "" for the filter as a whole.
	Path  string `json:"path,omitempty"`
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
	doc, ok := decodeFilterDoc(w, r)
	if !ok {
		return
	}
	disable := r.URL.Query().Get("disable") == "1" || r.URL.Query().Get("disable") == "true"
	resolver, ok := h.newFilterResolver(w, r, userID)
	if !ok {
		return
	}
	existing, err := h.db.ListFilters(ctx, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	result := filterImportResult{Imported: []db.MailFilter{}, Skipped: []filterIssue{}}
	for i, f := range doc.Filters {
		if disable {
			f.Enabled = false
		}
		req, issue, err := resolver.resolve(ctx, i, f, true)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		if issue != nil {
			result.Skipped = append(result.Skipped, *issue)
			continue
		}
		if slices.ContainsFunc(existing, func(e db.MailFilter) bool { return sameFilter(e, req) }) {
			result.Skipped = append(result.Skipped, filterIssue{Index: i, Name: f.Name, Error: "an identical filter already exists", Code: "DUPLICATE"})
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

type filterReplaceResult struct {
	// Valid reports whether the document can replace the filters; when not,
	// nothing was changed.
	Valid  bool          `json:"valid"`
	Errors []filterIssue `json:"errors"`
	// Filters are the user's filters after the replacement (not on a dry
	// run).
	Filters []db.MailFilter `json:"filters,omitempty"`
}

// PUT /api/filters[?dry_run=1]
// Replaces all filters of the user by those of a filter export document,
// in its order (accounts and folders are resolved as by Import). Nothing
// is changed unless every filter is valid and the enabled ones form no
// loop; the answer is then {"valid": false, "errors": [...]} (still 200).
// dry_run=1 only validates. 409 FILTER_RUNNING while a filter runs.
func (h *FilterHandler) Replace(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	ctx := r.Context()
	doc, ok := decodeFilterDoc(w, r)
	if !ok {
		return
	}
	dryRun := r.URL.Query().Get("dry_run") == "1" || r.URL.Query().Get("dry_run") == "true"
	resolver, ok := h.newFilterResolver(w, r, userID)
	if !ok {
		return
	}

	result := filterReplaceResult{Errors: []filterIssue{}}
	params := make([]db.FilterParams, 0, len(doc.Filters))
	for i, f := range doc.Filters {
		// Loops are checked among the new filters below, not with the
		// filters being replaced.
		req, issue, err := resolver.resolve(ctx, i, f, false)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		if issue != nil {
			result.Errors = append(result.Errors, *issue)
			continue
		}
		params = append(params, req)
	}
	if len(result.Errors) == 0 {
		issue, err := h.replacementCycle(ctx, params)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		if issue != nil {
			result.Errors = append(result.Errors, *issue)
		}
	}
	result.Valid = len(result.Errors) == 0
	if !result.Valid || dryRun {
		writeJSON(w, http.StatusOK, result)
		return
	}

	existing, err := h.db.ListFilters(ctx, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	for _, f := range existing {
		if _, busy := h.running.Load(f.ID); busy {
			writeError(w, http.StatusConflict, "filter "+f.Name+" is running; try again when it is done", "FILTER_RUNNING")
			return
		}
	}
	// Sources the new enabled filters cover that no enabled filter covered
	// so far start at their current end (see resetStaleSourcePositions).
	sources := map[string]map[string]bool{}
	for _, p := range params {
		if !p.Enabled {
			continue
		}
		if sources[p.AccountID] == nil {
			sources[p.AccountID] = map[string]bool{}
		}
		for id := range filterSources(p.Conditions) {
			sources[p.AccountID][id] = true
		}
	}
	for accountID, ids := range sources {
		if err := h.resetStaleSourcePositions(ctx, "", accountID, ids); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
	}
	filters, err := h.db.ReplaceFilters(ctx, userID, params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	for _, f := range filters {
		h.baselineSourceMailboxes(f)
	}
	h.manager.RefreshFilterSources(userID)
	result.Filters = filters
	writeJSON(w, http.StatusOK, result)
}

// replacementCycle reports a loop among the enabled filters of params.
func (h *FilterHandler) replacementCycle(ctx context.Context, params []db.FilterParams) (*filterIssue, error) {
	byAccount := map[string][]db.MailFilter{}
	for _, p := range params {
		if p.Enabled {
			byAccount[p.AccountID] = append(byAccount[p.AccountID],
				db.MailFilter{Enabled: true, TargetMailboxID: p.TargetMailboxID, Conditions: p.Conditions})
		}
	}
	for accountID, filters := range byAccount {
		cycle := db.FindFilterCycle(filters)
		if cycle == nil {
			continue
		}
		mailboxes, err := h.db.ListMailboxes(ctx, accountID)
		if err != nil {
			return nil, err
		}
		names := make(map[string]string, len(mailboxes))
		for _, mb := range mailboxes {
			names[mb.ID] = mb.Name
		}
		parts := make([]string, len(cycle))
		for i, id := range cycle {
			parts[i] = cmp.Or(names[id], id)
		}
		return &filterIssue{
			Index: -1,
			Error: "enabled filters would move messages around in a loop (" + strings.Join(parts, " → ") + "); change a target or disable one of them",
			Code:  "FILTER_CYCLE",
		}, nil
	}
	return nil, nil
}

// decodeFilterDoc reads a filter export document from the request body
// and writes the error response if it is not one.
func decodeFilterDoc(w http.ResponseWriter, r *http.Request) (filterExport, bool) {
	var doc filterExport
	if err := json.NewDecoder(r.Body).Decode(&doc); err != nil {
		writeError(w, http.StatusBadRequest, "invalid filter file: not valid JSON", "BAD_REQUEST")
		return doc, false
	}
	if doc.Format != filterExportFormat {
		writeError(w, http.StatusBadRequest, "invalid filter file: not an m-mail filter export", "BAD_REQUEST")
		return doc, false
	}
	if doc.Version < 1 || doc.Version > filterExportVersion {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported filter file version %d", doc.Version), "BAD_REQUEST")
		return doc, false
	}
	if len(doc.Filters) > maxImportFilters {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("a filter file can hold at most %d filters", maxImportFilters), "BAD_REQUEST")
		return doc, false
	}
	return doc, true
}

// filterResolver turns the filters of an export document into params of
// new filters of the user's accounts.
type filterResolver struct {
	h        *FilterHandler
	userID   string
	accounts []db.Account
	// forced, if set, takes every filter (account_id parameter).
	forced    *db.Account
	mailboxes map[string][]db.Mailbox // by account ID
}

// newFilterResolver loads the user's accounts and the account_id
// parameter, writing the error response if that fails.
func (h *FilterHandler) newFilterResolver(w http.ResponseWriter, r *http.Request, userID string) (*filterResolver, bool) {
	accounts, err := h.db.ListAccounts(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return nil, false
	}
	resolver := &filterResolver{h: h, userID: userID, accounts: accounts, mailboxes: map[string][]db.Mailbox{}}
	if id := r.URL.Query().Get("account_id"); id != "" {
		i := slices.IndexFunc(accounts, func(a db.Account) bool { return a.ID == id })
		if i < 0 {
			writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
			return nil, false
		}
		resolver.forced = &accounts[i]
	}
	return resolver, true
}

// resolve returns the checked params of the new filter for f, the filter
// at index i of the document, or why it cannot be one. checkCycle is
// passed on to checkFilterParams. err is set only for internal errors.
func (fr *filterResolver) resolve(ctx context.Context, i int, f exportedFilter, checkCycle bool) (db.FilterParams, *filterIssue, error) {
	issue := func(path, message, code string) *filterIssue {
		return &filterIssue{Index: i, Name: f.Name, Path: path, Error: message, Code: code}
	}
	if f.TargetMailbox == "" {
		return db.FilterParams{}, issue("target_mailbox", "the filter has no target folder", "BAD_REQUEST"), nil
	}
	acc, ok := importAccount(fr.accounts, f.Account)
	if fr.forced != nil {
		acc, ok = *fr.forced, true
	}
	if !ok {
		return db.FilterParams{}, issue("account",
			"no matching account for "+cmp.Or(f.Account.EmailAddress, f.Account.Username, "(unknown)"), "ACCOUNT_NOT_FOUND"), nil
	}
	mailboxes, ok := fr.mailboxes[acc.ID]
	if !ok {
		var err error
		if mailboxes, err = fr.h.db.ListMailboxes(ctx, acc.ID); err != nil {
			return db.FilterParams{}, nil, err
		}
		fr.mailboxes[acc.ID] = mailboxes
	}
	req, missing, path := importFilterParams(f, acc.ID, mailboxes)
	if missing != "" {
		return db.FilterParams{}, issue(path, "folder "+missing+" not found in account "+acc.FromAddress(), "MAILBOX_NOT_FOUND"), nil
	}
	if perr := fr.h.checkFilterParams(ctx, fr.userID, "", &req, checkCycle); perr != nil {
		if perr.status == http.StatusInternalServerError {
			return db.FilterParams{}, nil, fmt.Errorf("check filter: %s", perr.message)
		}
		return db.FilterParams{}, issue("", perr.message, perr.code), nil
	}
	return req, nil, nil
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
// the first folder name that has no mailbox and the path of its field.
func importFilterParams(f exportedFilter, accountID string, mailboxes []db.Mailbox) (db.FilterParams, string, string) {
	req := db.FilterParams{
		AccountID: accountID,
		Name:      f.Name,
		Enabled:   f.Enabled,
		MatchMode: f.MatchMode,
	}
	id, ok := mailboxIDByName(mailboxes, f.TargetMailbox)
	if !ok {
		return req, f.TargetMailbox, "target_mailbox"
	}
	req.TargetMailboxID = id
	for i, c := range f.Conditions {
		value := c.Value
		if strings.EqualFold(strings.TrimSpace(c.Field), "mailbox") {
			id, ok := mailboxIDByName(mailboxes, c.Value)
			if !ok {
				return req, c.Value, fmt.Sprintf("conditions[%d].value", i)
			}
			value = id
		}
		req.Conditions = append(req.Conditions, db.FilterCondition{Field: c.Field, HeaderName: c.HeaderName, Operator: c.Operator, Value: value})
	}
	return req, "", ""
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
	h.manager.RefreshFilterSources(userID)
	return filter, nil
}
