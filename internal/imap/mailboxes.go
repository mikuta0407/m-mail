package imap

import (
	"context"
	"errors"
	"fmt"
	"strings"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/mikuta0407/m-mail/internal/storage/db"
)

// MailboxInfo holds metadata about an IMAP mailbox returned by LIST.
type MailboxInfo struct {
	Name       string
	Delimiter  string
	Attributes []string // e.g. ["\\Sent", "\\HasNoChildren"]
	// UIDValidity and UIDNext are the mailbox's STATUS (0 if unknown, e.g.
	// for a \Noselect mailbox or when STATUS failed).
	UIDValidity uint32
	UIDNext     uint32
}

// MailboxStatus holds the state of a selected mailbox (from SELECT response).
type MailboxStatus struct {
	NumMessages uint32
	UIDValidity uint32
	UIDNext     uint32
}

// ListMailboxes issues LIST "" "*" and returns all available mailboxes with
// the UIDVALIDITY and UIDNEXT of the selectable ones: in the same command
// if the server has LIST-STATUS, else with one STATUS per mailbox. The
// UIDVALIDITY lets the mailbox sync recognise renamed folders and folders
// deleted and recreated under the same name.
func ListMailboxes(ctx context.Context, c *Client) ([]MailboxInfo, error) {
	var infos []MailboxInfo
	withStatus := false
	err := c.Do(ctx, func(conn *imapclient.Client) error {
		infos = nil
		caps := conn.Caps()
		withStatus = caps.Has(imap.CapListStatus) || caps.Has(imap.CapIMAP4rev2)
		var options *imap.ListOptions
		if withStatus {
			// A LIST with return options is an extended LIST, for which
			// servers (Dovecot) only send the special-use and children
			// attributes when asked to.
			options = &imap.ListOptions{
				ReturnStatus:     &imap.StatusOptions{UIDValidity: true, UIDNext: true},
				ReturnChildren:   true,
				ReturnSpecialUse: caps.Has(imap.CapSpecialUse) || caps.Has(imap.CapIMAP4rev2),
			}
		}
		data, err := conn.List("", "*", options).Collect()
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
			if d.Status != nil {
				info.UIDValidity = d.Status.UIDValidity
				info.UIDNext = uint32(d.Status.UIDNext)
			}
			infos = append(infos, info)
		}
		return nil
	})
	if err != nil || withStatus {
		return infos, err
	}
	var names []string
	for _, info := range infos {
		if mailboxInfoSelectable(info) {
			names = append(names, info.Name)
		}
	}
	statuses, err := statusUIDs(ctx, c, names)
	if err != nil {
		return nil, err
	}
	for i := range infos {
		if st, ok := statuses[infos[i].Name]; ok {
			infos[i].UIDValidity, infos[i].UIDNext = st.UIDValidity, st.UIDNext
		}
	}
	return infos, nil
}

// mailboxInfoSelectable reports whether a listed mailbox can be selected.
func mailboxInfoSelectable(info MailboxInfo) bool {
	return (db.Mailbox{Attributes: info.Attributes}).Selectable()
}

// statusUIDs returns the UIDVALIDITY and UIDNEXT of each named mailbox,
// read with STATUS. Mailboxes whose STATUS fails (e.g. deleted meanwhile)
// are left out; an error means the connection failed.
func statusUIDs(ctx context.Context, c *Client, names []string) (map[string]MailboxStatus, error) {
	var result map[string]MailboxStatus
	err := c.Do(ctx, func(conn *imapclient.Client) error {
		result = make(map[string]MailboxStatus, len(names))
		for _, name := range names {
			data, err := conn.Status(name, &imap.StatusOptions{UIDValidity: true, UIDNext: true}).Wait()
			if err != nil {
				var imapErr *imap.Error
				if errors.As(err, &imapErr) {
					continue
				}
				return fmt.Errorf("STATUS %s: %w", name, err)
			}
			result[name] = MailboxStatus{UIDValidity: data.UIDValidity, UIDNext: uint32(data.UIDNext)}
		}
		return nil
	})
	return result, err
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
