package mime

import (
	"bufio"
	"bytes"
	"fmt"
	"html"
	"io"
	"strings"
	"time"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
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
// concatenated in order. A part with a Content-ID referenced from an
// <img src="cid:..."> that survives SanitizeHTML is an inline (the client
// only rewrites those); every other non-body part, including one only
// referenced from CSS, is an attachment.
//
// Parsing is lenient: a part with an unknown charset is decoded by guessing
// (see decodeCharset), one with an unknown transfer encoding is kept with
// its raw body, broken base64 and quoted-printable are decoded as far as
// possible, and a malformed multipart structure (e.g. a missing closing
// boundary) ends parsing with the parts read so far.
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
			text := decodeText(body, p.ctParams["charset"], p.contentType == "text/html", p.encodingErr)
			if p.contentType == "text/plain" && strings.EqualFold(p.ctParams["format"], "flowed") {
				text = decodeFlowed(text, strings.EqualFold(p.ctParams["delsp"], "yes"))
			}
			p.node.body = &bodyText{html: p.contentType == "text/html", text: text}
			return true
		}
		// Only the size is needed here: don't hold attachments in memory
		// (except the head of an attached message, for its file name).
		var size int64
		if isMessagePart(p.contentType) && filename == "" {
			var head bytes.Buffer
			n, _ := io.Copy(&head, io.LimitReader(p.body, maxEmbeddedHeader))
			rest, _ := io.Copy(io.Discard, p.body)
			size = n + rest
			filename = embeddedMessageFilename(head.Bytes())
		} else {
			size, _ = io.Copy(io.Discard, p.body)
		}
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

	referenced := imgCIDRefs(SanitizeHTML(msg.HTMLBody))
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

// maxEmbeddedHeader bounds how much of an attached message is read to name
// it after its subject.
const maxEmbeddedHeader = 64 << 10

func isMessagePart(ct string) bool {
	return ct == "message/rfc822" || ct == "message/global"
}

// embeddedMessageFilename names an attached message (message/rfc822 without
// a file name) "<subject>.eml", or "message.eml".
func embeddedMessageFilename(head []byte) string {
	// Cut at the end of the header so a truncated body is not parsed.
	if i := bytes.Index(head, []byte("\r\n\r\n")); i >= 0 {
		head = head[:i+4]
	} else if i := bytes.Index(head, []byte("\n\n")); i >= 0 {
		head = head[:i+2]
	}
	if subject := strings.TrimSpace(Subject(head)); subject != "" {
		return subject + ".eml"
	}
	return "message.eml"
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
	// An HTML-only part makes the plain text incomplete: with an HTML body
	// plus a plain list footer it would be just the footer, which the
	// client would quote in replies. Leave it empty then, so that the text
	// is derived from the HTML (which has the plain parts too).
	for _, c := range children {
		if c.hasHTML && !c.hasPlain {
			out.plain, out.hasPlain = "", false
			break
		}
	}
	return out
}

// decodeText converts a text part's body to UTF-8. declared is the charset
// parameter ("" if absent). A body whose transfer encoding could not be
// decoded is returned as is.
func decodeText(body []byte, declared string, isHTML, encodingErr bool) string {
	if encodingErr {
		return strings.ToValidUTF8(string(body), "\uFFFD")
	}
	return decodeCharset(body, declared, isHTML)
}

// partFilename returns a part's file name: the Content-Disposition
// filename, else the Content-Type name. RFC 2231 extended values
// (filename*=charset'lang'value) are already decoded into these keys by
// parseMediaHeader; RFC 2047 encoded-words, which many mailers use instead,
// are decoded here.
func partFilename(ctParams, dispParams map[string]string) string {
	filename := dispParams["filename"]
	if filename == "" {
		filename = ctParams["name"]
	}
	return DecodeHeader(filename)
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
	target, ok := parsePartIndex(partID)
	if !ok {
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
		if part.Filename == "" && isMessagePart(p.contentType) {
			part.Filename = embeddedMessageFilename(part.Data[:min(len(part.Data), maxEmbeddedHeader)])
		}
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

// parsePartIndex parses a part ID as assigned by Parse: a positive decimal
// integer and nothing else ("2.1", "2abc" and "+2" are not part IDs).
func parsePartIndex(s string) (int, bool) {
	if s == "" || len(s) > 9 {
		return 0, false
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, n >= 1
}

// GetPartByCID finds a part by its Content-ID (without angle brackets).
// Content-IDs are matched case-insensitively, as Parse does when it decides
// which parts are inlines.
func GetPartByCID(raw []byte, cid string) ([]byte, string, error) {
	var (
		body  []byte
		ct    string
		found bool
	)
	_, err := walkParts(raw, nil, func(p *leafPart) bool {
		if p.cid == "" || !strings.EqualFold(p.cid, cid) {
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
	fixHeaderBytes(&h)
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
		fixHeaderBytes(&p.Header)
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
		return newLenientQPReader(r), true
	case "base64":
		return newLenientBase64Reader(r), true
	case "7bit", "8bit", "binary", "":
		return r, true
	default:
		return r, false
	}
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

// convertAddressList converts parsed addresses. Encoded-words inside a
// quoted display name ("=?UTF-8?B?...?=" <a@example.com>) are not decoded
// by the address parser (RFC 2047 5 forbids them there) but are common, so
// they are decoded here.
func convertAddressList(addrs []*mail.Address, _ error) []Address {
	out := make([]Address, 0, len(addrs))
	for _, a := range addrs {
		name := a.Name
		if strings.Contains(name, "=?") {
			name = DecodeHeader(name)
		}
		out = append(out, Address{Name: name, Address: a.Address})
	}
	return out
}

// parseContentType returns the lower-cased media type and parameters of a
// Content-Type header. Without one, RFC 2045 5.2 / RFC 2046 5.1.5 defaults
// apply: text/plain, or message/rfc822 inside a multipart/digest
// (parentSubtype is the enclosing multipart subtype, "" if none). A
// malformed type becomes application/octet-stream; malformed parameters
// are recovered as far as possible (parseMediaHeader).
func parseContentType(raw, parentSubtype string) (string, map[string]string) {
	if strings.TrimSpace(raw) == "" {
		if parentSubtype == "digest" {
			return "message/rfc822", nil
		}
		return "text/plain", nil
	}
	t, params, ok := parseMediaHeader(raw, true)
	if !ok {
		return "application/octet-stream", params
	}
	return t, params
}

func parseContentDisposition(raw string) (string, map[string]string) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	disp, params, ok := parseMediaHeader(raw, false)
	if !ok {
		// Keep the parameters (e.g. the file name) even if the type is odd.
		return "", params
	}
	return disp, params
}

// Subject returns the decoded Subject header of raw without parsing the body.
func Subject(raw []byte) string {
	h, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(raw)))
	if err != nil {
		return ""
	}
	fixHeaderBytes(&h)
	mh := mail.Header{Header: message.Header{Header: h}}
	subject, _ := mh.Subject()
	return subject
}
