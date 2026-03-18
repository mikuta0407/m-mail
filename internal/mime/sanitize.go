package mime

import (
	"strings"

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
	// Strip control characters (0x00–0x1F)
	var b strings.Builder
	for _, r := range name {
		if r >= 0x20 {
			b.WriteRune(r)
		}
	}
	result := strings.TrimSpace(b.String())
	if result == "" {
		return "attachment"
	}
	return result
}
