package imap

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"slices"
	"sort"
	"strings"
	"sync"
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
	UID uint32
	// MessageID is the Message-ID header without angle brackets ("" if
	// none).
	MessageID string
	Subject   string
	From      []Address
	To        []Address
	Date      time.Time
	Headers   textproto.MIMEHeader
}

type FilterMoveResult struct {
	Moved bool
	// Gone is set when the matching message no longer existed (another
	// client moved or deleted it first): there is nothing to do for it.
	Gone            bool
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

	pass := newFilterPassState()
	for {
		if err := applyAccountFilters(ctx, accountID, userID, client, database, broker, skip, onMailboxGone, pass); err != nil && ctx.Err() == nil {
			slog.Warn("imap: filter pass failed", "account", accountID, "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// filterPassState is what RunFilterLoop remembers between passes.
type filterPassState struct {
	// first is set until the first pass has run.
	first bool
	// catchUpEnd is, per source mailbox, its end at the first pass: mail
	// up to there arrived while m-mail was down. Moving it to a watched
	// mailbox announces nothing there.
	catchUpEnd map[string]int64
	// failures counts failed moves per source mailbox.
	failures map[string]*moveFailures
}

func newFilterPassState() *filterPassState {
	return &filterPassState{first: true, catchUpEnd: map[string]int64{}, failures: map[string]*moveFailures{}}
}

func (p *filterPassState) failuresFor(mailboxID string) *moveFailures {
	f, ok := p.failures[mailboxID]
	if !ok {
		f = &moveFailures{}
		p.failures[mailboxID] = f
	}
	return f
}

// ApplyAccountFilters runs one filter pass over the source mailboxes of the
// account's enabled filters: each is filtered from its last_uid on, up to
// maxFilterCandidatesBatch messages per pass. A source whose position is
// not set yet is baselined at its current end instead.
func ApplyAccountFilters(ctx context.Context, accountID, userID string, client *Client, database *db.DB, broker *notify.Broker, skip func(mailboxID string) bool, onMailboxGone func()) error {
	return applyAccountFilters(ctx, accountID, userID, client, database, broker, skip, onMailboxGone, newFilterPassState())
}

func applyAccountFilters(ctx context.Context, accountID, userID string, client *Client, database *db.DB, broker *notify.Broker, skip func(mailboxID string) bool, onMailboxGone func(), pass *filterPassState) error {
	first := pass.first
	filters, err := database.ListEnabledFiltersForAccount(ctx, accountID)
	if err != nil {
		return err
	}
	if len(filters) == 0 {
		pass.first = false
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

	pass.first = false
	gone := false
	sourceIDs := sourceMailboxIDs(filters)
	for _, sourceID := range sourceIDs {
		sourceMailbox, ok := mailboxByID[sourceID]
		if !ok || !sourceMailbox.Selectable() || (skip != nil && skip(sourceID)) {
			continue
		}
		batch, err := FetchFilterCandidates(ctx, client, sourceMailbox.Name, sourceMailbox.LastUID, sourceMailbox.LastUIDSet, uint32(sourceMailbox.UIDValidity), maxFilterCandidatesBatch)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("imap: fetch filter candidates failed", "mailbox", sourceMailbox.Name, "error", err)
			gone = gone || isMailboxGone(err)
			continue
		}
		if batch.UIDValidityChanged {
			// Every UID clients cached for the mailbox is void; the
			// position restarts from the current end.
			slog.Warn("imap: UIDVALIDITY changed",
				"account", accountID, "mailbox", sourceMailbox.Name,
				"old", sourceMailbox.UIDValidity, "new", batch.UIDValidity)
			if broker != nil {
				broker.Publish(userID, notify.Event{
					Type: notify.EventMailboxReset,
					Data: notify.MailboxResetData{
						AccountID:   accountID,
						MailboxID:   sourceMailbox.ID,
						UIDValidity: batch.UIDValidity,
					},
				})
			}
			_ = database.ResetMailboxUIDs(ctx, sourceMailbox.ID, int64(batch.UIDValidity), batch.LatestUID)
			delete(pass.catchUpEnd, sourceID)
			delete(pass.failures, sourceID)
			continue
		}
		if batch.Baseline {
			// No position yet: start from the current end.
			_ = database.ResetMailboxUIDs(ctx, sourceMailbox.ID, int64(batch.UIDValidity), batch.LatestUID)
			continue
		}
		if first {
			pass.catchUpEnd[sourceID] = batch.EndUID
		}
		failures := pass.failuresFor(sourceID)
		position := sourceMailbox.LastUID
		failed := false
		for _, candidate := range batch.Candidates {
			catchUp := int64(candidate.UID) <= pass.catchUpEnd[sourceID]
			if _, err := ApplyFiltersToCandidate(ctx, client, database, broker, userID, sourceMailbox, batch.UIDValidity, mailboxByID, filters, candidate, catchUp); err != nil {
				gone = gone || isMailboxGone(err)
				if !failures.skip(imap.UID(candidate.UID), err) {
					// Stop before this message: it is retried next
					// pass instead of being skipped for good.
					slog.Warn("imap: apply filter failed, retrying next pass", "mailbox", sourceMailbox.Name, "uid", candidate.UID, "error", err)
					failed = true
					break
				}
				slog.Warn("imap: apply filter failed, leaving message unfiltered", "mailbox", sourceMailbox.Name, "uid", candidate.UID, "error", err)
			}
			position = int64(candidate.UID)
		}
		if !failed {
			position = max(position, batch.LatestUID)
		}
		if position > sourceMailbox.LastUID {
			_ = database.AdvanceLastUID(ctx, sourceMailbox.ID, int64(batch.UIDValidity), position)
		}
	}
	if gone && onMailboxGone != nil {
		onMailboxGone()
	}
	return nil
}

// maxMoveAttempts is how often a filter move of the same message may fail
// before the message is left unfiltered, so that one message the server
// refuses to move cannot hold up filtering (and new-mail notification) of
// everything delivered after it.
const maxMoveAttempts = 3

// moveFailures tracks consecutive failed filter moves of one mailbox.
type moveFailures struct {
	uid   imap.UID
	count int
}

// skip records a failed move of uid and reports whether to give up on the
// message: at once if err is permanent or the message is gone, after
// maxMoveAttempts consecutive failures if it is a server refusal, never
// for connection problems (everything would fail alike; retrying later is
// right).
func (f *moveFailures) skip(uid imap.UID, err error) bool {
	switch classifyMoveError(err) {
	case movePermanent, moveGone:
		f.uid, f.count = 0, 0
		return true
	case moveRefused:
		if f.uid != uid {
			f.uid, f.count = uid, 0
		}
		f.count++
		if f.count >= maxMoveAttempts {
			f.uid, f.count = 0, 0
			return true
		}
	}
	return false
}

type moveErrorKind int

const (
	// moveTransient: a connection or state problem; retry, don't count.
	moveTransient moveErrorKind = iota
	// moveRefused: the server refused the move; retry a few times.
	moveRefused
	// movePermanent: retrying cannot help.
	movePermanent
	// moveGone: the message does not exist (any more); nothing to move.
	moveGone
)

// classifyMoveError says how a failed filter move should be handled.
func classifyMoveError(err error) moveErrorKind {
	switch {
	case errors.Is(err, ErrMessageNotFound):
		return moveGone
	case errors.Is(err, ErrNoSafeExpunge):
		return movePermanent
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, ErrClientClosed), errors.Is(err, ErrAuthFailed),
		errors.Is(err, ErrUIDValidityChanged):
		return moveTransient
	}
	var imapErr *imap.Error
	if !errors.As(err, &imapErr) {
		return moveTransient
	}
	switch imapErr.Code {
	case imap.ResponseCodeOverQuota, imap.ResponseCodeNoPerm, imap.ResponseCodeCannot,
		imap.ResponseCodeLimit, imap.ResponseCodeTooBig:
		return movePermanent
	case imap.ResponseCodeUnavailable, imap.ResponseCodeInUse:
		return moveTransient
	}
	// Everything else, including a target the server says does not exist
	// (TRYCREATE / NONEXISTENT), gets a few attempts: such a failure makes
	// the mailbox list resync, which either finds the folder renamed (the
	// next attempt moves to the new name) or disables the filter (the
	// message is then simply not moved), usually before the attempts run
	// out.
	return moveRefused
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
	// EndUID is the highest UID in the mailbox when it was read.
	EndUID int64
}

// FetchFilterCandidates fetches up to limit messages with UID > lastUID.
// initialized says whether lastUID is a position at all (otherwise the
// batch is a baseline); knownUIDValidity is the UIDVALIDITY lastUID refers
// to (0 = unknown).
func FetchFilterCandidates(ctx context.Context, client *Client, mailboxName string, lastUID int64, initialized bool, knownUIDValidity uint32, limit int) (FilterBatch, error) {
	var candidates []FilterCandidate
	var latestUID, endUID int64
	var uidValidity uint32
	var changed, baseline bool

	err := client.Do(ctx, func(c *imapclient.Client) error {
		candidates, latestUID, endUID = nil, lastUID, lastUID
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
			latestUID, endUID = int64(end), int64(end)
			return nil
		}
		if selectData.UIDNext > 0 {
			endUID = int64(selectData.UIDNext) - 1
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
		endUID = max(endUID, int64(uids[len(uids)-1]))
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
	return FilterBatch{Candidates: candidates, LatestUID: latestUID, UIDValidity: uidValidity, UIDValidityChanged: changed, Baseline: baseline, EndUID: endUID}, err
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
	// Skipped counts matching messages the server refused to move for
	// good (over quota, too big, no permission): they stay where they are.
	Skipped int `json:"skipped"`
}

// ErrFilterTargetMissing means the filter's target mailbox is not known
// (or cannot receive mail: \Noselect / \NonExistent).
var ErrFilterTargetMissing = errors.New("imap: filter target mailbox not found")

// filterRunProgress remembers, per filter version, source mailbox and
// UIDVALIDITY, the highest UID an interrupted RunFilter (timeout, failed
// move, shutdown) got through: the next run continues after it instead of
// examining the same prefix of a huge mailbox again. A run that completes
// forgets its progress, so running again re-examines everything.
var filterRunProgress sync.Map // filterRunKey -> imap.UID

type filterRunKey struct {
	filterID    string
	version     time.Time // filter.UpdatedAt: edited conditions start over
	sourceID    string
	uidValidity uint32
}

// RunFilter applies one filter (enabled or not) to every message already
// in its source mailboxes, with the same matching as automatic filtering,
// moving matches to the target in batches of filterRunBatch. A batch the
// server refuses is moved message by message, and messages it refuses
// individually are skipped (and counted), so one message that can never
// be moved does not stop every run at the same place. It stops at the
// first failed move that is not about one message (connection lost,
// target gone); the result then counts what was done before.
// Unread counts of the mailboxes involved and one mail.moved event per
// source mailbox (UID 0, Count = number moved) are published. Moved
// messages are not announced as new mail in the target.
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
	if !ok || !target.Selectable() {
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
		if !ok || source.ID == target.ID || !source.Selectable() {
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

	key := filterRunKey{filterID: filter.ID, version: filter.UpdatedAt, sourceID: source.ID, uidValidity: uidValidity}
	if v, ok := filterRunProgress.Load(key); ok {
		done := v.(imap.UID)
		uids = slices.DeleteFunc(uids, func(uid imap.UID) bool { return uid <= done })
	}

	moved := 0
	for chunk := range slices.Chunk(uids, filterRunBatch) {
		if err := ctx.Err(); err != nil {
			return moved, err
		}
		var matched []imap.UID
		var messageIDs []string
		err := client.Do(ctx, func(c *imapclient.Client) error {
			matched, messageIDs = nil, nil
			if _, err := selectMailbox(c, source.Name, true, uidValidity); err != nil {
				return err
			}
			msgs, err := fetchCandidates(c, chunk)
			if err != nil {
				return err
			}
			for _, uid := range chunk {
				msg, ok := msgs[uid]
				if !ok {
					continue
				}
				candidate := candidateFromFetchMessage(msg)
				if MatchesFilter(source.ID, candidate, filter) {
					matched = append(matched, uid)
					messageIDs = append(messageIDs, candidate.MessageID)
				}
			}
			return nil
		})
		if err != nil {
			return moved, err
		}
		result.Scanned += len(chunk)
		result.Matched += len(matched)
		if len(matched) > 0 {
			n, skipped, err := moveFilterRunChunk(ctx, client, source, target, matched, messageIDs, uidValidity)
			moved += n
			result.Moved += n
			result.Skipped += skipped
			if err != nil {
				return moved, err
			}
		}
		filterRunProgress.Store(key, chunk[len(chunk)-1])
	}
	filterRunProgress.Delete(key)
	return moved, nil
}

// moveFilterRunChunk moves the matched messages of one RunFilter batch
// (messageIDs[i] is the Message-ID of uids[i]) and returns how many it
// moved and how many it skipped because the server refused to move them.
// One command moves them all; if the server refuses that, each is moved
// on its own, so that the others still move.
func moveFilterRunChunk(ctx context.Context, client *Client, source, target db.Mailbox, uids []imap.UID, messageIDs []string, uidValidity uint32) (moved, skipped int, err error) {
	var set imap.UIDSet
	for _, uid := range uids {
		set.AddNum(uid)
	}
	arrivals.suppressMessageIDs(target.ID, messageIDs)
	err = MoveMessages(ctx, client, source.Name, target.Name, set, uidValidity)
	if err == nil {
		return len(uids), 0, nil
	}
	if classifyMoveError(err) == moveGone {
		// None of them exists any more (another client moved or
		// deleted them meanwhile).
		for _, id := range messageIDs {
			arrivals.unsuppressMessageID(target.ID, id)
		}
		return 0, 0, nil
	}
	if !messageMoveRefused(err) {
		for _, id := range messageIDs {
			arrivals.unsuppressMessageID(target.ID, id)
		}
		return 0, 0, err
	}
	slog.Info("imap: filter run batch move refused, moving one by one",
		"source", source.Name, "target", target.Name, "count", len(uids), "error", err)
	for i, uid := range uids {
		err := MoveMessage(ctx, client, source.Name, target.Name, uint32(uid), uidValidity)
		if err == nil {
			moved++
			continue
		}
		arrivals.unsuppressMessageID(target.ID, messageIDs[i])
		if classifyMoveError(err) == moveGone {
			continue // moved or deleted by another client meanwhile
		}
		if !messageMoveRefused(err) {
			for _, id := range messageIDs[i+1:] {
				arrivals.unsuppressMessageID(target.ID, id)
			}
			return moved, skipped, err
		}
		slog.Warn("imap: filter run skipped a message the server refuses to move",
			"source", source.Name, "target", target.Name, "uid", uid, "error", err)
		skipped++
	}
	return moved, skipped, nil
}

// messageMoveRefused reports whether a failed MoveMessages is the server
// refusing the MOVE / COPY itself (quota, size, permission, ...), which
// may be down to particular messages, rather than a problem of the
// connection, of a mailbox (gone, UIDVALIDITY changed) or of the server
// as a whole (no safe way to move). The COPY fallback can also fail after
// the copy, when moving again would duplicate the messages: those errors
// do not count.
func messageMoveRefused(err error) bool {
	var imapErr *imap.Error
	if !errors.As(err, &imapErr) || isMailboxGone(err) || classifyMoveError(err) == moveTransient {
		return false
	}
	// MoveMessages prefixes the MOVE / COPY step's errors so.
	msg := err.Error()
	return strings.HasPrefix(msg, "move: ") || strings.HasPrefix(msg, "copy: ")
}

// ApplyFiltersToCandidate moves candidate (a message of sourceMailbox) to
// the target of the first enabled filter it matches. catchUp says the
// message arrived while nothing watched the source: it is then not
// announced as new mail in the target either.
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
	catchUp bool,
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
		if !ok || !targetMailbox.Selectable() {
			continue
		}

		if catchUp {
			arrivals.suppressMessageIDs(targetMailbox.ID, []string{candidate.MessageID})
		}
		if err := MoveMessage(ctx, client, sourceMailbox.Name, targetMailbox.Name, candidate.UID, uidValidity); err != nil {
			if catchUp {
				arrivals.unsuppressMessageID(targetMailbox.ID, candidate.MessageID)
			}
			if classifyMoveError(err) == moveGone {
				return FilterMoveResult{Gone: true}, nil
			}
			return FilterMoveResult{}, err
		}
		// One line per message: debug only (LOG_LEVEL=debug).
		slog.Debug("imap: filter moved message", "account", sourceMailbox.AccountID, "filter", filter.Name,
			"from", sourceMailbox.Name, "to", targetMailbox.Name, "uid", candidate.UID)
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
		candidate.MessageID = normalizeMessageID(msg.Envelope.MessageID)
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

// parseHeader parses a message header leniently: a malformed line (no
// colon, bad field name) is skipped instead of discarding the whole header
// as textproto.ReadMIMEHeader would, so the other header conditions still
// match.
func parseHeader(raw []byte) textproto.MIMEHeader {
	header := textproto.MIMEHeader{}
	var key, value string
	flush := func() {
		if key != "" {
			header.Add(key, strings.TrimSpace(value))
		}
		key, value = "", ""
	}
	for line := range bytes.Lines(raw) {
		l := strings.TrimRight(string(line), "\r\n")
		if l == "" {
			break // end of header
		}
		if l[0] == ' ' || l[0] == '\t' {
			if key != "" {
				value += " " + strings.TrimSpace(l)
			}
			continue
		}
		flush()
		name, val, ok := strings.Cut(l, ":")
		name = strings.TrimRight(name, " \t")
		if !ok || name == "" || strings.ContainsAny(name, " \t") {
			continue
		}
		key, value = textproto.CanonicalMIMEHeaderKey(name), val
	}
	flush()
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
		switch condition.Operator {
		case db.OperatorExists:
			return len(values) > 0
		case db.OperatorNotExists:
			return len(values) == 0
		}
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
