package handler

import (
	"bytes"
	"strings"
	"testing"

	"github.com/emersion/go-message/mail"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

func TestComposeMIME_BccOnlyInFullCopy(t *testing.T) {
	account := db.Account{SenderName: "Alice", Username: "alice-login", EmailAddress: "alice@example.com"}
	msg, err := composeMIME(account,
		[]string{"to@example.com"}, nil, []string{"secret@example.com"},
		"Hi", "body", "", "", "")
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
		[]string{"to@example.com"}, nil, nil, "Hi", "body", "<p>body</p>", "", "")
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
