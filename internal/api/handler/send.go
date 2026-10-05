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
	// DraftUIDValidity is the UIDVALIDITY DraftUID belongs to (0 = unknown).
	DraftUIDValidity uint32 `json:"draft_uid_validity"`
	// The message this one replies to or forwards (optional): it is flagged
	// \Answered ("reply") or $Forwarded ("forward") once delivered.
	OriginalMailboxID   string `json:"original_mailbox_id"`
	OriginalUID         uint32 `json:"original_uid"`
	OriginalUIDValidity uint32 `json:"original_uid_validity"`
	OriginalAction      string `json:"original_action"`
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

	msg, err := composeMIME(account, rcpt, req.Subject, req.BodyText, req.BodyHTML, req.InReplyTo, req.References)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build message", "INTERNAL_ERROR")
		return
	}

	// The draft is deleted by the outbox worker only after the message has
	// actually been delivered, so a failed send never loses it.
	var draftMailboxID string
	if req.DraftMailboxID != "" && req.DraftUID > 0 && h.isDraftsMailbox(r.Context(), account.ID, req.DraftMailboxID) {
		draftMailboxID = req.DraftMailboxID
	}

	// Flagging the original is best effort: one that is not the user's is
	// ignored rather than failing the send.
	var original db.OutboxOriginal
	if action != "" && req.OriginalMailboxID != "" && req.OriginalUID > 0 &&
		h.isUserMailbox(r.Context(), userID, req.OriginalMailboxID) {
		original = db.OutboxOriginal{
			MailboxID:   req.OriginalMailboxID,
			UID:         req.OriginalUID,
			UIDValidity: req.OriginalUIDValidity,
			Action:      action,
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
		DraftUID:         req.DraftUID,
		DraftUIDValidity: req.DraftUIDValidity,
		Original:         original,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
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
// draft_saved (after a failure, the message is in the Drafts mailbox) and
// rejected_recipients (refused by the server; never null).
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
	writeJSON(w, http.StatusOK, map[string]any{
		"id":                  item.ID,
		"status":              item.Status,
		"error":               item.Error,
		"retries":             item.Retries,
		"draft_saved":         item.DraftSaved,
		"rejected_recipients": rejected,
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

	// Drafts may be incomplete: unparsable addresses are kept as typed.
	rcpt, _ := parseRecipients(req.To, req.CC, req.BCC, false)
	msg, err := composeMIME(account, rcpt, req.Subject, req.BodyText, req.BodyHTML, req.InReplyTo, req.References)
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

	uid, uidValidity, err := imappkg.AppendMessage(r.Context(), client, draftsName,
		[]imap.Flag{imap.FlagDraft}, time.Now(), msg.Full)
	if err != nil {
		writeIMAPError(w, "append draft", err)
		return
	}
	if uid == 0 {
		writeDraftUIDUnknown(w)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"mailbox_id":   mailbox.ID,
		"uid":          uid,
		"uid_validity": uidValidity,
	})
}

// PATCH /api/drafts/:mailboxID/:uid
func (h *SendHandler) DraftUpdate(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	mailboxID := chi.URLParam(r, "mailboxID")

	oldUID, ok := parseUID(w, r)
	if !ok {
		return
	}
	oldUIDValidity, ok := parseUIDValidity(w, r)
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

	// Drafts may be incomplete: unparsable addresses are kept as typed.
	rcpt, _ := parseRecipients(req.To, req.CC, req.BCC, false)
	msg, err := composeMIME(account, rcpt, req.Subject, req.BodyText, req.BodyHTML, req.InReplyTo, req.References)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "build message failed", "INTERNAL_ERROR")
		return
	}

	// Append the new version before deleting the old one, so a failure
	// never leaves the user without any copy of the draft.
	newUID, uidValidity, err := imappkg.AppendMessage(r.Context(), client, mailbox.Name,
		[]imap.Flag{imap.FlagDraft}, time.Now(), msg.Full)
	if err != nil {
		writeIMAPError(w, "append draft", err)
		return
	}
	if newUID == 0 {
		// Keep the old version: the client still refers to it.
		writeDraftUIDUnknown(w)
		return
	}

	// With a changed UIDVALIDITY the old UID may name another message; the
	// delete is then refused and the stale copy is left behind.
	if err := imappkg.DeleteMessage(r.Context(), client, mailbox.Name, oldUID, oldUIDValidity); err != nil {
		// The new draft is saved; a leftover old copy is only cosmetic.
		slog.Warn("draft: delete old version failed", "mailbox", mailboxID, "uid", oldUID, "error", err)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"mailbox_id":   mailboxID,
		"uid":          newUID,
		"uid_validity": uidValidity,
	})
}

// DELETE /api/drafts/:mailboxID/:uid
func (h *SendHandler) DraftDelete(w http.ResponseWriter, r *http.Request) {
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

	mailbox, client, ok := h.resolveMailboxForDraft(w, r, userID, mailboxID)
	if !ok {
		return
	}

	if err := imappkg.DeleteMessage(r.Context(), client, mailbox.Name, uid, uidValidity); err != nil {
		writeIMAPError(w, "delete draft", err)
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

// writeDraftUIDUnknown reports a draft that was stored but whose UID the
// server didn't return and couldn't be found by Message-ID: the client
// could not update or delete it later.
func writeDraftUIDUnknown(w http.ResponseWriter) {
	writeError(w, http.StatusBadGateway,
		"the draft was saved, but the mail server did not report where; it cannot be updated", "DRAFT_UID_UNKNOWN")
}

// composedMessage holds two renderings of the same message (identical
// Message-ID and Date).
type composedMessage struct {
	Deliver []byte // for SMTP delivery: Bcc header removed
	Full    []byte // for Sent/Drafts: Bcc header kept
}

// composeMIME builds a raw RFC822 message.
func composeMIME(account db.Account, rcpt recipients, subject, bodyText, bodyHTML, inReplyTo, references string) (composedMessage, error) {
	var h mail.Header
	h.SetDate(time.Now())
	h.SetSubject(subject)
	h.SetMessageID(newMessageID(account.FromAddress()))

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

	deliver, err := renderMessage(h.Copy(), bodyText, bodyHTML)
	if err != nil {
		return composedMessage{}, err
	}
	if len(rcpt.BCC) == 0 {
		return composedMessage{Deliver: deliver, Full: deliver}, nil
	}
	h.SetAddressList("Bcc", rcpt.BCC)
	full, err := renderMessage(h, bodyText, bodyHTML)
	if err != nil {
		return composedMessage{}, err
	}
	return composedMessage{Deliver: deliver, Full: full}, nil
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

// parseRecipients parses each entry ("a@x", "Name <a@x>", or several
// comma-separated) with RFC 5322 rules. In strict mode an invalid entry is
// an error; otherwise it is kept verbatim as a bare address (drafts).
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
		if err != nil {
			if strict {
				return nil, fmt.Errorf("invalid %s address: %q", field, e)
			}
			out = append(out, &mail.Address{Address: e})
			continue
		}
		out = append(out, list...)
	}
	return out, nil
}
