package mime

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"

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
}

// Parse parses a full RFC822 message from raw bytes.
// Parts are assigned sequential IDs ("1", "2", ...) matching the iteration order.
func Parse(raw []byte) (*ParsedMessage, error) {
	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("create reader: %w", err)
	}

	msg := &ParsedMessage{
		Attachments: []PartInfo{},
		Inlines:     []InlineInfo{},
	}

	msg.Subject, _ = mr.Header.Subject()
	msg.Date, _ = mr.Header.Date()
	msg.From = convertAddressList(mr.Header.AddressList("From"))
	msg.To = convertAddressList(mr.Header.AddressList("To"))
	msg.CC = convertAddressList(mr.Header.AddressList("Cc"))
	msg.ReplyTo = convertAddressList(mr.Header.AddressList("Reply-To"))

	partIdx := 0
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Skip unreadable parts but continue
			continue
		}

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

	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		return nil, "", fmt.Errorf("create reader: %w", err)
	}

	idx := 0
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue
		}
		idx++
		ct, _ := parseContentType(p.Header.Get("Content-Type"))
		body, readErr := io.ReadAll(p.Body)
		if idx == target {
			if readErr != nil {
				return nil, "", readErr
			}
			return body, ct, nil
		}
	}

	return nil, "", fmt.Errorf("part %s not found", partID)
}

// GetPartByCID finds a part by its Content-ID (without angle brackets).
func GetPartByCID(raw []byte, cid string) ([]byte, string, error) {
	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		return nil, "", fmt.Errorf("create reader: %w", err)
	}

	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue
		}
		partCID := strings.Trim(p.Header.Get("Content-Id"), " <>")
		ct, _ := parseContentType(p.Header.Get("Content-Type"))
		body, _ := io.ReadAll(p.Body)
		if partCID == cid {
			return body, ct, nil
		}
	}

	return nil, "", fmt.Errorf("inline part with CID %q not found", cid)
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
