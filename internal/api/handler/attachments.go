package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
	"github.com/go-chi/chi/v5"

	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	mimepkg "github.com/mikuta0407/m-mail/internal/mime"
	"github.com/mikuta0407/m-mail/internal/searchindex"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

const (
	// maxAttachmentsSize bounds the files of one message (before base64,
	// which adds a third). A single upload is bounded by the request body
	// limit, which is the same.
	maxAttachmentsSize = 25 << 20
	// maxAttachments bounds their number.
	maxAttachments = 100
	// attachmentQuota bounds a user's stored files over all unsent messages.
	attachmentQuota = 500 << 20
	// uploadTimeout replaces the server's read timeout for uploads, which is
	// too short for a large file on a slow connection.
	uploadTimeout = 10 * time.Minute
)

// messageSource names a message to take content from: one in a mailbox (by
// UID), or a copy in the search index (by account and Message-ID).
type messageSource struct {
	MailboxID   string `json:"mailbox_id"`
	UID         uint32 `json:"uid"`
	UIDValidity uint32 `json:"uid_validity"`
	AccountID   string `json:"account_id"`
	MessageID   string `json:"message_id"`
}

// fetchSource returns the source of a message of the user, or writes the
// error response.
func (h *SendHandler) fetchSource(w http.ResponseWriter, r *http.Request, userID string, src messageSource) ([]byte, bool) {
	ctx := r.Context()
	notFound := func() ([]byte, bool) {
		writeError(w, http.StatusNotFound, "message not found", "NOT_FOUND")
		return nil, false
	}
	if src.MailboxID == "" {
		if _, err := h.db.GetAccount(ctx, userID, src.AccountID); err != nil || !h.Index.Serves(src.AccountID) || !searchindex.ValidMessageID(src.MessageID) {
			return notFound()
		}
		raw, err := h.Index.Raw(ctx, src.MessageID, imappkg.MaxMessageSize)
		switch {
		case err == nil:
			return raw, true
		case errors.Is(err, searchindex.ErrNotFound):
			return notFound()
		case errors.Is(err, searchindex.ErrTooLarge):
			writeIMAPError(w, "fetch indexed message", imappkg.ErrMessageTooLarge)
		default:
			slog.Warn("search index failed", "account", src.AccountID, "error", err)
			writeError(w, http.StatusBadGateway, "the search index could not be reached", "INDEX_ERROR")
		}
		return nil, false
	}
	mailbox, err := h.db.GetMailboxByID(ctx, src.MailboxID)
	if err != nil {
		return notFound()
	}
	if _, err := h.db.GetAccount(ctx, userID, mailbox.AccountID); err != nil {
		return notFound()
	}
	client := h.opClient(mailbox.AccountID)
	if client == nil {
		writeError(w, http.StatusServiceUnavailable, "account not connected", "ACCOUNT_NOT_CONNECTED")
		return nil, false
	}
	fetched, err := imappkg.FetchRaw(ctx, client, mailbox.Name, src.UID, src.UIDValidity)
	if err != nil {
		writeMailboxError(w, h.manager, mailbox.AccountID, "fetch message", err)
		return nil, false
	}
	return fetched.Raw, true
}

// AttachmentUpload handles POST /api/attachments?filename=: the body is the
// file. Responds 201 with id, filename, content_type and size; the id goes
// into attachment_ids of a draft or send request.
func (h *SendHandler) AttachmentUpload(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(uploadTimeout))
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeAttachmentsTooLarge(w)
			return
		}
		writeError(w, http.StatusBadRequest, "the upload was interrupted", "BAD_REQUEST")
		return
	}
	if len(data) > maxAttachmentsSize {
		writeAttachmentsTooLarge(w)
		return
	}
	created, ok := h.storeAttachments(w, r.Context(), userID, []db.Attachment{{
		Filename:    mimepkg.SanitizeFilename(r.URL.Query().Get("filename")),
		ContentType: attachmentType(r.Header.Get("Content-Type")),
		Data:        data,
	}})
	if ok {
		writeJSON(w, http.StatusCreated, created[0])
	}
}

// AttachmentImport handles POST /api/attachments/import: attaches parts
// (part_ids, as in the message detail) of an existing message (source), to
// forward them or to go on editing a draft. Responds 201 with attachments,
// in the order of part_ids.
func (h *SendHandler) AttachmentImport(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	var req struct {
		Source  messageSource `json:"source"`
		PartIDs []string      `json:"part_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.PartIDs) == 0 || len(req.PartIDs) > maxAttachments {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	raw, ok := h.fetchSource(w, r, userID, req.Source)
	if !ok {
		return
	}
	files := make([]db.Attachment, 0, len(req.PartIDs))
	total := 0
	for _, id := range req.PartIDs {
		part, err := mimepkg.GetPart(raw, id)
		if err != nil {
			writeError(w, http.StatusNotFound, "part not found", "NOT_FOUND")
			return
		}
		if total += len(part.Data); total > maxAttachmentsSize {
			writeAttachmentsTooLarge(w)
			return
		}
		files = append(files, db.Attachment{
			Filename:    mimepkg.SanitizeFilename(part.Filename),
			ContentType: attachmentType(part.ContentType),
			Data:        part.Data,
		})
	}
	if created, ok := h.storeAttachments(w, r.Context(), userID, files); ok {
		writeJSON(w, http.StatusCreated, map[string]any{"attachments": created})
	}
}

// AttachmentDelete handles DELETE /api/attachments/:id.
func (h *SendHandler) AttachmentDelete(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	if err := h.db.DeleteAttachments(r.Context(), userID, []string{chi.URLParam(r, "id")}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *SendHandler) storeAttachments(w http.ResponseWriter, ctx context.Context, userID string, files []db.Attachment) ([]db.Attachment, bool) {
	created, err := h.db.CreateAttachments(ctx, userID, files, attachmentQuota)
	if errors.Is(err, db.ErrAttachmentQuota) {
		writeError(w, http.StatusRequestEntityTooLarge, "too many files are attached to unsent messages", "ATTACHMENT_QUOTA")
		return nil, false
	}
	if err != nil {
		slog.Error("store attachments failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return nil, false
	}
	return created, true
}

// loadAttachments returns the files of a draft or send request, or writes
// the error response: 409 ATTACHMENT_GONE if one was deleted (unused for
// too long).
func (h *SendHandler) loadAttachments(w http.ResponseWriter, ctx context.Context, userID string, ids []string) ([]db.Attachment, bool) {
	if len(ids) == 0 {
		return nil, true
	}
	if len(ids) > maxAttachments {
		writeError(w, http.StatusBadRequest, "too many attachments", "BAD_REQUEST")
		return nil, false
	}
	files, err := h.db.UseAttachments(ctx, userID, ids)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusConflict, "an attached file is no longer stored; attach it again", "ATTACHMENT_GONE")
		return nil, false
	}
	if err != nil {
		slog.Error("load attachments failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return nil, false
	}
	var total int64
	for _, f := range files {
		total += f.Size
	}
	if total > maxAttachmentsSize {
		writeAttachmentsTooLarge(w)
		return nil, false
	}
	return files, true
}

func writeAttachmentsTooLarge(w http.ResponseWriter) {
	writeError(w, http.StatusRequestEntityTooLarge, "attachments are limited to 25 MB per message", "ATTACHMENTS_TOO_LARGE")
}

// attachmentType returns the media type to send a file with. Parameters are
// dropped (a charset would be a guess), and types that must not be base64
// encoded (RFC 2045 6.4) are sent as plain files.
func attachmentType(ct string) string {
	t, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.Contains(t, "/") || strings.HasPrefix(t, "multipart/") || strings.HasPrefix(t, "message/") {
		return "application/octet-stream"
	}
	return t
}

type redirectRequest struct {
	AccountID string        `json:"account_id"`
	To        []string      `json:"to"`
	Source    messageSource `json:"source"`
	// The message on the mail server, flagged $Forwarded after delivery
	// (optional).
	OriginalMailboxID   string `json:"original_mailbox_id"`
	OriginalUID         uint32 `json:"original_uid"`
	OriginalUIDValidity uint32 `json:"original_uid_validity"`
}

// Redirect handles POST /api/redirect: sends an existing message unchanged
// to other recipients (RFC 5322 3.6.6 "resent"). It keeps its sender, To,
// date and content; only Resent-* header fields are added. Responds like
// POST /api/send.
func (h *SendHandler) Redirect(w http.ResponseWriter, r *http.Request) {
	userID, _ := h.sessions.GetUserID(r)
	var req redirectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	rcpt, err := parseRecipients(req.To, nil, nil, true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "BAD_REQUEST")
		return
	}
	if len(rcpt.To) == 0 {
		writeError(w, http.StatusBadRequest, "to is required", "BAD_REQUEST")
		return
	}
	account, err := h.db.GetAccount(r.Context(), userID, req.AccountID)
	if errors.Is(err, db.ErrNotFound) {
		writeError(w, http.StatusNotFound, "account not found", "NOT_FOUND")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	raw, ok := h.fetchSource(w, r, userID, req.Source)
	if !ok {
		return
	}
	msg, err := redirectMIME(account, rcpt.To, raw)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build message", "INTERNAL_ERROR")
		return
	}
	item, err := h.db.CreateOutbox(r.Context(), db.CreateOutboxParams{
		AccountID: account.ID,
		MimeRaw:   msg,
		ToAddrs:   rcpt.envelope(),
		Subject:   mimepkg.Subject(raw),
		Original: h.checkOriginal(r.Context(), userID, db.OutboxOriginal{
			MailboxID: req.OriginalMailboxID, UID: req.OriginalUID, UIDValidity: req.OriginalUIDValidity,
			Action: db.OriginalActionForward,
		}),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"outbox_id": item.ID, "status": item.Status})
}

// redirectDropped are header fields that must not be passed on: they belong
// to the delivery of the original, or are private to the sender.
var redirectDropped = map[string]bool{
	"return-path": true, "bcc": true, "resent-bcc": true, strings.ToLower(db.OriginalHeader): true,
}

// redirectMIME puts Resent-* fields in front of raw and leaves the rest
// byte for byte as it is (signatures stay valid), except for line endings,
// which local Maildirs store as LF.
func redirectMIME(account db.Account, to []*mail.Address, raw []byte) ([]byte, error) {
	var resent mail.Header
	// Written in reverse: fields are added at the top.
	resent.SetText("Resent-Message-ID", "<"+newMessageID(account.FromAddress())+">")
	resent.SetAddressList("Resent-To", to)
	resent.SetAddressList("Resent-From", []*mail.Address{{Name: account.SenderName, Address: account.FromAddress()}})
	resent.Set("Resent-Date", time.Now().Format("Mon, 02 Jan 2006 15:04:05 -0700"))

	var out bytes.Buffer
	if err := textproto.WriteHeader(&out, resent.Header.Header); err != nil {
		return nil, err
	}
	out.Truncate(out.Len() - len("\r\n")) // the header goes on with raw's
	raw = bytes.ReplaceAll(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))
	dropping := false
	for first := true; len(raw) > 0; first = false {
		line := raw
		if i := bytes.IndexByte(raw, '\n'); i >= 0 {
			line = raw[:i+1]
		}
		if len(bytes.TrimRight(line, "\r\n")) == 0 {
			break // end of the header; the rest is written below
		}
		raw = raw[len(line):]
		if line[0] != ' ' && line[0] != '\t' {
			name, _, _ := strings.Cut(string(line), ":")
			dropping = redirectDropped[strings.ToLower(strings.TrimSpace(name))] ||
				(first && bytes.HasPrefix(line, []byte("From "))) // mbox separator
		}
		if !dropping {
			out.Write(line)
		}
	}
	out.Write(raw)
	return out.Bytes(), nil
}
