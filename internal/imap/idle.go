package imap

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

const (
	noopPollInterval = 5 * time.Minute
)

// IDLEConfig holds the parameters needed to run an IDLE loop for one mailbox.
type IDLEConfig struct {
	Account  db.AccountWithSecret
	Mailbox  db.Mailbox
	UserID   string
	Password string // decrypted IMAP password
	OpClient *Client
	Broker   *notify.Broker
	Database *db.DB
}

// IDLELoop monitors a mailbox for new messages.
// It maintains a dedicated IMAP connection for IDLE or NOOP polling.
// The function blocks until ctx is cancelled.
func IDLELoop(ctx context.Context, cfg IDLEConfig) {
	for {
		if ctx.Err() != nil {
			return
		}
		if err := runIDLE(ctx, cfg); err != nil {
			slog.Warn("imap: IDLE loop error, reconnecting",
				"account", cfg.Account.ID, "mailbox", cfg.Mailbox.Name, "error", err)
			// Backoff before retry
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}
}

func runIDLE(ctx context.Context, cfg IDLEConfig) error {
	// Dedicated IDLE connection (single-goroutine, no mutex needed)
	existsCh := make(chan uint32, 8)

	a := cfg.Account
	idleConn, err := dialRaw(
		a.IMAPHost,
		fmt.Sprintf("%d", a.IMAPPort),
		a.IMAPTLS,
		a.Username,
		cfg.Password,
		&imapclient.Options{
			UnilateralDataHandler: &imapclient.UnilateralDataHandler{
				Mailbox: func(data *imapclient.UnilateralDataMailbox) {
					if data.NumMessages != nil {
						select {
						case existsCh <- *data.NumMessages:
						default:
						}
					}
				},
			},
		},
	)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer idleConn.Close()

	// Select the mailbox on the IDLE connection
	selectData, err := idleConn.Select(cfg.Mailbox.Name, nil).Wait()
	if err != nil {
		return fmt.Errorf("select %s: %w", cfg.Mailbox.Name, err)
	}

	// Update UIDValidity if it changed
	if uint32(selectData.UIDValidity) != uint32(cfg.Mailbox.UIDValidity) {
		_ = cfg.Database.UpdateUIDValidity(ctx, cfg.Mailbox.ID, int64(selectData.UIDValidity))
		cfg.Mailbox.UIDValidity = int64(selectData.UIDValidity)
	}

	knownCount := selectData.NumMessages

	// Publish initial sync status
	cfg.Broker.Publish(cfg.UserID, notify.Event{
		Type: notify.EventSyncStatus,
		Data: notify.SyncStatusData{AccountID: cfg.Account.ID, Status: "idle"},
	})

	// Start IDLE if supported, otherwise fall back to NOOP polling
	if idleConn.Caps().Has(imap.CapIdle) {
		return runWithIDLE(ctx, cfg, idleConn, existsCh, &knownCount)
	}
	return runWithNOOP(ctx, cfg, idleConn, &knownCount)
}

func runWithIDLE(
	ctx context.Context,
	cfg IDLEConfig,
	idleConn *imapclient.Client,
	existsCh chan uint32,
	knownCount *uint32,
) error {
	for {
		if ctx.Err() != nil {
			return nil
		}

		idleCmd, err := idleConn.Idle()
		if err != nil {
			return fmt.Errorf("IDLE: %w", err)
		}

		// Wait for a new EXISTS signal or context cancellation.
		// Idle() handles the 28-minute keepalive automatically.
		var newCount uint32
		select {
		case <-ctx.Done():
			idleCmd.Close()
			return nil
		case newCount = <-existsCh:
		}

		if err := idleCmd.Close(); err != nil {
			return fmt.Errorf("IDLE close: %w", err)
		}

		if newCount > *knownCount {
			finalCount, err := fetchAndPublishNew(ctx, cfg, idleConn, *knownCount, newCount)
			if err != nil {
				slog.Warn("imap: fetch new failed", "error", err)
				*knownCount = newCount
			} else {
				*knownCount = finalCount
			}
		}
	}
}

func runWithNOOP(
	ctx context.Context,
	cfg IDLEConfig,
	idleConn *imapclient.Client,
	knownCount *uint32,
) error {
	ticker := time.NewTicker(noopPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			statusData, err := idleConn.Status(cfg.Mailbox.Name, &imap.StatusOptions{
				NumMessages: true,
				NumUnseen:   true,
				UIDNext:     true,
			}).Wait()
			if err != nil {
				return fmt.Errorf("STATUS: %w", err)
			}

			if statusData.NumMessages != nil && *statusData.NumMessages > *knownCount {
				newCount := *statusData.NumMessages
				// Re-select to get current state, then fetch new
				selectData, err := idleConn.Select(cfg.Mailbox.Name, nil).Wait()
				if err != nil {
					return fmt.Errorf("re-select: %w", err)
				}
				finalCount, err := fetchAndPublishNew(ctx, cfg, idleConn, *knownCount, selectData.NumMessages)
				if err != nil {
					slog.Warn("imap: fetch new (noop) failed", "error", err)
					*knownCount = newCount
				} else {
					*knownCount = finalCount
				}
			}

			// Persist and publish current unread count
			if statusData.NumUnseen != nil {
				count := int(*statusData.NumUnseen)
				if dbErr := cfg.Database.UpdateUnreadCount(ctx, cfg.Mailbox.ID, count); dbErr != nil {
					slog.Warn("imap: update unread count failed", "mailbox", cfg.Mailbox.ID, "error", dbErr)
				}
				cfg.Broker.Publish(cfg.UserID, notify.Event{
					Type: notify.EventUnreadCount,
					Data: notify.UnreadCountData{
						MailboxID:   cfg.Mailbox.ID,
						UnreadCount: uint32(count),
					},
				})
			}
		}
	}
}

// fetchAndPublishNew fetches headers for messages with seq > knownCount,
// publishes mail.new SSE events, and fetches the updated unread count.
func fetchAndPublishNew(
	ctx context.Context,
	cfg IDLEConfig,
	idleConn *imapclient.Client,
	knownCount, newCount uint32,
) (uint32, error) {
	if newCount <= knownCount {
		return newCount, nil
	}
	finalCount := newCount
	moved := false
	latestUID := int64(0)

	filters, err := cfg.Database.ListEnabledFiltersForAccount(ctx, cfg.Account.ID)
	if err != nil {
		slog.Warn("imap: list filters failed", "account", cfg.Account.ID, "error", err)
		filters = []db.MailFilter{}
	}
	mailboxByID := map[string]db.Mailbox{cfg.Mailbox.ID: cfg.Mailbox}
	if len(filters) > 0 {
		mailboxes, err := cfg.Database.ListMailboxes(ctx, cfg.Account.ID)
		if err != nil {
			slog.Warn("imap: list mailboxes for filters failed", "account", cfg.Account.ID, "error", err)
		} else {
			for _, mailbox := range mailboxes {
				mailboxByID[mailbox.ID] = mailbox
			}
		}
	}

	// Fetch headers of the new messages by sequence range
	var seqSet imap.SeqSet
	seqSet.AddRange(knownCount+1, newCount)
	section := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true}
	fetchOptions := &imap.FetchOptions{
		UID:      true,
		Flags:    true,
		Envelope: true,
	}
	if len(filters) > 0 {
		fetchOptions.BodySection = []*imap.FetchItemBodySection{section}
	}
	msgs, err := idleConn.Fetch(seqSet, &imap.FetchOptions{
		UID:         fetchOptions.UID,
		Flags:       fetchOptions.Flags,
		Envelope:    fetchOptions.Envelope,
		BodySection: fetchOptions.BodySection,
	}).Collect()
	if err != nil {
		return finalCount, fmt.Errorf("fetch new: %w", err)
	}

	for _, msg := range msgs {
		if int64(msg.UID) > latestUID {
			latestUID = int64(msg.UID)
		}
		candidate := candidateFromFetchMessage(msg)
		if len(filters) > 0 {
			result, err := ApplyFiltersToCandidate(ctx, cfg.OpClient, cfg.Database, cfg.Broker, cfg.UserID, cfg.Mailbox, mailboxByID, filters, candidate)
			if err != nil {
				slog.Warn("imap: apply filter to new message failed", "mailbox", cfg.Mailbox.Name, "uid", candidate.UID, "error", err)
			} else if result.Moved {
				moved = true
				continue
			}
		}
		if msg.Envelope == nil {
			continue
		}
		event := notify.MailNewData{
			AccountID: cfg.Account.ID,
			MailboxID: cfg.Mailbox.ID,
			UID:       uint32(msg.UID),
			Subject:   decodeHeader(msg.Envelope.Subject),
			Date:      msg.Envelope.Date,
		}
		for _, addr := range msg.Envelope.From {
			event.From = append(event.From, notify.Address{
				Name:    decodeHeader(addr.Name),
				Address: addr.Mailbox + "@" + addr.Host,
			})
		}
		cfg.Broker.Publish(cfg.UserID, notify.Event{
			Type: notify.EventMailNew,
			Data: event,
		})
	}
	if latestUID > 0 {
		_ = cfg.Database.UpdateLastUID(ctx, cfg.Mailbox.ID, latestUID)
	}
	if moved {
		statusData, err := idleConn.Status(cfg.Mailbox.Name, &imap.StatusOptions{NumMessages: true}).Wait()
		if err == nil && statusData.NumMessages != nil {
			finalCount = *statusData.NumMessages
		}
	}

	// Refresh unread count after new messages
	return finalCount, fetchAndPublishUnread(ctx, cfg, idleConn)
}

func fetchAndPublishUnread(ctx context.Context, cfg IDLEConfig, idleConn *imapclient.Client) error {
	statusData, err := idleConn.Status(cfg.Mailbox.Name, &imap.StatusOptions{
		NumUnseen: true,
	}).Wait()
	if err != nil {
		return fmt.Errorf("STATUS unseen: %w", err)
	}
	if statusData.NumUnseen != nil {
		count := int(*statusData.NumUnseen)
		// Persist to DB so ListMailboxes can return fresh unread counts.
		if dbErr := cfg.Database.UpdateUnreadCount(ctx, cfg.Mailbox.ID, count); dbErr != nil {
			slog.Warn("imap: update unread count failed", "mailbox", cfg.Mailbox.ID, "error", dbErr)
		}
		cfg.Broker.Publish(cfg.UserID, notify.Event{
			Type: notify.EventUnreadCount,
			Data: notify.UnreadCountData{
				MailboxID:   cfg.Mailbox.ID,
				UnreadCount: uint32(count),
			},
		})
	}
	return nil
}

// dialRaw dials an IMAP server with custom options (for IDLE connections).
func dialRaw(host, port, tlsMode, username, password string, opts *imapclient.Options) (*imapclient.Client, error) {
	addr := host + ":" + port
	var (
		conn *imapclient.Client
		err  error
	)
	switch tlsMode {
	case "tls":
		conn, err = imapclient.DialTLS(addr, opts)
	case "starttls":
		conn, err = imapclient.DialStartTLS(addr, opts)
	case "none":
		conn, err = imapclient.DialInsecure(addr, opts)
	default:
		return nil, fmt.Errorf("unknown tls mode: %q", tlsMode)
	}
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", addr, err)
	}
	if err := conn.Login(username, password).Wait(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("login: %w", err)
	}
	return conn, nil
}
