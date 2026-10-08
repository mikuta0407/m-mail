package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mikuta0407/m-mail/internal/api/handler"
)

// An admin can rename the app; "" (or the default) goes back to APP_NAME.
func TestAdminAppName(t *testing.T) {
	db := openTestDB(t)
	h := handler.NewAdminHandler(db, handler.NewRegistration(db, nil))
	h.DefaultAppName = "m-mail"
	update := func(body string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		h.SettingsUpdate(rec, httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(body)))
		var res map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}
	name := func() string { return db.AppName(context.Background(), "m-mail") }

	if status, res := update(`{"app_name":"  Family Mail  "}`); status != http.StatusOK || res["app_name"] != "Family Mail" || res["app_name_default"] != "m-mail" {
		t.Fatalf("rename: %d %v", status, res)
	}
	if name() != "Family Mail" {
		t.Fatalf("stored name %q", name())
	}
	// Other settings leave the name alone.
	if status, _ := update(`{"registration_enabled":false}`); status != http.StatusOK || name() != "Family Mail" {
		t.Fatalf("registration update changed the name to %q (%d)", name(), status)
	}
	for _, bad := range []string{`{"app_name":"` + strings.Repeat("あ", 65) + `"}`, `{"app_name":"a\u0007b"}`} {
		if status, _ := update(bad); status != http.StatusBadRequest {
			t.Fatalf("update %s: %d", bad, status)
		}
	}
	if status, res := update(`{"app_name":""}`); status != http.StatusOK || res["app_name"] != "m-mail" || name() != "m-mail" {
		t.Fatalf("reset: %d %v (%q)", status, res, name())
	}
}
