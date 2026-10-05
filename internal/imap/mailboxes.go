package imap

import (
	"context"
	"fmt"
	"strings"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// MailboxInfo holds metadata about an IMAP mailbox returned by LIST.
type MailboxInfo struct {
	Name       string
	Delimiter  string
	Attributes []string // e.g. ["\\Sent", "\\HasNoChildren"]
}

// MailboxStatus holds the state of a selected mailbox (from SELECT response).
type MailboxStatus struct {
	NumMessages uint32
	UIDValidity uint32
	UIDNext     uint32
}

// ListMailboxes issues LIST "" "*" and returns all available mailboxes.
func ListMailboxes(ctx context.Context, c *Client) ([]MailboxInfo, error) {
	var infos []MailboxInfo
	err := c.Do(ctx, func(conn *imapclient.Client) error {
		data, err := conn.List("", "*", nil).Collect()
		if err != nil {
			return fmt.Errorf("LIST: %w", err)
		}
		for _, d := range data {
			info := MailboxInfo{
				Name:      d.Mailbox,
				Delimiter: string(d.Delim),
			}
			for _, attr := range d.Attrs {
				info.Attributes = append(info.Attributes, string(attr))
			}
			infos = append(infos, info)
		}
		return nil
	})
	return infos, err
}

// SelectMailbox issues a SELECT command and returns mailbox status.
func SelectMailbox(ctx context.Context, c *Client, name string) (*MailboxStatus, error) {
	var status *MailboxStatus
	err := c.Do(ctx, func(conn *imapclient.Client) error {
		data, err := conn.Select(name, nil).Wait()
		if err != nil {
			return fmt.Errorf("SELECT %s: %w", name, err)
		}
		status = &MailboxStatus{
			NumMessages: data.NumMessages,
			UIDValidity: data.UIDValidity,
			UIDNext:     uint32(data.UIDNext),
		}
		return nil
	})
	return status, err
}

// FindMailboxByAttr searches the mailbox list for one with the given attribute.
// Returns the first match or empty string if not found.
func FindMailboxByAttr(mailboxes []MailboxInfo, attr imap.MailboxAttr) string {
	target := string(attr)
	for _, m := range mailboxes {
		for _, a := range m.Attributes {
			if strings.EqualFold(a, target) {
				return m.Name
			}
		}
	}
	return ""
}

// MailboxEnd returns the UIDVALIDITY and the highest UID of a mailbox (0 if
// empty), using UIDNEXT or, for servers that don't send it, a search.
func MailboxEnd(ctx context.Context, c *Client, name string) (uidValidity uint32, lastUID uint32, err error) {
	err = c.Do(ctx, func(conn *imapclient.Client) error {
		data, err := selectMailbox(conn, name, true, 0)
		if err != nil {
			return err
		}
		end, err := baselineUID(conn, data)
		if err != nil {
			return fmt.Errorf("baseline %s: %w", name, err)
		}
		uidValidity, lastUID = data.UIDValidity, uint32(end)
		return nil
	})
	return uidValidity, lastUID, err
}
