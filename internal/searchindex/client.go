package searchindex

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

var (
	// ErrNotFound means the index has no (readable) copy of the message.
	ErrNotFound = errors.New("searchindex: message not found")
	// ErrTooLarge means the message exceeds the requested size limit.
	ErrTooLarge = errors.New("searchindex: message too large")
	// ErrUnsearchable means the index cannot look up the terms.
	ErrUnsearchable = errors.New("searchindex: terms cannot be searched")
)

const (
	dialTimeout    = 3 * time.Second
	requestTimeout = 30 * time.Second
	maxJSONBody    = 16 << 20
)

// Config configures a Client.
type Config struct {
	URL       string // https://host:port, or http:// on a loopback address
	Token     string
	CAFile    string // PEM certificates to trust instead of the system's
	AccountID string // the only account whose mail the index holds
}

// Client calls a search index server.
type Client struct {
	base      string
	token     string
	accountID string
	http      *http.Client
}

// NewClient validates cfg. It does not connect: the server may be down.
func NewClient(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid URL %q: want https://host[:port]", cfg.URL)
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && isLoopback(u.Hostname()):
	default:
		return nil, errors.New("the URL must be https:// (http:// only for a loopback address)")
	}
	if cfg.Token == "" {
		return nil, errors.New("a token is required")
	}
	if cfg.AccountID == "" {
		return nil, errors.New("an account ID is required")
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("CA file: %w", err)
		}
		tlsConfig.RootCAs = x509.NewCertPool()
		if !tlsConfig.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("CA file %s: no certificates found", cfg.CAFile)
		}
	}
	return &Client{
		base:      strings.TrimSuffix(u.String(), "/"),
		token:     cfg.Token,
		accountID: cfg.AccountID,
		http: &http.Client{
			Timeout: requestTimeout,
			// Never forward the token elsewhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				// Proxy is left out on purpose: the index server is
				// contacted directly, whatever HTTP_PROXY says.
				DialContext:         (&net.Dialer{Timeout: dialTimeout}).DialContext,
				TLSClientConfig:     tlsConfig,
				TLSHandshakeTimeout: dialTimeout,
				IdleConnTimeout:     90 * time.Second,
				ForceAttemptHTTP2:   true,
			},
		},
	}, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// Serves reports whether the index holds the mail of accountID. A nil
// Client (no index configured) serves none.
func (c *Client) Serves(accountID string) bool {
	return c != nil && accountID != "" && c.accountID == accountID
}

// Status returns the state of the index.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var out Status
	return out, c.call(ctx, http.MethodGet, "/v1/status", nil, &out)
}

// Search returns one page of matches.
func (c *Client) Search(ctx context.Context, req SearchRequest) (SearchResponse, error) {
	var out SearchResponse
	return out, c.call(ctx, http.MethodPost, "/v1/search", req, &out)
}

// Match returns the set of ids whose messages match crit. IDs that cannot
// be looked up are left out.
func (c *Client) Match(ctx context.Context, crit Criteria, ids []string) (map[string]bool, error) {
	valid := make([]string, 0, len(ids))
	for _, id := range ids {
		if ValidMessageID(id) {
			valid = append(valid, id)
		}
	}
	matched := map[string]bool{}
	for len(valid) > 0 {
		n := min(len(valid), MaxMatchIDs)
		var out MatchResponse
		if err := c.call(ctx, http.MethodPost, "/v1/match", MatchRequest{Criteria: crit, IDs: valid[:n]}, &out); err != nil {
			return nil, err
		}
		for _, id := range out.IDs {
			matched[id] = true
		}
		valid = valid[n:]
	}
	return matched, nil
}

// Raw returns the RFC 822 source of a message of at most maxSize bytes.
func (c *Client) Raw(ctx context.Context, id string, maxSize int64) ([]byte, error) {
	resp, err := c.send(ctx, http.MethodGet, "/v1/message?id="+url.QueryEscape(id), nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxSize {
		return nil, ErrTooLarge
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return nil, fmt.Errorf("searchindex: read message: %w", err)
	}
	if int64(len(raw)) > maxSize {
		return nil, ErrTooLarge
	}
	return raw, nil
}

func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	resp, err := c.send(ctx, method, path, in)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONBody)).Decode(out); err != nil {
		return fmt.Errorf("searchindex: decode response: %w", err)
	}
	return nil
}

// send returns the response if its status is 200; the caller closes it.
func (c *Client) send(ctx context.Context, method, path string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// Without the URL, which may hold a message ID.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("searchindex: %w", err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer resp.Body.Close()
	var apiErr struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&apiErr)
	switch {
	case apiErr.Code == CodeUnsearchable:
		return nil, ErrUnsearchable
	case resp.StatusCode == http.StatusNotFound && apiErr.Code == "NOT_FOUND":
		return nil, ErrNotFound
	}
	return nil, fmt.Errorf("searchindex: server answered %d %s", resp.StatusCode, apiErr.Code)
}
