package smtp

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	netsmtp "net/smtp"
	"net/textproto"
	"os"
	"strings"
	"time"

	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/netguard"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

const (
	dialTimeout = 30 * time.Second
	// baseSessionTimeout bounds a whole SMTP session (greeting, auth,
	// envelope, data). Large messages get extra time on top of it.
	baseSessionTimeout = 2 * time.Minute
	// minUploadRate is the slowest upload speed tolerated before timing out.
	minUploadRate = 32 * 1024 // bytes/s
)

// Result reports what happened to individual recipients of a delivery.
type Result struct {
	// Rejected were refused permanently (5xx on RCPT TO); the message was
	// delivered to the others.
	Rejected []string
	// Deferred were refused temporarily (4xx on RCPT TO, e.g. greylisting);
	// the message was delivered to the others and must be retried for these.
	Deferred []string
}

// Send sends mimeRaw via SMTP using the account's settings.
// The account password is decrypted using crypto.
//
// Recipients the server refuses (RCPT TO) are skipped and reported in the
// result, permanently (5xx) or temporarily (4xx) refused ones separately;
// the message is still delivered to the others. If no recipient is
// accepted, the returned error wraps the last refusal: permanent if all were
// refused permanently, else temporary.
//
// Errors that retrying cannot fix (a configuration problem such as an
// unknown smtp_tls mode, a password that cannot be decrypted, a server that
// offers no authentication or would get the password in plain text) are
// marked permanent (see isPermanent).
func Send(account db.AccountWithSecret, crypto *auth.Crypto, toAddrs []string, mimeRaw []byte) (Result, error) {
	password, err := crypto.Decrypt(account.EncryptedSecret)
	if err != nil {
		return Result{}, permanent(fmt.Errorf("decrypt: %w", err))
	}

	host := account.SMTPHost
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", account.SMTPPort))
	timeout := baseSessionTimeout + time.Duration(len(mimeRaw)/minUploadRate)*time.Second

	s := session{
		host:     host,
		addr:     addr,
		username: account.Username,
		password: string(password),
		from:     account.FromAddress(),
		helo:     helloName(account.FromAddress()),
		deadline: time.Now().Add(timeout),
	}

	implicitTLS, startTLS, err := tlsFlags(account.SMTPTLS)
	if err != nil {
		return Result{}, err
	}
	return s.send(implicitTLS, startTLS, toAddrs, mimeRaw)
}

// permanentError marks a failure that retrying cannot fix, typically a
// configuration problem; see isPermanent.
type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

func permanent(err error) error { return &permanentError{err: err} }

type session struct {
	host     string
	addr     string
	username string
	password string
	from     string // envelope sender (MAIL FROM)
	helo     string // EHLO/HELO name
	deadline time.Time
}

// helloName returns the name announced in EHLO: the domain of addr (the
// sender address, or a login name of the user@domain form), else the host
// name if it is fully qualified, else "localhost". Many servers penalise a
// bare "localhost" or a non-FQDN greeting.
func helloName(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		if d := strings.ToLower(addr[i+1:]); isFQDN(d) {
			return d
		}
	}
	if h, err := os.Hostname(); err == nil && isFQDN(h) {
		return strings.ToLower(h)
	}
	return "localhost"
}

// isFQDN reports whether s looks like a dotted DNS name.
func isFQDN(s string) bool {
	s = strings.TrimSuffix(s, ".")
	if len(s) == 0 || len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// TestConnection connects and authenticates without sending a message.
func TestConnection(host string, port int, tlsMode, username, password string) error {
	s := session{
		host:     host,
		addr:     net.JoinHostPort(host, fmt.Sprintf("%d", port)),
		username: username,
		password: password,
		helo:     helloName(username),
		deadline: time.Now().Add(baseSessionTimeout),
	}
	implicitTLS, startTLS, err := tlsFlags(tlsMode)
	if err != nil {
		return err
	}
	c, err := s.connect(implicitTLS, startTLS)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = c.Quit()
	return nil
}

// tlsFlags maps an smtp_tls mode to the connect flags.
func tlsFlags(mode string) (implicitTLS, startTLS bool, err error) {
	switch mode {
	case "tls":
		return true, false, nil
	case "starttls":
		return false, true, nil
	case "none":
		return false, false, nil
	default:
		return false, false, permanent(fmt.Errorf("unknown smtp_tls mode: %q", mode))
	}
}

// connect dials, negotiates TLS and authenticates. implicitTLS = SMTPS
// (port 465); startTLS = upgrade a plain connection (port 587); neither =
// plain (local/dev only). The caller must Close the returned client.
func (s session) connect(implicitTLS, startTLS bool) (*netsmtp.Client, error) {
	// netguard rejects internal addresses (SSRF). STARTTLS upgrades this
	// same connection, so all modes are covered.
	dialer := netguard.Dialer(dialTimeout)
	var (
		conn net.Conn
		err  error
	)
	if implicitTLS {
		conn, err = tls.DialWithDialer(dialer, "tcp", s.addr, &tls.Config{ServerName: s.host})
	} else {
		conn, err = dialer.Dial("tcp", s.addr)
	}
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	// A single deadline for the whole session: net/smtp has no timeouts of
	// its own, so an unresponsive server would otherwise block forever.
	if err := conn.SetDeadline(s.deadline); err != nil {
		conn.Close()
		return nil, fmt.Errorf("set deadline: %w", err)
	}

	c, err := netsmtp.NewClient(conn, s.host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("new smtp client: %w", err)
	}
	if err := c.Hello(s.helo); err != nil {
		c.Close()
		return nil, fmt.Errorf("ehlo: %w", err)
	}

	if startTLS {
		if err := c.StartTLS(&tls.Config{ServerName: s.host}); err != nil {
			c.Close()
			return nil, fmt.Errorf("starttls: %w", err)
		}
	}
	// Both mechanisms refuse to send credentials over an unencrypted
	// connection unless the server is localhost. Those refusals (and a
	// server offering no AUTH at all) are checked here so they are reported
	// as permanent: they only change when the account settings do.
	if s.username != "" {
		if ok, _ := c.Extension("AUTH"); !ok {
			c.Close()
			return nil, permanent(errors.New("auth: the server offers no authentication on this connection (check the TLS setting)"))
		}
		if _, isTLS := c.TLSConnectionState(); !isTLS && !isLocalhost(s.host) {
			c.Close()
			return nil, permanent(errors.New("auth: refusing to send the password over an unencrypted connection (use TLS or STARTTLS)"))
		}
		if err := c.Auth(s.authFor(c)); err != nil {
			c.Close()
			return nil, fmt.Errorf("auth: %w", err)
		}
	}
	return c, nil
}

// authFor picks the SASL mechanism from the server's AUTH advertisement:
// PLAIN if offered, else LOGIN; PLAIN when the server lists neither (or
// does not advertise AUTH at all).
func (s session) authFor(c *netsmtp.Client) netsmtp.Auth {
	if ok, mechs := c.Extension("AUTH"); ok {
		offered := strings.Fields(strings.ToUpper(mechs))
		if !containsString(offered, "PLAIN") && containsString(offered, "LOGIN") {
			return &loginAuth{username: s.username, password: s.password, host: s.host}
		}
	}
	return netsmtp.PlainAuth("", s.username, s.password, s.host)
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// loginAuth implements the (non-standard but widespread) AUTH LOGIN
// mechanism: the server prompts for the user name and then the password.
type loginAuth struct {
	username, password, host string
	step                     int
}

func (a *loginAuth) Start(server *netsmtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && !isLocalhost(server.Name) {
		return "", nil, errors.New("unencrypted connection")
	}
	if server.Name != a.host {
		return "", nil, errors.New("wrong host name")
	}
	a.step = 0
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	prompt := strings.ToLower(string(fromServer))
	switch {
	case strings.Contains(prompt, "username") || strings.Contains(prompt, "user name"):
		return []byte(a.username), nil
	case strings.Contains(prompt, "password"):
		return []byte(a.password), nil
	case a.step == 1:
		return []byte(a.username), nil
	case a.step == 2:
		return []byte(a.password), nil
	default:
		return nil, fmt.Errorf("unexpected AUTH LOGIN challenge %q", fromServer)
	}
}

func isLocalhost(name string) bool {
	return name == "localhost" || name == "127.0.0.1" || name == "::1"
}

// send runs one SMTP session that delivers msg to the given recipients.
func (s session) send(implicitTLS, startTLS bool, to []string, msg []byte) (Result, error) {
	c, err := s.connect(implicitTLS, startTLS)
	if err != nil {
		return Result{}, err
	}
	defer c.Close()

	res, err := deliver(c, s.from, to, msg)
	if err != nil {
		return res, err
	}
	// The message was accepted at the end of DATA; a failed QUIT must not
	// be reported as a send failure (that would trigger a duplicate retry).
	_ = c.Quit()
	return res, nil
}

// smtpClient is the part of *netsmtp.Client deliver uses (an interface so
// tests can script server replies).
type smtpClient interface {
	Mail(from string) error
	Rcpt(to string) error
	Data() (io.WriteCloser, error)
}

// deliver runs MAIL FROM / RCPT TO / DATA. A recipient refused permanently
// (5xx) or temporarily (4xx) is skipped and reported; the message goes to
// the accepted ones. Any other RCPT failure (e.g. a dropped connection), or
// no recipient being accepted, aborts the transaction.
func deliver(c smtpClient, from string, to []string, msg []byte) (Result, error) {
	if err := c.Mail(from); err != nil {
		return Result{}, fmt.Errorf("MAIL FROM: %w", err)
	}
	var (
		res                    Result
		lastPerm, lastDeferred error
	)
	for _, addr := range to {
		err := c.Rcpt(addr)
		if err == nil {
			continue
		}
		var tpErr *textproto.Error
		if errors.As(err, &tpErr) && tpErr.Code >= 500 && tpErr.Code < 600 {
			res.Rejected = append(res.Rejected, addr)
			lastPerm = fmt.Errorf("RCPT TO %s: %w", addr, err)
			continue
		}
		if errors.As(err, &tpErr) && tpErr.Code >= 400 && tpErr.Code < 500 {
			res.Deferred = append(res.Deferred, addr)
			lastDeferred = fmt.Errorf("RCPT TO %s: %w", addr, err)
			continue
		}
		return res, fmt.Errorf("RCPT TO %s: %w", addr, err)
	}
	if len(to) > 0 && len(res.Rejected)+len(res.Deferred) == len(to) {
		if lastDeferred != nil {
			// Retried later (for every recipient not rejected permanently).
			return res, fmt.Errorf("no recipient accepted: %w", lastDeferred)
		}
		return res, fmt.Errorf("all recipients rejected: %w", lastPerm)
	}
	wc, err := c.Data()
	if err != nil {
		return res, fmt.Errorf("DATA: %w", err)
	}
	if _, err := bytes.NewReader(msg).WriteTo(wc); err != nil {
		wc.Close()
		return res, fmt.Errorf("write: %w", err)
	}
	return res, wc.Close()
}
