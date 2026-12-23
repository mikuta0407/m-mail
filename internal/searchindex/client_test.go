package searchindex

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewClientRequiresTLS(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://index.example.com:8090": true,
		"http://127.0.0.1:8090":          true,
		"http://localhost:8090":          true,
		"http://index.example.com:8090":  false,
		"index.example.com":              false,
		"":                               false,
	} {
		if _, err := NewClient(Config{URL: url, Token: "t", AccountID: "1"}); (err == nil) != ok {
			t.Errorf("%q: err = %v", url, err)
		}
	}
	if _, err := NewClient(Config{URL: "https://x", AccountID: "1"}); err == nil {
		t.Error("missing token accepted")
	}
	if _, err := NewClient(Config{URL: "https://x", Token: "t"}); err == nil {
		t.Error("missing account accepted")
	}
}

func TestNilClientServesNothing(t *testing.T) {
	var c *Client
	if c.Serves("1") {
		t.Error("nil client serves an account")
	}
}

func TestRawSizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.(http.Flusher).Flush() // no Content-Length
		w.Write(make([]byte, 100))
	}))
	defer srv.Close()
	c, err := NewClient(Config{URL: srv.URL, Token: "t", AccountID: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := c.Raw(context.Background(), "m@x", 100); err != nil || len(raw) != 100 {
		t.Errorf("at the limit: %d bytes, %v", len(raw), err)
	}
	if _, err := c.Raw(context.Background(), "m@x", 99); !errors.Is(err, ErrTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
}
