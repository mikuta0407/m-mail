package config

import (
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	DBPath         string // SQLite file path
	AppSecretKey   []byte // 32 bytes for AES-256
	SessionAuthKey []byte // 64 bytes
	SessionEncKey  []byte // 32 bytes (optional)
	ListenAddr     string
	LogLevel       string
	Secure         bool   // true in production (HTTPS); sets Secure flag on cookies
	AppName        string // display name shown in the UI (default: m-mail)
	AccentColor    string // Radix UI accent color token (default: blue)

	// AllowRegistration forces self-registration on/off when set via
	// ALLOW_REGISTRATION. nil = not set; admins control it from the UI.
	AllowRegistration *bool
	// TrustedProxies lists reverse proxies whose X-Forwarded-For / X-Real-IP
	// headers are trusted for the client IP (TRUSTED_PROXIES, comma-separated
	// IPs or CIDRs). Empty = never trust these headers.
	TrustedProxies []netip.Prefix
	// AllowPrivateMailHosts permits IMAP/SMTP hosts that resolve to
	// loopback/private/link-local addresses (ALLOW_PRIVATE_MAIL_HOSTS).
	// Default false: such hosts are rejected to prevent SSRF.
	AllowPrivateMailHosts bool
}

func Load() (*Config, error) {
	cfg := &Config{
		DBPath:      getEnv("DB_PATH", "./m-mail.db"),
		ListenAddr:  getEnv("LISTEN_ADDR", ":8080"),
		LogLevel:    getEnv("LOG_LEVEL", "info"),
		Secure:      os.Getenv("SECURE") == "true",
		AppName:     getEnv("APP_NAME", "m-mail"),
		AccentColor: getEnv("ACCENT_COLOR", "blue"),
	}

	if v := os.Getenv("ALLOW_PRIVATE_MAIL_HOSTS"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("ALLOW_PRIVATE_MAIL_HOSTS: %w", err)
		}
		cfg.AllowPrivateMailHosts = b
	}

	if v := os.Getenv("ALLOW_REGISTRATION"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("ALLOW_REGISTRATION: %w", err)
		}
		cfg.AllowRegistration = &b
	}

	proxies, err := parsePrefixes(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return nil, fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	cfg.TrustedProxies = proxies

	secretHex := mustEnv("APP_SECRET_KEY")
	key, err := decodeHexKey(secretHex, 32)
	if err != nil {
		return nil, fmt.Errorf("APP_SECRET_KEY: %w", err)
	}
	cfg.AppSecretKey = key

	authKeyHex := mustEnv("SESSION_AUTH_KEY")
	authKey, err := decodeHexKey(authKeyHex, 64)
	if err != nil {
		return nil, fmt.Errorf("SESSION_AUTH_KEY: %w", err)
	}
	cfg.SessionAuthKey = authKey

	if encKeyHex := os.Getenv("SESSION_ENC_KEY"); encKeyHex != "" {
		encKey, err := decodeHexKey(encKeyHex, 32)
		if err != nil {
			return nil, fmt.Errorf("SESSION_ENC_KEY: %w", err)
		}
		cfg.SessionEncKey = encKey
	}

	return cfg, nil
}

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		fmt.Fprintf(os.Stderr, "fatal: required environment variable %s is not set\n", key)
		os.Exit(1)
	}
	return v
}

func getEnv(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}

func decodeHexKey(s string, expectedLen int) ([]byte, error) {
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("invalid hex: %w", err)
	}
	if len(b) != expectedLen {
		return nil, fmt.Errorf("expected %d bytes, got %d", expectedLen, len(b))
	}
	return b, nil
}

// parsePrefixes parses a comma-separated list of IPs and CIDRs.
// A bare IP is treated as a single-address prefix.
func parsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			p, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, err
			}
			out = append(out, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, err
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}
