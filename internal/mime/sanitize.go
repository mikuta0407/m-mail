package mime

import "github.com/microcosm-cc/bluemonday"

var htmlPolicy = buildPolicy()

func buildPolicy() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()
	// Allow inline styles so basic email formatting is preserved
	p.AllowAttrs("style").OnElements(
		"span", "div", "p", "table", "td", "th", "tr", "thead", "tbody",
		"h1", "h2", "h3", "h4", "h5", "h6",
		"b", "i", "u", "strong", "em",
		"font",
	)
	// Allow background and width/height attributes common in email HTML
	p.AllowAttrs("bgcolor", "width", "height", "align", "valign", "cellpadding", "cellspacing", "border").
		OnElements("table", "td", "th", "tr", "font")
	// Allow cid: URLs for inline images
	p.AllowURLSchemes("http", "https", "mailto", "cid")
	return p
}

// SanitizeHTML removes dangerous HTML, keeping safe formatting tags.
func SanitizeHTML(html string) string {
	return htmlPolicy.Sanitize(html)
}
