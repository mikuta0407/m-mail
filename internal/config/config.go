package config

import (
	"encoding/hex"
	"fmt"
	"os"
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
