package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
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
	Messages    []imappkg.MessageHeader `json:"messages"`
	Total       int                     `json:"total"`
	Page        int                     `json:"page"`
	PageSize    int                     `json:"page_size"`
	UIDValidity uint32                  `json:"uid_validity"`
}

type messageDetailResponse struct {
	UID         uint32               `json:"uid"`
	UIDValidity uint32               `json:"uid_validity"`
	Flags       []string             `json:"flags"`
	Subject     string               `json:"subject"`
	From        []addressInfo        `json:"from"`
	To          []addressInfo        `json:"to"`
	CC          []addressInfo        `json:"cc"`
	BCC         []addressInfo        `json:"bcc"`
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

// maxListPage bounds the page parameter of message lists (50 messages a
// page): far beyond any real mailbox, and small enough that page offsets
// cannot overflow.
const maxListPage = 1 << 20

// writeMailboxError reports an IMAP error of an operation on mailbox (see
// writeMailboxError in helpers.go).
func (h *MessageHandler) writeMailboxError(w http.ResponseWriter, mailbox db.Mailbox, op string, err error) {
	writeMailboxError(w, h.manager, mailbox.AccountID, op, err)
}

// GET /api/mailboxes/:mailboxID/messages
func (h *MessageHandler) List(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxListPage {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("page must be between 1 and %d", maxListPage), "BAD_REQUEST")
			return
		}
		page = n
	}
	sortField := r.URL.Query().Get("sort")
	sortDir := r.URL.Query().Get("dir")
	const pageSize = 50

	headers, total, uidValidity, err := imappkg.FetchHeaders(r.Context(), client, mailbox.Name, page, pageSize, sortField, sortDir)
	if err != nil {
		h.writeMailboxError(w, mailbox, "list messages", err)
		return
	}

	// Update cached unread count so the sidebar badge stays current; the
	// user's clients are told when it changed (e.g. another mail client
	// read or deleted messages).
	if unseen, err := imappkg.FetchUnseenCount(r.Context(), client, mailbox.Name); err == nil && unseen != mailbox.UnreadCount {
		h.publishUnread(r.Context(), userID, mailboxID, unseen)
	}

	writeJSON(w, http.StatusOK, messageListResponse{
		Messages:    headers,
		Total:       total,
		Page:        page,
		PageSize:    pageSize,
		UIDValidity: uidValidity,
	})
}

// GET /api/mailboxes/:mailboxID/messages/:uid
func (h *MessageHandler) Get(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	uid, ok := parseUID(w, r)
	if !ok {
		return
	}
	uidValidity, ok := parseUIDValidity(w, r)
	if !ok {
		return
	}

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	fetched, err := imappkg.FetchRaw(r.Context(), client, mailbox.Name, uid, uidValidity)
	if err != nil {
		h.writeMailboxError(w, mailbox, "fetch message", err)
		return
	}

	writeMessageDetail(w, uid, fetched)
}

// writeMessageDetail responds with the parsed, sanitized message.
func writeMessageDetail(w http.ResponseWriter, uid uint32, fetched imappkg.RawMessage) {
	parsed, err := mimepkg.Parse(fetched.Raw)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "parse failed", "PARSE_ERROR")
		return
	}

	// Sanitize HTML body
	if parsed.HTMLBody != "" {
		parsed.HTMLBody = mimepkg.SanitizeHTML(parsed.HTMLBody)
	}
	// Like the list: without a usable Date header, the arrival date.
	date := parsed.Date
	if date.IsZero() {
		date = fetched.InternalDate
	}
	inlines, attachments := splitServableInlines(fetched.Raw, parsed.Inlines, parsed.Attachments)

	resp := messageDetailResponse{
		UID:         uid,
		UIDValidity: fetched.UIDValidity,
		Flags:       fetched.Flags,
		Subject:     parsed.Subject,
		From:        toAddressInfos(parsed.From),
		To:          toAddressInfos(parsed.To),
		CC:          toAddressInfos(parsed.CC),
		BCC:         toAddressInfos(parsed.BCC),
		ReplyTo:     toAddressInfos(parsed.ReplyTo),
		Date:        date,
		TextBody:    parsed.TextBody,
		HTMLBody:    parsed.HTMLBody,
		Attachments: attachments,
		Inlines:     inlines,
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
	partID := chi.URLParam(r, "partID")

	uid, ok := parseUID(w, r)
	if !ok {
		return
	}
	uidValidity, ok := parseUIDValidity(w, r)
	if !ok {
		return
	}

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	fetched, err := imappkg.FetchRaw(r.Context(), client, mailbox.Name, uid, uidValidity)
	if err != nil {
		h.writeMailboxError(w, mailbox, "fetch attachment", err)
		return
	}

	writeAttachment(w, fetched.Raw, partID)
}

// writeAttachment responds with a part of raw as a download.
func writeAttachment(w http.ResponseWriter, raw []byte, partID string) {
	part, err := mimepkg.GetPart(raw, partID)
	if err != nil {
		writeError(w, http.StatusNotFound, "part not found", "NOT_FOUND")
		return
	}
	filename := "attachment"
	if part.Filename != "" {
		filename = mimepkg.SanitizeFilename(part.Filename)
	}

	// Force safe Content-Type and prevent MIME sniffing
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mimepkg.AttachmentDisposition(filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(part.Data)))
	w.WriteHeader(http.StatusOK)
	w.Write(part.Data)
}

// GET /api/mailboxes/:mailboxID/messages/:uid/inline/:cid
func (h *MessageHandler) InlineGet(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")
	// chi matches on the raw (escaped) path when one exists, so the param can
	// still be percent-encoded — e.g. "@", present in nearly every CID.
	cid, err := url.PathUnescape(chi.URLParam(r, "cid"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid cid", "BAD_REQUEST")
		return
	}

	uid, ok := parseUID(w, r)
	if !ok {
		return
	}
	uidValidity, ok := parseUIDValidity(w, r)
	if !ok {
		return
	}

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	fetched, err := imappkg.FetchRaw(r.Context(), client, mailbox.Name, uid, uidValidity)
	if err != nil {
		h.writeMailboxError(w, mailbox, "fetch inline part", err)
		return
	}

	writeInline(w, fetched.Raw, cid)
}

// writeInline responds with the inline image cid of raw.
func writeInline(w http.ResponseWriter, raw []byte, cid string) {
	data, ct, err := mimepkg.GetPartByCID(raw, cid)
	if err != nil {
		writeError(w, http.StatusNotFound, "inline not found", "NOT_FOUND")
		return
	}
	servedCT := inlineImageType(ct, data)
	if servedCT == "" {
		writeError(w, http.StatusNotFound, "inline not found", "NOT_FOUND")
		return
	}

	w.Header().Set("Content-Type", servedCT)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// safeInlineTypes maps the raster image types served inline to the type
// they are served as (legacy aliases to the standard name).
// image/svg+xml is explicitly excluded: SVG can contain JavaScript and
// would execute in the same origin, enabling XSS.
var safeInlineTypes = map[string]string{
	"image/jpeg":     "image/jpeg",
	"image/jpg":      "image/jpeg",
	"image/pjpeg":    "image/jpeg",
	"image/png":      "image/png",
	"image/x-png":    "image/png",
	"image/gif":      "image/gif",
	"image/webp":     "image/webp",
	"image/bmp":      "image/bmp",
	"image/x-ms-bmp": "image/bmp",
}

// inlineImageType returns the Content-Type to serve an inline part of
// declared type ct with, or "" if it is not a safe raster image. Parts
// declared with another type (mailers often send application/octet-stream)
// are served if their content is one: http.DetectContentType never reports
// SVG or other scriptable types as images.
func inlineImageType(ct string, data []byte) string {
	base := strings.TrimSpace(strings.ToLower(strings.SplitN(ct, ";", 2)[0]))
	if t, ok := safeInlineTypes[base]; ok {
		return t
	}
	return safeInlineTypes[http.DetectContentType(data)]
}

// splitServableInlines moves the inline parts InlineGet would not serve
// (not a safe raster image, by type or content) to the attachments, so
// they can at least be downloaded.
func splitServableInlines(raw []byte, inlines []mimepkg.InlineInfo, attachments []mimepkg.PartInfo) ([]mimepkg.InlineInfo, []mimepkg.PartInfo) {
	kept := make([]mimepkg.InlineInfo, 0, len(inlines))
	for _, in := range inlines {
		base := strings.TrimSpace(strings.ToLower(strings.SplitN(in.ContentType, ";", 2)[0]))
		if _, ok := safeInlineTypes[base]; ok {
			kept = append(kept, in)
			continue
		}
		part, err := mimepkg.GetPart(raw, in.PartID)
		if err == nil && inlineImageType(in.ContentType, part.Data) != "" {
			kept = append(kept, in)
			continue
		}
		info := mimepkg.PartInfo{PartID: in.PartID, ContentType: in.ContentType}
		if err == nil {
			info.Filename = mimepkg.StripUnsafeRunes(part.Filename)
			info.Size = len(part.Data)
		}
		attachments = append(attachments, info)
	}
	return kept, attachments
}

// POST /api/mailboxes/:mailboxID/messages/:uid/move
func (h *MessageHandler) Move(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	uid, ok := parseUID(w, r)
	if !ok {
		return
	}
	uidValidity, ok := parseUIDValidity(w, r)
	if !ok {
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
	if dstMailbox.ID == srcMailbox.ID || dstMailbox.Name == srcMailbox.Name {
		writeError(w, http.StatusBadRequest, "the message is already in this mailbox", "SAME_MAILBOX")
		return
	}
	if !imappkg.Selectable(dstMailbox) {
		writeError(w, http.StatusBadRequest, "the target mailbox cannot hold messages", "MAILBOX_NOT_SELECTABLE")
		return
	}

	h.suppressArrival(r.Context(), client, srcMailbox, dstMailbox.ID, uid, uidValidity)
	if err := imappkg.MoveMessage(r.Context(), client, srcMailbox.Name, dstMailbox.Name, uid, uidValidity); err != nil {
		h.writeMailboxError(w, srcMailbox, "move message", err)
		return
	}
	_, _ = h.refreshUnread(r.Context(), userID, client, srcMailbox)
	_, _ = h.refreshUnread(r.Context(), userID, client, dstMailbox)
	h.publishMoved(userID, srcMailbox, dstMailbox.ID, uid)

	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/mailboxes/:mailboxID/messages/:uid[?permanent=1]
//
// Moves the message to the account's Trash. A message already in Trash (or
// in an account without one) is removed permanently, which requires
// permanent=1; without it the client gets CONFIRM_PERMANENT_DELETE so it can
// ask the user first.
func (h *MessageHandler) Delete(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	uid, ok := parseUID(w, r)
	if !ok {
		return
	}
	uidValidity, ok := parseUIDValidity(w, r)
	if !ok {
		return
	}
	permanent := r.URL.Query().Get("permanent") == "1"

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	trashName, err := imappkg.FindSpecialMailbox(r.Context(), h.db, mailbox.AccountID, `\Trash`)
	if err != nil && !errors.Is(err, imappkg.ErrSpecialMailboxNotFound) {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err == nil && trashName != mailbox.Name {
		trash, err := h.db.GetMailboxByName(r.Context(), mailbox.AccountID, trashName)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		h.suppressArrival(r.Context(), client, mailbox, trash.ID, uid, uidValidity)
		if err := imappkg.MoveMessage(r.Context(), client, mailbox.Name, trash.Name, uid, uidValidity); err != nil {
			h.writeMailboxError(w, mailbox, "move message to trash", err)
			return
		}
		_, _ = h.refreshUnread(r.Context(), userID, client, mailbox)
		_, _ = h.refreshUnread(r.Context(), userID, client, trash)
		h.publishMoved(userID, mailbox, trash.ID, uid)
		writeJSON(w, http.StatusOK, map[string]string{"result": "trashed", "target_mailbox_id": trash.ID})
		return
	}

	if !permanent {
		writeError(w, http.StatusConflict, "the message will be deleted permanently", "CONFIRM_PERMANENT_DELETE")
		return
	}
	// STORE/EXPUNGE of a missing UID succeed silently: report it as gone
	// (like a move does) instead of announcing a deletion.
	if _, err := imappkg.FetchHeader(r.Context(), client, mailbox.Name, uid, uidValidity, "Message-Id"); errors.Is(err, imappkg.ErrMessageNotFound) {
		h.writeMailboxError(w, mailbox, "delete message", err)
		return
	}
	if err := imappkg.DeleteMessage(r.Context(), client, mailbox.Name, uid, uidValidity); err != nil {
		h.writeMailboxError(w, mailbox, "delete message", err)
		return
	}
	_, _ = h.refreshUnread(r.Context(), userID, client, mailbox)
	h.publishMoved(userID, mailbox, "", uid)
	writeJSON(w, http.StatusOK, map[string]string{"result": "deleted"})
}

// suppressArrival keeps a user's own move from being announced as new mail
// in targetID (when that mailbox is watched for notifications). A message
// without a Message-ID is registered as one anonymous arrival. Best
// effort: if the header cannot be read (e.g. the message is gone, and the
// move fails anyway), nothing is registered.
func (h *MessageHandler) suppressArrival(ctx context.Context, client *imappkg.Client, source db.Mailbox, targetID string, uid, uidValidity uint32) {
	messageID, err := imappkg.FetchHeader(ctx, client, source.Name, uid, uidValidity, "Message-Id")
	if err == nil {
		// "" registers one arrival without a Message-ID.
		h.manager.SuppressNewMailNotifications(targetID, messageID)
	}
}

// publishMoved tells the user's clients (other tabs and devices) that the
// message uid left source, so they refresh their lists: moved to the
// mailbox targetID, or deleted permanently if targetID is "".
func (h *MessageHandler) publishMoved(userID string, source db.Mailbox, targetID string, uid uint32) {
	h.broker.Publish(userID, notify.Event{
		Type: notify.EventMailMoved,
		Data: notify.MailMovedData{
			AccountID:       source.AccountID,
			SourceMailboxID: source.ID,
			TargetMailboxID: targetID,
			UID:             uid,
		},
	})
}

// refreshUnread re-reads a mailbox's unread count, caches it and notifies
// the user's clients. Failures only leave the cached count stale; the
// error is returned for callers that report it.
func (h *MessageHandler) refreshUnread(ctx context.Context, userID string, client *imappkg.Client, mailbox db.Mailbox) (int, error) {
	unseen, err := imappkg.FetchUnseenCount(ctx, client, mailbox.Name)
	if err != nil {
		return 0, err
	}
	h.publishUnread(ctx, userID, mailbox.ID, unseen)
	return unseen, nil
}

// publishUnread caches a mailbox's unread count and notifies the user's
// clients.
func (h *MessageHandler) publishUnread(ctx context.Context, userID, mailboxID string, unseen int) {
	_ = h.db.UpdateUnreadCount(ctx, mailboxID, unseen)
	h.broker.Publish(userID, notify.Event{
		Type: notify.EventUnreadCount,
		Data: notify.UnreadCountData{MailboxID: mailboxID, UnreadCount: uint32(unseen)},
	})
}

// POST /api/mailboxes/:mailboxID/sync
//
// Message lists and bodies are always read live from the IMAP server, so
// the only server-side state to refresh is the cached unread count shown in
// the sidebar: it is re-read from the server, stored, and published to the
// user's clients as unread.count. Responds {"status":"ok","unread_count":n}.
func (h *MessageHandler) Sync(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	unseen, err := h.refreshUnread(r.Context(), userID, client, mailbox)
	if err != nil {
		h.writeMailboxError(w, mailbox, "sync mailbox", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "unread_count": unseen})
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
		h.writeMailboxError(w, mailbox, "mark all read", err)
		return
	}

	// Re-read the count (new mail may have arrived meanwhile); if that
	// fails, every message that existed is now seen.
	if _, err := h.refreshUnread(r.Context(), userID, client, mailbox); err != nil {
		h.publishUnread(r.Context(), userID, mailbox.ID, 0)
	}
	// Other tabs refresh the mailbox's message list. UID 0 means "every
	// message of the mailbox" (no single message is meant).
	h.broker.Publish(userID, notify.Event{
		Type: notify.EventFlagsUpdate,
		Data: notify.FlagsUpdatedData{MailboxID: mailbox.ID, UID: 0, Flags: []string{string(imap.FlagSeen)}},
	})

	w.WriteHeader(http.StatusNoContent)
}

// GET /api/mailboxes/:mailboxID/messages/:uid/raw
// Returns the raw RFC822 message. Used for eml download and source view.
func (h *MessageHandler) RawGet(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	uid, ok := parseUID(w, r)
	if !ok {
		return
	}
	uidValidity, ok := parseUIDValidity(w, r)
	if !ok {
		return
	}

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	fetched, err := imappkg.FetchRaw(r.Context(), client, mailbox.Name, uid, uidValidity)
	if err != nil {
		h.writeMailboxError(w, mailbox, "fetch raw message", err)
		return
	}
	writeRaw(w, r, fetched.Raw)
}

// writeRaw responds with the message source: as a download, or with
// ?source=1 as text.
func writeRaw(w http.ResponseWriter, r *http.Request, raw []byte) {
	// Build a safe filename from the subject (only the header is needed).
	filename := "message.eml"
	if subject := mimepkg.Subject(raw); subject != "" {
		filename = mimepkg.SanitizeFilename(subject) + ".eml"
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
	w.Header().Set("Content-Disposition", mimepkg.AttachmentDisposition(filename))
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	w.Write(raw)
}

// PATCH /api/mailboxes/:mailboxID/messages/:uid/flags
func (h *MessageHandler) FlagsUpdate(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	uid, ok := parseUID(w, r)
	if !ok {
		return
	}
	uidValidity, ok := parseUIDValidity(w, r)
	if !ok {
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
	if len(req.Add)+len(req.Remove) > maxFlagsPerRequest {
		writeError(w, http.StatusBadRequest, "too many flags", "BAD_REQUEST")
		return
	}
	for _, f := range append(slices.Clone(req.Add), req.Remove...) {
		if !validFlag(f) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid flag: %q", f), "BAD_REQUEST")
			return
		}
	}

	mailbox, client, ok := h.resolveMailbox(w, r, userID, mailboxID)
	if !ok {
		return
	}

	addFlags := stringsToFlags(req.Add)
	removeFlags := stringsToFlags(req.Remove)

	currentFlags, err := imappkg.StoreAndFetchFlags(r.Context(), client, mailbox.Name, uid, uidValidity, addFlags, removeFlags)
	if err != nil {
		h.writeMailboxError(w, mailbox, "store flags", err)
		return
	}

	// Update the cached unread count and notify clients when \Seen changes.
	if containsFlag(req.Add, `\Seen`) || containsFlag(req.Remove, `\Seen`) {
		_, _ = h.refreshUnread(r.Context(), userID, client, mailbox)
	}

	// Publish SSE event
	h.broker.Publish(userID, notify.Event{
		Type: notify.EventFlagsUpdate,
		Data: notify.FlagsUpdatedData{
			MailboxID: mailboxID,
			UID:       uid,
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

// containsFlag reports whether ss has flag (flags are case-insensitive).
func containsFlag(ss []string, flag string) bool {
	for _, s := range ss {
		if strings.EqualFold(s, flag) {
			return true
		}
	}
	return false
}
