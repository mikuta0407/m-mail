package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-message/mail"
	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/searchindex"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type SendHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
	manager  *imappkg.AccountManager
	// Index, if set, is a source of messages to forward (see fetchSource).
	Index *searchindex.Client
}

func NewSendHandler(database *db.DB, sessions *auth.SessionStore, manager *imappkg.AccountManager) *SendHandler {
	return &SendHandler{db: database, sessions: sessions, manager: manager}
}

type sendRequest struct {
	AccountID      string   `json:"account_id"`
	To             []string `json:"to"`
	CC             []string `json:"cc"`
	BCC            []string `json:"bcc"`
	Subject        string   `json:"subject"`
	BodyText       string   `json:"body_text"`
	BodyHTML       string   `json:"body_html"`
	InReplyTo      string   `json:"in_reply_to"`
	References     string   `json:"references"`
	DraftMailboxID string   `json:"draft_mailbox_id"`
	DraftUID       uint32   `json:"draft_uid"`
	// DraftUIDValidity is the UIDVALIDITY DraftUID belongs to (0 = unknown).
	DraftUIDValidity uint32 `json:"draft_uid_validity"`
	// DraftMessageID identifies the draft when its UID is unknown
	// (DraftUID 0; see DraftCreate).
	DraftMessageID string `json:"draft_message_id"`
	// The message this one replies to or forwards (optional): it is flagged
	// \Answered ("reply") or $Forwarded ("forward") once delivered. Without
	// it, the one recorded in the draft (OriginalHeader) is used.
	OriginalMailboxID   string `json:"original_mailbox_id"`
	OriginalUID         uint32 `json:"original_uid"`
	OriginalUIDValidity uint32 `json:"original_uid_validity"`
	OriginalAction      string `json:"original_action"`
	// SourceDraft is another copy of the draft (optional), e.g. one that
	// was refused as draft_mailbox_id (not in Drafts) or left in the
	// previous From account: without original_*, the original is read from
	// it. It is not deleted.
	SourceDraft *draftSource `json:"source_draft"`
	// AttachmentIDs are files uploaded to /api/attachments.
	AttachmentIDs []string `json:"attachment_ids"`
}

// draftSource names an earlier copy of a draft by UID, or by Message-ID if
// the UID is unknown (UID 0).
type draftSource struct {
	MailboxID   string `json:"mailbox_id"`
	UID         uint32 `json:"uid"`
	UIDValidity uint32 `json:"uid_validity"`
	MessageID   string `json:"message_id"`
}

type draftRequest struct {
	AccountID  string   `json:"account_id"`
	To         []string `json:"to"`
	CC         []string `json:"cc"`
	BCC        []string `json:"bcc"`
	Subject    string   `json:"subject"`
	BodyText   string   `json:"body_text"`
	BodyHTML   string   `json:"body_html"`
	InReplyTo  string   `json:"in_reply_to"`
	References string   `json:"references"`
	// The message the draft replies to or forwards (optional), recorded in
	// the draft (OriginalHeader) so sending it later flags that message.
	// Without it, an updated draft keeps the one of its previous version,
	// and a new draft takes the one of SourceDraft.
	OriginalMailboxID   string `json:"original_mailbox_id"`
	OriginalUID         uint32 `json:"original_uid"`
	OriginalUIDValidity uint32 `json:"original_uid_validity"`
	OriginalAction      string `json:"original_action"`
	// SourceDraft is the copy a new draft replaces (optional): e.g. the one
	// in the previous From account, or one that could not be updated.
	SourceDraft *draftSource `json:"source_draft"`
	// AttachmentIDs are files uploaded to /api/attachments.
	AttachmentIDs []string `json:"attachment_ids"`
}

// POST /api/send
func (h *SendHandler) SendMessage(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)

	var req sendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if len(req.To) == 0 || req.Subject == "" {
		writeError(w, http.StatusBadRequest, "to and subject are required", "BAD_REQUEST")
		return
	}

	rcpt, err := parseRecipients(req.To, req.CC, req.BCC, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	if len(rcpt.To) == 0 {
		writeError(w, http.StatusBadRequest, "to and subject are required", "BAD_REQUEST")
		return
	}

	action, ok := normalizeOriginalAction(req.OriginalAction)
	if !ok {
		writeError(w, http.StatusBadRequest, `original_action must be "reply" or "forward"`, "BAD_REQUEST")
		return
	}

	account, err := h.db.GetAccount(r.Context(), userID, req.AccountID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	attachments, ok := h.loadAttachments(w, r.Context(), userID, req.AttachmentIDs)
	if !ok {
		return
	}
	msg, err := composeMIME(account, rcpt, req.Subject, req.BodyText, req.BodyHTML, req.InReplyTo, req.References, attachments)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build message", "INTERNAL_ERROR")
		return
	}

	// The draft is deleted by the outbox worker only after the message has
	// actually been delivered (and its Sent copy stored), so a failed send
	// never loses it. A draft reference outside the Drafts mailbox is
	// refused: the client then sends without it.
	var draftMailboxID, draftMessageID string
	draftUID, draftUIDValidity := req.DraftUID, req.DraftUIDValidity
	if req.DraftMailboxID != "" && (req.DraftUID > 0 || req.DraftMessageID != "") {
		if !h.isDraftsMailbox(r.Context(), account.ID, req.DraftMailboxID) {
			writeError(w, http.StatusBadRequest, "the draft is not in the Drafts mailbox", "NOT_DRAFTS_MAILBOX")
			return
		}
		draftMailboxID = req.DraftMailboxID
		if draftUID == 0 {
			draftUID, draftUIDValidity = h.findDraftByMessageID(r.Context(), account.ID, draftMailboxID, req.DraftMessageID)
			if draftUID == 0 {
				// Not found yet (e.g. the server indexes new messages
				// late): the outbox worker looks it up again by
				// Message-ID when it deletes the draft.
				draftMessageID = req.DraftMessageID
			}
		}
	}

	// Flagging the original is best effort: one that is not the user's is
	// ignored rather than failing the send.
	reqOriginal := db.OutboxOriginal{
		MailboxID: req.OriginalMailboxID, UID: req.OriginalUID, UIDValidity: req.OriginalUIDValidity, Action: action,
	}
	original := h.checkOriginal(r.Context(), userID, reqOriginal)
	if action == "" && req.OriginalMailboxID == "" {
		// A reply / forward resumed from a draft: the draft recorded it.
		if draftMailboxID != "" {
			original = h.checkOriginal(r.Context(), userID,
				h.draftOriginal(r.Context(), account.ID, draftMailboxID, draftUID, draftUIDValidity))
		}
		if original.MailboxID == "" {
			original = h.sourceOriginal(r.Context(), userID, req.SourceDraft)
		}
	}

	// Deliver the copy without the Bcc header (otherwise every recipient
	// would see the Bcc list); keep the full copy for the Sent folder.
	item, err := h.db.CreateOutbox(r.Context(), db.CreateOutboxParams{
		AccountID:        req.AccountID,
		MimeRaw:          msg.Deliver,
		SentMimeRaw:      msg.Full,
		ToAddrs:          rcpt.envelope(),
		Subject:          req.Subject,
		DraftMailboxID:   draftMailboxID,
		DraftUID:         draftUID,
		DraftUIDValidity: draftUIDValidity,
		DraftMessageID:   draftMessageID,
		Original:         original,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// The outbox has its own copy of the files.
	if err := h.db.DeleteAttachments(r.Context(), userID, req.AttachmentIDs); err != nil {
		slog.Warn("send: delete attachments failed", "error", err)
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"outbox_id": item.ID,
		"status":    item.Status,
	})
}

// normalizeOriginalAction maps original_action to an outbox action ("" if
// absent); "reply-all" counts as a reply. ok is false for anything else.
func normalizeOriginalAction(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return "", true
	case "reply", "reply-all", "reply_all", "replyall":
		return db.OriginalActionReply, true
	case "forward":
		return db.OriginalActionForward, true
	}
	return "", false
}

// checkOriginal returns o if it names a message in one of the user's
// mailboxes with a valid action, else the zero value (nothing to flag).
func (h *SendHandler) checkOriginal(ctx context.Context, userID string, o db.OutboxOriginal) db.OutboxOriginal {
	if o.Action == "" || o.MailboxID == "" || o.UID == 0 || !h.isUserMailbox(ctx, userID, o.MailboxID) {
		return db.OutboxOriginal{}
	}
	return o
}

// opClient returns the account's IMAP connection, nil if not connected.
func (h *SendHandler) opClient(accountID string) *imappkg.Client {
	if h.manager == nil {
		return nil
	}
	return h.manager.GetOpClient(accountID)
}

// findDraftByMessageID looks up the UID of a draft by its Message-ID (for a
// draft saved while the server did not report its UID). 0 if not found.
func (h *SendHandler) findDraftByMessageID(ctx context.Context, accountID, mailboxID, messageID string) (uid, uidValidity uint32) {
	client := h.opClient(accountID)
	mailbox, err := h.db.GetMailboxByID(ctx, mailboxID)
	if client == nil || err != nil {
		return 0, 0
	}
	uids, v, err := imappkg.FindByMessageID(ctx, client, mailbox.Name, messageID)
	if err != nil {
		slog.Warn("send: look up draft by Message-ID failed", "error", err)
		return 0, 0
	}
	for _, u := range uids {
		uid = max(uid, u)
	}
	return uid, v
}

// draftOriginal reads the original recorded in a draft (OriginalHeader);
// the zero value if there is none or it cannot be read. The caller must
// still check it with checkOriginal.
func (h *SendHandler) draftOriginal(ctx context.Context, accountID, mailboxID string, uid, uidValidity uint32) db.OutboxOriginal {
	client := h.opClient(accountID)
	mailbox, err := h.db.GetMailboxByID(ctx, mailboxID)
	if client == nil || err != nil || uid == 0 {
		return db.OutboxOriginal{}
	}
	v, err := imappkg.FetchHeader(ctx, client, mailbox.Name, uid, uidValidity, db.OriginalHeader)
	if err != nil {
		slog.Warn("send: read original of draft failed", "error", err)
		return db.OutboxOriginal{}
	}
	if v == "" {
		return db.OutboxOriginal{}
	}
	o, ok := db.ParseOutboxOriginal(v)
	if !ok {
		slog.Warn("send: ignoring malformed original header in draft")
		return db.OutboxOriginal{}
	}
	return o
}

// sourceOriginal reads the original recorded in src, a copy of the draft
// in one of the user's mailboxes (validated with checkOriginal); the zero
// value if there is none.
func (h *SendHandler) sourceOriginal(ctx context.Context, userID string, src *draftSource) db.OutboxOriginal {
	if src == nil || src.MailboxID == "" || (src.UID == 0 && src.MessageID == "") ||
		!h.isUserMailbox(ctx, userID, src.MailboxID) {
		return db.OutboxOriginal{}
	}
	mailbox, err := h.db.GetMailboxByID(ctx, src.MailboxID)
	if err != nil {
		return db.OutboxOriginal{}
	}
	uid, uidValidity := src.UID, src.UIDValidity
	if uid == 0 {
		uid, uidValidity = h.findDraftByMessageID(ctx, mailbox.AccountID, mailbox.ID, src.MessageID)
	}
	return h.checkOriginal(ctx, userID, h.draftOriginal(ctx, mailbox.AccountID, mailbox.ID, uid, uidValidity))
}

// requestOriginal returns the original given in a draft request (validated
// with checkOriginal), the zero value if none.
func (h *SendHandler) requestOriginal(ctx context.Context, userID string, req draftRequest) db.OutboxOriginal {
	action, ok := normalizeOriginalAction(req.OriginalAction)
	if !ok {
		return db.OutboxOriginal{}
	}
	return h.checkOriginal(ctx, userID, db.OutboxOriginal{
		MailboxID: req.OriginalMailboxID, UID: req.OriginalUID, UIDValidity: req.OriginalUIDValidity, Action: action,
	})
}

// originalHeaders returns the extra header recording o in a draft (none if
// o is zero).
func originalHeaders(o db.OutboxOriginal) []headerField {
	if o.MailboxID == "" {
		return nil
	}
	return []headerField{{Key: db.OriginalHeader, Value: o.HeaderValue()}}
}

// isUserMailbox reports whether mailboxID belongs to one of the user's
// accounts.
func (h *SendHandler) isUserMailbox(ctx context.Context, userID, mailboxID string) bool {
	mailbox, err := h.db.GetMailboxByID(ctx, mailboxID)
	if err == nil {
		_, err = h.db.GetAccount(ctx, userID, mailbox.AccountID)
	}
	if err != nil {
		slog.Warn("send: ignoring original from a mailbox not owned by the user", "mailbox", mailboxID)
		return false
	}
	return true
}

// isDraftsMailbox reports whether mailboxID is the Drafts mailbox of the
// account (which the caller has already verified belongs to the user).
// Anything else is ignored rather than deleted after sending.
func (h *SendHandler) isDraftsMailbox(ctx context.Context, accountID, mailboxID string) bool {
	mailbox, err := h.db.GetMailboxByID(ctx, mailboxID)
	if err != nil || mailbox.AccountID != accountID {
		slog.Warn("send: ignoring draft from a mailbox not owned by the account", "account", accountID, "mailbox", mailboxID)
		return false
	}
	draftsName, err := imappkg.FindSpecialMailbox(ctx, h.db, accountID, `\Drafts`)
	if err != nil || mailbox.Name != draftsName {
		slog.Warn("send: ignoring draft outside the Drafts mailbox", "account", accountID, "mailbox", mailbox.Name)
		return false
	}
	return true
}

// GET /api/outbox/:id
//
// Response: id, status (pending | sending | sent | failed), error (latest
// failure, "" if none; also set while a retry is pending), retries,
// draft_saved (after a failure, the message is in the Drafts mailbox),
// rejected_recipients (refused by the server; never null), delivered_to
// (recipients that already got it while others are being retried; never
// null), pending_recipients (still to be delivered to while pending /
// sending; never null) and post_delivery_done (the follow-up work is over:
// Sent copy stored, draft deleted, original flagged; after a failure, the
// Drafts copy saved).
func (h *SendHandler) OutboxGet(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	id := chi.URLParam(r, "id")

	item, err := h.db.GetOutboxItem(r.Context(), userID, id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	rejected := item.RejectedRecipients
	if rejected == nil {
		rejected = []string{}
	}
	pending := []string{}
	if item.Status == "pending" || item.Status == "sending" {
		pending = append(pending, item.ToAddrs...)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":                  item.ID,
		"status":              item.Status,
		"error":               item.Error,
		"retries":             item.Retries,
		"draft_saved":         item.DraftSaved,
		"rejected_recipients": rejected,
		"delivered_to":        item.DeliveredTo,
		"pending_recipients":  pending,
		"post_delivery_done":  item.FollowUpDone(),
	})
}

// POST /api/drafts
//
// Response: mailbox_id, uid, uid_validity and message_id of the stored
// draft. uid is 0 if the server stored the draft but neither reported its
// UID nor let it be found by Message-ID yet; the client then refers to the
// draft by message_id (uid 0 with ?message_id= on update / delete,
// draft_message_id when sending).
func (h *SendHandler) DraftCreate(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)

	var req draftRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}

	account, client, ok := h.resolveAccount(w, r, userID, req.AccountID)
	if !ok {
		return
	}

	// A draft re-created from another copy (resumed from Drafts, so the
	// client doesn't know the original) keeps the original of that copy.
	original := h.requestOriginal(r.Context(), userID, req)
	if original.MailboxID == "" && req.OriginalAction == "" {
		original = h.sourceOriginal(r.Context(), userID, req.SourceDraft)
	}

	attachments, ok := h.loadAttachments(w, r.Context(), userID, req.AttachmentIDs)
	if !ok {
		return
	}
	// Drafts may be incomplete: unparsable addresses are kept as typed.
	rcpt, _ := parseRecipients(req.To, req.CC, req.BCC, false)
	msg, err := composeMIME(account, rcpt, req.Subject, req.BodyText, req.BodyHTML, req.InReplyTo, req.References,
		attachments, originalHeaders(original)...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "build message failed", "INTERNAL_ERROR")
		return
	}

	draftsName, err := imappkg.FindSpecialMailbox(r.Context(), h.db, account.ID, `\Drafts`)
	if errors.Is(err, imappkg.ErrSpecialMailboxNotFound) {
		writeError(w, http.StatusConflict, "the account has no Drafts mailbox (or it has not been synced yet)", "NO_DRAFTS_MAILBOX")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	mailbox, err := h.db.GetMailboxByName(r.Context(), account.ID, draftsName)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	h.manager.SuppressNewMailNotifications(mailbox.ID, msg.MessageID)
	uid, uidValidity, err := imappkg.AppendMessage(r.Context(), client, draftsName,
		[]imap.Flag{imap.FlagDraft}, time.Now(), msg.Full)
	if err != nil {
		writeIMAPError(w, "append draft", err)
		return
	}
	writeDraftResponse(w, http.StatusCreated, mailbox.ID, uid, uidValidity, msg.MessageID)
}

// PATCH /api/drafts/:mailboxID/:uid
//
// Replaces a draft (uid 0 with ?message_id=: the draft with that
// Message-ID). Response as for POST /api/drafts.
func (h *SendHandler) DraftUpdate(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	ref, ok := parseDraftRef(w, r)
	if !ok {
		return
	}

	var req draftRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}

	mailbox, client, ok := h.resolveMailboxForDraft(w, r, userID, mailboxID)
	if !ok {
		return
	}

	account, _ := h.db.GetAccount(r.Context(), userID, mailbox.AccountID)

	oldUIDs, oldUIDValidity := h.draftUIDs(r.Context(), client, mailbox, ref)

	// A draft resumed from Drafts doesn't know what it replies to: keep the
	// original recorded in its previous version.
	original := h.requestOriginal(r.Context(), userID, req)
	if original.MailboxID == "" && req.OriginalAction == "" && len(oldUIDs) > 0 {
		original = h.checkOriginal(r.Context(), userID,
			h.draftOriginal(r.Context(), mailbox.AccountID, mailbox.ID, oldUIDs[0], oldUIDValidity))
	}

	attachments, ok := h.loadAttachments(w, r.Context(), userID, req.AttachmentIDs)
	if !ok {
		return
	}
	// Drafts may be incomplete: unparsable addresses are kept as typed.
	rcpt, _ := parseRecipients(req.To, req.CC, req.BCC, false)
	msg, err := composeMIME(account, rcpt, req.Subject, req.BodyText, req.BodyHTML, req.InReplyTo, req.References,
		attachments, originalHeaders(original)...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "build message failed", "INTERNAL_ERROR")
		return
	}

	// Append the new version before deleting the old one, so a failure
	// never leaves the user without any copy of the draft.
	h.manager.SuppressNewMailNotifications(mailbox.ID, msg.MessageID)
	newUID, uidValidity, err := imappkg.AppendMessage(r.Context(), client, mailbox.Name,
		[]imap.Flag{imap.FlagDraft}, time.Now(), msg.Full)
	if err != nil {
		writeIMAPError(w, "append draft", err)
		return
	}

	// With a changed UIDVALIDITY the old UID may name another message; the
	// delete is then refused and the stale copy is left behind.
	for _, oldUID := range oldUIDs {
		if oldUID == newUID {
			continue
		}
		if err := imappkg.DeleteMessage(r.Context(), client, mailbox.Name, oldUID, oldUIDValidity); err != nil {
			// The new draft is saved; a leftover old copy is only cosmetic.
			slog.Warn("draft: delete old version failed", "mailbox", mailboxID, "uid", oldUID, "error", err)
		}
	}

	writeDraftResponse(w, http.StatusOK, mailboxID, newUID, uidValidity, msg.MessageID)
}

// DELETE /api/drafts/:mailboxID/:uid
//
// uid 0 with ?message_id=: deletes the drafts with that Message-ID.
func (h *SendHandler) DraftDelete(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	ref, ok := parseDraftRef(w, r)
	if !ok {
		return
	}

	mailbox, client, ok := h.resolveMailboxForDraft(w, r, userID, mailboxID)
	if !ok {
		return
	}

	if ref.uid == 0 {
		uids, uidValidity := h.draftUIDs(r.Context(), client, mailbox, ref)
		for _, uid := range uids {
			if err := imappkg.DeleteMessage(r.Context(), client, mailbox.Name, uid, uidValidity); err != nil {
				writeIMAPError(w, "delete draft", err)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := imappkg.DeleteMessage(r.Context(), client, mailbox.Name, ref.uid, ref.uidValidity); err != nil {
		writeIMAPError(w, "delete draft", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// draftRef names a draft in a request path: by UID, or by Message-ID when
// the UID is unknown (path uid 0, ?message_id=).
type draftRef struct {
	uid, uidValidity uint32
	messageID        string
}

func parseDraftRef(w http.ResponseWriter, r *http.Request) (draftRef, bool) {
	if chi.URLParam(r, "uid") == "0" {
		id := strings.TrimSpace(r.URL.Query().Get("message_id"))
		if id == "" {
			writeError(w, http.StatusBadRequest, "uid 0 requires message_id", "BAD_REQUEST")
			return draftRef{}, false
		}
		return draftRef{messageID: id}, true
	}
	uid, ok := parseUID(w, r)
	if !ok {
		return draftRef{}, false
	}
	uidValidity, ok := parseUIDValidity(w, r)
	if !ok {
		return draftRef{}, false
	}
	return draftRef{uid: uid, uidValidity: uidValidity}, true
}

// draftUIDs resolves ref to UIDs in mailbox: its UID, or the UIDs of the
// messages with its Message-ID (none if they cannot be found).
func (h *SendHandler) draftUIDs(ctx context.Context, client *imappkg.Client, mailbox db.Mailbox, ref draftRef) ([]uint32, uint32) {
	if ref.uid != 0 {
		return []uint32{ref.uid}, ref.uidValidity
	}
	uids, uidValidity, err := imappkg.FindByMessageID(ctx, client, mailbox.Name, ref.messageID)
	if err != nil {
		slog.Warn("draft: look up by Message-ID failed", "mailbox", mailbox.ID, "error", err)
		return nil, 0
	}
	if len(uids) == 0 {
		slog.Warn("draft: no draft with the given Message-ID; a copy may be left behind", "mailbox", mailbox.ID)
	}
	return uids, uidValidity
}

func (h *SendHandler) resolveAccount(w http.ResponseWriter, r *http.Request, userID, accountID string) (db.Account, *imappkg.Client, bool) {
	account, err := h.db.GetAccount(r.Context(), userID, accountID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
		} else {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		}
		return db.Account{}, nil, false
	}
	client := h.manager.GetOpClient(account.ID)
	if client == nil {
		writeError(w, http.StatusServiceUnavailable, "account not connected", "ACCOUNT_NOT_CONNECTED")
		return db.Account{}, nil, false
	}
	return account, client, true
}

// resolveMailboxForDraft resolves the mailbox of a draft update/delete. It
// must be the account's Drafts mailbox: these endpoints expunge messages
// without going through Trash, which must never hit other mail.
func (h *SendHandler) resolveMailboxForDraft(w http.ResponseWriter, r *http.Request, userID, mailboxID string) (db.Mailbox, *imappkg.Client, bool) {
	mailbox, err := h.db.GetMailboxByID(r.Context(), mailboxID)
	if err != nil {
		writeError(w, http.StatusNotFound, "mailbox not found", "NOT_FOUND")
		return db.Mailbox{}, nil, false
	}
	if _, err := h.db.GetAccount(r.Context(), userID, mailbox.AccountID); err != nil {
		writeError(w, http.StatusNotFound, "not found", "NOT_FOUND")
		return db.Mailbox{}, nil, false
	}
	if !h.isDraftsMailbox(r.Context(), mailbox.AccountID, mailbox.ID) {
		writeError(w, http.StatusBadRequest, "not a Drafts mailbox", "NOT_DRAFTS_MAILBOX")
		return db.Mailbox{}, nil, false
	}
	client := h.manager.GetOpClient(mailbox.AccountID)
	if client == nil {
		writeError(w, http.StatusServiceUnavailable, "account not connected", "ACCOUNT_NOT_CONNECTED")
		return db.Mailbox{}, nil, false
	}
	return mailbox, client, true
}

// writeDraftResponse reports a stored draft. uid 0 means the server did not
// report where it was stored; the client refers to it by messageID.
func writeDraftResponse(w http.ResponseWriter, status int, mailboxID string, uid, uidValidity uint32, messageID string) {
	writeJSON(w, status, map[string]any{
		"mailbox_id":   mailboxID,
		"uid":          uid,
		"uid_validity": uidValidity,
		"message_id":   "<" + messageID + ">",
	})
}

// composedMessage holds two renderings of the same message (identical
// Message-ID and Date).
type composedMessage struct {
	Deliver   []byte // for SMTP delivery: Bcc header removed
	Full      []byte // for Sent/Drafts: Bcc header kept
	MessageID string // without angle brackets
}

// headerField is an extra header of a composed message.
type headerField struct {
	Key, Value string
}

// composeMIME builds a raw RFC822 message. extra headers are only meant for
// drafts (e.g. OriginalHeader); a message to send must not carry them.
func composeMIME(account db.Account, rcpt recipients, subject, bodyText, bodyHTML, inReplyTo, references string, attachments []db.Attachment, extra ...headerField) (composedMessage, error) {
	var h mail.Header
	h.SetDate(time.Now())
	h.SetSubject(subject)
	messageID := newMessageID(account.FromAddress())
	h.SetMessageID(messageID)
	for _, f := range extra {
		h.Set(f.Key, f.Value)
	}

	// display_name is only a UI label for the account (e.g. "Work"): without
	// a sender_name the From has no display name.
	h.SetAddressList("From", []*mail.Address{{Name: account.SenderName, Address: account.FromAddress()}})
	if len(rcpt.To) > 0 {
		h.SetAddressList("To", rcpt.To)
	}
	if len(rcpt.CC) > 0 {
		h.SetAddressList("Cc", rcpt.CC)
	}
	// Accept ids with or without angle brackets; SetMsgIDList adds them.
	parents := parseMsgIDs(inReplyTo)
	refs := parseMsgIDs(references)
	if len(parents) > 0 {
		h.SetMsgIDList("In-Reply-To", parents)
		// RFC 5322 3.6.4: References = parent's References + parent's Message-ID.
		for _, p := range parents {
			if !slices.Contains(refs, p) {
				refs = append(refs, p)
			}
		}
	}
	if len(refs) > 0 {
		h.SetMsgIDList("References", refs)
	}

	deliver, err := renderMessage(h.Copy(), bodyText, bodyHTML, attachments)
	if err != nil {
		return composedMessage{}, err
	}
	if len(rcpt.BCC) == 0 {
		return composedMessage{Deliver: deliver, Full: deliver, MessageID: messageID}, nil
	}
	h.SetAddressList("Bcc", rcpt.BCC)
	full, err := renderMessage(h, bodyText, bodyHTML, attachments)
	if err != nil {
		return composedMessage{}, err
	}
	return composedMessage{Deliver: deliver, Full: full, MessageID: messageID}, nil
}

// newMessageID returns a unique Message-ID (without angle brackets) in the
// sender's domain. mail.Header.GenerateMessageID would use os.Hostname,
// leaking the container ID or machine name and looking unlike a FQDN to
// spam filters.
func newMessageID(from string) string {
	domain := "localhost"
	if i := strings.LastIndexByte(from, '@'); i >= 0 && i < len(from)-1 {
		domain = from[i+1:]
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%d.%s@%s", time.Now().UnixNano(), hex.EncodeToString(b[:]), domain)
}

// parseMsgIDs splits a Message-ID list ("<a@x> <b@y>", "a@x b@y", "<a@x><b@y>",
// comma-separated, ...) into bare ids without angle brackets.
func parseMsgIDs(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == '<' || r == '>' || r == ',' || unicode.IsSpace(r)
	})
}

func renderMessage(h mail.Header, bodyText, bodyHTML string, attachments []db.Attachment) ([]byte, error) {
	var buf bytes.Buffer
	if len(attachments) > 0 {
		if err := writeMixed(&buf, h, bodyText, bodyHTML, attachments); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	if bodyHTML != "" {
		iw, err := mail.CreateInlineWriter(&buf, h)
		if err != nil {
			return nil, err
		}
		if err := writeMailPart(iw, "text/plain", bodyText); err != nil {
			return nil, err
		}
		if err := writeMailPart(iw, "text/html", bodyHTML); err != nil {
			return nil, err
		}
		if err := iw.Close(); err != nil {
			return nil, err
		}
	} else {
		h.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
		wc, err := mail.CreateSingleInlineWriter(&buf, h)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(wc, bodyText); err != nil {
			wc.Close()
			return nil, err
		}
		if err := wc.Close(); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

// writeMixed writes a message with attachments.
func writeMixed(w io.Writer, h mail.Header, bodyText, bodyHTML string, attachments []db.Attachment) error {
	mw, err := mail.CreateWriter(w, h)
	if err != nil {
		return err
	}
	if bodyHTML != "" {
		iw, err := mw.CreateInline()
		if err != nil {
			return err
		}
		if err := writeMailPart(iw, "text/plain", bodyText); err != nil {
			return err
		}
		if err := writeMailPart(iw, "text/html", bodyHTML); err != nil {
			return err
		}
		if err := iw.Close(); err != nil {
			return err
		}
	} else {
		var ph mail.InlineHeader
		ph.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
		pw, err := mw.CreateSingleInline(ph)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(pw, bodyText); err != nil {
			return err
		}
		if err := pw.Close(); err != nil {
			return err
		}
	}
	for _, a := range attachments {
		var ah mail.AttachmentHeader
		ah.SetContentType(a.ContentType, nil)
		ah.SetFilename(a.Filename)
		pw, err := mw.CreateAttachment(ah)
		if err != nil {
			return err
		}
		if _, err := pw.Write(a.Data); err != nil {
			return err
		}
		if err := pw.Close(); err != nil {
			return err
		}
	}
	return mw.Close()
}

func writeMailPart(iw *mail.InlineWriter, contentType, body string) error {
	var ph mail.InlineHeader
	ph.SetContentType(contentType, map[string]string{"charset": "utf-8"})
	wc, err := iw.CreatePart(ph)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(wc, body); err != nil {
		wc.Close()
		return err
	}
	return wc.Close()
}

// recipients holds parsed To/Cc/Bcc addresses.
type recipients struct {
	To, CC, BCC []*mail.Address
}

// envelope returns the bare addr-specs for SMTP RCPT TO, without duplicates.
func (r recipients) envelope() []string {
	seen := make(map[string]bool)
	var out []string
	for _, list := range [][]*mail.Address{r.To, r.CC, r.BCC} {
		for _, a := range list {
			key := strings.ToLower(a.Address)
			if !seen[key] {
				seen[key] = true
				out = append(out, a.Address)
			}
		}
	}
	return out
}

// incompleteAddress is the address of a recipient a draft keeps as typed
// because it could not be parsed (e.g. "yamada@"): the typed text becomes
// the display name. The .invalid TLD (RFC 2606) can never be delivered to;
// the web client turns such entries back into the typed text when the
// draft is reopened (utils/drafts.ts), and sending refuses them.
const incompleteAddress = "incomplete@m-mail.invalid"

// parseRecipients parses each entry ("a@x", "Name <a@x>", or several
// comma-separated) with RFC 5322 rules. In strict mode an invalid entry is
// an error; otherwise (drafts) it is kept verbatim as the display name of
// incompleteAddress, so reopening the draft shows exactly what was typed.
func parseRecipients(to, cc, bcc []string, strict bool) (recipients, error) {
	var r recipients
	var err error
	if r.To, err = parseAddressField("to", to, strict); err != nil {
		return recipients{}, err
	}
	if r.CC, err = parseAddressField("cc", cc, strict); err != nil {
		return recipients{}, err
	}
	if r.BCC, err = parseAddressField("bcc", bcc, strict); err != nil {
		return recipients{}, err
	}
	return r, nil
}

func parseAddressField(field string, entries []string, strict bool) ([]*mail.Address, error) {
	var out []*mail.Address
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		list, err := mail.ParseAddressList(e)
		if err == nil && strict && slices.ContainsFunc(list, func(a *mail.Address) bool {
			return strings.EqualFold(a.Address, incompleteAddress)
		}) {
			err = errors.New("incomplete address")
		}
		if err != nil {
			if strict {
				return nil, fmt.Errorf("invalid %s address: %q", field, e)
			}
			out = append(out, &mail.Address{Name: stripControl(e), Address: incompleteAddress})
			continue
		}
		// A draft keeps an entry as typed unless every address in it is a
		// plain one: e.g. `"Doe, John <j"@x.com` parses (quoted local
		// part), but would not read back as what was typed.
		if !strict && !slices.ContainsFunc(list, func(a *mail.Address) bool { return !plainAddrSpec(a.Address) }) {
			out = append(out, list...)
			continue
		}
		if !strict {
			out = append(out, &mail.Address{Name: stripControl(e), Address: incompleteAddress})
			continue
		}
		out = append(out, list...)
	}
	return out, nil
}

// plainAddrSpec reports whether addr is an ASCII local@domain whose local
// part needs no quoting (dot-atom text).
func plainAddrSpec(addr string) bool {
	local, domain, ok := strings.Cut(addr, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") {
		return false
	}
	for _, r := range local {
		if r > unicode.MaxASCII || unicode.IsControl(r) || strings.ContainsRune(" \"(),:;<>@[\\]", r) {
			return false
		}
	}
	for _, r := range domain {
		if r > unicode.MaxASCII || !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '[' || r == ']' || r == ':') {
			return false
		}
	}
	return true
}

// stripControl removes control characters (e.g. CR/LF), which cannot be
// part of a header.
func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
