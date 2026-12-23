package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/searchindex"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

const (
	// recentSearchBudget bounds the IMAP search for mail the index does not
	// have yet: a slow mail server must not make indexed searches slow.
	recentSearchBudget = 5 * time.Second
	// maxRecentPerMailbox bounds the not yet indexed matches of a mailbox.
	maxRecentPerMailbox = 200
	// locateBudget bounds the search for a message through all mailboxes.
	locateBudget = 30 * time.Second
)

// searchIndex answers a search from the index, completed by an IMAP search
// for mail that arrived since the index was last updated. It writes the
// response unless it returns an error.
//
// The matches missing from the index come first (they are the newest), then
// those of the index. recent_incomplete is set if mail that is not indexed
// yet could not (all) be searched. Index results have the state (folder,
// flags) of the last index update.
func (h *SearchHandler) searchIndex(w http.ResponseWriter, r *http.Request, accountID string, crit imappkg.SearchCriteria, mailboxes []db.Mailbox, oneMailbox bool, offset, limit int) error {
	ctx := r.Context()
	indexCrit := toIndexCriteria(crit)
	byPath := map[string]db.Mailbox{}
	for _, mb := range mailboxes {
		byPath[mailboxPath(mb)] = mb
	}
	if oneMailbox {
		indexCrit.Folder = mailboxPath(mailboxes[0])
	}

	status, err := h.Index.Status(ctx)
	if err != nil {
		return err
	}
	recent, complete := h.searchRecent(ctx, accountID, crit, mailboxes, status.Newest)

	// Drop what the index finds itself. Comparing with its matches (rather
	// than with everything it has) keeps messages it finds elsewhere or not
	// at all, e.g. those moved since into the searched folder.
	var ids []string
	for _, hit := range recent {
		if hit.messageID != "" {
			ids = append(ids, hit.messageID)
		}
	}
	matched, err := h.Index.Match(ctx, indexCrit, ids)
	if err != nil {
		return err
	}
	recent = slices.DeleteFunc(recent, func(hit recentHit) bool { return matched[hit.messageID] })
	sort.SliceStable(recent, func(i, j int) bool { return recent[i].item.Date.After(recent[j].item.Date) })

	results := []searchResultItem{}
	for _, hit := range recent[min(offset, len(recent)):min(offset+limit, len(recent))] {
		results = append(results, hit.item)
	}
	// Also asked when the page is full already, for the total.
	found, err := h.Index.Search(ctx, searchindex.SearchRequest{
		Criteria: indexCrit,
		Offset:   max(offset-len(recent), 0),
		Limit:    max(limit-len(results), 1),
	})
	if err != nil {
		return err
	}
	for _, m := range found.Messages {
		if len(results) == limit {
			break
		}
		results = append(results, indexResultItem(accountID, m, byPath, indexCrit.Folder))
	}

	total := len(recent) + found.Total
	writeJSON(w, http.StatusOK, map[string]any{
		"results": results,
		"total":   total,
		"offset":  offset,
		"limit":   limit,
		// Not len(results): messages can vanish from the index meanwhile.
		"has_more":          offset+limit < total && offset+limit <= maxSearchOffset,
		"partial":           false,
		"failed_mailboxes":  []string{},
		"backend":           "index",
		"index_unavailable": false,
		"recent_incomplete": !complete,
	})
	return nil
}

type recentHit struct {
	item      searchResultItem
	messageID string
}

// searchRecent searches mailboxes with IMAP for mail that arrived since the
// newest indexed message (Unix time). complete is false if some of it could
// not be searched.
func (h *SearchHandler) searchRecent(ctx context.Context, accountID string, crit imappkg.SearchCriteria, mailboxes []db.Mailbox, newest int64) (hits []recentHit, complete bool) {
	client := h.manager.GetOpClient(accountID)
	if client == nil || newest == 0 {
		return nil, false
	}
	// A day earlier: IMAP compares dates in the server's time zone, and
	// senders' clocks may be ahead.
	crit.ArrivedSince = time.Unix(newest, 0).UTC().AddDate(0, 0, -1)

	ctx, cancel := context.WithTimeout(ctx, recentSearchBudget)
	defer cancel()
	type result struct {
		hits []recentHit
		ok   bool
	}
	// Unblocked by the buffer if nobody listens any more: a running IMAP
	// command is not interrupted by the context.
	ch := make(chan result, len(mailboxes))
	go func() {
		for _, mb := range mailboxes {
			if ctx.Err() != nil {
				return
			}
			headers, total, uidValidity, err := imappkg.SearchMessages(ctx, client, mb.Name, crit, imappkg.SearchOptions{Limit: maxRecentPerMailbox})
			if err != nil {
				slog.Warn("search for recent mail failed in mailbox", "account", accountID, "mailbox", mb.Name, "error", err)
				if imappkg.IsMailboxGone(err) {
					h.manager.RequestResync(accountID)
				}
			}
			res := result{ok: err == nil && total <= maxRecentPerMailbox}
			for _, hd := range headers {
				res.hits = append(res.hits, recentHit{
					item: searchResultItem{
						MailboxID: mb.ID, MailboxName: mb.Name, AccountID: accountID,
						UID: hd.UID, UIDValidity: uidValidity,
						Subject: hd.Subject, From: hd.From, To: hd.To, Date: hd.Date,
						Flags: hd.Flags, Size: hd.Size, Seen: hd.Seen,
					},
					messageID: hd.MessageID,
				})
			}
			ch <- res
		}
	}()
	complete = true
	for range mailboxes {
		select {
		case res := <-ch:
			hits = append(hits, res.hits...)
			complete = complete && res.ok
		case <-ctx.Done():
			return hits, false
		}
	}
	return hits, complete
}

func toIndexCriteria(crit imappkg.SearchCriteria) searchindex.Criteria {
	out := searchindex.Criteria{
		Text:    imappkg.SearchTerms(crit.Query),
		From:    imappkg.SearchTerms(crit.From),
		To:      imappkg.SearchTerms(crit.To),
		Subject: imappkg.SearchTerms(crit.Subject),
	}
	// Since and Before are calendar dates of the reader's time zone.
	unix := func(day time.Time) *int64 {
		if day.IsZero() {
			return nil
		}
		loc := crit.Location
		if loc == nil {
			loc = time.UTC
		}
		t := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc).Unix()
		return &t
	}
	out.Since, out.Before = unix(crit.Since), unix(crit.Before)
	return out
}

// mailboxPath is the path of a mailbox in the index: its name with "/"
// between the levels, as mbsync writes folders with "SubFolders Verbatim".
func mailboxPath(mb db.Mailbox) string {
	if mb.Delimiter == "" || mb.Delimiter == "/" {
		return mb.Name
	}
	return strings.ReplaceAll(mb.Name, mb.Delimiter, "/")
}

// indexResultItem converts a message of the index. Of several copies, the
// one in the searched folder, else in a mailbox of the account, is shown.
func indexResultItem(accountID string, m searchindex.Message, byPath map[string]db.Mailbox, folder string) searchResultItem {
	item := searchResultItem{
		AccountID: accountID,
		MessageID: m.ID,
		Subject:   m.Subject,
		From:      parseIndexAddresses(m.From),
		To:        parseIndexAddresses(m.To),
		Date:      time.Unix(m.Timestamp, 0).UTC(),
		Flags:     []string{},
		Size:      m.Size,
	}
	if len(m.Folders) > 0 {
		item.MailboxName = m.Folders[0].Path
	}
	for _, f := range m.Folders {
		mb, ok := byPath[f.Path]
		if !f.IMAP || !ok {
			continue
		}
		if item.MailboxID == "" || f.Path == folder {
			item.MailboxID, item.MailboxName = mb.ID, mb.Name
		}
	}
	if !slices.Contains(m.Tags, "unread") {
		item.Seen = true
		item.Flags = append(item.Flags, `\Seen`)
	}
	for _, tf := range [][2]string{{"flagged", `\Flagged`}, {"replied", `\Answered`}, {"draft", `\Draft`}} {
		if slices.Contains(m.Tags, tf[0]) {
			item.Flags = append(item.Flags, tf[1])
		}
	}
	return item
}

// parseIndexAddresses parses an address header the index has decoded. One
// that is not valid is kept as a display name.
func parseIndexAddresses(s string) []imappkg.Address {
	out := []imappkg.Address{}
	if strings.TrimSpace(s) == "" {
		return out
	}
	addrs, err := mail.ParseAddressList(s)
	if err == nil {
		for _, a := range addrs {
			out = append(out, imappkg.Address{Name: a.Name, Address: a.Address})
		}
		return out
	}
	// Decoding leaves names with special characters unquoted.
	if name, rest, ok := strings.Cut(s, "<"); ok {
		if addr, tail, ok := strings.Cut(rest, ">"); ok && strings.TrimSpace(tail) == "" {
			return append(out, imappkg.Address{Name: strings.Trim(strings.TrimSpace(name), `"`), Address: strings.TrimSpace(addr)})
		}
	}
	return append(out, imappkg.Address{Name: s})
}

// indexedAccount checks the account_id and message_id parameters of the
// /api/search/message endpoints: the user must own the account and the
// index serve it.
func (h *SearchHandler) indexedAccount(w http.ResponseWriter, r *http.Request) (accountID, messageID string, ok bool) {
	userID, _ := h.sessions.GetUserID(r)
	accountID = r.URL.Query().Get("account_id")
	messageID = r.URL.Query().Get("message_id")
	if !searchindex.ValidMessageID(messageID) {
		writeError(w, http.StatusBadRequest, "invalid message_id", "BAD_REQUEST")
		return "", "", false
	}
	if _, err := h.db.GetAccount(r.Context(), userID, accountID); err != nil || !h.Index.Serves(accountID) {
		if err != nil && !errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return "", "", false
		}
		writeError(w, http.StatusNotFound, "message not found", "NOT_FOUND")
		return "", "", false
	}
	return accountID, messageID, true
}

func (h *SearchHandler) indexedRaw(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	accountID, messageID, ok := h.indexedAccount(w, r)
	if !ok {
		return nil, false
	}
	raw, err := h.Index.Raw(r.Context(), messageID, imappkg.MaxMessageSize)
	switch {
	case err == nil:
		return raw, true
	case errors.Is(err, searchindex.ErrNotFound):
		writeIMAPError(w, "fetch indexed message", imappkg.ErrMessageNotFound)
	case errors.Is(err, searchindex.ErrTooLarge):
		writeIMAPError(w, "fetch indexed message", imappkg.ErrMessageTooLarge)
	default:
		slog.Warn("search index failed", "account", accountID, "error", err)
		writeError(w, http.StatusBadGateway, "the search index could not be reached", "INDEX_ERROR")
	}
	return nil, false
}

// IndexedGet handles GET /api/search/message?account_id=&message_id=: the
// copy of a message the index has, in the form of the message detail with
// uid 0 and no flags.
func (h *SearchHandler) IndexedGet(w http.ResponseWriter, r *http.Request) {
	if raw, ok := h.indexedRaw(w, r); ok {
		writeMessageDetail(w, 0, imappkg.RawMessage{Raw: raw})
	}
}

// IndexedRaw handles GET /api/search/message/raw (see MessageHandler.RawGet).
func (h *SearchHandler) IndexedRaw(w http.ResponseWriter, r *http.Request) {
	if raw, ok := h.indexedRaw(w, r); ok {
		writeRaw(w, r, raw)
	}
}

// IndexedAttachment handles GET /api/search/message/attachments/:partID.
func (h *SearchHandler) IndexedAttachment(w http.ResponseWriter, r *http.Request) {
	if raw, ok := h.indexedRaw(w, r); ok {
		writeAttachment(w, raw, chi.URLParam(r, "partID"))
	}
}

// IndexedInline handles GET /api/search/message/inline/:cid.
func (h *SearchHandler) IndexedInline(w http.ResponseWriter, r *http.Request) {
	cid, err := url.PathUnescape(chi.URLParam(r, "cid"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid cid", "BAD_REQUEST")
		return
	}
	if raw, ok := h.indexedRaw(w, r); ok {
		writeInline(w, raw, cid)
	}
}

// IndexedLocation handles GET /api/search/message/location?account_id=&message_id=[&mailbox_id=]:
// where the message is on the mail server now, by its Message-ID (UIDs in
// synced Maildirs are not the server's). mailbox_id is looked at first.
//
// status is "found" (with mailbox_id, uid, uid_validity and flags),
// "missing" if no mailbox has the message, or "unknown" if not all could be
// searched.
func (h *SearchHandler) IndexedLocation(w http.ResponseWriter, r *http.Request) {
	accountID, messageID, ok := h.indexedAccount(w, r)
	if !ok {
		return
	}
	mailboxes, err := h.db.ListMailboxes(r.Context(), accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	client := h.manager.GetOpClient(accountID)
	if client == nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "unknown"})
		return
	}
	hint := r.URL.Query().Get("mailbox_id")
	sort.SliceStable(mailboxes, func(i, j int) bool { return mailboxes[i].ID == hint && mailboxes[j].ID != hint })

	ctx, cancel := context.WithTimeout(r.Context(), locateBudget)
	defer cancel()
	status := "missing"
	for _, mb := range mailboxes {
		if !imappkg.Selectable(mb) {
			continue
		}
		loc, err := imappkg.LocateMessageID(ctx, client, mb.Name, messageID)
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, map[string]any{
				"status":     "found",
				"mailbox_id": mb.ID, "uid": loc.UID, "uid_validity": loc.UIDValidity, "flags": loc.Flags,
			})
			return
		case errors.Is(err, imappkg.ErrMessageNotFound):
			continue
		case ctx.Err() != nil:
			writeJSON(w, http.StatusOK, map[string]any{"status": "unknown"})
			return
		}
		slog.Warn("looking for an indexed message failed in mailbox", "account", accountID, "mailbox", mb.Name, "error", err)
		if imappkg.IsMailboxGone(err) {
			h.manager.RequestResync(accountID)
			continue
		}
		status = "unknown"
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": status})
}
