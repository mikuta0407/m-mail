package searchd

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/mikuta0407/m-mail/internal/config"
)

// Config is read from SEARCHD_* environment variables.
type Config struct {
	Listen    string
	Token     string
	TLSCert   string
	TLSKey    string
	AllowFrom []netip.Prefix
	IMAPRoot  string // folder of the IMAP folders, relative to the mail root
	Notmuch   string // the notmuch command
}

const minTokenLength = 32

// LoadConfig reads and checks the configuration. Listening on anything but
// a loopback address requires TLS and a client allowlist.
func LoadConfig() (*Config, error) {
	cfg := &Config{
		Listen:  envOr("SEARCHD_LISTEN", "127.0.0.1:8090"),
		Token:   os.Getenv("SEARCHD_TOKEN"),
		TLSCert: os.Getenv("SEARCHD_TLS_CERT"),
		TLSKey:  os.Getenv("SEARCHD_TLS_KEY"),
		Notmuch: envOr("SEARCHD_NOTMUCH", "notmuch"),
	}
	if len(cfg.Token) < minTokenLength {
		return nil, fmt.Errorf("SEARCHD_TOKEN: at least %d characters are required (e.g. openssl rand -hex 32)", minTokenLength)
	}
	if (cfg.TLSCert == "") != (cfg.TLSKey == "") {
		return nil, errors.New("SEARCHD_TLS_CERT and SEARCHD_TLS_KEY must be set together")
	}
	var err error
	if cfg.AllowFrom, err = config.ParsePrefixes(os.Getenv("SEARCHD_ALLOW_FROM")); err != nil {
		return nil, fmt.Errorf("SEARCHD_ALLOW_FROM: %w", err)
	}
	if root := strings.Trim(os.Getenv("SEARCHD_IMAP_ROOT"), "/"); root != "" {
		cfg.IMAPRoot = path.Clean(root)
		if !filepath.IsLocal(cfg.IMAPRoot) {
			return nil, errors.New("SEARCHD_IMAP_ROOT must be a path below the mail root")
		}
		if cfg.IMAPRoot == "." {
			cfg.IMAPRoot = ""
		}
	}
	host, _, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("SEARCHD_LISTEN: %w", err)
	}
	if !isLoopback(host) {
		if cfg.TLSCert == "" {
			return nil, errors.New("SEARCHD_TLS_CERT and SEARCHD_TLS_KEY are required unless SEARCHD_LISTEN is a loopback address")
		}
		if len(cfg.AllowFrom) == 0 {
			return nil, errors.New("SEARCHD_ALLOW_FROM is required unless SEARCHD_LISTEN is a loopback address")
		}
	}
	return cfg, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
