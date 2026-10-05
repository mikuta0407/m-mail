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

func TestParseOrigins(t *testing.T) {
	got, err := parseOrigins(" mail.example.com, https://Mail.Example.org ,http://10.0.0.5:8080,https://x.example:443,https://[::1]:443, ")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"mail.example.com", "mail.example.org", "10.0.0.5:8080", "x.example", "[::1]"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}
	for _, bad := range []string{"ftp://example.com", "https://example.com/mail", "https://", "https://u@example.com", "https://example.com?x=1"} {
		if _, err := parseOrigins(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}

	t.Setenv("APP_SECRET_KEY", "01"+strings.Repeat("ab", 31))
	t.Setenv("SESSION_AUTH_KEY", "01"+strings.Repeat("ab", 63))
	t.Setenv("TRUSTED_ORIGINS", "https://example.com/path")
	if _, err := Load(); err == nil {
		t.Error("invalid TRUSTED_ORIGINS accepted")
	}
}
