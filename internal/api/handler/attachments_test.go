package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	mimepkg "github.com/mikuta0407/m-mail/internal/mime"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

func (e *messageEnv) json(method, path, body string, want int) map[string]any {
	e.t.Helper()
	rec := e.do(method, path, body)
	if rec.Code != want {
		e.t.Fatalf("%s %s: %d %s, want %d", method, path, rec.Code, rec.Body, want)
	}
	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			e.t.Fatal(err)
		}
	}
	return out
}

func (e *messageEnv) queued(res map[string]any) storagedb.OutboxItem {
	e.t.Helper()
	items, err := e.db.GetOutboxItem(context.Background(), e.userID, res["outbox_id"].(string))
	if err != nil {
		e.t.Fatal(err)
	}
	return items
}

func TestSendWithAttachments(t *testing.T) {
	e := newMessageEnv(t)
	data := "\x00\x01binary\r\n\xff"
	name := "見積書 2026.pdf"
	up := e.json(http.MethodPost, "/api/attachments?filename="+url.QueryEscape(name), data, http.StatusCreated)
	id := up["id"].(string)
	empty := e.json(http.MethodPost, "/api/attachments?filename=empty.txt", "", http.StatusCreated)["id"].(string)

	req := `{"account_id":"` + e.account + `","to":["x@example.com"],"subject":"s","body_text":"本文","attachment_ids":["` + id + `","` + empty + `"]}`
	item := e.queued(e.json(http.MethodPost, "/api/send", req, http.StatusAccepted))
	msg, err := mimepkg.Parse(item.MimeRaw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(msg.TextBody) != "本文" || len(msg.Attachments) != 2 || msg.Attachments[0].Filename != name {
		t.Fatalf("message = %+v", msg)
	}
	part, err := mimepkg.GetPart(item.MimeRaw, msg.Attachments[0].PartID)
	if err != nil || string(part.Data) != data {
		t.Errorf("attachment = %q, %v", part.Data, err)
	}

	// Sent: the files are gone, and an unknown one is refused.
	if rec := e.do(http.MethodPost, "/api/send", req); rec.Code != http.StatusConflict || errorCode(rec) != "ATTACHMENT_GONE" {
		t.Errorf("deleted attachment: %d %s", rec.Code, rec.Body)
	}
}

func TestAttachmentLimitsAndOwner(t *testing.T) {
	e := newMessageEnv(t)
	big := strings.Repeat("x", 25<<20)
	a := e.json(http.MethodPost, "/api/attachments?filename=a", big, http.StatusCreated)["id"].(string)
	b := e.json(http.MethodPost, "/api/attachments?filename=b", "1", http.StatusCreated)["id"].(string)
	send := func(ids string) (int, string) {
		rec := e.do(http.MethodPost, "/api/send", `{"account_id":"`+e.account+`","to":["x@example.com"],"subject":"s","attachment_ids":[`+ids+`]}`)
		return rec.Code, errorCode(rec)
	}
	if code, c := send(`"` + a + `","` + b + `"`); code != http.StatusRequestEntityTooLarge || c != "ATTACHMENTS_TOO_LARGE" {
		t.Errorf("over the total: %d %s", code, c)
	}
	if rec := e.do(http.MethodPost, "/api/attachments?filename=c", big+"x"); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("over the size: %d", rec.Code)
	}

	ctx := context.Background()
	other := createTestUser(t, e.db, "other@example.com", "pw")
	files, err := e.db.CreateAttachments(ctx, other, []storagedb.Attachment{{Filename: "f", ContentType: "text/plain", Data: []byte("x")}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if code, c := send(`"` + files[0].ID + `"`); code != http.StatusConflict || c != "ATTACHMENT_GONE" {
		t.Errorf("another user's file: %d %s", code, c)
	}
	e.json(http.MethodDelete, "/api/attachments/"+files[0].ID, "", http.StatusNoContent)
	if _, err := e.db.UseAttachments(ctx, other, []string{files[0].ID}); err != nil {
		t.Errorf("another user's file was deleted: %v", err)
	}
	if _, err := e.db.CreateAttachments(ctx, other, []storagedb.Attachment{{Data: make([]byte, 10)}}, 10); err != storagedb.ErrAttachmentQuota {
		t.Errorf("quota: %v", err)
	}
	if n, err := e.db.DeleteUnusedAttachments(ctx, time.Now().Add(-time.Hour)); n != 0 || err != nil {
		t.Errorf("cleanup deleted %d files in use, %v", n, err)
	}
	if n, _ := e.db.DeleteUnusedAttachments(ctx, time.Now().Add(time.Hour)); n != 3 {
		t.Errorf("cleanup deleted %d files, want 3", n)
	}
}

const mailWithFiles = "Return-Path: <bounce@example.org>\r\nFrom: Origin <origin@example.org>\r\nTo: me@example.com\r\n" +
	"Bcc: hidden@example.com\r\n folded@example.com\r\nSubject: files\r\nMessage-ID: <orig@example.org>\r\n" +
	"Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nReturn-Path: in the body\r\n" +
	"--b\r\nContent-Type: text/csv; charset=shift_jis\r\nContent-Disposition: attachment; filename=\"a.csv\"\r\n\r\n\x82\xa0\r\n" +
	"--b\r\nContent-Type: message/rfc822\r\nContent-Disposition: attachment; filename=\"m.eml\"\r\n\r\nSubject: inner\r\n\r\nx\r\n--b--\r\n"

func TestImportAttachments(t *testing.T) {
	e := newMessageEnv(t)
	e.appendRaw("INBOX", mailWithFiles)
	var detail struct {
		Attachments []mimepkg.PartInfo `json:"attachments"`
	}
	json.Unmarshal(e.do(http.MethodGet, "/api/mailboxes/"+e.inbox.ID+"/messages/1", "").Body.Bytes(), &detail)
	if len(detail.Attachments) != 2 {
		t.Fatalf("attachments = %+v", detail.Attachments)
	}
	imp := func(source string, want int) map[string]any {
		return e.json(http.MethodPost, "/api/attachments/import",
			`{"source":`+source+`,"part_ids":["`+detail.Attachments[0].PartID+`","`+detail.Attachments[1].PartID+`"]}`, want)
	}
	files := imp(`{"mailbox_id":"`+e.inbox.ID+`","uid":1}`, http.StatusCreated)["attachments"].([]any)
	first, second := files[0].(map[string]any), files[1].(map[string]any)
	if first["filename"] != "a.csv" || first["content_type"] != "text/csv" || second["content_type"] != "application/octet-stream" {
		t.Errorf("imported = %v", files)
	}
	stored, err := e.db.UseAttachments(context.Background(), e.userID, []string{first["id"].(string)})
	if err != nil || !bytes.HasPrefix(stored[0].Data, []byte("\x82\xa0")) {
		t.Errorf("content = %+v, %v", stored, err)
	}

	imp(`{"mailbox_id":"`+e.inbox.ID+`","uid":9}`, http.StatusNotFound)
	imp(`{"account_id":"`+e.account+`","message_id":"orig@example.org"}`, http.StatusNotFound) // no index
	other := createTestUser(t, e.db, "other@example.com", "pw")
	acc, err := e.db.CreateAccount(context.Background(), other, storagedb.CreateAccountParams{IMAPTLS: "none", SMTPTLS: "none", EncryptedSecret: []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	mb, _ := e.db.UpsertMailbox(context.Background(), acc.ID, storagedb.MailboxUpsertParams{Name: "INBOX"})
	imp(`{"mailbox_id":"`+mb.ID+`","uid":1}`, http.StatusNotFound)
}

func TestRedirectKeepsMessage(t *testing.T) {
	e := newMessageEnv(t)
	e.appendRaw("INBOX", mailWithFiles)
	item := e.queued(e.json(http.MethodPost, "/api/redirect", `{"account_id":"`+e.account+`","to":["山田 <y@example.net>"],
		"source":{"mailbox_id":"`+e.inbox.ID+`","uid":1},"original_mailbox_id":"`+e.inbox.ID+`","original_uid":1}`, http.StatusAccepted))
	raw := string(item.MimeRaw)
	kept := strings.Replace(mailWithFiles, "Return-Path: <bounce@example.org>\r\n", "", 1)
	kept = strings.Replace(kept, "Bcc: hidden@example.com\r\n folded@example.com\r\n", "", 1)
	resent, ok := strings.CutSuffix(raw, kept)
	if !ok {
		t.Fatalf("message was changed:\n%s", raw)
	}
	for _, f := range []string{"Resent-Date: ", "Resent-From: ", "Resent-To: =?utf-8?", "<y@example.net>", "Resent-Message-Id: <"} {
		if !strings.Contains(strings.ToLower(resent), strings.ToLower(f)) {
			t.Errorf("no %q in:\n%s", f, resent)
		}
	}
	if strings.Contains(resent, "\r\n\r\n") || strings.Contains(strings.ReplaceAll(raw, "\r\n", ""), "\n") {
		t.Errorf("bad line endings:\n%q", resent)
	}
	if len(item.ToAddrs) != 1 || item.ToAddrs[0] != "y@example.net" || item.Subject != "files" || item.Original.Action != "forward" {
		t.Errorf("item = %+v", item)
	}
	e.json(http.MethodPost, "/api/redirect", `{"account_id":"`+e.account+`","to":["bad"],"source":{"mailbox_id":"`+e.inbox.ID+`","uid":1}}`, http.StatusBadRequest)
}
