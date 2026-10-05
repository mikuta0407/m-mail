package imap

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/textproto"
	"slices"
	"sort"
	"strings"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/mikuta0407/m-mail/internal/notify"
	"github.com/mikuta0407/m-mail/internal/storage/db"
)

const (
	filterPollInterval       = time.Minute
	maxFilterCandidatesBatch = 100
)

type FilterCandidate struct {
	UID     uint32
	Subject string
	From    []Address
	To      []Address
	Date    time.Time
	Headers textproto.MIMEHeader
}

type FilterMoveResult struct {
	Moved           bool
	SourceMailboxID string
	TargetMailboxID string
	UID             uint32
}

// RunFilterLoop periodically applies the account's filters to new mail.
// Mailboxes for which skip returns true are left out: their IDLE loop
// already filters new mail as it arrives (skip may be nil).
func RunFilterLoop(ctx context.Context, accountID, userID string, client *Client, database *db.DB, broker *notify.Broker, skip func(mailboxID string) bool) {
	ticker := time.NewTicker(filterPollInterval)
	defer ticker.Stop()

	for {
		if err := ApplyAccountFilters(ctx, accountID, userID, client, database, broker, skip); err != nil {
			slog.Warn("imap: filter pass failed", "account", accountID, "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func ApplyAccountFilters(ctx context.Context, accountID, userID string, client *Client, database *db.DB, broker *notify.Broker, skip func(mailboxID string) bool) error {
	filters, err := database.ListEnabledFiltersForAccount(ctx, accountID)
	if err != nil {
		return err
	}
	if len(filters) == 0 {
		return nil
	}

	mailboxes, err := database.ListMailboxes(ctx, accountID)
	if err != nil {
		return err
	}
	mailboxByID := make(map[string]db.Mailbox, len(mailboxes))
	for _, mailbox := range mailboxes {
		mailboxByID[mailbox.ID] = mailbox
	}

	sourceIDs := sourceMailboxIDs(filters)
	for _, sourceID := range sourceIDs {
		sourceMailbox, ok := mailboxByID[sourceID]
		if !ok || (skip != nil && skip(sourceID)) {
			continue
		}
		batch, err := FetchFilterCandidates(ctx, client, sourceMailbox.Name, sourceMailbox.LastUID, uint32(sourceMailbox.UIDValidity), maxFilterCandidatesBatch)
		if err != nil {
			slog.Warn("imap: fetch filter candidates failed", "mailbox", sourceMailbox.Name, "error", err)
			continue
		}
		switch {
		case batch.UIDValidityChanged:
			// last_uid refers to the old UIDs: restart from the current end.
			_ = database.ResetMailboxUIDs(ctx, sourceMailbox.ID, int64(batch.UIDValidity), batch.LatestUID)
			continue
		case sourceMailbox.UIDValidity == 0:
			_ = database.UpdateUIDValidity(ctx, sourceMailbox.ID, int64(batch.UIDValidity))
		}
		for _, candidate := range batch.Candidates {
			if _, err := ApplyFiltersToCandidate(ctx, client, database, broker, userID, sourceMailbox, batch.UIDValidity, mailboxByID, filters, candidate); err != nil {
				slog.Warn("imap: apply filter failed", "mailbox", sourceMailbox.Name, "uid", candidate.UID, "error", err)
			}
		}
		if batch.LatestUID > sourceMailbox.LastUID {
			_ = database.UpdateLastUID(ctx, sourceMailbox.ID, batch.LatestUID)
		}
	}
	return nil
}

// FilterBatch is the result of FetchFilterCandidates.
type FilterBatch struct {
	Candidates []FilterCandidate
	// LatestUID is the new filter pass position (highest UID handled).
	LatestUID   int64
	UIDValidity uint32
	// UIDValidityChanged is set (with no candidates and LatestUID at the
	// end of the mailbox) when the mailbox's UIDVALIDITY differs from the
	// non-zero knownUIDValidity, so lastUID is meaningless.
	UIDValidityChanged bool
}

// FetchFilterCandidates fetches up to limit messages with UID > lastUID.
// knownUIDValidity is the UIDVALIDITY lastUID refers to (0 = unknown).
func FetchFilterCandidates(ctx context.Context, client *Client, mailboxName string, lastUID int64, knownUIDValidity uint32, limit int) (FilterBatch, error) {
	var candidates []FilterCandidate
	latestUID := lastUID
	var uidValidity uint32
	var changed bool

	err := client.Do(ctx, func(c *imapclient.Client) error {
		selectData, err := selectMailbox(c, mailboxName, true, 0)
		if err != nil {
			return err
		}
		uidValidity = selectData.UIDValidity
		changed = knownUIDValidity != 0 && uidValidity != knownUIDValidity
		if lastUID <= 0 || changed {
			if selectData.UIDNext > 0 {
				latestUID = int64(selectData.UIDNext) - 1
			}
			return nil
		}

		var uidRange imap.UIDSet
		uidRange.AddRange(imap.UID(lastUID+1), 0)
		searchData, err := c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{uidRange}}, nil).Wait()
		if err != nil {
			return fmt.Errorf("uid search new: %w", err)
		}
		// "n:*" always matches the last message, even if its UID < n.
		uids := slices.DeleteFunc(searchData.AllUIDs(), func(uid imap.UID) bool { return int64(uid) <= lastUID })
		if len(uids) == 0 {
			uidNext := int64(selectData.UIDNext)
			if uidNext > 0 && uidNext-1 > latestUID {
				latestUID = uidNext - 1
			}
			return nil
		}
		sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
		if limit > 0 && len(uids) > limit {
			uids = uids[:limit]
		}

		var uidSet imap.UIDSet
		for _, uid := range uids {
			uidSet.AddNum(uid)
		}
		section := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true}
		msgs, err := c.Fetch(uidSet, &imap.FetchOptions{
			UID:         true,
			Envelope:    true,
			BodySection: []*imap.FetchItemBodySection{section},
		}).Collect()
		if err != nil {
			return fmt.Errorf("fetch filter candidates: %w", err)
		}

		byUID := make(map[imap.UID]*imapclient.FetchMessageBuffer, len(msgs))
		for _, msg := range msgs {
			byUID[msg.UID] = msg
		}
		for _, uid := range uids {
			msg, ok := byUID[uid]
			if !ok {
				continue
			}
			candidate := candidateFromFetchMessage(msg)
			candidates = append(candidates, candidate)
			if int64(uid) > latestUID {
				latestUID = int64(uid)
			}
		}
		return nil
	})

	if candidates == nil {
		candidates = []FilterCandidate{}
	}
	return FilterBatch{Candidates: candidates, LatestUID: latestUID, UIDValidity: uidValidity, UIDValidityChanged: changed}, err
}

func ApplyFiltersToCandidate(
	ctx context.Context,
	client *Client,
	database *db.DB,
	broker *notify.Broker,
	userID string,
	sourceMailbox db.Mailbox,
	uidValidity uint32,
	mailboxByID map[string]db.Mailbox,
	filters []db.MailFilter,
	candidate FilterCandidate,
) (FilterMoveResult, error) {
	for _, filter := range filters {
		if filter.AccountID != sourceMailbox.AccountID || !filter.Enabled {
			continue
		}
		if !MatchesFilter(sourceMailbox.ID, candidate, filter) {
			continue
		}
		if filter.TargetMailboxID == sourceMailbox.ID {
			continue
		}
		targetMailbox, ok := mailboxByID[filter.TargetMailboxID]
		if !ok {
			continue
		}

		if err := MoveMessage(ctx, client, sourceMailbox.Name, targetMailbox.Name, candidate.UID, uidValidity); err != nil {
			return FilterMoveResult{}, err
		}
		publishMailboxChanged(ctx, database, broker, userID, client, sourceMailbox)
		publishMailboxChanged(ctx, database, broker, userID, client, targetMailbox)
		if broker != nil {
			broker.Publish(userID, notify.Event{
				Type: notify.EventMailMoved,
				Data: notify.MailMovedData{
					AccountID:       sourceMailbox.AccountID,
					SourceMailboxID: sourceMailbox.ID,
					TargetMailboxID: targetMailbox.ID,
					UID:             candidate.UID,
					FilterID:        filter.ID,
					FilterName:      filter.Name,
				},
			})
		}
		return FilterMoveResult{Moved: true, SourceMailboxID: sourceMailbox.ID, TargetMailboxID: targetMailbox.ID, UID: candidate.UID}, nil
	}
	return FilterMoveResult{Moved: false}, nil
}

func MatchesFilter(sourceMailboxID string, candidate FilterCandidate, filter db.MailFilter) bool {
	if len(filter.Conditions) == 0 {
		return false
	}
	sourceMatches := false
	var conditions []db.FilterCondition
	for _, condition := range filter.Conditions {
		if condition.Field == "mailbox" {
			if condition.Value == sourceMailboxID {
				sourceMatches = true
			}
			continue
		}
		conditions = append(conditions, condition)
	}
	if !sourceMatches {
		return false
	}
	if len(conditions) == 0 {
		return true
	}
	if filter.MatchMode == "any" {
		for _, condition := range conditions {
			if matchesCondition(sourceMailboxID, candidate, condition) {
				return true
			}
		}
		return false
	}
	for _, condition := range conditions {
		if !matchesCondition(sourceMailboxID, candidate, condition) {
			return false
		}
	}
	return true
}

func sourceMailboxIDs(filters []db.MailFilter) []string {
	seen := map[string]bool{}
	var ids []string
	for _, filter := range filters {
		for _, condition := range filter.Conditions {
			if condition.Field != "mailbox" || condition.Value == "" || seen[condition.Value] {
				continue
			}
			seen[condition.Value] = true
			ids = append(ids, condition.Value)
		}
	}
	sort.Strings(ids)
	return ids
}

func candidateFromFetchMessage(msg *imapclient.FetchMessageBuffer) FilterCandidate {
	candidate := FilterCandidate{UID: uint32(msg.UID), Headers: textproto.MIMEHeader{}}
	if msg.Envelope != nil {
		candidate.Subject = decodeHeader(msg.Envelope.Subject)
		candidate.Date = msg.Envelope.Date
		candidate.From = convertIMAPAddresses(msg.Envelope.From)
		candidate.To = convertIMAPAddresses(msg.Envelope.To)
	}
	for _, section := range msg.BodySection {
		if section.Section != nil && section.Section.Specifier == imap.PartSpecifierHeader {
			candidate.Headers = parseHeader(section.Bytes)
			break
		}
	}
	return candidate
}

func parseHeader(raw []byte) textproto.MIMEHeader {
	if len(raw) == 0 {
		return textproto.MIMEHeader{}
	}
	reader := textproto.NewReader(bufio.NewReader(bytes.NewReader(raw)))
	header, err := reader.ReadMIMEHeader()
	if err != nil {
		return textproto.MIMEHeader{}
	}
	return header
}

func matchesCondition(sourceMailboxID string, candidate FilterCandidate, condition db.FilterCondition) bool {
	switch condition.Field {
	case "from":
		return addressesContain(candidate.From, condition.Value)
	case "to":
		return addressesContain(candidate.To, condition.Value)
	case "subject":
		return containsFold(candidate.Subject, condition.Value)
	case "header":
		values := candidate.Headers.Values(condition.HeaderName)
		for _, value := range values {
			if containsFold(decodeHeader(value), condition.Value) {
				return true
			}
		}
		return false
	case "mailbox":
		return sourceMailboxID == condition.Value
	default:
		return false
	}
}

func addressesContain(addresses []Address, needle string) bool {
	for _, address := range addresses {
		if containsFold(address.Name, needle) || containsFold(address.Address, needle) {
			return true
		}
	}
	return false
}

func containsFold(value, needle string) bool {
	return strings.Contains(strings.ToLower(value), strings.ToLower(needle))
}

func publishMailboxChanged(ctx context.Context, database *db.DB, broker *notify.Broker, userID string, client *Client, mailbox db.Mailbox) {
	count, err := FetchUnseenCount(ctx, client, mailbox.Name)
	if err != nil {
		return
	}
	if err := database.UpdateUnreadCount(ctx, mailbox.ID, count); err != nil {
		return
	}
	if broker != nil {
		broker.Publish(userID, notify.Event{
			Type: notify.EventUnreadCount,
			Data: notify.UnreadCountData{MailboxID: mailbox.ID, UnreadCount: uint32(count)},
		})
	}
}
