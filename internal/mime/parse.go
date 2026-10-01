package mime

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // registers charset decoders for go-message
	"github.com/emersion/go-message/mail"
	"golang.org/x/net/html/charset"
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

// Parse parses a full RFC822 message from raw bytes.
// Parts are assigned sequential IDs ("1", "2", ...) matching the iteration order.
//
// Parsing is lenient: a part with an unknown charset or transfer encoding is
// kept with its raw (undecoded) body, and a malformed multipart structure
// (e.g. a missing closing boundary) ends parsing with the parts read so far.
func Parse(raw []byte) (*ParsedMessage, error) {
	msg := &ParsedMessage{
		Attachments: []PartInfo{},
		Inlines:     []InlineInfo{},
	}

	partIdx := 0
	err := walkParts(raw, func(h mail.Header) {
		msg.Subject, _ = h.Subject()
		msg.Date, _ = h.Date()
		msg.From = convertAddressList(h.AddressList("From"))
		msg.To = convertAddressList(h.AddressList("To"))
		msg.CC = convertAddressList(h.AddressList("Cc"))
		msg.ReplyTo = convertAddressList(h.AddressList("Reply-To"))
		msg.MessageID = msgIDHeader(h, "Message-Id")
		msg.InReplyTo = msgIDHeader(h, "In-Reply-To")
		msg.References = msgIDHeader(h, "References")
	}, func(p *message.Entity) bool {
		partIdx++
		partID := fmt.Sprintf("%d", partIdx)

		ct, ctParams := parseContentType(p.Header.Get("Content-Type"))
		disp, dispParams := parseContentDisposition(p.Header.Get("Content-Disposition"))
		cid := strings.Trim(p.Header.Get("Content-Id"), " <>")

		body, _ := io.ReadAll(p.Body)

		switch {
		case ct == "text/plain" && disp != "attachment" && msg.TextBody == "":
			msg.TextBody = string(body)

		case ct == "text/html" && disp != "attachment" && msg.HTMLBody == "":
			msg.HTMLBody = string(body)

		case cid != "" || disp == "inline":
			msg.Inlines = append(msg.Inlines, InlineInfo{
				PartID:      partID,
				CID:         cid,
				ContentType: ct,
			})

		default:
			// Prefer RFC 5987 extended parameter (filename*) over filename.
			// mime.ParseMediaType handles the charset/language prefix decoding.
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
			filename = decodeRFC2047(filename)
			msg.Attachments = append(msg.Attachments, PartInfo{
				PartID:      partID,
				Filename:    filename,
				ContentType: ct,
				Size:        len(body),
			})
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return msg, nil
}

// GetPart extracts the nth part (1-based partID string) from a raw message.
// Returns the decoded bytes and content type.
func GetPart(raw []byte, partID string) ([]byte, string, error) {
	var target int
	if _, err := fmt.Sscanf(partID, "%d", &target); err != nil || target < 1 {
		return nil, "", fmt.Errorf("invalid part id: %q", partID)
	}

	var (
		body    []byte
		ct      string
		readErr error
		found   bool
	)
	idx := 0
	err := walkParts(raw, nil, func(p *message.Entity) bool {
		idx++
		if idx != target {
			return true // unread bodies are skipped by the multipart reader
		}
		ct, _ = parseContentType(p.Header.Get("Content-Type"))
		body, readErr = io.ReadAll(p.Body)
		found = true
		return false
	})
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, "", fmt.Errorf("part %s not found", partID)
	}
	if readErr != nil {
		return nil, "", readErr
	}
	return body, ct, nil
}

// GetPartByCID finds a part by its Content-ID (without angle brackets).
func GetPartByCID(raw []byte, cid string) ([]byte, string, error) {
	var (
		body  []byte
		ct    string
		found bool
	)
	err := walkParts(raw, nil, func(p *message.Entity) bool {
		if strings.Trim(p.Header.Get("Content-Id"), " <>") != cid {
			return true
		}
		ct, _ = parseContentType(p.Header.Get("Content-Type"))
		body, _ = io.ReadAll(p.Body)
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

// walkParts visits the leaf (non-multipart) parts of raw in depth-first
// order, the same order mail.Reader uses. onHeader, if non-nil, receives the
// top-level header first. onPart returns false to stop early.
//
// Unlike mail.Reader, parts with an unknown charset or transfer encoding are
// still visited (their body is left undecoded), and any other multipart error
// stops the walk instead of being returned again on every call, which would
// otherwise loop forever (e.g. on a missing closing boundary).
func walkParts(raw []byte, onHeader func(mail.Header), onPart func(*message.Entity) bool) error {
	root, err := message.Read(bytes.NewReader(raw))
	if err != nil && !isDecodeError(err) {
		return fmt.Errorf("read message: %w", err)
	}
	if onHeader != nil {
		onHeader(mail.Header{Header: root.Header})
	}

	mr := root.MultipartReader()
	if mr == nil {
		onPart(root)
		return nil
	}
	stack := []message.MultipartReader{mr}
	for len(stack) > 0 {
		top := stack[len(stack)-1]
		p, err := top.NextPart()
		if err == io.EOF {
			stack = stack[:len(stack)-1]
			continue
		}
		if err != nil && !isDecodeError(err) {
			// Malformed structure: keep what was read so far.
			return nil
		}
		if pmr := p.MultipartReader(); pmr != nil {
			stack = append(stack, pmr)
			continue
		}
		if !onPart(p) {
			return nil
		}
	}
	return nil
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

func parseContentType(raw string) (string, map[string]string) {
	if raw == "" {
		return "application/octet-stream", nil
	}
	t, params, err := mime.ParseMediaType(raw)
	if err != nil {
		return "application/octet-stream", nil
	}
	return strings.ToLower(t), params
}

func parseContentDisposition(raw string) (string, map[string]string) {
	if raw == "" {
		return "", nil
	}
	disp, params, err := mime.ParseMediaType(raw)
	if err != nil {
		return raw, nil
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
