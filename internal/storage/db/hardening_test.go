package db_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	dbpkg "github.com/mikuta0407/m-mail/db"
	storagedb "github.com/mikuta0407/m-mail/internal/storage/db"
)

// foreign_keys and busy_timeout are per-connection settings: they must also
// hold on connections database/sql opens later, not only the first one.
func TestPragmasApplyToEveryConnection(t *testing.T) {
	db, err := storagedb.New(filepath.Join(t.TempDir(), "t.db"), dbpkg.Migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Without idle connections, every query runs on a fresh connection.
	db.SetMaxIdleConns(0)
	for i := 0; i < 3; i++ {
		var fk, timeout int
		if err := db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil {
			t.Fatal(err)
		}
		if err := db.QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil {
			t.Fatal(err)
		}
		if fk != 1 || timeout != 5000 {
			t.Fatalf("connection %d: foreign_keys=%d busy_timeout=%d", i, fk, timeout)
		}
	}
}

func TestCreateAccountLimited(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	user, _ := db.CreateUser(ctx, "limit@example.com", "pw")
	other, _ := db.CreateUser(ctx, "other@example.com", "pw")
	params := storagedb.CreateAccountParams{
		IMAPHost: "imap.example.com", IMAPPort: 993, IMAPTLS: "tls",
		SMTPHost: "smtp.example.com", SMTPPort: 465, SMTPTLS: "tls",
		Username: "limit@example.com", EncryptedSecret: []byte("x"),
	}
	for i := 0; i < 2; i++ {
		if _, err := db.CreateAccountLimited(ctx, user.ID, params, 2); err != nil {
			t.Fatalf("account %d: %v", i, err)
		}
	}
	if _, err := db.CreateAccountLimited(ctx, user.ID, params, 2); !errors.Is(err, storagedb.ErrAccountLimitReached) {
		t.Fatalf("third account: err = %v, want ErrAccountLimitReached", err)
	}
	if _, err := db.CreateAccountLimited(ctx, other.ID, params, 2); err != nil {
		t.Fatalf("other user's account: %v", err)
	}
	if _, err := db.CreateAccountLimited(ctx, user.ID, params, 0); err != nil {
		t.Fatalf("unlimited: %v", err)
	}
}

// Making a non-existent (or another user's) signature the default must not
// clear the user's current default.
func TestUpdateSignatureNotFoundKeepsDefault(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	user, _ := db.CreateUser(ctx, "sig@example.com", "pw")
	sig, err := db.CreateSignature(ctx, user.ID, "main", "-- \nme", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpdateSignature(ctx, user.ID, "missing-id", "x", "y", true); !errors.Is(err, storagedb.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	sigs, err := db.ListSignatures(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sigs) != 1 || sigs[0].ID != sig.ID || !sigs[0].IsDefault {
		t.Fatalf("signatures = %+v, want %s still default", sigs, sig.ID)
	}
}
