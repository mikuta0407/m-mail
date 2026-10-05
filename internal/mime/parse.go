package mime

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-message"
	gmcharset "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
)

// Address is an email address with optional display name.
type Address struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// PartInfo describes an attachment part.
type PartInfo struct {
	PartID      string `json:"part_id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
}

// InlineInfo describes an inline embedded part (e.g. inline image with CID).
type InlineInfo struct {
	PartID      string `json:"part_id"`
	CID         string `json:"cid"`
	ContentType string `json:"content_type"`
}

// ParsedMessage is the result of parsing a full RFC822 message.
type ParsedMessage struct {
	Subject     string       `json:"subject"`
	From        []Address    `json:"from"`
	To          []Address    `json:"to"`
	CC          []Address    `json:"cc"`
	BCC         []Address    `json:"bcc"` // only present in drafts and sent copies
	ReplyTo     []Address    `json:"reply_to"`
	Date        time.Time    `json:"date"`
	TextBody    string       `json:"text_body,omitempty"`
	HTMLBody    string       `json:"html_body,omitempty"`
	Attachments []PartInfo   `json:"attachments"`
	Inlines     []InlineInfo `json:"inlines"`
	// Threading headers as space-separated "<id>" tokens ("" if absent).
	MessageID  string `json:"message_id"`
	InReplyTo  string `json:"in_reply_to"`
	References string `json:"references"`
}

// bodyText is a text part that belongs to the message body.
type bodyText struct {
	html bool
	text string // UTF-8
}

// otherPart is a leaf part that is not body text: an attachment or an
// inline (cid-referenced) part, decided once the HTML body is known.
type otherPart struct {
	info PartInfo
	disp string
	cid  string
}

// Parse parses a full RFC822 message from raw bytes.
// Leaf parts are assigned sequential IDs ("1", "2", ...) in depth-first
// order; GetPart uses the same numbering.
//
// The body is made of the inline text/plain and text/html parts: within a
// multipart/alternative only the last (richest) representation of each kind
// counts, while the parts of any other multipart (mixed, related, ...) are
// concatenated in order. A part with a Content-ID referenced as "cid:" from
// the HTML body is an inline; every other non-body part is an attachment.
//
// Parsing is lenient: a part with an unknown charset or transfer encoding is
// kept with its raw (undecoded) body, and a malformed multipart structure
// (e.g. a missing closing boundary) ends parsing with the parts read so far.
func Parse(raw []byte) (*ParsedMessage, error) {
	msg := &ParsedMessage{
		Attachments: []PartInfo{},
		Inlines:     []InlineInfo{},
	}

	var others []otherPart
	root, err := walkParts(raw, func(h mail.Header) {
		msg.Subject, _ = h.Subject()
		msg.Date, _ = h.Date()
		msg.From = convertAddressList(h.AddressList("From"))
		msg.To = convertAddressList(h.AddressList("To"))
		msg.CC = convertAddressList(h.AddressList("Cc"))
		msg.BCC = convertAddressList(h.AddressList("Bcc"))
		msg.ReplyTo = convertAddressList(h.AddressList("Reply-To"))
		msg.MessageID = msgIDHeader(h, "Message-Id")
		msg.InReplyTo = msgIDHeader(h, "In-Reply-To")
		msg.References = msgIDHeader(h, "References")
	}, func(p *leafPart) bool {
		filename := partFilename(p.ctParams, p.dispParams)
		isText := p.contentType == "text/plain" || p.contentType == "text/html"
		// A single-part message is its own body even if it names a file.
		if isText && p.disp != "attachment" && (filename == "" || p.node.parent == nil) {
			body, _ := io.ReadAll(p.body)
			p.node.body = &bodyText{
				html: p.contentType == "text/html",
				text: decodeText(body, p.ctParams["charset"], p.contentType == "text/html", p.encodingErr),
			}
			return true
		}
		// Only the size is needed here: don't hold attachments in memory.
		size, _ := io.Copy(io.Discard, p.body)
		others = append(others, otherPart{
			info: PartInfo{
				PartID:      p.partID,
				Filename:    StripUnsafeRunes(filename),
				ContentType: p.contentType,
				Size:        int(size),
			},
			disp: p.disp,
			cid:  p.cid,
		})
		return true
	})
	if err != nil {
		return nil, err
	}

	if root != nil {
		r := root.render()
		msg.TextBody, msg.HTMLBody = r.plain, r.html
	}

	referenced := referencedCIDs(msg.HTMLBody)
	for _, o := range others {
		if o.disp != "attachment" && o.cid != "" && referenced[strings.ToLower(o.cid)] {
			msg.Inlines = append(msg.Inlines, InlineInfo{
				PartID:      o.info.PartID,
				CID:         o.cid,
				ContentType: o.info.ContentType,
			})
			continue
		}
		msg.Attachments = append(msg.Attachments, o.info)
	}
	return msg, nil
}

// cidRefRe matches "cid:" URLs in an HTML body.
var cidRefRe = regexp.MustCompile(`(?i)cid:([^"'\s<>()]+)`)

// referencedCIDs returns the Content-IDs (lower-cased, without angle
// brackets) referenced as "cid:" URLs from htmlBody.
func referencedCIDs(htmlBody string) map[string]bool {
	refs := make(map[string]bool)
	for _, m := range cidRefRe.FindAllStringSubmatch(htmlBody, -1) {
		id := html.UnescapeString(m[1])
		if u, err := url.PathUnescape(id); err == nil {
			id = u
		}
		refs[strings.ToLower(strings.Trim(id, "<>"))] = true
	}
	return refs
}

// rendered is the body text contributed by a MIME subtree.
type rendered struct {
	plain, html       string
	hasPlain, hasHTML bool
}

// render assembles the body of the subtree rooted at n.
func (n *mimeNode) render() rendered {
	if !n.multipart {
		if n.body == nil {
			return rendered{}
		}
		if n.body.html {
			return rendered{html: n.body.text, hasHTML: true}
		}
		return rendered{plain: n.body.text, hasPlain: true}
	}

	children := make([]rendered, len(n.children))
	for i, c := range n.children {
		children[i] = c.render()
	}

	var out rendered
	if n.subtype == "alternative" {
		// Alternatives are in increasing order of preference (RFC 2046
		// 5.1.4): keep the last one of each kind.
		for _, c := range children {
			if c.hasPlain {
				out.plain, out.hasPlain = c.plain, true
			}
			if c.hasHTML {
				out.html, out.hasHTML = c.html, true
			}
		}
		return out
	}

	// mixed, related, report, ...: the parts are shown one after another.
	for _, c := range children {
		out.hasHTML = out.hasHTML || c.hasHTML
	}
	var plain, htmlBuf strings.Builder
	for _, c := range children {
		if c.hasPlain {
			if plain.Len() > 0 && !strings.HasSuffix(plain.String(), "\n") {
				plain.WriteString("\n")
			}
			plain.WriteString(c.plain)
			out.hasPlain = true
		}
		if !out.hasHTML {
			continue
		}
		switch {
		case c.hasHTML:
			htmlBuf.WriteString(c.html)
		case c.hasPlain:
			// A plain-only part next to HTML (e.g. a mailing list footer)
			// would be invisible in the HTML view: include it there too.
			htmlBuf.WriteString("<pre>" + html.EscapeString(c.plain) + "</pre>")
		}
	}
	out.plain, out.html = plain.String(), htmlBuf.String()
	return out
}

// decodeText converts a text part's body to UTF-8. declared is the charset
// parameter ("" if absent). A body whose transfer encoding could not be
// decoded, or whose charset is unknown, is returned as is.
func decodeText(body []byte, declared string, isHTML, encodingErr bool) string {
	if encodingErr {
		return string(body)
	}
	if declared != "" {
		r, err := gmcharset.Reader(declared, bytes.NewReader(body))
		if err != nil {
			return string(body)
		}
		out, err := io.ReadAll(r)
		if err != nil {
			return string(body)
		}
		return string(out)
	}
	return decodeUnlabeled(body, isHTML)
}

// decodeUnlabeled guesses the charset of a text part without a charset
// parameter: an HTML <meta charset> declaration wins; otherwise ISO-2022-JP
// escape sequences, valid UTF-8, then the Japanese multibyte charsets are
// tried, falling back to Windows-1252.
func decodeUnlabeled(body []byte, isHTML bool) string {
	if isHTML {
		enc, name, _ := charset.DetermineEncoding(body, "text/html")
		// "windows-1252" is also DetermineEncoding's guess when nothing is
		// declared; only an explicit declaration is trusted here.
		if enc != nil && name != "utf-8" && name != "windows-1252" {
			if s, ok := decodeWith(enc, body); ok {
				return s
			}
		}
	}
	if bytes.Contains(body, []byte("\x1b$B")) || bytes.Contains(body, []byte("\x1b$@")) {
		if s, ok := decodeWith(japanese.ISO2022JP, body); ok {
			return s
		}
	}
	if utf8.Valid(body) {
		return string(body)
	}
	for _, enc := range []encoding.Encoding{japanese.ShiftJIS, japanese.EUCJP} {
		if s, ok := decodeWith(enc, body); ok && !strings.ContainsRune(s, utf8.RuneError) {
			return s
		}
	}
	if s, ok := decodeWith(charmap.Windows1252, body); ok {
		return s
	}
	return string(body)
}

func decodeWith(enc encoding.Encoding, body []byte) (string, bool) {
	out, err := enc.NewDecoder().Bytes(body)
	if err != nil {
		return "", false
	}
	return string(out), true
}

// partFilename returns a part's file name: RFC 2231 extended parameters
// (filename*, decoded by mime.ParseMediaType) are preferred, and RFC 2047
// encoded-words, which many mailers use instead, are decoded.
func partFilename(ctParams, dispParams map[string]string) string {
	filename := dispParams["filename*"]
	if filename == "" {
		filename = dispParams["filename"]
	}
	if filename == "" {
		filename = ctParams["name*"]
	}
	if filename == "" {
		filename = ctParams["name"]
	}
	return decodeRFC2047(filename)
}

// Part is a single decoded part of a message.
type Part struct {
	// Data is the part's original content: only the transfer encoding
	// (base64, quoted-printable) is undone, the charset is left as is.
	Data        []byte
	ContentType string
	Filename    string // as declared by the message, not sanitized ("" if none)
}

// GetPart extracts the nth part (1-based partID string, as assigned by
// Parse) from a raw message.
func GetPart(raw []byte, partID string) (Part, error) {
	var target int
	if _, err := fmt.Sscanf(partID, "%d", &target); err != nil || target < 1 {
		return Part{}, fmt.Errorf("invalid part id: %q", partID)
	}

	var (
		part    Part
		readErr error
		found   bool
	)
	idx := 0
	_, err := walkParts(raw, nil, func(p *leafPart) bool {
		idx++
		if idx != target {
			return true // unread bodies are skipped by the multipart reader
		}
		part.ContentType = p.contentType
		part.Filename = partFilename(p.ctParams, p.dispParams)
		part.Data, readErr = io.ReadAll(p.body)
		found = true
		return false
	})
	if err != nil {
		return Part{}, err
	}
	if !found {
		return Part{}, fmt.Errorf("part %s not found", partID)
	}
	if readErr != nil {
		return Part{}, readErr
	}
	return part, nil
}

// GetPartByCID finds a part by its Content-ID (without angle brackets).
func GetPartByCID(raw []byte, cid string) ([]byte, string, error) {
	var (
		body  []byte
		ct    string
		found bool
	)
	_, err := walkParts(raw, nil, func(p *leafPart) bool {
		if p.cid != cid {
			return true
		}
		ct = p.contentType
		body, _ = io.ReadAll(p.body)
		found = true
		return false
	})
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, "", fmt.Errorf("inline part with CID %q not found", cid)
	}
	return body, ct, nil
}

// Limits on the multipart structure walkParts follows. Every nesting level
// adds a buffered reader that each byte below it passes through, so the cost
// of a deeply nested message grows quadratically with its depth; real mail
// rarely nests more than a handful of levels.
const (
	maxMultipartDepth = 32
	maxParts          = 1000
)

// mimeNode is a node of the MIME tree built by walkParts: a multipart or a
// leaf part.
type mimeNode struct {
	parent    *mimeNode
	multipart bool
	subtype   string // multipart subtype ("mixed", "alternative", ...)
	children  []*mimeNode
	body      *bodyText // set by Parse for leaves that are body text
}

// leafPart is a non-multipart part visited by walkParts.
type leafPart struct {
	partID      string
	contentType string // lower-cased, with RFC 2045 defaults applied
	ctParams    map[string]string
	disp        string // lower-cased disposition type ("" if absent)
	dispParams  map[string]string
	cid         string // Content-ID without angle brackets
	// body has the transfer encoding undone (unless encodingErr) but the
	// charset untouched.
	body        io.Reader
	encodingErr bool
	node        *mimeNode
}

type walkFrame struct {
	mr   *textproto.MultipartReader
	node *mimeNode
}

// walkParts visits the leaf (non-multipart) parts of raw in depth-first
// order and returns the MIME tree. onHeader, if non-nil, receives the
// top-level header first. onPart returns false to stop early.
//
// Bodies are handed over with only the transfer encoding undone; a part
// with an unknown transfer encoding is still visited with its raw body. A
// multipart error (e.g. a missing closing boundary) stops the walk, keeping
// what was read so far. Multiparts nested deeper than maxMultipartDepth are
// skipped, and the walk stops after maxParts parts.
func walkParts(raw []byte, onHeader func(mail.Header), onPart func(*leafPart) bool) (*mimeNode, error) {
	br := bufio.NewReader(bytes.NewReader(raw))
	h, err := textproto.ReadHeader(br)
	if err != nil {
		return nil, fmt.Errorf("read message: %w", err)
	}
	if onHeader != nil {
		onHeader(mail.Header{Header: message.Header{Header: h}})
	}

	root := &mimeNode{}
	ct, ctParams := parseContentType(h.Get("Content-Type"), "")
	if !isMultipart(ct, ctParams) {
		onPart(newLeafPart(1, h, ct, ctParams, br, root))
		return root, nil
	}
	root.multipart, root.subtype = true, multipartSubtype(ct)

	idx := 0
	stack := []walkFrame{{mr: textproto.NewMultipartReader(br, ctParams["boundary"]), node: root}}
	for parts := 0; len(stack) > 0; parts++ {
		if parts >= maxParts {
			return root, nil
		}
		top := stack[len(stack)-1]
		p, err := top.mr.NextPart()
		if err == io.EOF {
			stack = stack[:len(stack)-1]
			continue
		}
		if err != nil {
			// Malformed structure: keep what was read so far.
			return root, nil
		}
		ct, ctParams := parseContentType(p.Header.Get("Content-Type"), top.node.subtype)
		if isMultipart(ct, ctParams) {
			// Too deep: skip the nested multipart (NextPart of the parent
			// discards its unread body).
			if len(stack) < maxMultipartDepth {
				n := &mimeNode{parent: top.node, multipart: true, subtype: multipartSubtype(ct)}
				top.node.children = append(top.node.children, n)
				stack = append(stack, walkFrame{mr: textproto.NewMultipartReader(p, ctParams["boundary"]), node: n})
			}
			continue
		}
		n := &mimeNode{parent: top.node}
		top.node.children = append(top.node.children, n)
		idx++
		if !onPart(newLeafPart(idx, p.Header, ct, ctParams, p, n)) {
			return root, nil
		}
	}
	return root, nil
}

func isMultipart(ct string, params map[string]string) bool {
	return strings.HasPrefix(ct, "multipart/") && params["boundary"] != ""
}

func multipartSubtype(ct string) string {
	return strings.TrimPrefix(ct, "multipart/")
}

func newLeafPart(idx int, h textproto.Header, ct string, ctParams map[string]string, body io.Reader, node *mimeNode) *leafPart {
	disp, dispParams := parseContentDisposition(h.Get("Content-Disposition"))
	decoded, ok := transferDecoder(h.Get("Content-Transfer-Encoding"), body)
	return &leafPart{
		partID:      fmt.Sprintf("%d", idx),
		contentType: ct,
		ctParams:    ctParams,
		disp:        disp,
		dispParams:  dispParams,
		cid:         strings.Trim(h.Get("Content-Id"), " <>"),
		body:        decoded,
		encodingErr: !ok,
		node:        node,
	}
}

// transferDecoder undoes a Content-Transfer-Encoding. An unknown encoding
// returns r unchanged and false.
func transferDecoder(enc string, r io.Reader) (io.Reader, bool) {
	switch strings.ToLower(strings.TrimSpace(enc)) {
	case "quoted-printable":
		return quotedprintable.NewReader(r), true
	case "base64":
		return base64.NewDecoder(base64.StdEncoding, &blankStrippingReader{r: r}), true
	case "7bit", "8bit", "binary", "":
		return r, true
	default:
		return r, false
	}
}

// blankStrippingReader drops spaces and tabs, which some mailers put into
// base64 bodies (e.g. as a continuation indent) and the decoder rejects.
type blankStrippingReader struct {
	r io.Reader
}

func (b *blankStrippingReader) Read(p []byte) (int, error) {
	for {
		n, err := b.r.Read(p)
		j := 0
		for _, c := range p[:n] {
			if c != ' ' && c != '\t' {
				p[j] = c
				j++
			}
		}
		if j > 0 || err != nil || n == 0 {
			return j, err
		}
	}
}

// isDecodeError reports whether err only means that a charset or transfer
// encoding could not be decoded; the entity returned alongside is usable.
func isDecodeError(err error) bool {
	return message.IsUnknownCharset(err) || message.IsUnknownEncoding(err)
}

// msgIDHeader returns a Message-ID style header normalised to
// space-separated "<id>" tokens, or the raw (unfolded) value if it does not
// parse as a msg-id list.
func msgIDHeader(h mail.Header, key string) string {
	ids, err := h.MsgIDList(key)
	if err == nil && len(ids) > 0 {
		return "<" + strings.Join(ids, "> <") + ">"
	}
	return strings.Join(strings.Fields(h.Get(key)), " ")
}

func convertAddressList(addrs []*mail.Address, _ error) []Address {
	out := make([]Address, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, Address{Name: a.Name, Address: a.Address})
	}
	return out
}

// parseContentType returns the lower-cased media type and parameters of a
// Content-Type header. Without one, RFC 2045 5.2 / RFC 2046 5.1.5 defaults
// apply: text/plain, or message/rfc822 inside a multipart/digest
// (parentSubtype is the enclosing multipart subtype, "" if none).
func parseContentType(raw, parentSubtype string) (string, map[string]string) {
	if strings.TrimSpace(raw) == "" {
		if parentSubtype == "digest" {
			return "message/rfc822", nil
		}
		return "text/plain", nil
	}
	t, params, err := mime.ParseMediaType(raw)
	if errors.Is(err, mime.ErrInvalidMediaParameter) {
		return strings.ToLower(t), params
	}
	if err != nil {
		return "application/octet-stream", nil
	}
	return strings.ToLower(t), params
}

func parseContentDisposition(raw string) (string, map[string]string) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	disp, params, err := mime.ParseMediaType(raw)
	if err != nil && !errors.Is(err, mime.ErrInvalidMediaParameter) {
		// e.g. an unquoted file name with spaces: keep the type at least.
		disp, _, _ = strings.Cut(raw, ";")
		return strings.ToLower(strings.TrimSpace(disp)), nil
	}
	return strings.ToLower(disp), params
}

func decodeRFC2047(s string) string {
	dec := mime.WordDecoder{CharsetReader: charset.NewReaderLabel}
	decoded, err := dec.DecodeHeader(s)
	if err != nil {
		return s
	}
	return decoded
}

// Subject returns the decoded Subject header of raw without parsing the body.
func Subject(raw []byte) string {
	entity, err := message.Read(bytes.NewReader(raw))
	if err != nil && !isDecodeError(err) {
		return ""
	}
	h := mail.Header{Header: entity.Header}
	subject, _ := h.Subject()
	return subject
}
