package config

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/mikuta0407/m-mail/internal/searchindex"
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
	// TrustedOrigins lists extra origins (as host[:port]) whose cross-origin
	// mutations pass the CSRF origin check (TRUSTED_ORIGINS, comma-separated
	// hosts or origins). Needed when a reverse proxy rewrites the Host header,
	// so the browser's Origin no longer matches the request host.
	TrustedOrigins []string
	// AllowPrivateMailHosts permits IMAP/SMTP hosts that resolve to
	// loopback/private/link-local addresses (ALLOW_PRIVATE_MAIL_HOSTS).
	// Default false: such hosts are rejected to prevent SSRF.
	AllowPrivateMailHosts bool
	// MaxAccountsPerUser limits the mail accounts each user can add
	// (MAX_ACCOUNTS_PER_USER, default 3; 0 = unlimited).
	MaxAccountsPerUser int
	// MaxMessageSize is the largest message (bytes) the server loads to
	// display or download it (MAX_MESSAGE_SIZE_MB, default 50).
	MaxMessageSize int64

	// SearchIndex is the optional search index server (SEARCH_INDEX_*).
	// Without a URL, searches use IMAP only.
	SearchIndex searchindex.Config
}

func Load() (*Config, error) {
	cfg := &Config{
		DBPath:      getEnv("DB_PATH", "./m-mail.db"),
		ListenAddr:  getEnv("LISTEN_ADDR", ":8080"),
		LogLevel:    getEnv("LOG_LEVEL", "info"),
		AppName:     getEnv("APP_NAME", "m-mail"),
		AccentColor: getEnv("ACCENT_COLOR", "blue"),
	}

	// Parsed like the other booleans: "1"/"TRUE" must not silently mean
	// false, or every POST behind an HTTPS proxy fails the CSRF origin check.
	if v := os.Getenv("SECURE"); v != "" {
		secure, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("SECURE: must be true or false, got %q", v)
		}
		cfg.Secure = secure
	}

	switch strings.ToLower(cfg.LogLevel) {
	case "debug", "info", "warn", "error":
	default:
		return nil, fmt.Errorf("LOG_LEVEL: must be debug, info, warn or error, got %q", cfg.LogLevel)
	}

	maxAccounts, err := getNonNegativeInt("MAX_ACCOUNTS_PER_USER", 3)
	if err != nil {
		return nil, err
	}
	cfg.MaxAccountsPerUser = maxAccounts

	maxMessageMB, err := getNonNegativeInt("MAX_MESSAGE_SIZE_MB", 50)
	if err != nil {
		return nil, err
	}
	if maxMessageMB == 0 {
		return nil, fmt.Errorf("MAX_MESSAGE_SIZE_MB: must be at least 1")
	}
	cfg.MaxMessageSize = int64(maxMessageMB) << 20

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

	proxies, err := ParsePrefixes(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return nil, fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	cfg.TrustedProxies = proxies

	origins, err := parseOrigins(os.Getenv("TRUSTED_ORIGINS"))
	if err != nil {
		return nil, fmt.Errorf("TRUSTED_ORIGINS: %w", err)
	}
	cfg.TrustedOrigins = origins

	cfg.SearchIndex = searchindex.Config{
		URL:       os.Getenv("SEARCH_INDEX_URL"),
		Token:     os.Getenv("SEARCH_INDEX_TOKEN"),
		CAFile:    os.Getenv("SEARCH_INDEX_CA_FILE"),
		AccountID: os.Getenv("SEARCH_INDEX_ACCOUNT_ID"),
	}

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
	// Reject keys that are obviously placeholders (such as the all-zero
	// values in .env.example), which would make secrets and sessions
	// trivially forgeable.
	if bytes.Count(b, b[:1]) == len(b) {
		return nil, fmt.Errorf("key consists of a single repeated byte; generate one with `openssl rand -hex %d`", expectedLen)
	}
	return b, nil
}

func getNonNegativeInt(key string, defaultVal int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s: must be a non-negative integer, got %q", key, v)
	}
	return n, nil
}

// SlogLevel returns LogLevel as a slog.Level (validated by Load).
func (c *Config) SlogLevel() slog.Level {
	var l slog.Level
	_ = l.UnmarshalText([]byte(c.LogLevel))
	return l
}

// ParsePrefixes parses a comma-separated list of IPs and CIDRs.
// A bare IP is treated as a single-address prefix.
func ParsePrefixes(s string) ([]netip.Prefix, error) {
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

// parseOrigins parses a comma-separated list of hosts ("mail.example.com",
// "mail.example.com:8443") or origins ("https://mail.example.com") into the
// host[:port] form gorilla/csrf compares against the Origin header's host.
func parseOrigins(s string) ([]string, error) {
	var out []string
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		raw := item
		if !strings.Contains(raw, "://") {
			raw = "https://" + raw
		}
		u, err := url.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid origin %q: %w", item, err)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, fmt.Errorf("invalid origin %q: scheme must be http or https", item)
		}
		if u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("invalid origin %q: want a host or scheme://host[:port]", item)
		}
		host := strings.ToLower(u.Host)
		// Browsers omit the default port from Origin.
		if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
			host = strings.ToLower(u.Hostname())
			if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
		}
		out = append(out, host)
	}
	return out, nil
}
