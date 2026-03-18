package auth

import (
	"bytes"
	"testing"
)

func newTestCrypto(t *testing.T) *Crypto {
	t.Helper()
	key := bytes.Repeat([]byte{0x42}, 32)
	c, err := NewCrypto(key)
	if err != nil {
		t.Fatalf("NewCrypto: %v", err)
	}
	return c
}

func TestCrypto_RoundTrip(t *testing.T) {
	c := newTestCrypto(t)

	plaintext := []byte("super-secret-password")
	ciphertext, err := c.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	if bytes.Equal(ciphertext, plaintext) {
		t.Fatal("ciphertext equals plaintext")
	}

	got, err := c.Decrypt(ciphertext)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Errorf("Decrypt: got %q, want %q", got, plaintext)
	}
}

func TestCrypto_DifferentNonces(t *testing.T) {
	c := newTestCrypto(t)

	plaintext := []byte("same plaintext")
	ct1, _ := c.Encrypt(plaintext)
	ct2, _ := c.Encrypt(plaintext)

	// Each encryption should produce a different ciphertext (random nonce)
	if bytes.Equal(ct1, ct2) {
		t.Error("two encryptions of the same plaintext produced the same ciphertext (nonce reuse?)")
	}
}

func TestCrypto_TamperedCiphertext(t *testing.T) {
	c := newTestCrypto(t)

	ct, _ := c.Encrypt([]byte("hello"))
	// Flip a byte in the ciphertext (after the nonce)
	ct[len(ct)-1] ^= 0xFF

	_, err := c.Decrypt(ct)
	if err == nil {
		t.Error("Decrypt should fail on tampered ciphertext")
	}
}

func TestCrypto_EmptyPlaintext(t *testing.T) {
	c := newTestCrypto(t)

	ct, err := c.Encrypt([]byte(""))
	if err != nil {
		t.Fatalf("Encrypt empty: %v", err)
	}
	got, err := c.Decrypt(ct)
	if err != nil {
		t.Fatalf("Decrypt empty: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected empty plaintext, got %q", got)
	}
}
