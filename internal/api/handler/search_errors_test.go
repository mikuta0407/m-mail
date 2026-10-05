package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	imap "github.com/emersion/go-imap/v2"
)

func TestSearchErrorMapping(t *testing.T) {
	h := &SearchHandler{}
	cases := []struct {
		err        error
		status     int
		wantInBody string
	}{
		{fmt.Errorf("uid search: %w", &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeBadCharset}), http.StatusBadRequest, "SEARCH_CHARSET_UNSUPPORTED"},
		{fmt.Errorf("select X: %w", &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeNonExistent}), http.StatusNotFound, "MAILBOX_NOT_FOUND"},
		{fmt.Errorf("select X: %w", &imap.Error{Type: imap.StatusResponseTypeNo, Text: "Mailbox doesn't exist: X"}), http.StatusNotFound, "MAILBOX_NOT_FOUND"},
		{fmt.Errorf("boom"), http.StatusBadGateway, "IMAP_ERROR"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		h.writeSearchError(rec, "acc", tc.err) // nil manager: no resync
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.wantInBody) {
			t.Errorf("%v: got %d %s", tc.err, rec.Code, rec.Body.String())
		}
	}
}
