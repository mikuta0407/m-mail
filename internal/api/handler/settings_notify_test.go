package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/mikuta0407/m-mail/internal/api/handler"
	imappkg "github.com/mikuta0407/m-mail/internal/imap"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

// Enabling notifications is refused for a mailbox that cannot be watched
// (\Noselect) and beyond the per-account IDLE limit; nothing is stored.
func TestNotificationUpdate_RejectsUnwatchable(t *testing.T) {
	db := openTestDB(t)
	sessions := newTestSessions()
	manager, _ := newTestManager(t, db)
	ctx := context.Background()
	user := createTestUser(t, db, "owner@example.com", "pw")
	acc, err := db.CreateAccount(ctx, user, storagedb.CreateAccountParams{
		IMAPHost: "127.0.0.1", IMAPPort: 1, IMAPTLS: "none",
		SMTPHost: "127.0.0.1", SMTPPort: 1, SMTPTLS: "none",
		Username: "owner", EncryptedSecret: []byte("x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := handler.NewSettingsHandler(db, sessions, manager)
	r := chi.NewRouter()
	r.Put("/api/settings/notifications/{mailboxID}", h.NotificationUpdate)
	put := func(mailboxID string) *httptest.ResponseRecorder {
		req := withCookies(httptest.NewRequest(http.MethodPut, "/api/settings/notifications/"+mailboxID,
			strings.NewReader(`{"notify_enabled":true,"desktop_enabled":true}`)), sessionCookies(t, sessions, user, 0))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	code := func(rec *httptest.ResponseRecorder) string {
		var body struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return body.Code
	}

	parent, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "Parent", Delimiter: "/", Attributes: []string{`\Noselect`}})
	if err != nil {
		t.Fatal(err)
	}
	if rec := put(parent.ID); rec.Code != http.StatusBadRequest || code(rec) != "MAILBOX_NOT_SELECTABLE" {
		t.Fatalf("noselect: %d %s", rec.Code, rec.Body.String())
	}

	for i := 0; i < imappkg.MaxIDLEConnections; i++ {
		mb, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: fmt.Sprintf("F%d", i), Delimiter: "/"})
		if err != nil {
			t.Fatal(err)
		}
		if rec := put(mb.ID); rec.Code != http.StatusOK {
			t.Fatalf("mailbox %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	extra, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: "Extra", Delimiter: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if rec := put(extra.ID); rec.Code != http.StatusConflict || code(rec) != "IDLE_LIMIT_REACHED" {
		t.Fatalf("over limit: %d %s", rec.Code, rec.Body.String())
	}
	for _, id := range []string{parent.ID, extra.ID} {
		pref, err := db.GetNotificationPref(ctx, user, id)
		if err != nil || pref.NotifyEnabled {
			t.Fatalf("pref of refused mailbox stored: %+v, %v", pref, err)
		}
	}
}
