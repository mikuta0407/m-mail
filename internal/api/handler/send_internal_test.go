package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emersion/go-message/mail"
	"github.com/go-chi/chi/v5"

	dbpkg "github.com/mikuta0407/m-mail/db"
	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

func TestComposeMIME_BccOnlyInFullCopy(t *testing.T) {
	account := db.Account{SenderName: "Alice", Username: "alice-login", EmailAddress: "alice@example.com"}
	msg, err := composeMIME(account,
		mustRecipients(t, []string{"to@example.com"}, nil, []string{"secret@example.com"}),
		"Hi", "body", "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(bytes.ToLower(msg.Deliver), []byte("bcc:")) ||
		bytes.Contains(msg.Deliver, []byte("secret@example.com")) {
		t.Errorf("delivered message leaks Bcc:\n%s", msg.Deliver)
	}
	if !bytes.Contains(msg.Full, []byte("secret@example.com")) {
		t.Errorf("Sent copy should keep Bcc:\n%s", msg.Full)
	}

	deliver := readHeader(t, msg.Deliver)
	full := readHeader(t, msg.Full)
	if deliver.Get("Message-Id") == "" || deliver.Get("Message-Id") != full.Get("Message-Id") {
		t.Errorf("Message-ID differs: %q vs %q", deliver.Get("Message-Id"), full.Get("Message-Id"))
	}
	if from := deliver.Get("From"); !strings.Contains(from, "alice@example.com") {
		t.Errorf("From = %q, want email_address rather than username", from)
	}
}

func TestComposeMIME_NoBcc(t *testing.T) {
	msg, err := composeMIME(db.Account{Username: "a@example.com"},
		mustRecipients(t, []string{"to@example.com"}, nil, nil), "Hi", "body", "<p>body</p>", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(msg.Deliver, msg.Full) {
		t.Error("without Bcc both copies should be identical")
	}
}

func readHeader(t *testing.T, raw []byte) mail.Header {
	t.Helper()
	r, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return r.Header
}

func mustRecipients(t *testing.T, to, cc, bcc []string) recipients {
	t.Helper()
	r, err := parseRecipients(to, cc, bcc, true)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Only the account's own Drafts mailbox may be recorded for deletion after
// sending.
func TestIsDraftsMailbox(t *testing.T) {
	ctx := context.Background()
	database, err := db.New(":memory:", dbpkg.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	h := &SendHandler{db: database}

	newAccount := func(email string) db.Account {
		user, err := database.CreateUser(ctx, email, "pw")
		if err != nil {
			t.Fatal(err)
		}
		acc, err := database.CreateAccount(ctx, user.ID, db.CreateAccountParams{
			IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
			SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
			Username: email, EncryptedSecret: []byte("enc"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return acc
	}
	mine, other := newAccount("me@example.com"), newAccount("other@example.com")
	upsert := func(acc db.Account, name string, attrs ...string) db.Mailbox {
		mb, err := database.UpsertMailbox(ctx, acc.ID, db.MailboxUpsertParams{Name: name, Attributes: attrs})
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	myDrafts := upsert(mine, "Entw&APw-rfe", `\Drafts`)
	myInbox := upsert(mine, "INBOX")
	otherDrafts := upsert(other, "Drafts", `\Drafts`)

	if !h.isDraftsMailbox(ctx, mine.ID, myDrafts.ID) {
		t.Error("own Drafts mailbox rejected")
	}
	if h.isDraftsMailbox(ctx, mine.ID, myInbox.ID) {
		t.Error("INBOX accepted as Drafts")
	}
	if h.isDraftsMailbox(ctx, mine.ID, otherDrafts.ID) {
		t.Error("another user's Drafts accepted")
	}
	if h.isDraftsMailbox(ctx, mine.ID, "no-such-id") {
		t.Error("unknown mailbox accepted")
	}
}

// Draft update/delete expunge without Trash, so they must refuse any
// mailbox but the account's Drafts.
func TestResolveMailboxForDraftRejectsOtherMailboxes(t *testing.T) {
	ctx := context.Background()
	database, err := db.New(":memory:", dbpkg.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	user, _ := database.CreateUser(ctx, "me@example.com", "pw")
	acc, err := database.CreateAccount(ctx, user.ID, db.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "me@example.com", EncryptedSecret: []byte("enc"),
	})
	if err != nil {
		t.Fatal(err)
	}
	inbox, _ := database.UpsertMailbox(ctx, acc.ID, db.MailboxUpsertParams{Name: "INBOX"})
	_, _ = database.UpsertMailbox(ctx, acc.ID, db.MailboxUpsertParams{Name: "Drafts", Attributes: []string{`\Drafts`}})

	h := &SendHandler{db: database}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/drafts/"+inbox.ID+"/1", nil)
	if _, _, ok := h.resolveMailboxForDraft(rec, req, user.ID, inbox.ID); ok {
		t.Fatal("INBOX accepted as a draft mailbox")
	}
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "NOT_DRAFTS_MAILBOX") {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}

func TestParseUIDRejectsZero(t *testing.T) {
	for uid, wantOK := range map[string]bool{"0": false, "1": true, "-1": false, "4294967296": false, "x": false} {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("uid", uid)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		if _, ok := parseUID(httptest.NewRecorder(), req); ok != wantOK {
			t.Errorf("parseUID(%q) ok = %v, want %v", uid, ok, wantOK)
		}
	}
}

func TestValidFlag(t *testing.T) {
	for flag, want := range map[string]bool{
		`\Seen`: true, `\flagged`: true, "$Label1": true, "Junk": true,
		`\Recent`: false, `\Custom`: false, "a b": false, "": false, "x(y": false, "日本": false,
	} {
		if got := validFlag(flag); got != want {
			t.Errorf("validFlag(%q) = %v, want %v", flag, got, want)
		}
	}
}

// The Message-ID must use the sender's domain, not the server's hostname.
func TestComposeMIME_MessageIDUsesSenderDomain(t *testing.T) {
	msg, err := composeMIME(db.Account{EmailAddress: "a@example.org"},
		mustRecipients(t, []string{"b@example.com"}, nil, nil), "Hi", "body", "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h := readHeader(t, msg.Deliver)
	id, err := h.MessageID()
	if err != nil || !strings.HasSuffix(id, "@example.org") {
		t.Fatalf("Message-ID = %q (%v), want ...@example.org", id, err)
	}
}

func TestParseRecipients(t *testing.T) {
	r, err := parseRecipients(
		[]string{`"Bob Smith" <bob@example.com>`, "carol@example.com, Dave <dave@example.com>"},
		[]string{" ", "BOB@example.com"},
		[]string{"=?UTF-8?B?5aSq6YOO?= <taro@example.jp>"},
		true)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(r.envelope(), ",")
	if want := "bob@example.com,carol@example.com,dave@example.com,taro@example.jp"; got != want {
		t.Errorf("envelope = %q, want %q (bare addr-specs, deduplicated)", got, want)
	}
	if r.To[0].Name != "Bob Smith" || r.BCC[0].Name != "太郎" {
		t.Errorf("display names lost: %+v %+v", r.To[0], r.BCC[0])
	}

	for _, bad := range []string{"not an address", "a@b.com>", "x@y\r\nBcc: evil@example.com"} {
		if _, err := parseRecipients([]string{bad}, nil, nil, true); err == nil {
			t.Errorf("parseRecipients(%q) succeeded, want error", bad)
		}
	}
	// Drafts keep whatever was typed.
	r, err = parseRecipients([]string{"half typed"}, nil, nil, false)
	if err != nil || len(r.To) != 1 || r.To[0].Name != "half typed" || r.To[0].Address != incompleteAddress {
		t.Errorf("lenient parse = %+v, %v", r.To, err)
	}
	// ...but such a placeholder is never sent to.
	if _, err := parseRecipients([]string{"x <" + incompleteAddress + ">"}, nil, nil, true); err == nil {
		t.Error("placeholder address accepted for sending")
	}
}

func TestComposeMIME_DisplayNameInHeader(t *testing.T) {
	msg, err := composeMIME(db.Account{EmailAddress: "a@example.com"},
		mustRecipients(t, []string{`"Bob Smith" <bob@example.com>`}, nil, nil), "Hi", "body", "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h := readHeader(t, msg.Deliver)
	to, err := h.AddressList("To")
	if err != nil || len(to) != 1 || to[0].Name != "Bob Smith" || to[0].Address != "bob@example.com" {
		t.Errorf("To = %v (%v), raw %q", to, err, h.Get("To"))
	}
}

func TestComposeMIME_ThreadingHeaders(t *testing.T) {
	for _, tc := range []struct{ inReplyTo, refs string }{
		{"<p@example.com>", "<r1@example.com> <p@example.com>"},
		{"p@example.com", "r1@example.com"},
		{"<p@example.com>", "<r1@example.com><p@example.com>"},
	} {
		msg, err := composeMIME(db.Account{EmailAddress: "a@example.com"},
			mustRecipients(t, []string{"b@example.com"}, nil, nil), "Re: x", "body", "", tc.inReplyTo, tc.refs, nil)
		if err != nil {
			t.Fatal(err)
		}
		h := readHeader(t, msg.Deliver)
		if got := h.Get("In-Reply-To"); got != "<p@example.com>" {
			t.Errorf("%+v: In-Reply-To = %q", tc, got)
		}
		if got := h.Get("References"); got != "<r1@example.com> <p@example.com>" {
			t.Errorf("%+v: References = %q", tc, got)
		}
	}
}

// display_name is a UI label ("仕事用"); it must not become the From name.
func TestComposeMIME_NoDisplayNameFallback(t *testing.T) {
	msg, err := composeMIME(db.Account{DisplayName: "仕事用", EmailAddress: "a@example.com"},
		mustRecipients(t, []string{"b@example.com"}, nil, nil), "Hi", "body", "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	h := readHeader(t, msg.Deliver)
	from, err := h.AddressList("From")
	if err != nil || len(from) != 1 || from[0].Name != "" || from[0].Address != "a@example.com" {
		t.Fatalf("From = %v (%v)", from, err)
	}
}

func TestNormalizeOriginalAction(t *testing.T) {
	for in, want := range map[string]string{"": "", "reply": "reply", "Reply-All": "reply", "forward": "forward"} {
		if got, ok := normalizeOriginalAction(in); !ok || got != want {
			t.Errorf("normalizeOriginalAction(%q) = %q, %v", in, got, ok)
		}
	}
	if _, ok := normalizeOriginalAction("delete"); ok {
		t.Error("unknown action accepted")
	}
}

func TestSendRecordsOriginalAndOutboxGetShape(t *testing.T) {
	ctx := context.Background()
	database, err := db.New(":memory:", dbpkg.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	newAccount := func(email string) (db.User, db.Account) {
		user, err := database.CreateUser(ctx, email, "pw")
		if err != nil {
			t.Fatal(err)
		}
		acc, err := database.CreateAccount(ctx, user.ID, db.CreateAccountParams{
			IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
			SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
			Username: email, EncryptedSecret: []byte("enc"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return user, acc
	}
	me, myAcc := newAccount("me@example.com")
	_, otherAcc := newAccount("other@example.com")
	myInbox, _ := database.UpsertMailbox(ctx, myAcc.ID, db.MailboxUpsertParams{Name: "INBOX"})
	otherInbox, _ := database.UpsertMailbox(ctx, otherAcc.ID, db.MailboxUpsertParams{Name: "INBOX"})

	sessions := auth.NewSessionStore(bytes.Repeat([]byte{0x05}, 64), nil, false)
	rec := httptest.NewRecorder()
	if err := sessions.SetUserID(rec, httptest.NewRequest(http.MethodGet, "/", nil), me.ID, 0); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	h := &SendHandler{db: database, sessions: sessions}

	send := func(body string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(body))
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.SendMessage(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("send: status %d body %s", rec.Code, rec.Body)
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	res := send(`{"account_id":"` + myAcc.ID + `","to":["x@example.com"],"subject":"re","body_text":"b",
		"original_mailbox_id":"` + myInbox.ID + `","original_uid":5,"original_uid_validity":9,"original_action":"reply"}`)
	item, err := database.GetOutboxItem(ctx, me.ID, res["outbox_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if item.Original != (db.OutboxOriginal{MailboxID: myInbox.ID, UID: 5, UIDValidity: 9, Action: "reply"}) {
		t.Fatalf("original = %+v", item.Original)
	}

	// Another user's mailbox is ignored.
	res = send(`{"account_id":"` + myAcc.ID + `","to":["x@example.com"],"subject":"fw","body_text":"b",
		"original_mailbox_id":"` + otherInbox.ID + `","original_uid":5,"original_action":"forward"}`)
	item, _ = database.GetOutboxItem(ctx, me.ID, res["outbox_id"].(string))
	if item.Original.MailboxID != "" {
		t.Fatalf("foreign original recorded: %+v", item.Original)
	}

	// GET /api/outbox/{id} shape.
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", item.ID)
	req := httptest.NewRequest(http.MethodGet, "/api/outbox/"+item.ID, nil)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	h.OutboxGet(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("outbox get: %d %s", rec.Code, rec.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["error"] != "" || got["draft_saved"] != false || got["status"] != "pending" {
		t.Fatalf("outbox get = %v", got)
	}
	if rr, ok := got["rejected_recipients"].([]any); !ok || len(rr) != 0 {
		t.Fatalf("rejected_recipients = %#v, want []", got["rejected_recipients"])
	}
	if d, ok := got["delivered_to"].([]any); !ok || len(d) != 0 {
		t.Fatalf("delivered_to = %#v, want []", got["delivered_to"])
	}
	if p, ok := got["pending_recipients"].([]any); !ok || len(p) != 1 || p[0] != "x@example.com" {
		t.Fatalf("pending_recipients = %#v", got["pending_recipients"])
	}
	if got["post_delivery_done"] != false {
		t.Fatalf("post_delivery_done = %v before delivery", got["post_delivery_done"])
	}

	// A source draft that cannot be read (here: IMAP unavailable, or not
	// the user's) leaves the message without an original.
	res = send(`{"account_id":"` + myAcc.ID + `","to":["x@example.com"],"subject":"re","body_text":"b",
		"source_draft":{"mailbox_id":"` + otherInbox.ID + `","uid":3}}`)
	item, _ = database.GetOutboxItem(ctx, me.ID, res["outbox_id"].(string))
	if item.Original.MailboxID != "" {
		t.Fatalf("original from an unreadable source draft: %+v", item.Original)
	}
}

// A draft with incomplete recipients keeps exactly what was typed: valid
// headers (7-bit, encoded words) that parse back to the typed text.
func TestComposeMIME_DraftKeepsUnparsableRecipients(t *testing.T) {
	typed := []string{"<yamada@>", "<山田@>", `"Doe, John <j"@x.com`, "half typed", "山田@example.jp", "ok@example.com"}
	rcpt, err := parseRecipients(typed, nil, []string{"<bcc@"}, false)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := composeMIME(db.Account{EmailAddress: "me@example.com"}, rcpt, "s", "b", "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := bytes.Cut(msg.Full, []byte("\r\n\r\n"))
	for _, c := range head {
		if c >= 0x80 {
			t.Fatalf("raw 8-bit byte in header:\n%s", head)
		}
	}
	h := readHeader(t, msg.Full)
	to, err := h.AddressList("To")
	if err != nil {
		t.Fatalf("To does not parse: %v (%q)", err, h.Get("To"))
	}
	if len(to) != len(typed) {
		t.Fatalf("To = %+v", to)
	}
	for i, want := range typed[:5] {
		if to[i].Name != want || to[i].Address != incompleteAddress {
			t.Errorf("To[%d] = %+v, want name %q", i, to[i], want)
		}
	}
	if to[5].Address != "ok@example.com" {
		t.Errorf("To[5] = %+v", to[5])
	}
	bcc, err := h.AddressList("Bcc")
	if err != nil || len(bcc) != 1 || bcc[0].Name != "<bcc@" {
		t.Errorf("Bcc = %+v, %v", bcc, err)
	}
}

func TestComposeMIME_ExtraHeaderOnlyWhenGiven(t *testing.T) {
	rcpt := mustRecipients(t, []string{"a@example.com"}, nil, nil)
	o := db.OutboxOriginal{MailboxID: "mb", UID: 3, UIDValidity: 9, Action: db.OriginalActionForward}
	msg, err := composeMIME(db.Account{EmailAddress: "me@example.com"}, rcpt, "s", "b", "", "", "", nil, originalHeaders(o)...)
	if err != nil {
		t.Fatal(err)
	}
	full := readHeader(t, msg.Full)
	got, ok := db.ParseOutboxOriginal(full.Get(db.OriginalHeader))
	if !ok || got != o {
		t.Fatalf("original = %+v, %v", got, ok)
	}
	msg, err = composeMIME(db.Account{EmailAddress: "me@example.com"}, rcpt, "s", "b", "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	full = readHeader(t, msg.Full)
	if v := full.Get(db.OriginalHeader); v != "" || msg.MessageID == "" {
		t.Fatalf("header %q, message id %q", v, msg.MessageID)
	}
}

// A draft reference outside the Drafts mailbox is refused, so the client can
// send without it (instead of the draft silently staying behind).
func TestSendRejectsDraftOutsideDrafts(t *testing.T) {
	ctx := context.Background()
	database, err := db.New(":memory:", dbpkg.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	user, _ := database.CreateUser(ctx, "me@example.com", "pw")
	acc, err := database.CreateAccount(ctx, user.ID, db.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPTLS: "starttls",
		Username: "me@example.com", EncryptedSecret: []byte("enc"),
	})
	if err != nil {
		t.Fatal(err)
	}
	inbox, _ := database.UpsertMailbox(ctx, acc.ID, db.MailboxUpsertParams{Name: "INBOX"})
	drafts, _ := database.UpsertMailbox(ctx, acc.ID, db.MailboxUpsertParams{Name: "Drafts", Attributes: []string{`\Drafts`}})

	sessions := auth.NewSessionStore(bytes.Repeat([]byte{0x05}, 64), nil, false)
	rec := httptest.NewRecorder()
	if err := sessions.SetUserID(rec, httptest.NewRequest(http.MethodGet, "/", nil), user.ID, 0); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	h := &SendHandler{db: database, sessions: sessions}
	send := func(mailboxID string) *httptest.ResponseRecorder {
		body := `{"account_id":"` + acc.ID + `","to":["x@example.com"],"subject":"s","body_text":"b",
			"draft_mailbox_id":"` + mailboxID + `","draft_uid":4}`
		req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(body))
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.SendMessage(rec, req)
		return rec
	}
	if rec := send(inbox.ID); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "NOT_DRAFTS_MAILBOX") {
		t.Fatalf("INBOX draft: %d %s", rec.Code, rec.Body)
	}
	rec = send(drafts.ID)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("Drafts draft: %d %s", rec.Code, rec.Body)
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	item, err := database.GetOutboxItem(ctx, user.ID, out["outbox_id"].(string))
	if err != nil || item.DraftMailboxID != drafts.ID || item.DraftUID != 4 {
		t.Fatalf("draft not recorded: %+v %v", item, err)
	}

	// A draft whose UID is unknown and cannot be found yet (server without
	// UIDPLUS) is recorded by Message-ID, for the worker to delete it.
	body := `{"account_id":"` + acc.ID + `","to":["x@example.com"],"subject":"s","body_text":"b",
		"draft_mailbox_id":"` + drafts.ID + `","draft_uid":0,"draft_message_id":"<d1@example.com>"}`
	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(body))
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	h.SendMessage(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("draft by Message-ID: %d %s", rec.Code, rec.Body)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	item, err = database.GetOutboxItem(ctx, user.ID, out["outbox_id"].(string))
	if err != nil || item.DraftMailboxID != drafts.ID || item.DraftUID != 0 || item.DraftMessageID != "<d1@example.com>" {
		t.Fatalf("draft by Message-ID not recorded: %+v %v", item, err)
	}
}
