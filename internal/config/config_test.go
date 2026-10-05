package config

import (
	"strings"
	"testing"
)

func TestDecodeHexKeyRejectsPlaceholders(t *testing.T) {
	if _, err := decodeHexKey(strings.Repeat("00", 32), 32); err == nil {
		t.Error("all-zero key accepted")
	}
	if _, err := decodeHexKey(strings.Repeat("ab", 32), 32); err == nil {
		t.Error("repeated-byte key accepted")
	}
	if _, err := decodeHexKey("00"+strings.Repeat("ab", 31), 32); err != nil {
		t.Errorf("valid key rejected: %v", err)
	}
}

func TestLoadLimits(t *testing.T) {
	t.Setenv("APP_SECRET_KEY", "01"+strings.Repeat("ab", 31))
	t.Setenv("SESSION_AUTH_KEY", "01"+strings.Repeat("ab", 63))
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxAccountsPerUser != 3 || cfg.MaxMessageSize != 50<<20 {
		t.Errorf("defaults: accounts %d, size %d", cfg.MaxAccountsPerUser, cfg.MaxMessageSize)
	}
	t.Setenv("MAX_ACCOUNTS_PER_USER", "-1")
	if _, err := Load(); err == nil {
		t.Error("negative MAX_ACCOUNTS_PER_USER accepted")
	}
	t.Setenv("MAX_ACCOUNTS_PER_USER", "0")
	t.Setenv("LOG_LEVEL", "verbose")
	if _, err := Load(); err == nil {
		t.Error("invalid LOG_LEVEL accepted")
	}
}

func TestLoadSecure(t *testing.T) {
	t.Setenv("APP_SECRET_KEY", "01"+strings.Repeat("ab", 31))
	t.Setenv("SESSION_AUTH_KEY", "01"+strings.Repeat("ab", 63))
	for v, want := range map[string]bool{"": false, "true": true, "1": true, "TRUE": true, "false": false, "0": false} {
		t.Setenv("SECURE", v)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("SECURE=%q: %v", v, err)
		}
		if cfg.Secure != want {
			t.Errorf("SECURE=%q: got %v, want %v", v, cfg.Secure, want)
		}
	}
	t.Setenv("SECURE", "yes")
	if _, err := Load(); err == nil {
		t.Error("invalid SECURE accepted")
	}
}
