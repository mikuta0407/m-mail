package smtp

import (
	"bytes"
	"crypto/tls"
	"fmt"
	netsmtp "net/smtp"

	"github.com/mikuta0407/m-mail/internal/auth"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// Send sends mimeRaw via SMTP using the account's settings.
// The account password is decrypted using crypto.
func Send(account db.AccountWithSecret, crypto *auth.Crypto, toAddrs []string, mimeRaw []byte) error {
	password, err := crypto.Decrypt(account.EncryptedSecret)
	if err != nil {
		return fmt.Errorf("decrypt: %w", err)
	}

	host := account.SMTPHost
	port := fmt.Sprintf("%d", account.SMTPPort)
	addr := host + ":" + port
	username := account.Username
	pass := string(password)

	switch account.SMTPTLS {
	case "tls":
		return sendImplicitTLS(host, addr, username, pass, toAddrs, mimeRaw)
	case "starttls":
		return sendSTARTTLS(host, addr, username, pass, toAddrs, mimeRaw)
	case "none":
		return sendPlain(host, addr, username, pass, toAddrs, mimeRaw)
	default:
		return fmt.Errorf("unknown smtp_tls mode: %q", account.SMTPTLS)
	}
}

// TestConnection connects and authenticates without sending a message.
func TestConnection(host string, port int, tlsMode, username, password string) error {
	addr := host + ":" + fmt.Sprintf("%d", port)

	switch tlsMode {
	case "tls":
		c, err := dialImplicitTLS(host, addr)
		if err != nil {
			return err
		}
		defer c.Quit()
		return authSMTP(c, host, username, password)
	case "starttls":
		c, err := netsmtp.Dial(addr)
		if err != nil {
			return fmt.Errorf("dial: %w", err)
		}
		defer c.Quit()
		if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return fmt.Errorf("starttls: %w", err)
		}
		return authSMTP(c, host, username, password)
	case "none":
		c, err := netsmtp.Dial(addr)
		if err != nil {
			return fmt.Errorf("dial: %w", err)
		}
		defer c.Quit()
		return authSMTP(c, host, username, password)
	default:
		return fmt.Errorf("unknown smtp_tls mode: %q", tlsMode)
	}
}

// sendImplicitTLS connects with implicit TLS (port 465 / SMTPS).
func sendImplicitTLS(host, addr, username, password string, to []string, msg []byte) error {
	c, err := dialImplicitTLS(host, addr)
	if err != nil {
		return err
	}
	defer c.Quit()

	if err := authSMTP(c, host, username, password); err != nil {
		return err
	}
	return doSend(c, username, to, msg)
}

func dialImplicitTLS(host, addr string) (*netsmtp.Client, error) {
	conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: host})
	if err != nil {
		return nil, fmt.Errorf("tls dial: %w", err)
	}
	c, err := netsmtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("new smtp client: %w", err)
	}
	return c, nil
}

func authSMTP(c *netsmtp.Client, host, username, password string) error {
	if username == "" {
		return nil
	}
	if err := c.Auth(netsmtp.PlainAuth("", username, password, host)); err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	return nil
}

// sendSTARTTLS connects in plain, upgrades to TLS via STARTTLS (port 587).
func sendSTARTTLS(host, addr, username, password string, to []string, msg []byte) error {
	c, err := netsmtp.Dial(addr)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer c.Quit()

	if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
		return fmt.Errorf("starttls: %w", err)
	}
	if err := authSMTP(c, host, username, password); err != nil {
		return err
	}
	return doSend(c, username, to, msg)
}

// sendPlain connects without encryption (port 25, for local/dev SMTP servers).
func sendPlain(host, addr, username, password string, to []string, msg []byte) error {
	c, err := netsmtp.Dial(addr)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer c.Quit()

	if err := authSMTP(c, host, username, password); err != nil {
		return err
	}
	return doSend(c, username, to, msg)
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
