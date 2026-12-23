package searchd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mikuta0407/m-mail/internal/searchindex"
)

// notmuch runs read-only notmuch commands. The environment is inherited:
// notmuch needs NOTMUCH_CONFIG / HOME, and XAPIAN_CJK_NGRAM must be set the
// same way as when the index was built.
type notmuch struct {
	bin      string
	mailRoot string // as notmuch spells it in file names
	realRoot string // mailRoot with symlinks resolved
	imapRoot string // relative to mailRoot
	sem      chan struct{}
}

const (
	commandTimeout = 25 * time.Second
	maxParallel    = 4
	// A reader fails when the index is written to repeatedly while it runs
	// (e.g. during "notmuch new"); trying again helps.
	maxAttempts = 3
)

func newNotmuch(ctx context.Context, bin, imapRoot string) (*notmuch, error) {
	n := &notmuch{bin: bin, imapRoot: imapRoot, sem: make(chan struct{}, maxParallel)}
	for _, key := range []string{"database.mail_root", "database.path"} {
		out, err := n.run(ctx, "config", "get", key)
		if err != nil {
			return nil, err
		}
		root := strings.TrimSpace(string(out))
		if root == "" {
			continue
		}
		n.mailRoot = root
		if n.realRoot, err = filepath.EvalSymlinks(root); err != nil {
			return nil, fmt.Errorf("mail root: %w", err)
		}
		return n, nil
	}
	return nil, errors.New("notmuch has no mail root configured")
}

func (n *notmuch) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	select {
	case n.sem <- struct{}{}:
		defer func() { <-n.sem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	for attempt := 1; ; attempt++ {
		var stdout, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, n.bin, args...)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		cmd.WaitDelay = time.Second
		err := cmd.Run()
		if err == nil {
			return stdout.Bytes(), nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || attempt == maxAttempts {
			msg := strings.TrimSpace(stderr.String())
			return nil, fmt.Errorf("notmuch %s: %w: %.300s", args[0], err, msg)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (n *notmuch) count(ctx context.Context, query string) (int, error) {
	out, err := n.run(ctx, "count", "--exclude=false", "--output=messages", "--", query)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

// ids returns message IDs matching query, newest first (limit 0 = all).
func (n *notmuch) ids(ctx context.Context, query string, offset, limit int) ([]string, error) {
	args := []string{"search", "--exclude=false", "--format=json", "--output=messages", "--sort=newest-first",
		"--offset=" + strconv.Itoa(offset)}
	if limit > 0 {
		args = append(args, "--limit="+strconv.Itoa(limit))
	}
	out, err := n.run(ctx, append(args, "--", query)...)
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal(out, &ids); err != nil {
		return nil, fmt.Errorf("notmuch search output: %w", err)
	}
	return ids, nil
}

type shownMessage struct {
	ID        string            `json:"id"`
	Timestamp int64             `json:"timestamp"`
	Filenames []string          `json:"filename"`
	Tags      []string          `json:"tags"`
	Headers   map[string]string `json:"headers"`
}

// messages returns the messages with the given IDs, in that order. Those
// gone meanwhile are left out.
func (n *notmuch) messages(ctx context.Context, ids []string) ([]searchindex.Message, error) {
	if len(ids) == 0 {
		return []searchindex.Message{}, nil
	}
	out, err := n.run(ctx, "show", "--exclude=false", "--format=json", "--body=false", "--entire-thread=false", "--", idsQuery(ids))
	if err != nil {
		return nil, err
	}
	byID := map[string]shownMessage{}
	if err := collectMessages(out, byID); err != nil {
		return nil, fmt.Errorf("notmuch show output: %w", err)
	}
	msgs := make([]searchindex.Message, 0, len(ids))
	for _, id := range ids {
		m, ok := byID[id]
		if !ok {
			continue
		}
		msg := searchindex.Message{
			ID: m.ID, Timestamp: m.Timestamp, Tags: m.Tags,
			Subject: m.Headers["Subject"], From: m.Headers["From"], To: m.Headers["To"],
			Folders: []searchindex.Folder{},
		}
		seen := map[searchindex.Folder]bool{}
		for _, name := range m.Filenames {
			if msg.Size == 0 {
				if fi, err := os.Stat(name); err == nil {
					msg.Size = fi.Size()
				}
			}
			if f, ok := n.folderOf(name); ok && !seen[f] {
				seen[f] = true
				msg.Folders = append(msg.Folders, f)
			}
		}
		msgs = append(msgs, msg)
	}
	return msgs, nil
}

// collectMessages adds the messages of "notmuch show" output, which nests
// them in arrays by thread and reply (null for those not asked for), to dst.
func collectMessages(raw json.RawMessage, dst map[string]shownMessage) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	switch raw[0] {
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return err
		}
		for _, item := range items {
			if err := collectMessages(item, dst); err != nil {
				return err
			}
		}
	case '{':
		var m shownMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return err
		}
		dst[m.ID] = m
	}
	return nil
}

// folderOf returns the folder of a Maildir file (.../folder/cur/file).
func (n *notmuch) folderOf(name string) (searchindex.Folder, bool) {
	rel, err := filepath.Rel(n.mailRoot, name)
	if err != nil || !filepath.IsLocal(rel) {
		return searchindex.Folder{}, false
	}
	dir := filepath.Dir(rel)
	if base := filepath.Base(dir); base == "cur" || base == "new" {
		dir = filepath.Dir(dir)
	}
	dir = filepath.ToSlash(dir)
	if n.imapRoot == "" {
		return searchindex.Folder{Path: dir, IMAP: true}, true
	}
	if rest, ok := strings.CutPrefix(dir, n.imapRoot+"/"); ok {
		return searchindex.Folder{Path: rest, IMAP: true}, true
	}
	return searchindex.Folder{Path: dir}, true
}

// open opens a copy of the message id. Files outside the mail root (through
// symlinks) are not served.
func (n *notmuch) open(ctx context.Context, id string) (*os.File, error) {
	out, err := n.run(ctx, "search", "--exclude=false", "--format=json", "--output=files", "--", "id:"+quoteValue(id))
	if err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal(out, &names); err != nil {
		return nil, fmt.Errorf("notmuch search output: %w", err)
	}
	for _, name := range names {
		// Mail clients and syncs rename and move files between index updates.
		real, err := filepath.EvalSymlinks(name)
		if err != nil {
			continue
		}
		if rel, err := filepath.Rel(n.realRoot, real); err != nil || !filepath.IsLocal(rel) {
			continue
		}
		f, err := os.Open(real)
		if err != nil {
			continue
		}
		if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
			f.Close()
			continue
		}
		return f, nil
	}
	return nil, fs.ErrNotExist
}

// newest returns the date of the newest message not dated in the future.
func (n *notmuch) newest(ctx context.Context) (int64, error) {
	now := time.Now()
	// Sorting a whole large index takes seconds: try the last week first.
	ids, err := n.ids(ctx, fmt.Sprintf("date:@%d..@%d", now.AddDate(0, 0, -7).Unix(), now.Unix()), 0, 1)
	if err == nil && len(ids) == 0 {
		ids, err = n.ids(ctx, fmt.Sprintf("date:..@%d", now.Unix()), 0, 1)
	}
	if err != nil {
		return 0, err
	}
	msgs, err := n.messages(ctx, ids)
	if err != nil || len(msgs) == 0 {
		return 0, err
	}
	return msgs[0].Timestamp, nil
}
