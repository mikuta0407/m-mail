package middleware

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestDedupeCookie(t *testing.T) {
	var got []string
	h := DedupeCookie("_csrf", false)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = nil
		for _, c := range r.Cookies() {
			got = append(got, c.Name+"="+c.Value)
		}
	}))

	t.Run("single cookie untouched", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/mailboxes/3/messages/9/move", nil)
		req.Header.Set("Cookie", "_csrf=root; m-mail-session=s")
		h.ServeHTTP(rec, req)
		if want := []string{"_csrf=root", "m-mail-session=s"}; !slices.Equal(got, want) {
			t.Fatalf("cookies = %v, want %v", got, want)
		}
		if sc := rec.Header().Values("Set-Cookie"); len(sc) != 0 {
			t.Fatalf("unexpected Set-Cookie: %v", sc)
		}
	})

	t.Run("path-scoped duplicates removed", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/mailboxes/3/messages/9/move", nil)
		// Longer paths first, as browsers send them.
		req.Header.Set("Cookie", "_csrf=deep; m-mail-session=s; _csrf=api; _csrf=root")
		h.ServeHTTP(rec, req)
		if want := []string{"m-mail-session=s", "_csrf=root"}; !slices.Equal(got, want) {
			t.Fatalf("cookies = %v, want %v", got, want)
		}
		var paths []string
		for _, c := range rec.Result().Cookies() {
			if c.Name != "_csrf" || c.MaxAge >= 0 {
				t.Fatalf("unexpected Set-Cookie %v", c)
			}
			paths = append(paths, c.Path)
		}
		want := []string{"/api/mailboxes/3/messages/9", "/api/mailboxes/3/messages", "/api/mailboxes/3", "/api/mailboxes", "/api"}
		if !slices.Equal(paths, want) {
			t.Fatalf("expired paths = %v, want %v", paths, want)
		}
	})
}
