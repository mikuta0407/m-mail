package imap

import (
	"bufio"
	"bytes"
	"context"
	"errors"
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
// already filters new mail as it arrives (skip may be nil). onMailboxGone,
// if set, is called when a source or target mailbox no longer exists on
// the server, to have the mailbox list resynced.
func RunFilterLoop(ctx context.Context, accountID, userID string, client *Client, database *db.DB, broker *notify.Broker, skip func(mailboxID string) bool, onMailboxGone func()) {
	ticker := time.NewTicker(filterPollInterval)
	defer ticker.Stop()

	for {
		if err := ApplyAccountFilters(ctx, accountID, userID, client, database, broker, skip, onMailboxGone); err != nil {
			slog.Warn("imap: filter pass failed", "account", accountID, "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ApplyAccountFilters runs one filter pass over the source mailboxes of the
// account's enabled filters: each is filtered from its last_uid on, up to
// maxFilterCandidatesBatch messages per pass. A source whose position is
// not set yet is baselined at its current end instead.
func ApplyAccountFilters(ctx context.Context, accountID, userID string, client *Client, database *db.DB, broker *notify.Broker, skip func(mailboxID string) bool, onMailboxGone func()) error {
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

	gone := false
	sourceIDs := sourceMailboxIDs(filters)
	for _, sourceID := range sourceIDs {
		sourceMailbox, ok := mailboxByID[sourceID]
		if !ok || (skip != nil && skip(sourceID)) {
			continue
		}
		batch, err := FetchFilterCandidates(ctx, client, sourceMailbox.Name, sourceMailbox.LastUID, sourceMailbox.LastUIDSet, uint32(sourceMailbox.UIDValidity), maxFilterCandidatesBatch)
		if err != nil {
			slog.Warn("imap: fetch filter candidates failed", "mailbox", sourceMailbox.Name, "error", err)
			gone = gone || isMailboxGone(err)
			continue
		}
		if batch.UIDValidityChanged || batch.Baseline {
			// No position yet, or last_uid refers to the old UIDs: start
			// from the current end.
			_ = database.ResetMailboxUIDs(ctx, sourceMailbox.ID, int64(batch.UIDValidity), batch.LatestUID)
			continue
		}
		if sourceMailbox.UIDValidity == 0 {
			_ = database.UpdateUIDValidity(ctx, sourceMailbox.ID, int64(batch.UIDValidity))
		}
		position := sourceMailbox.LastUID
		failed := false
		for _, candidate := range batch.Candidates {
			if _, err := ApplyFiltersToCandidate(ctx, client, database, broker, userID, sourceMailbox, batch.UIDValidity, mailboxByID, filters, candidate); err != nil {
				// Stop before this message: it is retried next pass
				// instead of being skipped for good.
				slog.Warn("imap: apply filter failed", "mailbox", sourceMailbox.Name, "uid", candidate.UID, "error", err)
				gone = gone || isMailboxGone(err)
				failed = true
				break
			}
			position = int64(candidate.UID)
		}
		if !failed {
			position = max(position, batch.LatestUID)
		}
		if position > sourceMailbox.LastUID {
			_ = database.UpdateLastUID(ctx, sourceMailbox.ID, position)
		}
	}
	if gone && onMailboxGone != nil {
		onMailboxGone()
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
	// Baseline is set (with no candidates and LatestUID at the end of the
	// mailbox) when there was no position yet.
	Baseline bool
}

// FetchFilterCandidates fetches up to limit messages with UID > lastUID.
// initialized says whether lastUID is a position at all (otherwise the
// batch is a baseline); knownUIDValidity is the UIDVALIDITY lastUID refers
// to (0 = unknown).
func FetchFilterCandidates(ctx context.Context, client *Client, mailboxName string, lastUID int64, initialized bool, knownUIDValidity uint32, limit int) (FilterBatch, error) {
	var candidates []FilterCandidate
	var latestUID int64
	var uidValidity uint32
	var changed, baseline bool

	err := client.Do(ctx, func(c *imapclient.Client) error {
		candidates, latestUID = nil, lastUID
		selectData, err := selectMailbox(c, mailboxName, true, 0)
		if err != nil {
			return err
		}
		uidValidity = selectData.UIDValidity
		changed = knownUIDValidity != 0 && uidValidity != knownUIDValidity
		baseline = !initialized && !changed
		if baseline || changed {
			end, err := baselineUID(c, selectData)
			if err != nil {
				return fmt.Errorf("baseline: %w", err)
			}
			latestUID = int64(end)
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
			// Every UID below UIDNEXT that is not listed was expunged.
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

		msgs, err := fetchCandidates(c, uids)
		if err != nil {
			return err
		}
		for _, uid := range uids {
			msg, ok := msgs[uid]
			if !ok {
				continue
			}
			candidates = append(candidates, candidateFromFetchMessage(msg))
			if int64(uid) > latestUID {
				latestUID = int64(uid)
			}
		}
		return nil
	})

	if candidates == nil {
		candidates = []FilterCandidate{}
	}
	return FilterBatch{Candidates: candidates, LatestUID: latestUID, UIDValidity: uidValidity, UIDValidityChanged: changed, Baseline: baseline}, err
}

// fetchCandidates fetches what filters match on (envelope and header) for
// uids of the selected mailbox, by UID.
func fetchCandidates(c *imapclient.Client, uids []imap.UID) (map[imap.UID]*imapclient.FetchMessageBuffer, error) {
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
		return nil, fmt.Errorf("fetch filter candidates: %w", err)
	}
	byUID := make(map[imap.UID]*imapclient.FetchMessageBuffer, len(msgs))
	for _, msg := range msgs {
		byUID[msg.UID] = msg
	}
	return byUID, nil
}

// filterRunBatch is how many messages RunFilter examines (and moves) per
// round trip. A variable so tests can shorten it.
var filterRunBatch = 200

// FilterRunResult counts what RunFilter did.
type FilterRunResult struct {
	Scanned int `json:"scanned"`
	Matched int `json:"matched"`
	Moved   int `json:"moved"`
}

// ErrFilterTargetMissing means the filter's target mailbox is not known.
var ErrFilterTargetMissing = errors.New("imap: filter target mailbox not found")

// RunFilter applies one filter (enabled or not) to every message already
// in its source mailboxes, with the same matching as automatic filtering,
// moving matches to the target in batches of filterRunBatch. It stops at
// the first failed move; the result then counts what was done before.
// Unread counts of the mailboxes involved and one mail.moved event per
// source mailbox (UID 0, Count = number moved) are published.
func RunFilter(ctx context.Context, client *Client, database *db.DB, broker *notify.Broker, userID string, filter db.MailFilter) (FilterRunResult, error) {
	var result FilterRunResult
	mailboxes, err := database.ListMailboxes(ctx, filter.AccountID)
	if err != nil {
		return result, err
	}
	mailboxByID := make(map[string]db.Mailbox, len(mailboxes))
	for _, mb := range mailboxes {
		mailboxByID[mb.ID] = mb
	}
	target, ok := mailboxByID[filter.TargetMailboxID]
	if !ok {
		return result, ErrFilterTargetMissing
	}

	movedAny := false
	defer func() {
		if movedAny {
			publishMailboxChanged(context.WithoutCancel(ctx), database, broker, userID, client, target)
		}
	}()
	for _, sourceID := range sourceMailboxIDs([]db.MailFilter{filter}) {
		source, ok := mailboxByID[sourceID]
		if !ok || source.ID == target.ID {
			continue
		}
		moved, err := runFilterOnMailbox(ctx, client, source, target, filter, &result)
		if moved > 0 {
			movedAny = true
			publishMailboxChanged(context.WithoutCancel(ctx), database, broker, userID, client, source)
			if broker != nil {
				broker.Publish(userID, notify.Event{
					Type: notify.EventMailMoved,
					Data: notify.MailMovedData{
						AccountID:       filter.AccountID,
						SourceMailboxID: source.ID,
						TargetMailboxID: target.ID,
						Count:           moved,
						FilterID:        filter.ID,
						FilterName:      filter.Name,
					},
				})
			}
		}
		if err != nil {
			return result, fmt.Errorf("mailbox %s: %w", source.Name, err)
		}
	}
	return result, nil
}

// runFilterOnMailbox is RunFilter for one source mailbox. It returns how
// many messages it moved.
func runFilterOnMailbox(ctx context.Context, client *Client, source, target db.Mailbox, filter db.MailFilter, result *FilterRunResult) (int, error) {
	var uids []imap.UID
	var uidValidity uint32
	err := client.Do(ctx, func(c *imapclient.Client) error {
		selectData, err := selectMailbox(c, source.Name, true, 0)
		if err != nil {
			return err
		}
		uidValidity = selectData.UIDValidity
		data, err := c.UIDSearch(listCriteria(), nil).Wait()
		if err != nil {
			return fmt.Errorf("uid search: %w", err)
		}
		uids = data.AllUIDs()
		return nil
	})
	if err != nil {
		return 0, err
	}
	slices.Sort(uids)

	moved := 0
	for chunk := range slices.Chunk(uids, filterRunBatch) {
		var matched imap.UIDSet
		n := 0
		err := client.Do(ctx, func(c *imapclient.Client) error {
			matched, n = nil, 0
			if _, err := selectMailbox(c, source.Name, true, uidValidity); err != nil {
				return err
			}
			msgs, err := fetchCandidates(c, chunk)
			if err != nil {
				return err
			}
			for _, uid := range chunk {
				msg, ok := msgs[uid]
				if ok && MatchesFilter(source.ID, candidateFromFetchMessage(msg), filter) {
					matched.AddNum(uid)
					n++
				}
			}
			return nil
		})
		if err != nil {
			return moved, err
		}
		result.Scanned += len(chunk)
		result.Matched += n
		if n == 0 {
			continue
		}
		if err := MoveMessages(ctx, client, source.Name, target.Name, matched, uidValidity); err != nil {
			return moved, err
		}
		moved += n
		result.Moved += n
	}
	return moved, nil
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
