package imap

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"
)

const (
	maxReconnectBackoff = 5 * time.Minute
	initialBackoff      = time.Second
)

// Client wraps an imapclient.Client with a mutex for exclusive access.
// All IMAP operations must go through Do() to prevent command interleaving.
type Client struct {
	mu       sync.Mutex
	conn     *imapclient.Client
	params   connectParams
	isClosed bool
}

type connectParams struct {
	host     string
	port     string
	tlsMode  string
	username string
	password string
}

// Connect dials an IMAP server and authenticates.
// tlsMode: "tls" | "starttls" | "none"
func Connect(host, port, tlsMode, username, password string) (*Client, error) {
	p := connectParams{host: host, port: port, tlsMode: tlsMode, username: username, password: password}
	conn, err := dial(p)
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, params: p}, nil
}

// TestConnection dials, logs in, and immediately logs out.
// Used to validate account credentials before saving.
func TestConnection(host, port, tlsMode, username, password string) error {
	p := connectParams{host: host, port: port, tlsMode: tlsMode, username: username, password: password}
	conn, err := dial(p)
	if err != nil {
		return err
	}
	if err := conn.Logout().Wait(); err != nil {
		conn.Close()
		return fmt.Errorf("logout: %w", err)
	}
	return nil
}

// Do acquires the mutex, executes fn with the underlying imapclient.Client,
// and releases the mutex. All IMAP operations should use this to prevent
// concurrent command interleaving on a single connection.
func (c *Client) Do(ctx context.Context, fn func(*imapclient.Client) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Check context before acquiring the lock work
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	return fn(c.conn)
}

// Reconnect attempts to re-establish the connection using exponential backoff.
// It should be called when a connection error is detected.
func (c *Client) Reconnect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	backoff := initialBackoff
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		conn, err := dial(c.params)
		if err == nil {
			if c.conn != nil {
				c.conn.Close()
			}
			c.conn = conn
			slog.Info("imap: reconnected", "host", c.params.host)
			return nil
		}

		slog.Warn("imap: reconnect failed, retrying",
			"host", c.params.host, "error", err, "backoff", backoff)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}

		backoff *= 2
		if backoff > maxReconnectBackoff {
			backoff = maxReconnectBackoff
		}
	}
}

// Close closes the underlying IMAP connection.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil && !c.isClosed {
		c.conn.Close()
		c.isClosed = true
	}
}

// IsConnected reports whether the connection is still alive.
func (c *Client) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn != nil && !c.isClosed
}

func dial(p connectParams) (*imapclient.Client, error) {
	addr := p.host + ":" + p.port

	opts := &imapclient.Options{
		TLSConfig: &tls.Config{ServerName: p.host},
	}

	var (
		conn *imapclient.Client
		err  error
	)
	switch p.tlsMode {
	case "tls":
		conn, err = imapclient.DialTLS(addr, opts)
	case "starttls":
		conn, err = imapclient.DialStartTLS(addr, opts)
	case "none":
		conn, err = imapclient.DialInsecure(addr, nil)
	default:
		return nil, fmt.Errorf("unknown tls mode: %q", p.tlsMode)
	}
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}

	if err := conn.Login(p.username, p.password).Wait(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("login: %w", err)
	}

	return conn, nil
}
