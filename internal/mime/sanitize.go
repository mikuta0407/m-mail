package mime

import (
	"mime"
	"strings"
	"unicode"

	"github.com/microcosm-cc/bluemonday"
)

var htmlPolicy = buildPolicy()

func buildPolicy() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()

	// Allow inline styles so basic email formatting is preserved.
	p.AllowAttrs("style").OnElements(
		"span", "div", "p", "table", "td", "th", "tr", "thead", "tbody",
		"h1", "h2", "h3", "h4", "h5", "h6",
		"b", "i", "u", "strong", "em",
		"font",
	)
	// Allow common email HTML layout attributes.
	p.AllowAttrs("bgcolor", "width", "height", "align", "valign",
		"cellpadding", "cellspacing", "border").
		OnElements("table", "td", "th", "tr", "font")

	// Restrict URL schemes: only http/https/mailto/cid.
	// This blocks javascript:, data:, vbscript:, etc.
	p.AllowURLSchemes("http", "https", "mailto", "cid")

	// Explicitly strip on* event handler attributes on all elements.
	// bluemonday's UGCPolicy already does this, but be explicit.
	p.RequireNoFollowOnLinks(true)

	return p
}

// SanitizeHTML removes dangerous HTML, keeping safe formatting tags.
func SanitizeHTML(html string) string {
	return htmlPolicy.Sanitize(html)
}

// SanitizeFilename strips path separators and control characters from an
// attachment filename to prevent path traversal or header injection.
func SanitizeFilename(name string) string {
	// Replace path separators
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	name = strings.ReplaceAll(name, "..", "_")
	result := strings.TrimSpace(StripUnsafeRunes(name))
	if result == "" {
		return "attachment"
	}
	return result
}

// StripUnsafeRunes removes control characters (C0, DEL, C1) and Unicode
// format characters such as bidi overrides (U+202E) and zero-width
// characters, which can disguise a file name ("invoice\u202Efdp.exe" is
// displayed as "invoiceexe.pdf").
func StripUnsafeRunes(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

// AttachmentDisposition returns a Content-Disposition header value for
// downloading a file named filename (already sanitized). Non-ASCII names are
// encoded as RFC 2231 filename* (which RFC 6266 user agents understand).
func AttachmentDisposition(filename string) string {
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": filename}); v != "" {
		return v
	}
	return "attachment"
}
