package mime

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-message/mail"
)

// buildSimpleMessage creates a minimal text/plain RFC822 message.
func buildTextMessage(subject, body string) []byte {
	var h mail.Header
	h.SetDate(time.Now())
	h.SetSubject(subject)
	h.SetAddressList("From", []*mail.Address{{Name: "Alice", Address: "alice@example.com"}})
	h.SetAddressList("To", []*mail.Address{{Address: "bob@example.com"}})
	h.SetContentType("text/plain", map[string]string{"charset": "utf-8"})

	var buf strings.Builder
	wc, err := mail.CreateSingleInlineWriter(&buf, h)
	if err != nil {
		panic(err)
	}
	fmt.Fprint(wc, body)
	wc.Close()
	return []byte(buf.String())
}

// buildMultipartMessage creates a multipart/alternative message.
func buildMultipartMessage(subject, textBody, htmlBody string) []byte {
	var h mail.Header
	h.SetDate(time.Now())
	h.SetSubject(subject)
	h.SetAddressList("From", []*mail.Address{{Name: "Alice", Address: "alice@example.com"}})
	h.SetAddressList("To", []*mail.Address{{Address: "bob@example.com"}})

	var buf strings.Builder
	iw, err := mail.CreateInlineWriter(&buf, h)
	if err != nil {
		panic(err)
	}

	var ph mail.InlineHeader
	ph.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	wc, _ := iw.CreatePart(ph)
	fmt.Fprint(wc, textBody)
	wc.Close()

	var ph2 mail.InlineHeader
	ph2.SetContentType("text/html", map[string]string{"charset": "utf-8"})
	wc2, _ := iw.CreatePart(ph2)
	fmt.Fprint(wc2, htmlBody)
	wc2.Close()

	iw.Close()
	return []byte(buf.String())
}

func TestParse_PlainText(t *testing.T) {
	raw := buildTextMessage("Hello world", "This is the body.")
	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if msg.Subject != "Hello world" {
		t.Errorf("Subject = %q, want %q", msg.Subject, "Hello world")
	}
	if !strings.Contains(msg.TextBody, "This is the body.") {
		t.Errorf("TextBody = %q, want it to contain body text", msg.TextBody)
	}
	if msg.HTMLBody != "" {
		t.Errorf("HTMLBody should be empty for text-only message, got %q", msg.HTMLBody)
	}
	if len(msg.From) == 0 || msg.From[0].Address != "alice@example.com" {
		t.Errorf("From = %v, want alice@example.com", msg.From)
	}
	if len(msg.To) == 0 || msg.To[0].Address != "bob@example.com" {
		t.Errorf("To = %v, want bob@example.com", msg.To)
	}
}

func TestParse_Multipart(t *testing.T) {
	raw := buildMultipartMessage("Multipart test", "plain text", "<p>HTML body</p>")
	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !strings.Contains(msg.TextBody, "plain text") {
		t.Errorf("TextBody = %q, want 'plain text'", msg.TextBody)
	}
	if !strings.Contains(msg.HTMLBody, "<p>HTML body</p>") {
		t.Errorf("HTMLBody = %q, want HTML content", msg.HTMLBody)
	}
}

func TestParse_EmptyMessage(t *testing.T) {
	// Minimal valid message with no body
	raw := buildTextMessage("Empty", "")
	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if msg.Subject != "Empty" {
		t.Errorf("Subject = %q", msg.Subject)
	}
}

func TestParse_AttachmentsAndInlinesInitialized(t *testing.T) {
	raw := buildTextMessage("Test", "body")
	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Should never be nil even if empty
	if msg.Attachments == nil {
		t.Error("Attachments is nil, want empty slice")
	}
	if msg.Inlines == nil {
		t.Error("Inlines is nil, want empty slice")
	}
}
