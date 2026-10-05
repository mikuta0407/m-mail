package mime

import (
	"encoding/base64"
	"mime"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/microcosm-cc/bluemonday"
	xhtml "golang.org/x/net/html"
)

var htmlPolicy = buildPolicy()

// The policy keeps what ordinary HTML mail needs to look right while
// dropping anything active. Mail is shown in a sandboxed iframe without
// allow-scripts, whose CSP (set by the client) only allows images from
// 'self' and data: — plus http(s) when the user allows remote images — and
// inline styles; it is the hard guarantee against remote loads that the
// filtering here (and the client's stripping) misses.
func buildPolicy() *bluemonday.Policy {
	p := bluemonday.UGCPolicy()

	// Classes and inline styles only affect the mail's own document.
	p.AllowAttrs("class").Globally()
	p.AllowAttrs("style").OnElements(
		"span", "div", "p", "table", "td", "th", "tr", "thead", "tbody", "tfoot",
		"caption", "col", "colgroup",
		"h1", "h2", "h3", "h4", "h5", "h6",
		"b", "i", "u", "s", "strong", "em", "small", "big", "sub", "sup", "code",
		"font", "center", "a", "img", "li", "ul", "ol", "dl", "dt", "dd",
		"blockquote", "pre", "hr", "br",
	)
	// Legacy presentational markup that mailers still generate.
	p.AllowElements("center", "font", "big", "small")
	p.AllowNoAttrs().OnElements("font", "center")
	p.AllowAttrs("color", "face", "size").OnElements("font")
	p.AllowAttrs("bgcolor", "width", "height", "valign",
		"cellpadding", "cellspacing", "border", "background").
		OnElements("table", "td", "th", "tr", "tbody", "thead", "tfoot", "col", "colgroup")
	p.AllowAttrs("align").OnElements(
		"div", "p", "td", "th", "tr", "table", "tbody", "thead", "tfoot", "col", "colgroup",
		"h1", "h2", "h3", "h4", "h5", "h6", "img", "hr", "center", "caption",
	)
	p.AllowAttrs("colspan", "rowspan", "nowrap").OnElements("td", "th")
	p.AllowAttrs("width", "height", "border", "hspace", "vspace").OnElements("img")
	p.AllowAttrs("width", "size", "noshade", "color").OnElements("hr")
	p.AllowAttrs("type", "start").OnElements("ol")
	// Fragment anchors (<a name="top">, id is a standard attribute).
	p.AllowAttrs("name").Matching(regexp.MustCompile(`^[\w:.\-]{1,128}$`)).OnElements("a")

	// URL schemes: http(s), mailto, tel, cid; javascript:, vbscript:, ...
	// are dropped. data: is only kept for raster images (image/png, gif,
	// jpeg, webp, base64), which the iframe CSP allows as img-src.
	p.AllowURLSchemes("http", "https", "mailto", "tel", "cid")
	p.AllowURLSchemeWithCustomPolicy("data", allowDataImage)

	p.RequireNoFollowOnLinks(true)

	return p
}

// dataImageRe matches the start of a base64 data: URL of a raster image
// type (the ones InlineGet serves too; no SVG).
var dataImageRe = regexp.MustCompile(`(?i)^image/(png|gif|jpe?g|webp|bmp);base64,`)

// allowDataImage accepts data: URLs of base64 raster images. As in
// browsers, whitespace in the data and missing padding are tolerated.
func allowDataImage(u *url.URL) bool {
	if u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	m := dataImageRe.FindString(u.Opaque)
	if m == "" {
		return false
	}
	data := strings.TrimRight(stripSpace(u.Opaque[len(m):]), "=")
	if len(data)%4 == 1 {
		return false
	}
	_, err := base64.RawStdEncoding.DecodeString(data)
	return err == nil
}

func stripSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' {
			return -1
		}
		return r
	}, s)
}

// dataImageSrcRe matches the base64 data of a data: image in a src
// attribute, which mailers often wrap over several lines. bluemonday
// rejects such a URL if it contains tabs, so the whitespace is removed
// beforehand.
var dataImageSrcRe = regexp.MustCompile(`(?i)(\bsrc\s*=\s*["']\s*data:image/[a-z]+;base64,)([a-z0-9+/=\s]*)`)

// SanitizeHTML removes dangerous HTML, keeping safe formatting tags.
//
// The mail's <style> sheets are kept too (as one sheet in front of the
// sanitized body; bluemonday itself drops them): they are filtered by
// sanitizeCSS, which removes @import, relative url()s and other active
// constructs. Remote images, in <img>, style attributes and style sheets
// alike, are left to the client, which strips them unless the user allows
// remote images, backed by the iframe CSP. The background of <body>, which
// bluemonday drops, is kept on a wrapping <div>.
func SanitizeHTML(html string) string {
	html = dataImageSrcRe.ReplaceAllStringFunc(html, func(m string) string {
		sub := dataImageSrcRe.FindStringSubmatch(m)
		return sub[1] + stripSpace(sub[2])
	})
	body := htmlPolicy.Sanitize(html)
	if open := bodyWrapper(html); open != "" {
		body = open + body + "</div>"
	}
	css := extractStyleSheets(html)
	if css == "" {
		return body
	}
	return "<style>" + css + "</style>" + body
}

// htmlColorRe matches a legacy color attribute value (#rgb or a name).
var htmlColorRe = regexp.MustCompile(`^#?[0-9A-Za-z]{1,20}$`)

// bodyWrapper returns the start tag of a sanitized <div> carrying the
// presentation attributes of the document's <body> (bgcolor, text, style),
// or "" if it has none.
func bodyWrapper(doc string) string {
	if !strings.Contains(strings.ToLower(doc), "<body") {
		return ""
	}
	z := xhtml.NewTokenizer(strings.NewReader(doc))
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			return ""
		}
		if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken {
			continue
		}
		name, hasAttr := z.TagName()
		if string(name) != "body" {
			continue
		}
		var decls []string
		for hasAttr {
			var key, val []byte
			key, val, hasAttr = z.TagAttr()
			v := strings.TrimSpace(string(val))
			switch string(key) {
			case "bgcolor":
				if htmlColorRe.MatchString(v) {
					decls = append(decls, "background-color:"+v)
				}
			case "text":
				if htmlColorRe.MatchString(v) {
					decls = append(decls, "color:"+v)
				}
			case "style":
				if v = strings.TrimSuffix(v, ";"); v != "" {
					decls = append(decls, v)
				}
			}
		}
		if len(decls) == 0 {
			return ""
		}
		// Through the policy, so the style gets the same treatment as
		// any other style attribute.
		div := htmlPolicy.Sanitize(`<div style="` + xhtml.EscapeString(strings.Join(decls, ";")) + `"></div>`)
		open := strings.TrimSuffix(div, "</div>")
		if !strings.HasPrefix(open, "<div style=") {
			return ""
		}
		return open
	}
}

// extractStyleSheets returns the sanitized contents of the <style>
// elements of an HTML document, joined.
func extractStyleSheets(doc string) string {
	if !strings.Contains(strings.ToLower(doc), "<style") {
		return ""
	}
	var sheets []string
	z := xhtml.NewTokenizer(strings.NewReader(doc))
	inStyle := false
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			return strings.Join(sheets, "\n")
		case xhtml.StartTagToken:
			name, _ := z.TagName()
			inStyle = string(name) == "style"
		case xhtml.TextToken:
			if inStyle {
				if css := sanitizeCSS(string(z.Text())); strings.TrimSpace(css) != "" {
					sheets = append(sheets, css)
				}
			}
		default:
			inStyle = false
		}
	}
}

var (
	cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssImportRe  = regexp.MustCompile(`(?i)@import[^;]*;?`)
	// url(...) not pointing at cid: or data: (remote, protocol-relative
	// or relative, which would resolve against the app).
	cssURLRe = regexp.MustCompile(`(?i)url\(\s*(['"]?)\s*([^)'"]*)['"]?\s*\)`)
	// A remote url() target, in the form the client recognises (and strips
	// while remote images are blocked).
	cssRemoteURLRe = regexp.MustCompile(`^(?:https?:)?//[^\s()]+$`)
	// Remote URLs left outside url(), e.g. in image-set("https://...").
	cssRemoteRe = regexp.MustCompile(`(?i)(?:https?:)?//[^\s'"(),;]*`)
	// Legacy constructs that could run code in old engines.
	cssActiveRe = regexp.MustCompile(`(?i)expression\s*\(|behavior\s*:|-moz-binding\s*:|javascript:|vbscript:`)
)

// sanitizeCSS neutralizes a style sheet: comments (which can hide
// keywords), @import rules and every url() except cid:, data: and remote
// http(s) ones are removed (relative ones would resolve against the app;
// remote ones are left to the client, like remote images elsewhere),
// remote URLs outside url() are removed, legacy active constructs are
// disabled, CSS escapes (which could smuggle any of these past the
// filters) are dropped, and '<' is removed so the sheet cannot close its
// <style> element.
func sanitizeCSS(css string) string {
	css = strings.NewReplacer("\\", "", "<", "", "\x00", "").Replace(css)
	css = cssCommentRe.ReplaceAllString(css, "")
	css = cssImportRe.ReplaceAllString(css, "")
	// Kept url()s are parked behind placeholders so that the remote URL
	// filter below can't touch them (base64 may contain "//", and remote
	// url()s are kept on purpose).
	var kept []string
	css = cssURLRe.ReplaceAllStringFunc(css, func(m string) string {
		target := strings.ToLower(strings.TrimSpace(cssURLRe.FindStringSubmatch(m)[2]))
		if strings.HasPrefix(target, "cid:") || strings.HasPrefix(target, "data:image/") || cssRemoteURLRe.MatchString(target) {
			kept = append(kept, m)
			return "\x00" + strconv.Itoa(len(kept)-1) + "\x00"
		}
		return "none"
	})
	css = cssRemoteRe.ReplaceAllString(css, "")
	css = cssActiveRe.ReplaceAllString(css, "x-blocked(")
	for i, m := range kept {
		css = strings.Replace(css, "\x00"+strconv.Itoa(i)+"\x00", m, 1)
	}
	return css
}

// imgCIDRefs returns the Content-IDs (lower-cased, without angle brackets)
// referenced as <img src="cid:..."> in sanitized HTML: the only references
// the client resolves.
func imgCIDRefs(sanitized string) map[string]bool {
	refs := make(map[string]bool)
	z := xhtml.NewTokenizer(strings.NewReader(sanitized))
	for {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			return refs
		}
		if tt != xhtml.StartTagToken && tt != xhtml.SelfClosingTagToken {
			continue
		}
		name, hasAttr := z.TagName()
		if string(name) != "img" {
			continue
		}
		for hasAttr {
			var key, val []byte
			key, val, hasAttr = z.TagAttr()
			if string(key) != "src" {
				continue
			}
			src := strings.TrimSpace(string(val))
			if len(src) < 4 || !strings.EqualFold(src[:4], "cid:") {
				continue
			}
			id := strings.TrimSpace(src[4:])
			if u, err := url.PathUnescape(id); err == nil {
				id = u
			}
			refs[strings.ToLower(strings.Trim(id, "<>"))] = true
		}
	}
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
