package smtp

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"net"
	netsmtp "net/smtp"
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

// Send sends mimeRaw via SMTP using the account's settings.
// The account password is decrypted using crypto.
func Send(account db.AccountWithSecret, crypto *auth.Crypto, toAddrs []string, mimeRaw []byte) error {
	password, err := crypto.Decrypt(account.EncryptedSecret)
	if err != nil {
		return fmt.Errorf("decrypt: %w", err)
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
		deadline: time.Now().Add(timeout),
	}

	implicitTLS, startTLS, err := tlsFlags(account.SMTPTLS)
	if err != nil {
		return err
	}
	return s.send(implicitTLS, startTLS, toAddrs, mimeRaw)
}

type session struct {
	host     string
	addr     string
	username string
	password string
	from     string // envelope sender (MAIL FROM)
	deadline time.Time
}

// TestConnection connects and authenticates without sending a message.
func TestConnection(host string, port int, tlsMode, username, password string) error {
	s := session{
		host:     host,
		addr:     net.JoinHostPort(host, fmt.Sprintf("%d", port)),
		username: username,
		password: password,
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
		return false, false, fmt.Errorf("unknown smtp_tls mode: %q", mode)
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

	if startTLS {
		if err := c.StartTLS(&tls.Config{ServerName: s.host}); err != nil {
			c.Close()
			return nil, fmt.Errorf("starttls: %w", err)
		}
	}
	// net/smtp's PlainAuth refuses to send credentials over an unencrypted
	// connection unless the server is localhost.
	if s.username != "" {
		if err := c.Auth(netsmtp.PlainAuth("", s.username, s.password, s.host)); err != nil {
			c.Close()
			return nil, fmt.Errorf("auth: %w", err)
		}
	}
	return c, nil
}

// send runs one SMTP session that delivers msg to the given recipients.
func (s session) send(implicitTLS, startTLS bool, to []string, msg []byte) error {
	c, err := s.connect(implicitTLS, startTLS)
	if err != nil {
		return err
	}
	defer c.Close()

	if err := doSend(c, s.from, to, msg); err != nil {
		return err
	}
	// The message was accepted at the end of DATA; a failed QUIT must not
	// be reported as a send failure (that would trigger a duplicate retry).
	_ = c.Quit()
	return nil
}

func doSend(c *netsmtp.Client, from string, to []string, msg []byte) error {
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("MAIL FROM: %w", err)
	}
	for _, addr := range to {
		if err := c.Rcpt(addr); err != nil {
			return fmt.Errorf("RCPT TO %s: %w", addr, err)
		}
	}
	wc, err := c.Data()
	if err != nil {
		return fmt.Errorf("DATA: %w", err)
	}
	if _, err := bytes.NewReader(msg).WriteTo(wc); err != nil {
		wc.Close()
		return fmt.Errorf("write: %w", err)
	}
	return wc.Close()
}
