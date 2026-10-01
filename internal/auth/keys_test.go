package auth

import (
	"bytes"
	"testing"
)

func TestDeriveCSRFKey(t *testing.T) {
	authKey := bytes.Repeat([]byte{0x5a}, 64)
	k := DeriveCSRFKey(authKey)
	if len(k) != 32 {
		t.Fatalf("len = %d, want 32", len(k))
	}
	if bytes.Equal(k, authKey[:32]) {
		t.Error("CSRF key must not reuse session key material directly")
	}
	if !bytes.Equal(k, DeriveCSRFKey(authKey)) {
		t.Error("derivation must be deterministic")
	}
}
