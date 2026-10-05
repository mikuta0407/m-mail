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
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

// A filter cannot be saved with a source that holds no mail (\Noselect)
// or whose only sources are its target.
func TestFilterCreate_RejectsUselessSources(t *testing.T) {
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
	mailbox := func(name string, attrs ...string) storagedb.Mailbox {
		mb, err := db.UpsertMailbox(ctx, acc.ID, storagedb.MailboxUpsertParams{Name: name, Delimiter: "/", Attributes: attrs})
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	inbox, parent, target := mailbox("INBOX"), mailbox("Parent", `\Noselect`), mailbox("Target")

	h := handler.NewFilterHandler(db, sessions, manager)
	r := chi.NewRouter()
	r.Post("/api/filters", h.Create)
	create := func(sources ...string) (int, string) {
		var conds []string
		for _, id := range sources {
			conds = append(conds, fmt.Sprintf(`{"field":"mailbox","value":%q}`, id))
		}
		body := fmt.Sprintf(`{"account_id":%q,"name":"f","enabled":true,"match_mode":"all","target_mailbox_id":%q,"conditions":[%s]}`,
			acc.ID, target.ID, strings.Join(conds, ","))
		req := withCookies(httptest.NewRequest(http.MethodPost, "/api/filters", strings.NewReader(body)), sessionCookies(t, sessions, user, 0))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var res struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res.Code
	}

	if status, code := create(parent.ID); status != http.StatusBadRequest || code != "MAILBOX_NOT_SELECTABLE" {
		t.Fatalf("noselect source: %d %s", status, code)
	}
	if status, code := create(inbox.ID, parent.ID); status != http.StatusBadRequest || code != "MAILBOX_NOT_SELECTABLE" {
		t.Fatalf("noselect among sources: %d %s", status, code)
	}
	if status, code := create(target.ID); status != http.StatusBadRequest || code != "SAME_MAILBOX" {
		t.Fatalf("source = target: %d %s", status, code)
	}
	if status, code := create(inbox.ID, target.ID); status != http.StatusCreated {
		t.Fatalf("valid filter: %d %s", status, code)
	}
	if filters, _ := db.ListFilters(ctx, user); len(filters) != 1 {
		t.Fatalf("stored %d filters, want 1", len(filters))
	}
}
