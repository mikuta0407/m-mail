package imap

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/mikuta0407/m-mail/internal/netguard"
)

const (
	// dialTimeout bounds TCP connect + TLS handshake.
	dialTimeout = 30 * time.Second
	// loginTimeout bounds the greeting / STARTTLS / LOGIN exchange.
	loginTimeout = 30 * time.Second
	// commandTimeout bounds a single Do() call. When exceeded the connection
	// is closed (go-imap has no per-command cancellation), which unblocks the
	// pending command; the next call reconnects.
	commandTimeout = 2 * time.Minute

	maxReconnectBackoff = time.Minute
	initialBackoff      = time.Second
)

// ErrClientClosed is returned by Do after Close has been called.
var ErrClientClosed = errors.New("imap: client closed")

// Client wraps an imapclient.Client with exclusive, serialised access.
// All IMAP operations must go through Do() to prevent command interleaving.
//
// The connection is established lazily and re-established transparently when
// it is found dead (server timeout, network drop, command timeout), so a
// transient failure never leaves the account permanently unusable.
type Client struct {
	// sem serialises commands. A channel (rather than a sync.Mutex) lets
	// callers give up waiting when their context is cancelled.
	sem chan struct{}

	params connectParams
	closed atomic.Bool

	connMu sync.Mutex // guards conn; held only briefly (never across I/O)
	conn   *imapclient.Client

	// Dial backoff state, guarded by sem.
	nextDialAt  time.Time
	backoff     time.Duration
	lastDialErr error

	// Cache of sort keys for from/subject sorting, guarded by sem.
	sortCache map[string]*sortCacheEntry
}

type connectParams struct {
	host     string
	port     string
	tlsMode  string
	username string
	password string
}

// NewClient returns a Client that connects on first use.
// tlsMode: "tls" | "starttls" | "none"
func NewClient(host, port, tlsMode, username, password string) *Client {
	return &Client{
		sem:    make(chan struct{}, 1),
		params: connectParams{host: host, port: port, tlsMode: tlsMode, username: username, password: password},
	}
}

// Connect returns a Client with an already-established connection.
func Connect(host, port, tlsMode, username, password string) (*Client, error) {
	c := NewClient(host, port, tlsMode, username, password)
	if err := c.Do(context.Background(), func(*imapclient.Client) error { return nil }); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// TestConnection dials, logs in, and immediately logs out.
// Used to validate account credentials before saving.
func TestConnection(host, port, tlsMode, username, password string) error {
	p := connectParams{host: host, port: port, tlsMode: tlsMode, username: username, password: password}
	conn, err := dial(p, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	timer := time.AfterFunc(loginTimeout, func() { conn.Close() })
	defer timer.Stop()
	if err := conn.Logout().Wait(); err != nil {
		return fmt.Errorf("logout: %w", err)
	}
	return nil
}

// Do runs fn with exclusive access to a live connection. If the connection
// turns out to be dead, it reconnects and retries fn once. fn must therefore
// be safe to run twice; use DoOnce for non-idempotent operations.
func (c *Client) Do(ctx context.Context, fn func(*imapclient.Client) error) error {
	return c.do(ctx, fn, true)
}

// DoOnce is like Do but never retries fn (e.g. APPEND, where a retry after a
// dropped connection could store the message twice).
func (c *Client) DoOnce(ctx context.Context, fn func(*imapclient.Client) error) error {
	return c.do(ctx, fn, false)
}

func (c *Client) do(ctx context.Context, fn func(*imapclient.Client) error, retry bool) error {
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-c.sem }()

	if c.closed.Load() {
		return ErrClientClosed
	}

	reused := c.currentConn() != nil
	conn, err := c.ensureConnLocked()
	if err != nil {
		return err
	}

	timedOut, err := runWithTimeout(conn, fn)
	if err == nil || !isClosed(conn) {
		return err
	}

	// The connection died during the command.
	c.dropConn(conn)
	slog.Warn("imap: connection lost", "host", c.params.host, "error", err, "timed_out", timedOut)

	// A reused connection may simply have gone stale while idle (server
	// autologout, NAT timeout). Retry once on a fresh connection, unless the
	// command itself timed out (retrying would likely time out again).
	if !retry || !reused || timedOut || ctx.Err() != nil || c.closed.Load() {
		return err
	}
	conn, dialErr := c.ensureConnLocked()
	if dialErr != nil {
		return fmt.Errorf("%w (reconnect failed: %v)", err, dialErr)
	}
	_, err = runWithTimeout(conn, fn)
	if err != nil && isClosed(conn) {
		c.dropConn(conn)
	}
	return err
}

// runWithTimeout runs fn and closes conn if it takes longer than commandTimeout.
func runWithTimeout(conn *imapclient.Client, fn func(*imapclient.Client) error) (timedOut bool, err error) {
	var fired atomic.Bool
	timer := time.AfterFunc(commandTimeout, func() {
		fired.Store(true)
		conn.Close()
	})
	err = fn(conn)
	timer.Stop()
	return fired.Load(), err
}

// ensureConnLocked returns a live connection, dialing if needed.
// Caller must hold sem.
func (c *Client) ensureConnLocked() (*imapclient.Client, error) {
	if conn := c.currentConn(); conn != nil {
		if !isClosed(conn) {
			return conn, nil
		}
		c.dropConn(conn)
	}

	// Don't hammer an unreachable server: while backing off, fail fast with
	// the last error instead of blocking every request on a new dial.
	if now := time.Now(); now.Before(c.nextDialAt) {
		return nil, fmt.Errorf("imap: reconnect backoff (retry in %s): %w",
			c.nextDialAt.Sub(now).Round(time.Second), c.lastDialErr)
	}

	conn, err := dial(c.params, nil)
	if err != nil {
		if c.backoff == 0 {
			c.backoff = initialBackoff
		} else {
			c.backoff = min(c.backoff*2, maxReconnectBackoff)
		}
		c.nextDialAt = time.Now().Add(c.backoff)
		c.lastDialErr = err
		return nil, err
	}
	c.backoff = 0
	c.nextDialAt = time.Time{}
	c.lastDialErr = nil

	c.connMu.Lock()
	defer c.connMu.Unlock()
	if c.closed.Load() {
		conn.Close()
		return nil, ErrClientClosed
	}
	c.conn = conn
	return conn, nil
}

func (c *Client) currentConn() *imapclient.Client {
	c.connMu.Lock()
	defer c.connMu.Unlock()
	return c.conn
}

// dropConn closes conn and forgets it if it is still the current connection.
func (c *Client) dropConn(conn *imapclient.Client) {
	conn.Close()
	c.connMu.Lock()
	defer c.connMu.Unlock()
	if c.conn == conn {
		c.conn = nil
	}
}

// Ping issues a NOOP, reconnecting if the connection was dead. Used as a
// periodic health check so stale connections are replaced proactively.
func (c *Client) Ping(ctx context.Context) error {
	return c.Do(ctx, func(conn *imapclient.Client) error {
		return conn.Noop().Wait()
	})
}

// Close closes the connection permanently. It does not wait for an in-flight
// command; closing the socket makes that command fail promptly.
func (c *Client) Close() {
	c.closed.Store(true)
	c.connMu.Lock()
	conn := c.conn
	c.conn = nil
	c.connMu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

func isClosed(conn *imapclient.Client) bool {
	select {
	case <-conn.Closed():
		return true
	default:
		return false
	}
}

// dial connects and logs in. opts may be nil; its TLSConfig and Dialer are
// filled in here.
func dial(p connectParams, opts *imapclient.Options) (*imapclient.Client, error) {
	addr := net.JoinHostPort(p.host, p.port)

	o := imapclient.Options{}
	if opts != nil {
		o = *opts
	}
	o.TLSConfig = &tls.Config{ServerName: p.host}
	// KeepAlive (enabled by default on net.Dialer) lets the kernel detect
	// dead peers on otherwise silent connections, e.g. during IDLE.
	// netguard rejects internal addresses (SSRF); every mode below dials
	// through this dialer.
	o.Dialer = netguard.Dialer(dialTimeout)

	var (
		conn *imapclient.Client
		err  error
	)
	switch p.tlsMode {
	case "tls":
		conn, err = imapclient.DialTLS(addr, &o)
	case "starttls":
		conn, err = dialStartTLSWithTimeout(addr, &o)
	case "none":
		conn, err = imapclient.DialInsecure(addr, &o)
	default:
		return nil, fmt.Errorf("unknown tls mode: %q", p.tlsMode)
	}
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}

	timer := time.AfterFunc(loginTimeout, func() { conn.Close() })
	err = conn.Login(p.username, p.password).Wait()
	timer.Stop()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("login: %w", err)
	}
	return conn, nil
}

// dialStartTLSWithTimeout is imapclient.DialStartTLS with a bound on the
// greeting + STARTTLS exchange, which the library performs without a timeout.
func dialStartTLSWithTimeout(addr string, o *imapclient.Options) (*imapclient.Client, error) {
	rawConn, err := o.Dialer.Dial("tcp", addr)
	if err != nil {
		return nil, err
	}
	rawConn.SetDeadline(time.Now().Add(loginTimeout))
	conn, err := imapclient.NewStartTLS(rawConn, o)
	if err != nil {
		return nil, err
	}
	// Clear the deadline; subsequent commands are bounded by Do/AfterFunc.
	rawConn.SetDeadline(time.Time{})
	return conn, nil
}
