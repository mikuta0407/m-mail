package imap

import (
	"context"
	"errors"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"

	dbpkg "github.com/mikuta0407/m-mail/db"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// UID 0 means "*" (the last message) to go-imap; it must never reach the
// server, or a delete/flag/move would hit the newest message.
func TestUIDZeroIsRejected(t *testing.T) {
	s := startServer(t)
	a := s.admin(t)
	appendMsg(t, a, "newest")
	a.Unselect().Wait()

	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	if err := DeleteMessage(ctx, c, "INBOX", 0, 0); !errors.Is(err, ErrMessageNotFound) {
		t.Errorf("DeleteMessage(0) = %v, want ErrMessageNotFound", err)
	}
	if err := MoveMessage(ctx, c, "INBOX", "INBOX", 0, 0); !errors.Is(err, ErrMessageNotFound) {
		t.Errorf("MoveMessage(0) = %v, want ErrMessageNotFound", err)
	}
	if _, err := StoreAndFetchFlags(ctx, c, "INBOX", 0, 0, []imap.Flag{imap.FlagSeen}, nil); !errors.Is(err, ErrMessageNotFound) {
		t.Errorf("StoreAndFetchFlags(0) = %v, want ErrMessageNotFound", err)
	}
	if n := inboxCount(t, a); n != 1 {
		t.Fatalf("INBOX has %d messages, want 1", n)
	}
}

// A UID from a mailbox whose UIDVALIDITY changed may name another message:
// operations given the old UIDVALIDITY must refuse.
func TestStaleUIDValidityIsRefused(t *testing.T) {
	s := startServer(t)
	a := s.admin(t)
	appendMsg(t, a, "one")
	sel, err := a.Select("INBOX", nil).Wait()
	if err != nil {
		t.Fatal(err)
	}
	a.Unselect().Wait()
	stale := sel.UIDValidity + 1

	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	ctx := context.Background()
	if err := DeleteMessage(ctx, c, "INBOX", 1, stale); !errors.Is(err, ErrUIDValidityChanged) {
		t.Errorf("DeleteMessage = %v, want ErrUIDValidityChanged", err)
	}
	if _, err := FetchRaw(ctx, c, "INBOX", 1, stale); !errors.Is(err, ErrUIDValidityChanged) {
		t.Errorf("FetchRaw = %v, want ErrUIDValidityChanged", err)
	}
	if n := inboxCount(t, a); n != 1 {
		t.Fatalf("INBOX has %d messages, want 1", n)
	}
	msg, err := FetchRaw(ctx, c, "INBOX", 1, sel.UIDValidity)
	if err != nil || msg.UIDValidity != sel.UIDValidity || len(msg.Raw) == 0 {
		t.Fatalf("FetchRaw with current UIDVALIDITY: %+v, %v", msg.UIDValidity, err)
	}
}

func TestFetchRawRefusesOversizedMessage(t *testing.T) {
	old := MaxMessageSize
	MaxMessageSize = 10
	t.Cleanup(func() { MaxMessageSize = old })

	s := startServer(t)
	a := s.admin(t)
	appendMsg(t, a, "big enough")
	a.Unselect().Wait()

	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	if _, err := FetchRaw(context.Background(), c, "INBOX", 1, 0); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("FetchRaw = %v, want ErrMessageTooLarge", err)
	}
}

// Without UIDPLUS the server returns no APPENDUID; the UID is then found by
// Message-ID so drafts can still be updated and deleted.
func TestAppendWithoutUIDPlusFindsUID(t *testing.T) {
	s := startServerWithCaps(t, imap.CapSet{imap.CapIMAP4rev1: {}})
	a := s.admin(t)
	appendMsg(t, a, "existing")
	a.Unselect().Wait()

	c := NewClient(s.host, s.port, "none", testUser, testPass)
	defer c.Close()
	raw := []byte("From: a@example.com\r\nMessage-Id: <draft-1@example.com>\r\nSubject: draft\r\n\r\nbody\r\n")
	uid, uidValidity, err := AppendMessage(context.Background(), c, "INBOX", nil, time.Now(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if uid != 2 || uidValidity == 0 {
		t.Fatalf("uid = %d, uidValidity = %d; want 2 and non-zero", uid, uidValidity)
	}
}

func TestFindSpecialMailbox(t *testing.T) {
	database, err := db.New(":memory:", dbpkg.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	user, err := database.CreateUser(ctx, "u@example.com", "x")
	if err != nil {
		t.Fatal(err)
	}
	acc, err := database.CreateAccount(ctx, user.ID, db.CreateAccountParams{
		IMAPHost: "h", IMAPPort: 993, IMAPTLS: "tls", SMTPHost: "h", SMTPPort: 465, SMTPTLS: "tls",
		Username: "u@example.com", Password: "p", EncryptedSecret: []byte("x"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, mb := range []db.MailboxUpsertParams{
		{Name: "INBOX", Delimiter: "."},
		{Name: "INBOX.Sent", Delimiter: "."},
		{Name: "Papierkorb", Delimiter: ".", Attributes: []string{`\Trash`}},
	} {
		if _, err := database.UpsertMailbox(ctx, acc.ID, mb); err != nil {
			t.Fatal(err)
		}
	}
	tests := map[string]string{`\Sent`: "INBOX.Sent", `\Trash`: "Papierkorb"}
	for attr, want := range tests {
		if got, err := FindSpecialMailbox(ctx, database, acc.ID, attr); err != nil || got != want {
			t.Errorf("FindSpecialMailbox(%s) = %q, %v; want %q", attr, got, err, want)
		}
	}
	if _, err := FindSpecialMailbox(ctx, database, acc.ID, `\Drafts`); !errors.Is(err, ErrSpecialMailboxNotFound) {
		t.Errorf("Drafts: err = %v, want ErrSpecialMailboxNotFound", err)
	}
}
