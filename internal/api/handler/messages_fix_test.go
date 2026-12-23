package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/api/handler"
	"github.com/mikuta0407/m-mail/internal/notify"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

type nopIMAPLogger struct{}

func (nopIMAPLogger) Printf(string, ...any) {}

// messageEnv is a user with an account on an in-memory IMAP server, served
// by a MessageHandler / SearchHandler router.
type messageEnv struct {
	t       *testing.T
	user    *imapmemserver.User
	db      *storagedb.DB
	userID  string
	cookies []*http.Cookie
	router  chi.Router
	events  <-chan notify.Event
	inbox   storagedb.Mailbox
	archive storagedb.Mailbox
	account string
	search  *handler.SearchHandler
}

func newMessageEnv(t *testing.T) *messageEnv {
	t.Helper()
	mem := imapmemserver.New()
	user := imapmemserver.NewUser("u", "p")
	for _, name := range []string{"INBOX", "Archive"} {
		if err := user.Create(name, nil); err != nil {
			t.Fatal(err)
		}
	}
	mem.AddUser(user)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}, imap.CapMove: {}},
		InsecureAuth: true,
		Logger:       nopIMAPLogger{},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	port, _ := strconv.Atoi(strings.Split(ln.Addr().String(), ":")[1])

	db := openTestDB(t)
	sessions := newTestSessions()
	manager, crypto := newTestManager(t, db)
	ctx := context.Background()
	userID := createTestUser(t, db, "owner@example.com", "pw")
	secret, err := crypto.Encrypt([]byte("p"))
	if err != nil {
		t.Fatal(err)
	}
	acc, err := db.CreateAccount(ctx, userID, storagedb.CreateAccountParams{
		IMAPHost: "127.0.0.1", IMAPPort: port, IMAPTLS: "none",
		SMTPHost: "127.0.0.1", SMTPPort: 1, SMTPTLS: "none",
		Username: "u", EncryptedSecret: secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	inbox, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "INBOX", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	archive, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "Archive", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	full, err := db.GetAccountWithSecret(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.AddAccount(ctx, full, userID); err != nil {
		t.Fatal(err)
	}

	broker := notify.NewBroker()
	events, unsubscribe := broker.Subscribe(userID)
	t.Cleanup(unsubscribe)
	h := handler.NewMessageHandler(db, sessions, manager, broker)
	sh := handler.NewSearchHandler(db, sessions, manager)
	r := chi.NewRouter()
	r.Get("/api/mailboxes/{mailboxID}/messages", h.List)
	r.Get("/api/mailboxes/{mailboxID}/messages/{uid}", h.Get)
	r.Get("/api/mailboxes/{mailboxID}/messages/{uid}/inline/{cid}", h.InlineGet)
	r.Get("/api/mailboxes/{mailboxID}/messages/{uid}/attachments/{partID}", h.AttachmentGet)
	r.Post("/api/mailboxes/{mailboxID}/messages/{uid}/move", h.Move)
	r.Delete("/api/mailboxes/{mailboxID}/messages/{uid}", h.Delete)
	r.Get("/api/search", sh.Search)
	send := handler.NewSendHandler(db, sessions, manager)
	r.Post("/api/send", send.SendMessage)
	r.Post("/api/redirect", send.Redirect)
	r.Post("/api/attachments", send.AttachmentUpload)
	r.Post("/api/attachments/import", send.AttachmentImport)
	r.Delete("/api/attachments/{id}", send.AttachmentDelete)
	r.Get("/api/search/message", sh.IndexedGet)
	r.Get("/api/search/message/location", sh.IndexedLocation)
	r.Get("/api/search/message/raw", sh.IndexedRaw)
	r.Get("/api/search/message/attachments/{partID}", sh.IndexedAttachment)
	r.Get("/api/search/message/inline/{cid}", sh.IndexedInline)
	return &messageEnv{
		t: t, user: user, db: db, userID: userID, cookies: sessionCookies(t, sessions, userID, 0),
		router: r, events: events, inbox: inbox, archive: archive, account: acc.ID, search: sh,
	}
}

func (e *messageEnv) appendRaw(mailbox, raw string, flags ...imap.Flag) {
	e.t.Helper()
	if _, err := e.user.Append(mailbox, strings.NewReader(raw), &imap.AppendOptions{Flags: flags}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *messageEnv) do(method, path, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := withCookies(httptest.NewRequest(method, path, strings.NewReader(body)), e.cookies)
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

// drain returns the events published so far.
func (e *messageEnv) drain() []notify.Event {
	var out []notify.Event
	for {
		select {
		case ev := <-e.events:
			out = append(out, ev)
		case <-time.After(50 * time.Millisecond):
			return out
		}
	}
}

func errorCode(rec *httptest.ResponseRecorder) string {
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Code
}

// Moving or trashing a UID that does not exist is 404 NOT_FOUND, with no
// mail.moved event.
func TestMoveMissingMessageIsNotFound(t *testing.T) {
	e := newMessageEnv(t)
	e.appendRaw("INBOX", "Subject: one\r\nMessage-ID: <one@x>\r\n\r\nbody\r\n")

	move := func(uid int) *httptest.ResponseRecorder {
		return e.do(http.MethodPost, fmt.Sprintf("/api/mailboxes/%s/messages/%d/move", e.inbox.ID, uid),
			`{"target_mailbox_id":"`+e.archive.ID+`"}`)
	}
	if rec := move(1); rec.Code != http.StatusNoContent {
		t.Fatalf("move: %d %s", rec.Code, rec.Body.String())
	}
	e.drain()
	if rec := move(1); rec.Code != http.StatusNotFound || errorCode(rec) != "NOT_FOUND" {
		t.Fatalf("second move: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.do(http.MethodDelete, fmt.Sprintf("/api/mailboxes/%s/messages/999", e.archive.ID), ""); rec.Code != http.StatusConflict {
		// No Trash: permanent delete needs confirmation (unchanged).
		t.Fatalf("delete without trash: %d %s", rec.Code, rec.Body.String())
	}
	_, err := e.db.UpsertMailbox(context.Background(), e.inbox.AccountID, storagedb.MailboxUpsertParams{Name: "Trash", Delimiter: "/", Attributes: []string{`\Trash`}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.user.Create("Trash", nil); err != nil {
		t.Fatal(err)
	}
	if rec := e.do(http.MethodDelete, fmt.Sprintf("/api/mailboxes/%s/messages/999", e.inbox.ID), ""); rec.Code != http.StatusNotFound || errorCode(rec) != "NOT_FOUND" {
		t.Fatalf("trash missing: %d %s", rec.Code, rec.Body.String())
	}
	for _, ev := range e.drain() {
		if ev.Type == notify.EventMailMoved {
			t.Errorf("mail.moved published for a failed move: %+v", ev)
		}
	}
}

// Listing a mailbox whose unread count changed publishes unread.count.
func TestListPublishesChangedUnreadCount(t *testing.T) {
	e := newMessageEnv(t)
	e.appendRaw("INBOX", "Subject: a\r\n\r\nbody\r\n")
	e.appendRaw("INBOX", "Subject: b\r\n\r\nbody\r\n", imap.FlagSeen)
	list := func() {
		t.Helper()
		if rec := e.do(http.MethodGet, "/api/mailboxes/"+e.inbox.ID+"/messages", ""); rec.Code != http.StatusOK {
			t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
		}
	}
	list()
	var got []notify.UnreadCountData
	for _, ev := range e.drain() {
		if ev.Type == notify.EventUnreadCount {
			got = append(got, ev.Data.(notify.UnreadCountData))
		}
	}
	if len(got) != 1 || got[0].MailboxID != e.inbox.ID || got[0].UnreadCount != 1 {
		t.Fatalf("unread.count events = %+v", got)
	}
	list() // unchanged: nothing published
	for _, ev := range e.drain() {
		if ev.Type == notify.EventUnreadCount {
			t.Fatalf("unread.count published for an unchanged count: %+v", ev)
		}
	}
}

// The detail falls back to INTERNALDATE without a Date header; inline
// parts declared application/octet-stream are served if they are images,
// and listed as attachments otherwise.
func TestMessageDetailDateAndInlineParts(t *testing.T) {
	e := newMessageEnv(t)
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	raw := "Subject: inline\r\nMIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/html\r\n\r\n<p><img src=\"cid:img@x\"><img src=\"cid:doc@x\"><img src=\"cid:old@x\"></p>\r\n" +
		"--b\r\nContent-Type: application/octet-stream\r\nContent-ID: <img@x>\r\n\r\n" + png + "\r\n" +
		"--b\r\nContent-Type: application/octet-stream; name=\"doc.html\"\r\nContent-ID: <doc@x>\r\n\r\n<script>alert(1)</script>\r\n" +
		"--b\r\nContent-Type: image/pjpeg\r\nContent-ID: <old@x>\r\n\r\n\xff\xd8\xff\xe0\r\n" +
		"--b--\r\n"
	e.appendRaw("INBOX", raw)

	rec := e.do(http.MethodGet, "/api/mailboxes/"+e.inbox.ID+"/messages/1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Date        time.Time              `json:"date"`
		Inlines     []struct{ CID string } `json:"inlines"`
		Attachments []struct {
			PartID   string `json:"part_id"`
			Filename string `json:"filename"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Date.IsZero() || time.Since(detail.Date) > time.Hour {
		t.Errorf("date = %v, want INTERNALDATE", detail.Date)
	}
	var cids []string
	for _, in := range detail.Inlines {
		cids = append(cids, in.CID)
	}
	if strings.Join(cids, ",") != "img@x,old@x" {
		t.Errorf("inlines = %v", cids)
	}
	if len(detail.Attachments) != 1 || detail.Attachments[0].Filename != "doc.html" {
		t.Fatalf("attachments = %+v", detail.Attachments)
	}

	inline := func(cid string) *httptest.ResponseRecorder {
		return e.do(http.MethodGet, "/api/mailboxes/"+e.inbox.ID+"/messages/1/inline/"+cid, "")
	}
	if rec := inline("img@x"); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Errorf("octet-stream png: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec := inline("old@x"); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("pjpeg: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec := inline("doc@x"); rec.Code != http.StatusNotFound {
		t.Errorf("octet-stream html served inline: %d", rec.Code)
	}
	rec = e.do(http.MethodGet, "/api/mailboxes/"+e.inbox.ID+"/messages/1/attachments/"+detail.Attachments[0].PartID, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<script>") ||
		rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Errorf("attachment download: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

// Search needs a term or a date; an unknown mailbox_id is
// MAILBOX_NOT_FOUND; tz must be a zone name.
func TestSearchValidation(t *testing.T) {
	e := newMessageEnv(t)
	e.appendRaw("INBOX", "Subject: hello\r\nDate: Mon, 11 Mar 2024 23:30:00 -0700\r\n\r\nbody\r\n")
	search := func(query string) *httptest.ResponseRecorder {
		return e.do(http.MethodGet, "/api/search?account_id="+e.account+"&"+query, "")
	}
	for _, q := range []string{"q=", "q=%22%22", "q=%22+%22&from=%22%22"} {
		if rec := search(q); rec.Code != http.StatusBadRequest || errorCode(rec) != "BAD_REQUEST" {
			t.Errorf("%s: %d %s", q, rec.Code, rec.Body.String())
		}
	}
	if rec := search("q=hello&mailbox_id=nope"); rec.Code != http.StatusNotFound || errorCode(rec) != "MAILBOX_NOT_FOUND" {
		t.Errorf("unknown mailbox: %d %s", rec.Code, rec.Body.String())
	}
	for _, tz := range []string{"Nowhere/City", "Local", "+09:00"} {
		if rec := search("since=2024-03-12&tz=" + tz); rec.Code != http.StatusBadRequest {
			t.Errorf("tz %s: %d %s", tz, rec.Code, rec.Body.String())
		}
	}
	total := func(query string) int {
		t.Helper()
		rec := search(query)
		var body struct {
			Total int `json:"total"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body.String())
		}
		return body.Total
	}
	// Mar 11 in the sender's zone, Mar 12 in Tokyo.
	if n := total("since=2024-03-12&before=2024-03-12"); n != 0 {
		t.Errorf("sender's date: total %d, want 0", n)
	}
	if n := total("since=2024-03-12&before=2024-03-12&tz=Asia/Tokyo"); n != 1 {
		t.Errorf("Tokyo date: total %d, want 1", n)
	}
	if n := total("q=%22%22&since=2024-03-11&before=2024-03-11"); n != 1 {
		t.Errorf("empty quotes with a date: total %d, want 1", n)
	}
}
