package mime

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-message/mail"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"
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

func TestParse_ISO2022JPSubjectAndBody(t *testing.T) {
	subjectWord := encodedWord(t, "ISO-2022-JP", japanese.ISO2022JP.NewEncoder(), "日本語の件名")
	body, _, err := transform.String(japanese.ISO2022JP.NewEncoder(), "本文です")
	if err != nil {
		t.Fatalf("encode body: %v", err)
	}

	raw := []byte(strings.Join([]string{
		"From: " + encodedWord(t, "ISO-2022-JP", japanese.ISO2022JP.NewEncoder(), "送信者") + " <alice@example.com>",
		"To: bob@example.com",
		"Subject: " + subjectWord,
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=ISO-2022-JP",
		"Content-Transfer-Encoding: base64",
		"",
		base64.StdEncoding.EncodeToString([]byte(body)),
		"",
	}, "\r\n"))

	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if msg.Subject != "日本語の件名" {
		t.Fatalf("Subject = %q, want 日本語の件名", msg.Subject)
	}
	if len(msg.From) == 0 || msg.From[0].Name != "送信者" {
		t.Fatalf("From = %#v, want decoded display name", msg.From)
	}
	if !strings.Contains(msg.TextBody, "本文です") {
		t.Fatalf("TextBody = %q, want decoded ISO-2022-JP body", msg.TextBody)
	}
}

func TestParse_AttachmentFilenameRFC2047(t *testing.T) {
	filename := encodedWord(t, "ISO-2022-JP", japanese.ISO2022JP.NewEncoder(), "添付資料.txt")
	raw := []byte(strings.Join([]string{
		"From: Alice <alice@example.com>",
		"To: bob@example.com",
		"Subject: attachment",
		"MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="b1"`,
		"",
		"--b1",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"body",
		"--b1",
		"Content-Type: application/octet-stream",
		`Content-Disposition: attachment; filename="` + filename + `"`,
		"Content-Transfer-Encoding: base64",
		"",
		base64.StdEncoding.EncodeToString([]byte("attachment data")),
		"--b1--",
		"",
	}, "\r\n"))

	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(msg.Attachments) != 1 {
		t.Fatalf("len(Attachments) = %d, want 1", len(msg.Attachments))
	}
	if msg.Attachments[0].Filename != "添付資料.txt" {
		t.Fatalf("Filename = %q, want 添付資料.txt", msg.Attachments[0].Filename)
	}
}

func encodedWord(t *testing.T, charset string, transformer transform.Transformer, value string) string {
	t.Helper()
	encoded, _, err := transform.String(transformer, value)
	if err != nil {
		t.Fatalf("encode %s: %v", charset, err)
	}
	return "=?" + charset + "?B?" + base64.StdEncoding.EncodeToString([]byte(encoded)) + "?="
}

// A multipart body without its closing boundary used to make Parse, GetPart
// and GetPartByCID spin forever on the repeated NextPart error.
func TestParse_TruncatedMultipartReturns(t *testing.T) {
	raw := []byte("From: a@example.com\r\n" +
		"Subject: truncated\r\n" +
		"Content-Type: multipart/mixed; boundary=XYZ\r\n\r\n" +
		"--XYZ\r\n" +
		"Content-Type: text/plain\r\n\r\n" +
		"first part\r\n" +
		"--XYZ\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Id: <img1>\r\n\r\n" +
		"not really a png\r\n")

	done := make(chan struct{})
	go func() {
		defer close(done)
		msg, err := Parse(raw)
		if err != nil {
			t.Errorf("Parse: %v", err)
			return
		}
		if !strings.Contains(msg.TextBody, "first part") {
			t.Errorf("TextBody = %q, want parts read before the error kept", msg.TextBody)
		}
		if _, err := GetPart(raw, "9"); err == nil {
			t.Error("GetPart(9) should fail")
		}
		if _, _, err := GetPartByCID(raw, "missing"); err == nil {
			t.Error("GetPartByCID(missing) should fail")
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("parsing a truncated multipart did not return")
	}
}

func TestParse_UnknownCharsetKeepsBody(t *testing.T) {
	raw := []byte("From: a@example.com\r\n" +
		"Subject: odd charset\r\n" +
		"Content-Type: multipart/alternative; boundary=B\r\n\r\n" +
		"--B\r\n" +
		"Content-Type: text/plain; charset=x-no-such-charset\r\n\r\n" +
		"hello raw\r\n" +
		"--B\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"Content-Transfer-Encoding: x-bogus\r\n\r\n" +
		"<p>html raw</p>\r\n" +
		"--B--\r\n")
	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !strings.Contains(msg.TextBody, "hello raw") {
		t.Errorf("TextBody = %q, want raw body of unknown-charset part", msg.TextBody)
	}
	if !strings.Contains(msg.HTMLBody, "html raw") {
		t.Errorf("HTMLBody = %q, want raw body of unknown-encoding part", msg.HTMLBody)
	}

	// Single-part message with an unknown charset.
	single := []byte("Subject: s\r\nContent-Type: text/plain; charset=x-unknown\r\n\r\nsingle body\r\n")
	msg, err = Parse(single)
	if err != nil {
		t.Fatalf("Parse(single): %v", err)
	}
	if !strings.Contains(msg.TextBody, "single body") {
		t.Errorf("TextBody = %q", msg.TextBody)
	}
}

func TestParse_ThreadingHeaders(t *testing.T) {
	raw := []byte("Subject: re\r\n" +
		"Message-ID: <c@example.com>\r\n" +
		"In-Reply-To: <b@example.com>\r\n" +
		"References: <a@example.com>\r\n <b@example.com>\r\n" +
		"Content-Type: text/plain\r\n\r\nbody\r\n")
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if msg.MessageID != "<c@example.com>" {
		t.Errorf("MessageID = %q", msg.MessageID)
	}
	if msg.InReplyTo != "<b@example.com>" {
		t.Errorf("InReplyTo = %q", msg.InReplyTo)
	}
	if msg.References != "<a@example.com> <b@example.com>" {
		t.Errorf("References = %q", msg.References)
	}
}

func TestGetPart_IDsMatchParse(t *testing.T) {
	raw := buildMultipartMessage("ids", "plain", "<b>html</b>")
	part, err := GetPart(raw, "2")
	if err != nil {
		t.Fatal(err)
	}
	if part.ContentType != "text/html" || !strings.Contains(string(part.Data), "<b>html</b>") {
		t.Errorf("GetPart(2) = %q (%s)", part.Data, part.ContentType)
	}
}

// A deeply nested multipart must not make parsing quadratic: multiparts
// below maxMultipartDepth are skipped, while parts above it are still found.
func TestParse_DeepNestingIsBounded(t *testing.T) {
	const depth = maxMultipartDepth + 10
	var b strings.Builder
	b.WriteString("From: a@example.com\r\nSubject: deep\r\nMIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=\"b0\"\r\n\r\n")
	b.WriteString("--b0\r\nContent-Type: text/plain\r\n\r\ntop text\r\n")
	for i := 0; i < depth; i++ {
		fmt.Fprintf(&b, "--b%d\r\nContent-Type: multipart/mixed; boundary=\"b%d\"\r\n\r\n", i, i+1)
	}
	fmt.Fprintf(&b, "--b%d\r\nContent-Type: application/octet-stream\r\n"+
		"Content-Disposition: attachment; filename=\"deep.bin\"\r\n\r\ndeepest\r\n", depth)
	for i := depth; i >= 0; i-- {
		fmt.Fprintf(&b, "--b%d--\r\n", i)
	}

	msg, err := Parse([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.TextBody, "top text") {
		t.Errorf("TextBody = %q, want the top-level part", msg.TextBody)
	}
	if len(msg.Attachments) != 0 {
		t.Errorf("attachments = %+v, want the part nested beyond the depth limit skipped", msg.Attachments)
	}
}

// mimeMsg joins header and body lines with CRLF.
func mimeMsg(lines ...string) []byte {
	return []byte(strings.Join(lines, "\r\n") + "\r\n")
}

func TestParse_AttachmentVsInlineClassification(t *testing.T) {
	raw := mimeMsg(
		"Subject: classify",
		`Content-Type: multipart/mixed; boundary="m"`,
		"",
		"--m",
		`Content-Type: multipart/related; boundary="r"`,
		"",
		"--r",
		// The referenced image comes before the HTML that refers to it.
		"Content-Type: image/png",
		"Content-Disposition: inline; filename=logo.png",
		"Content-Id: <logo@x>",
		"Content-Transfer-Encoding: base64",
		"",
		base64.StdEncoding.EncodeToString([]byte("PNGDATA")),
		"--r",
		"Content-Type: text/html; charset=utf-8",
		"",
		`<p>hi <img src="cid:logo@x"></p>`,
		"--r--",
		"--m",
		// Gmail/Outlook attachments carry a Content-ID too.
		"Content-Type: application/pdf; name=a.pdf",
		"Content-Disposition: attachment; filename=a.pdf",
		"Content-Id: <pdf@x>",
		"",
		"%PDF",
		"--m",
		// Apple Mail: inline photo with an unreferenced Content-ID.
		"Content-Type: image/jpeg; name=photo.jpg",
		"Content-Disposition: inline; filename=photo.jpg",
		"Content-Id: <photo@x>",
		"",
		"JPEG",
		"--m",
		// Inline without any Content-ID.
		"Content-Type: image/gif",
		"Content-Disposition: inline; filename=anim.gif",
		"",
		"GIF",
		"--m",
		// A referenced cid that is explicitly an attachment.
		"Content-Type: image/png",
		"Content-Disposition: attachment; filename=logo2.png",
		"Content-Id: <logo@x>",
		"",
		"PNG2",
		"--m--",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Inlines) != 1 || msg.Inlines[0].PartID != "1" || msg.Inlines[0].CID != "logo@x" {
		t.Fatalf("Inlines = %+v, want only part 1 (logo@x)", msg.Inlines)
	}
	var names []string
	for _, a := range msg.Attachments {
		names = append(names, a.PartID+":"+a.Filename)
	}
	want := "3:a.pdf 4:photo.jpg 5:anim.gif 6:logo2.png"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("attachments = %q, want %q", got, want)
	}
	// Part IDs agree with GetPart.
	part, err := GetPart(raw, "1")
	if err != nil || string(part.Data) != "PNGDATA" {
		t.Fatalf("GetPart(1) = %q, %v", part.Data, err)
	}
	part, err = GetPart(raw, "4")
	if err != nil || part.Filename != "photo.jpg" {
		t.Fatalf("GetPart(4) = %+v, %v", part, err)
	}
}

func TestParse_MissingContentTypeDefaults(t *testing.T) {
	raw := mimeMsg(
		"Subject: defaults",
		`Content-Type: multipart/mixed; boundary="m"`,
		"",
		"--m",
		"",
		"untyped body",
		"--m",
		`Content-Type: multipart/digest; boundary="d"`,
		"",
		"--d",
		"",
		"Subject: digested",
		"",
		"inner",
		"--d--",
		"--m--",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.TextBody, "untyped body") {
		t.Errorf("TextBody = %q, want the untyped part as text/plain", msg.TextBody)
	}
	if len(msg.Attachments) != 1 || msg.Attachments[0].ContentType != "message/rfc822" {
		t.Errorf("Attachments = %+v, want one message/rfc822 (digest default)", msg.Attachments)
	}

	// A top-level message without Content-Type is text/plain.
	msg, err = Parse(mimeMsg("Subject: s", "", "plain body"))
	if err != nil || !strings.Contains(msg.TextBody, "plain body") {
		t.Fatalf("TextBody = %q, %v", msg.TextBody, err)
	}
}

func TestParseContentTypeInvalidParameterKeepsType(t *testing.T) {
	ct, _ := parseContentType(`text/html; charset="utf-8"; bogus`, "")
	if ct != "text/html" {
		t.Fatalf("ct = %q, want text/html", ct)
	}
	if ct, _ := parseContentType("", "digest"); ct != "message/rfc822" {
		t.Fatalf("digest default = %q", ct)
	}
}

func TestGetPart_KeepsAttachmentCharset(t *testing.T) {
	sjis, _, err := transform.String(japanese.ShiftJIS.NewEncoder(), "名前,値\r\n山田,1\r\n")
	if err != nil {
		t.Fatal(err)
	}
	raw := mimeMsg(
		"Subject: csv",
		`Content-Type: multipart/mixed; boundary="m"`,
		"",
		"--m",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"see attached",
		"--m",
		"Content-Type: text/csv; charset=Shift_JIS; name=data.csv",
		"Content-Disposition: attachment; filename=data.csv",
		"Content-Transfer-Encoding: base64",
		"",
		base64.StdEncoding.EncodeToString([]byte(sjis)),
		"--m--",
	)
	part, err := GetPart(raw, "2")
	if err != nil {
		t.Fatal(err)
	}
	if string(part.Data) != sjis {
		t.Fatalf("GetPart converted the charset: %q", part.Data)
	}
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Attachments) != 1 || msg.Attachments[0].Size != len(sjis) {
		t.Fatalf("Attachments = %+v, want size %d", msg.Attachments, len(sjis))
	}
}

func TestParse_ConcatenatesInlineTextParts(t *testing.T) {
	raw := mimeMsg(
		"Subject: apple",
		`Content-Type: multipart/mixed; boundary="m"`,
		"",
		"--m",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"before image",
		"--m",
		"Content-Type: image/jpeg; name=p.jpg",
		"Content-Disposition: inline; filename=p.jpg",
		"",
		"JPEG",
		"--m",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"after image",
		"--m--",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.TextBody, "before image") || !strings.Contains(msg.TextBody, "after image") {
		t.Fatalf("TextBody = %q, want both text parts", msg.TextBody)
	}
	if msg.HTMLBody != "" {
		t.Fatalf("HTMLBody = %q, want none", msg.HTMLBody)
	}
	if len(msg.Attachments) != 1 {
		t.Fatalf("Attachments = %+v", msg.Attachments)
	}
}

func TestParse_AlternativeWithFooter(t *testing.T) {
	raw := mimeMsg(
		"Subject: list",
		`Content-Type: multipart/mixed; boundary="m"`,
		"",
		"--m",
		`Content-Type: multipart/alternative; boundary="a"`,
		"",
		"--a",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"plain version",
		"--a",
		"Content-Type: text/html; charset=utf-8",
		"",
		"<p>html version</p>",
		"--a--",
		"--m",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Disposition: inline",
		"",
		"list footer <unsubscribe>",
		"--m--",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msg.HTMLBody, "plain version") || !strings.Contains(msg.HTMLBody, "<p>html version</p>") {
		t.Errorf("HTMLBody = %q, want only the HTML alternative", msg.HTMLBody)
	}
	if !strings.Contains(msg.HTMLBody, "<pre>list footer &lt;unsubscribe&gt;</pre>") {
		t.Errorf("HTMLBody = %q, want the escaped footer", msg.HTMLBody)
	}
	if !strings.Contains(msg.TextBody, "plain version") || !strings.Contains(msg.TextBody, "list footer") ||
		strings.Contains(msg.TextBody, "html version") {
		t.Errorf("TextBody = %q", msg.TextBody)
	}
}

func TestParse_HTMLMetaCharset(t *testing.T) {
	body, _, err := transform.String(japanese.ShiftJIS.NewEncoder(),
		`<html><head><meta charset="shift_jis"></head><body>日本語</body></html>`)
	if err != nil {
		t.Fatal(err)
	}
	raw := mimeMsg("Subject: meta", "Content-Type: text/html", "", body)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.HTMLBody, "日本語") {
		t.Fatalf("HTMLBody = %q, want the meta charset honoured", msg.HTMLBody)
	}

	// UTF-8 HTML without any declaration stays UTF-8.
	msg, err = Parse(mimeMsg("Subject: u", "Content-Type: text/html", "", "<p>こんにちは</p>"))
	if err != nil || !strings.Contains(msg.HTMLBody, "こんにちは") {
		t.Fatalf("HTMLBody = %q, %v", msg.HTMLBody, err)
	}
}

func TestParse_UnlabeledJapanesePlainText(t *testing.T) {
	sjis, _, _ := transform.String(japanese.ShiftJIS.NewEncoder(), "シフトJISの本文")
	msg, err := Parse(mimeMsg("Subject: s", "Content-Type: text/plain", "", sjis))
	if err != nil || !strings.Contains(msg.TextBody, "シフトJISの本文") {
		t.Fatalf("TextBody = %q, %v", msg.TextBody, err)
	}
	jis, _, _ := transform.String(japanese.ISO2022JP.NewEncoder(), "JISの本文")
	msg, err = Parse(mimeMsg("Subject: s", "", jis))
	if err != nil || !strings.Contains(msg.TextBody, "JISの本文") {
		t.Fatalf("TextBody = %q, %v", msg.TextBody, err)
	}
}
