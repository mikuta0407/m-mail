package searchd

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/mikuta0407/m-mail/internal/searchindex"
)

var errUnsearchable = errors.New("a term has no letters or digits")

// buildQuery translates crit into a notmuch query. imapRoot is the folder
// (relative to the mail root) holding the IMAP folders.
func buildQuery(crit searchindex.Criteria, imapRoot string) (string, error) {
	var parts []string
	for _, f := range []struct {
		prefix string
		terms  []string
	}{
		{"", crit.Text},
		{"from:", crit.From},
		{"to:", crit.To}, // matches Cc too
		{"subject:", crit.Subject},
	} {
		for _, term := range f.terms {
			q, err := quoteTerm(term)
			if err != nil {
				return "", err
			}
			parts = append(parts, f.prefix+q)
		}
	}
	if crit.Since != nil || crit.Before != nil {
		var since, before string
		if crit.Since != nil {
			since = fmt.Sprintf("@%d", *crit.Since)
		}
		if crit.Before != nil {
			before = fmt.Sprintf("@%d", *crit.Before-1) // ranges include their end
		}
		parts = append(parts, "date:"+since+".."+before)
	}
	if crit.Folder != "" {
		parts = append(parts, "folder:"+quoteValue(joinFolder(imapRoot, crit.Folder)))
	}
	if len(parts) == 0 {
		return "*", nil
	}
	return strings.Join(parts, " and "), nil
}

// quoteTerm renders a search term so that nothing in it is query syntax. A
// plain word stays bare, so that it is stemmed ("meeting" finds "meetings")
// and may end in the wildcard "*"; anything else becomes a phrase.
func quoteTerm(term string) (string, error) {
	if !strings.ContainsFunc(term, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) {
		return "", errUnsearchable
	}
	word := strings.TrimSuffix(term, "*")
	if isPlainWord(word) && (word == term || len(word) >= 3) {
		return term, nil
	}
	// There is no escape for a quote in a phrase; it separates words anyway.
	return `"` + strings.Map(func(r rune) rune {
		if r == '"' || unicode.IsControl(r) {
			return ' '
		}
		return r
	}, term) + `"`, nil
}

// isPlainWord reports whether s is made of ASCII letters and digits only
// and is not a query operator.
func isPlainWord(s string) bool {
	switch strings.ToLower(s) {
	case "", "and", "or", "not", "xor", "near", "adj":
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

// quoteValue quotes the value of a boolean prefix (id:, folder:), in which
// a quote is escaped by doubling it.
func quoteValue(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func idsQuery(ids []string) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = "id:" + quoteValue(id)
	}
	return "(" + strings.Join(parts, " or ") + ")"
}

func joinFolder(root, folder string) string {
	if root == "" {
		return folder
	}
	return root + "/" + folder
}
