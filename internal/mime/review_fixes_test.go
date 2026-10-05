package mime

import (
	"encoding/base64"
	"io"
	"strings"
	"testing"
)

// An HTML-only body with a plain list footer must not get a text body made
// of the footer alone (the client would quote just that in replies).
func TestParse_HTMLBodyWithPlainFooter(t *testing.T) {
	raw := crlf(
		`Content-Type: multipart/mixed; boundary="m"`,
		"",
		"--m",
		"Content-Type: text/html; charset=utf-8",
		"",
		"<p>html body</p>",
		"--m",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"-- footer",
		"--m--",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if msg.TextBody != "" {
		t.Errorf("TextBody = %q, want empty", msg.TextBody)
	}
	if !strings.Contains(msg.HTMLBody, "<p>html body</p>") || !strings.Contains(msg.HTMLBody, "<pre>-- footer</pre>") {
		t.Errorf("HTMLBody = %q", msg.HTMLBody)
	}

	// Plain-only mixed parts are still concatenated.
	raw = crlf(
		`Content-Type: multipart/mixed; boundary="m"`,
		"",
		"--m",
		"Content-Type: text/plain",
		"",
		"body",
		"--m",
		"Content-Type: text/plain",
		"",
		"-- footer",
		"--m--",
	)
	if msg, err = Parse(raw); err != nil || msg.TextBody != "body\n-- footer" || msg.HTMLBody != "" {
		t.Errorf("plain mixed: %q / %q, %v", msg.TextBody, msg.HTMLBody, err)
	}
}

func TestDecodeText_WrongCharsetLabel(t *testing.T) {
	sjis := "\x93\xfa\x96\x7b\x8c\xea"  // 日本語 in Shift_JIS
	eucjp := "\xc6\xfc\xcb\xdc\xb8\xec" // 日本語 in EUC-JP
	cases := []struct {
		name, charset, body, want string
	}{
		{"utf-8 labelled iso-2022-jp", "iso-2022-jp", "日本語です", "日本語です"},
		{"sjis labelled iso-2022-jp", "ISO-2022-JP", sjis, "日本語"},
		{"utf-8 labelled euc-jp", "euc-jp", "こんにちは、世界", "こんにちは、世界"},
		{"sjis labelled euc-jp", "euc-jp", sjis, "日本語"},
		{"utf-8 labelled shift_jis", "shift_jis", "日本語です。", "日本語です。"},
		// Correct labels are unaffected.
		{"iso-2022-jp", "iso-2022-jp", "\x1b$BF|K\\8l\x1b(B", "日本語"},
		{"euc-jp", "euc-jp", eucjp, "日本語"},
		{"latin-1", "iso-8859-1", "caf\xe9", "café"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := decodeText([]byte(tc.body), tc.charset, false, false); got != tc.want {
				t.Errorf("decodeText(%q) = %q, want %q", tc.charset, got, tc.want)
			}
		})
	}

	// Headers go through the same decoder.
	subject := "=?ISO-2022-JP?B?" + base64.StdEncoding.EncodeToString([]byte("件名")) + "?="
	if got := DecodeHeader(subject); got != "件名" {
		t.Errorf("DecodeHeader(utf-8 labelled iso-2022-jp) = %q", got)
	}
}

func TestParse_QuotedEncodedWordDisplayName(t *testing.T) {
	raw := crlf(
		`From: "=?UTF-8?B?5pel5pys?=" <a@b.example>`,
		`To: "=?UTF-8?B?5pel5pys?= Taro" <c@b.example>, "plain =? name" <d@b.example>`,
		"",
		"body",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.From) != 1 || msg.From[0].Name != "日本" || msg.From[0].Address != "a@b.example" {
		t.Errorf("From = %+v", msg.From)
	}
	if len(msg.To) != 2 || msg.To[0].Name != "日本 Taro" || msg.To[1].Name != "plain =? name" {
		t.Errorf("To = %+v", msg.To)
	}
}

func TestParse_LenientQuotedPrintable(t *testing.T) {
	cases := []struct {
		name, charset, body, want string
	}{
		{"raw ESC (iso-2022-jp)", "iso-2022-jp", "\x1b$BF|K\\8l\x1b(B =1B$B$\"=1B(B", "日本語 あ"},
		{"form feed", "utf-8", "page 1\x0cpage 2=\r\n end", "page 1\x0cpage 2 end"},
		{"bare equals", "utf-8", "a=b =zz 1+1=2", "a=b =zz 1+1=2"},
		{"lower-case hex, trailing space", "utf-8", "caf=c3=a9  \r\nnext", "café\r\nnext"},
		{"soft break with trailing space", "utf-8", "long= \r\nline", "longline"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := crlf(
				`Content-Type: multipart/mixed; boundary="b"`,
				"",
				"--b",
				"Content-Type: text/plain; charset="+tc.charset,
				"Content-Transfer-Encoding: quoted-printable",
				"",
				tc.body,
				"--b",
				"Content-Type: application/octet-stream",
				"Content-Disposition: attachment; filename=a.bin",
				"Content-Id: <a@example>",
				"Content-Transfer-Encoding: quoted-printable",
				"",
				tc.body,
				"--b--",
			)
			msg, err := Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if msg.TextBody != tc.want {
				t.Errorf("TextBody = %q, want %q", msg.TextBody, tc.want)
			}
			if len(msg.Attachments) != 1 {
				t.Fatalf("Attachments = %+v", msg.Attachments)
			}
			part, err := GetPart(raw, msg.Attachments[0].PartID)
			if err != nil {
				t.Fatalf("GetPart: %v", err)
			}
			if len(part.Data) != msg.Attachments[0].Size {
				t.Errorf("GetPart returned %d bytes, listed size %d", len(part.Data), msg.Attachments[0].Size)
			}
			if tc.charset == "utf-8" && string(part.Data) != tc.want {
				t.Errorf("GetPart data = %q, want %q", part.Data, tc.want)
			}
			if data, _, err := GetPartByCID(raw, "a@example"); err != nil || string(data) != string(part.Data) {
				t.Errorf("GetPartByCID = %q, %v", data, err)
			}
		})
	}
}

func TestLenientBase64_PaddingInTheMiddle(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"padded lines", "aGVsbG8=\r\nIHdvcmxk\r\nIQ==\r\n", "hello world!"},
		{"padded groups on one line", "aGk=IHRoZXJl", "hi there"},
		{"blank line between", "aGk=\r\n\r\nIHRoZXJl\r\n", "hi there"},
		{"footer after padded lines", "aGk=\r\nIHRoZXJlIQ==\r\n-- \r\nfooter text\r\n", "hi there!"},
		{"padding run then footer", "aGk=====\r\nList footer\r\n", "hi"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := io.ReadAll(newLenientBase64Reader(strings.NewReader(tc.body)))
			if err != nil || string(got) != tc.want {
				t.Errorf("decoded %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	// An unwrapped line after padding, longer than what is collected
	// before deciding.
	tail := strings.Repeat("x", 3000)
	got, err := io.ReadAll(newLenientBase64Reader(strings.NewReader("aGk=\r\n" + base64.StdEncoding.EncodeToString([]byte(tail)))))
	if err != nil || string(got) != "hi"+tail {
		t.Errorf("long line after padding: %d bytes, %v", len(got), err)
	}
	// Long input read in small chunks.
	long := strings.Repeat("aGVsbG8=\r\n", 2000)
	got, err = io.ReadAll(newLenientBase64Reader(strings.NewReader(long)))
	if err != nil || string(got) != strings.Repeat("hello", 2000) {
		t.Errorf("long input: %d bytes, %v", len(got), err)
	}
}

func TestDecodeHeader_UnpaddedEncodedWords(t *testing.T) {
	jis := "\x1b$BF|K\\\x1b(B" // 日本 in ISO-2022-JP (10 bytes)
	unpadded := base64.RawStdEncoding.EncodeToString([]byte(jis))
	if len(unpadded)%4 == 0 {
		t.Fatal("test data needs padding")
	}
	word := "=?ISO-2022-JP?B?" + unpadded + "?="
	if got := DecodeHeader(word + " test"); got != "日本 test" {
		t.Errorf("DecodeHeader = %q", got)
	}
	cp932 := "=?cp932?B?" + base64.RawStdEncoding.EncodeToString([]byte("\x93\xfa\x96\x7b")) + "?="
	if got := DecodeHeader(cp932); got != "日本" {
		t.Errorf("DecodeHeader(cp932) = %q", got)
	}

	raw := crlf(
		"Subject: "+word,
		"From: "+word+" <a@b.example>",
		"Content-Type: multipart/mixed; boundary=b",
		"",
		"--b",
		"Content-Type: text/plain",
		"",
		"body",
		"--b",
		`Content-Type: application/pdf; name="`+word+`.pdf"`,
		"",
		"x",
		"--b--",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Subject != "日本" {
		t.Errorf("Subject = %q", msg.Subject)
	}
	if len(msg.From) != 1 || msg.From[0].Name != "日本" {
		t.Errorf("From = %+v", msg.From)
	}
	if len(msg.Attachments) != 1 || msg.Attachments[0].Filename != "日本.pdf" {
		t.Errorf("Attachments = %+v", msg.Attachments)
	}
	if got := Subject(raw); got != "日本" {
		t.Errorf("Subject() = %q", got)
	}
}
