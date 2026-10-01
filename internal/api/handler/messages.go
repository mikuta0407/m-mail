package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	mimepkg "github.com/mikuta0407/m-mail/internal/mime"
	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"

	imap "github.com/emersion/go-imap/v2"
)

type MessageHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
	manager  *imappkg.AccountManager
	broker   *notify.Broker
}

func NewMessageHandler(database *db.DB, sessions *auth.SessionStore, manager *imappkg.AccountManager, broker *notify.Broker) *MessageHandler {
	return &MessageHandler{db: database, sessions: sessions, manager: manager, broker: broker}
}

// addressInfo is the JSON shape used in API responses.
type addressInfo struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

type messageListResponse struct {
	Messages []imappkg.MessageHeader `json:"messages"`
	Total    int                     `json:"total"`
	Page     int                     `json:"page"`
	PageSize int                     `json:"page_size"`
}

type messageDetailResponse struct {
	UID         uint32               `json:"uid"`
	Flags       []string             `json:"flags"`
	Subject     string               `json:"subject"`
	From        []addressInfo        `json:"from"`
	To          []addressInfo        `json:"to"`
	CC          []addressInfo        `json:"cc"`
	ReplyTo     []addressInfo        `json:"reply_to"`
	Date        time.Time            `json:"date"`
	TextBody    string               `json:"text_body,omitempty"`
	HTMLBody    string               `json:"html_body,omitempty"`
	Attachments []mimepkg.PartInfo   `json:"attachments"`
	Inlines     []mimepkg.InlineInfo `json:"inlines"`
	// Threading headers as space-separated "<id>" tokens ("" if absent).
	MessageID  string `json:"message_id"`
	InReplyTo  string `json:"in_reply_to"`
	References string `json:"references"`
}

// GET /api/mailboxes/:mailboxID/messages
func (h *MessageHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	sortField := r.URL.Query().Get("sort")
	sortDir := r.URL.Query().Get("dir")
	const pageSize = 50

	headers, total, err := imappkg.FetchHeaders(r.Context(), client, mailbox.Name, page, pageSize, sortField, sortDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "fetch failed: "+err.Error(), "FETCH_ERROR")
		return
	}

	// Update cached unread count so the sidebar badge stays current.
	if unseen, err := imappkg.FetchUnseenCount(r.Context(), client, mailbox.Name); err == nil {
		_ = h.db.UpdateUnreadCount(r.Context(), mailboxID, unseen)
	}

	writeJSON(w, http.StatusOK, messageListResponse{
		Messages: headers,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
	})
}

// GET /api/mailboxes/:mailboxID/messages/:uid
func (h *MessageHandler) Get(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")
	uidStr := chi.URLParam(r, "uid")

	uid, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid uid", "BAD_REQUEST")
		return
	}

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	raw, flags, err := imappkg.FetchRaw(r.Context(), client, mailbox.Name, uint32(uid))
	if err != nil {
		writeError(w, http.StatusNotFound, "message not found", "NOT_FOUND")
		return
	}

	parsed, err := mimepkg.Parse(raw)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "parse failed", "PARSE_ERROR")
		return
	}

	// Sanitize HTML body
	if parsed.HTMLBody != "" {
		parsed.HTMLBody = mimepkg.SanitizeHTML(parsed.HTMLBody)
	}

	resp := messageDetailResponse{
		UID:         uint32(uid),
		Flags:       flags,
		Subject:     parsed.Subject,
		From:        toAddressInfos(parsed.From),
		To:          toAddressInfos(parsed.To),
		CC:          toAddressInfos(parsed.CC),
		ReplyTo:     toAddressInfos(parsed.ReplyTo),
		Date:        parsed.Date,
		TextBody:    parsed.TextBody,
		HTMLBody:    parsed.HTMLBody,
		Attachments: parsed.Attachments,
		Inlines:     parsed.Inlines,
		MessageID:   parsed.MessageID,
		InReplyTo:   parsed.InReplyTo,
		References:  parsed.References,
	}
	if resp.Flags == nil {
		resp.Flags = []string{}
	}
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/mailboxes/:mailboxID/messages/:uid/attachments/:partID
func (h *MessageHandler) AttachmentGet(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")
	uidStr := chi.URLParam(r, "uid")
	partID := chi.URLParam(r, "partID")

	uid, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid uid", "BAD_REQUEST")
		return
	}

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	raw, err := imappkg.FetchPartRaw(r.Context(), client, mailbox.Name, uint32(uid))
	if err != nil {
		writeError(w, http.StatusNotFound, "message not found", "NOT_FOUND")
		return
	}

	data, _, err := mimepkg.GetPart(raw, partID)
	if err != nil {
		writeError(w, http.StatusNotFound, "part not found", "NOT_FOUND")
		return
	}

	// Derive filename from parsed attachment metadata
	filename := "attachment"
	parsed, parseErr := mimepkg.Parse(raw)
	if parseErr == nil {
		for _, att := range parsed.Attachments {
			if att.PartID == partID && att.Filename != "" {
				filename = mimepkg.SanitizeFilename(att.Filename)
				break
			}
		}
	}

	// Force safe Content-Type and prevent MIME sniffing
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// GET /api/mailboxes/:mailboxID/messages/:uid/inline/:cid
func (h *MessageHandler) InlineGet(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")
	uidStr := chi.URLParam(r, "uid")
	// chi matches on the raw (escaped) path when one exists, so the param can
	// still be percent-encoded — e.g. "@", present in nearly every CID.
	cid, err := url.PathUnescape(chi.URLParam(r, "cid"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid cid", "BAD_REQUEST")
		return
	}

	uid, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid uid", "BAD_REQUEST")
		return
	}

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	raw, err := imappkg.FetchPartRaw(r.Context(), client, mailbox.Name, uint32(uid))
	if err != nil {
		writeError(w, http.StatusNotFound, "message not found", "NOT_FOUND")
		return
	}

	data, ct, err := mimepkg.GetPartByCID(raw, cid)
	if err != nil {
		writeError(w, http.StatusNotFound, "inline not found", "NOT_FOUND")
		return
	}

	// Only serve safe raster image types inline.
	// image/svg+xml is explicitly excluded: SVG can contain JavaScript and
	// would execute in the same origin, enabling XSS.
	safeInlineTypes := map[string]bool{
		"image/jpeg": true,
		"image/jpg":  true,
		"image/png":  true,
		"image/gif":  true,
		"image/webp": true,
		"image/bmp":  true,
	}
	// Strip charset/parameter suffix before lookup
	baseCT := strings.ToLower(strings.SplitN(ct, ";", 2)[0])
	baseCT = strings.TrimSpace(baseCT)
	if !safeInlineTypes[baseCT] {
		writeError(w, http.StatusNotFound, "inline not found", "NOT_FOUND")
		return
	}

	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// POST /api/mailboxes/:mailboxID/messages/:uid/move
func (h *MessageHandler) Move(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")
	uidStr := chi.URLParam(r, "uid")

	uid, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid uid", "BAD_REQUEST")
		return
	}

	var req struct {
		TargetMailboxID string `json:"target_mailbox_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.TargetMailboxID == "" {
		writeError(w, http.StatusBadRequest, "target_mailbox_id required", "BAD_REQUEST")
		return
	}

	srcMailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	dstMailbox, err := h.db.GetMailboxByID(r.Context(), req.TargetMailboxID)
	if err != nil {
		writeError(w, http.StatusNotFound, "target mailbox not found", "NOT_FOUND")
		return
	}

	// Ensure destination belongs to the same account as source (prevents cross-user moves)
	if dstMailbox.AccountID != srcMailbox.AccountID {
		writeError(w, http.StatusForbidden, "target mailbox not found", "NOT_FOUND")
		return
	}

	if err := imappkg.MoveMessage(r.Context(), client, srcMailbox.Name, dstMailbox.Name, uint32(uid)); err != nil {
		writeError(w, http.StatusInternalServerError, "move failed: "+err.Error(), "MOVE_ERROR")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// POST /api/mailboxes/:mailboxID/sync
func (h *MessageHandler) Sync(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	// Re-fetch latest headers and update unread count.
	if _, _, err := imappkg.FetchHeaders(r.Context(), client, mailbox.Name, 1, 1, "date", "desc"); err != nil {
		writeError(w, http.StatusInternalServerError, "sync failed: "+err.Error(), "SYNC_ERROR")
		return
	}
	if unseen, err := imappkg.FetchUnseenCount(r.Context(), client, mailbox.Name); err == nil {
		_ = h.db.UpdateUnreadCount(r.Context(), mailboxID, unseen)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// POST /api/mailboxes/:mailboxID/mark-all-read
func (h *MessageHandler) MarkAllRead(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	if err := imappkg.MarkAllRead(r.Context(), client, mailbox.Name); err != nil {
		writeError(w, http.StatusInternalServerError, "mark all read failed: "+err.Error(), "MARK_ALL_READ_ERROR")
		return
	}

	// unread count is now 0 — persist immediately so the sidebar badge clears.
	_ = h.db.UpdateUnreadCount(r.Context(), mailboxID, 0)

	w.WriteHeader(http.StatusNoContent)
}

// GET /api/mailboxes/:mailboxID/messages/:uid/raw
// Returns the raw RFC822 message. Used for eml download and source view.
func (h *MessageHandler) RawGet(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")
	uidStr := chi.URLParam(r, "uid")

	uid, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid uid", "BAD_REQUEST")
		return
	}

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	raw, _, err := imappkg.FetchRaw(r.Context(), client, mailbox.Name, uint32(uid))
	if err != nil {
		writeError(w, http.StatusNotFound, "message not found", "NOT_FOUND")
		return
	}

	// Build a safe filename from the subject
	filename := "message.eml"
	if parsed, parseErr := mimepkg.Parse(raw); parseErr == nil && parsed.Subject != "" {
		filename = mimepkg.SanitizeFilename(parsed.Subject) + ".eml"
	}

	// ?source=1 → serve as text/plain for in-browser source view
	if r.URL.Query().Get("source") == "1" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		w.Write(raw)
		return
	}

	w.Header().Set("Content-Type", "message/rfc822")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	w.Write(raw)
}

// PATCH /api/mailboxes/:mailboxID/messages/:uid/flags
func (h *MessageHandler) FlagsUpdate(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")
	uidStr := chi.URLParam(r, "uid")

	uid, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid uid", "BAD_REQUEST")
		return
	}

	var req struct {
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	addFlags := stringsToFlags(req.Add)
	removeFlags := stringsToFlags(req.Remove)

	currentFlags, err := imappkg.StoreAndFetchFlags(r.Context(), client, mailbox.Name, uint32(uid), addFlags, removeFlags)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "store flags failed: "+err.Error(), "STORE_ERROR")
		return
	}

	// Update cached unread count when \Seen flag changes.
	seenAdded := containsFlag(req.Add, `\Seen`)
	seenRemoved := containsFlag(req.Remove, `\Seen`)
	if seenAdded || seenRemoved {
		if unseen, err := imappkg.FetchUnseenCount(r.Context(), client, mailbox.Name); err == nil {
			_ = h.db.UpdateUnreadCount(r.Context(), mailboxID, unseen)
		}
	}

	// Publish SSE event
	h.broker.Publish(userID, notify.Event{
		Type: notify.EventFlagsUpdate,
		Data: notify.FlagsUpdatedData{
			MailboxID: mailboxID,
			UID:       uint32(uid),
			Flags:     currentFlags,
		},
	})

	writeJSON(w, http.StatusOK, map[string]any{"flags": currentFlags})
}

// resolveMailbox looks up the mailbox by ID, verifies user ownership via the account,
// and returns the IMAP client. If any step fails it writes the error response and returns ok=false.
func (h *MessageHandler) resolveMailbox(w http.ResponseWriter, r *http.Request, userID, mailboxID string) (db.Mailbox, *imappkg.Client, bool) {
	mailbox, err := h.db.GetMailboxByID(r.Context(), mailboxID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "mailbox not found", "NOT_FOUND")
			return db.Mailbox{}, nil, false
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return db.Mailbox{}, nil, false
	}

	// Verify the user owns the account this mailbox belongs to
	if _, err := h.db.GetAccount(r.Context(), userID, mailbox.AccountID); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "mailbox not found", "NOT_FOUND")
			return db.Mailbox{}, nil, false
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return db.Mailbox{}, nil, false
	}

	client := h.manager.GetOpClient(mailbox.AccountID)
	if client == nil {
		writeError(w, http.StatusServiceUnavailable, "account not connected", "ACCOUNT_NOT_CONNECTED")
		return db.Mailbox{}, nil, false
	}

	return mailbox, client, true
}

func toAddressInfos(addrs []mimepkg.Address) []addressInfo {
	out := make([]addressInfo, len(addrs))
	for i, a := range addrs {
		out[i] = addressInfo{Name: a.Name, Address: a.Address}
	}
	return out
}

func stringsToFlags(ss []string) []imap.Flag {
	flags := make([]imap.Flag, len(ss))
	for i, s := range ss {
		flags[i] = imap.Flag(s)
	}
	return flags
}

func containsFlag(ss []string, flag string) bool {
	for _, s := range ss {
		if s == flag {
			return true
		}
	}
	return false
}
