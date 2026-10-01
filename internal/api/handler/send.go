package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-message/mail"
	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/auth"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

type SendHandler struct {
	db       *db.DB
	sessions *auth.SessionStore
	manager  *imappkg.AccountManager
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

	account, err := h.db.GetAccount(r.Context(), userID, req.AccountID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	msg, err := composeMIME(account, req.To, req.CC, req.BCC, req.Subject, req.BodyText, req.BodyHTML, req.InReplyTo, req.References)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build message", "INTERNAL_ERROR")
		return
	}

	allTo := append(append([]string{}, req.To...), req.CC...)
	allTo = append(allTo, req.BCC...)

	// Deliver the copy without the Bcc header (otherwise every recipient
	// would see the Bcc list); keep the full copy for the Sent folder.
	item, err := h.db.CreateOutboxItem(r.Context(), req.AccountID, msg.Deliver, msg.Full, allTo, req.Subject)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// Delete draft asynchronously if specified
	if req.DraftMailboxID != "" && req.DraftUID > 0 {
		go h.deleteDraftAsync(userID, req.DraftMailboxID, req.DraftUID)
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"outbox_id": item.ID,
		"status":    item.Status,
	})
}

// GET /api/outbox/:id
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
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      item.ID,
		"status":  item.Status,
		"error":   item.Error,
		"retries": item.Retries,
	})
}

// POST /api/drafts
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

	msg, err := composeMIME(account, req.To, req.CC, req.BCC, req.Subject, req.BodyText, req.BodyHTML, req.InReplyTo, req.References)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "build message failed", "INTERNAL_ERROR")
		return
	}

	draftsName, _ := imappkg.FindSpecialMailbox(r.Context(), client, h.db, account.ID, `\Drafts`, "Drafts")
	uid, err := imappkg.AppendMessage(r.Context(), client, draftsName,
		[]imap.Flag{imap.FlagDraft}, time.Now(), msg.Full)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "append draft failed: "+err.Error(), "IMAP_ERROR")
		return
	}

	mailbox, _ := h.db.GetMailboxByName(r.Context(), account.ID, draftsName)
	writeJSON(w, http.StatusCreated, map[string]any{
		"mailbox_id": mailbox.ID,
		"uid":        uid,
	})
}

// PATCH /api/drafts/:mailboxID/:uid
func (h *SendHandler) DraftUpdate(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")
	uidStr := chi.URLParam(r, "uid")

	oldUID, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid uid", "BAD_REQUEST")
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

	msg, err := composeMIME(account, req.To, req.CC, req.BCC, req.Subject, req.BodyText, req.BodyHTML, req.InReplyTo, req.References)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "build message failed", "INTERNAL_ERROR")
		return
	}

	// Append the new version before deleting the old one, so a failure
	// never leaves the user without any copy of the draft.
	newUID, err := imappkg.AppendMessage(r.Context(), client, mailbox.Name,
		[]imap.Flag{imap.FlagDraft}, time.Now(), msg.Full)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "append draft: "+err.Error(), "IMAP_ERROR")
		return
	}

	if err := imappkg.DeleteMessage(r.Context(), client, mailbox.Name, uint32(oldUID)); err != nil {
		// The new draft is saved; a leftover old copy is only cosmetic.
		slog.Warn("draft: delete old version failed", "mailbox", mailboxID, "uid", oldUID, "error", err)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"mailbox_id": mailboxID,
		"uid":        newUID,
	})
}

// DELETE /api/drafts/:mailboxID/:uid
func (h *SendHandler) DraftDelete(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")
	uidStr := chi.URLParam(r, "uid")

	uid, err := strconv.ParseUint(uidStr, 10, 32)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid uid", "BAD_REQUEST")
		return
	}

	mailbox, client, ok := h.resolveMailboxForDraft(w, r, userID, mailboxID)
	if !ok {
		return
	}

	if err := imappkg.DeleteMessage(r.Context(), client, mailbox.Name, uint32(uid)); err != nil {
		writeError(w, http.StatusInternalServerError, "delete failed: "+err.Error(), "IMAP_ERROR")
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
	client := h.manager.GetOpClient(mailbox.AccountID)
	if client == nil {
		writeError(w, http.StatusServiceUnavailable, "account not connected", "ACCOUNT_NOT_CONNECTED")
		return db.Mailbox{}, nil, false
	}
	return mailbox, client, true
}

func (h *SendHandler) deleteDraftAsync(userID, mailboxID string, uid uint32) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	mailbox, err := h.db.GetMailboxByID(ctx, mailboxID)
	if err != nil {
		return
	}
	// Verify the requesting user owns the account that owns this mailbox.
	if _, err := h.db.GetAccount(ctx, userID, mailbox.AccountID); err != nil {
		return
	}
	client := h.manager.GetOpClient(mailbox.AccountID)
	if client == nil {
		return
	}
	_ = imappkg.DeleteMessage(ctx, client, mailbox.Name, uid)
}

// composedMessage holds two renderings of the same message (identical
// Message-ID and Date).
type composedMessage struct {
	Deliver []byte // for SMTP delivery: Bcc header removed
	Full    []byte // for Sent/Drafts: Bcc header kept
}

// composeMIME builds a raw RFC822 message.
func composeMIME(account db.Account, to, cc, bcc []string, subject, bodyText, bodyHTML, inReplyTo, references string) (composedMessage, error) {
	var h mail.Header
	h.SetDate(time.Now())
	h.SetSubject(subject)
	_ = h.GenerateMessageID() // ignore error; falls back gracefully

	senderName := account.SenderName
	if senderName == "" {
		senderName = account.DisplayName
	}
	h.SetAddressList("From", []*mail.Address{{Name: senderName, Address: account.FromAddress()}})
	if len(to) > 0 {
		h.SetAddressList("To", stringsToMailAddresses(to))
	}
	if len(cc) > 0 {
		h.SetAddressList("Cc", stringsToMailAddresses(cc))
	}
	if inReplyTo != "" {
		h.SetMsgIDList("In-Reply-To", []string{inReplyTo})
	}
	if references != "" {
		h.Set("References", references)
	}

	deliver, err := renderMessage(h.Copy(), bodyText, bodyHTML)
	if err != nil {
		return composedMessage{}, err
	}
	if len(bcc) == 0 {
		return composedMessage{Deliver: deliver, Full: deliver}, nil
	}
	h.SetAddressList("Bcc", stringsToMailAddresses(bcc))
	full, err := renderMessage(h, bodyText, bodyHTML)
	if err != nil {
		return composedMessage{}, err
	}
	return composedMessage{Deliver: deliver, Full: full}, nil
}

func renderMessage(h mail.Header, bodyText, bodyHTML string) ([]byte, error) {
	var buf bytes.Buffer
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

func stringsToMailAddresses(ss []string) []*mail.Address {
	addrs := make([]*mail.Address, len(ss))
	for i, s := range ss {
		addrs[i] = &mail.Address{Address: s}
	}
	return addrs
}
