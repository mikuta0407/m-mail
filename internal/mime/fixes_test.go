package mime

import (
	"strings"
	"testing"
)

// crlf joins lines with CRLF, as messages arrive from IMAP servers.
func crlf(lines ...string) []byte {
	return []byte(strings.Join(lines, "\r\n"))
}

func TestDecodeText_CharsetAliasesAndFallback(t *testing.T) {
	sjis := "\x93\xfa\x96\x7b\x8c\xea" // 日本語 in Shift_JIS
	cases := []struct {
		name, charset, body, want string
	}{
		{"cp932", "cp932", sjis, "日本語"},
		{"windows-31j", "Windows-31J", sjis, "日本語"},
		{"cp932 NEC extension", "cp932", "\x87\x40\x87\x41", "①②"},
		{"x-mac-japanese", "x-mac-japanese", sjis, "日本語"},
		{"iso-2022-jp-2", "ISO-2022-JP-2", "\x1b$BF|K\\8l\x1b(B", "日本語"},
		{"cp50220", "cp50220", "\x1b$BF|K\\8l\x1b(B", "日本語"},
		{"iso-2022-jp-ms", "iso-2022-jp-ms", "\x1b$BF|K\\8l\x1b(B", "日本語"},
		{"cp51932", "cp51932", "\xc6\xfc\xcb\xdc\xb8\xec", "日本語"},
		{"eucjp-ms", "eucJP-ms", "\xc6\xfc\xcb\xdc\xb8\xec", "日本語"},
		{"utf-7", "UTF-7", "+MFMwkzBrMGEwbw-", "こんにちは"},
		{"unknown label guesses sjis", "x-unknown-charset", sjis, "日本語"},
		{"unknown label keeps utf-8", "x-foo", "こんにちは", "こんにちは"},
		{"us-ascii with 8bit utf-8", "us-ascii", "こんにちは", "こんにちは"},
		{"ansi_x3.4-1968 with 8bit utf-8", "ANSI_X3.4-1968", "café", "café"},
		{"us-ascii with sjis", "us-ascii", sjis, "日本語"},
		{"utf-8 label with sjis bytes", "utf-8", sjis, "日本語"},
		{"quoted label", `"shift_jis"`, sjis, "日本語"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := decodeText([]byte(tc.body), tc.charset, false, false); got != tc.want {
				t.Errorf("decodeText(%q) = %q, want %q", tc.charset, got, tc.want)
			}
		})
	}
}

func TestDecodeUnlabeled_PrefersEUCOverHalfwidthKana(t *testing.T) {
	// EUC-JP 日本語です also decodes as Shift_JIS half-width katakana.
	eucjp := "\xc6\xfc\xcb\xdc\xb8\xec\xa4\xc7\xa4\xb9"
	if got := decodeUnlabeled([]byte(eucjp), false); got != "日本語です" {
		t.Errorf("decodeUnlabeled(EUC-JP) = %q", got)
	}
}

func TestParse_HeaderCharsets(t *testing.T) {
	raw := crlf(
		"From: =?cp932?B?k/qWe4zq?= <a@example.com>",
		"To: =?ISO-2022-JP-2?B?GyRCRnxLXDhsGyhC?= <b@example.com>",
		"Subject: =?cp932?B?jI+WvINlg1iDZw==?=",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"body",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Subject != "件名テスト" {
		t.Errorf("Subject = %q", msg.Subject)
	}
	if len(msg.From) != 1 || msg.From[0].Name != "日本語" {
		t.Errorf("From = %+v", msg.From)
	}
	if len(msg.To) != 1 || msg.To[0].Name != "日本語" {
		t.Errorf("To = %+v", msg.To)
	}
}

func TestParse_Raw8bitShiftJISHeaders(t *testing.T) {
	raw := crlf(
		"From: \x93\xfa\x96\x7b\x8c\xea <a@example.com>",
		"Subject: \x8c\x8f\x96\xbc\x83\x65\x83\x58\x83\x67",
		"MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="b"`,
		"",
		"--b",
		"Content-Type: text/plain; charset=shift_jis",
		"",
		"\x93\xfa\x96\x7b\x8c\xea",
		"--b",
		"Content-Type: application/pdf",
		"Content-Disposition: attachment; filename=\"\x93\xfa\x96\x7b\x8c\xea.pdf\"",
		"",
		"%PDF",
		"--b--",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Subject != "件名テスト" {
		t.Errorf("Subject = %q", msg.Subject)
	}
	if len(msg.From) != 1 || msg.From[0].Name != "日本語" {
		t.Errorf("From = %+v", msg.From)
	}
	if msg.TextBody != "日本語" {
		t.Errorf("TextBody = %q", msg.TextBody)
	}
	if len(msg.Attachments) != 1 || msg.Attachments[0].Filename != "日本語.pdf" {
		t.Fatalf("Attachments = %+v", msg.Attachments)
	}
	part, err := GetPart(raw, "2")
	if err != nil || part.Filename != "日本語.pdf" {
		t.Errorf("GetPart = %q, %v", part.Filename, err)
	}
}

func TestParse_LenientBase64(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"missing padding", "SGVsbG8gV29ybGQ", "Hello World"},
		{"extra padding", "SGVsbG8gV29ybGQ=====", "Hello World"},
		{"footer after padding", "SGVsbG8=\r\n\r\n-- \r\nMailing list footer\r\n", "Hello"},
		{"stray characters", "SGVs*bG8g\r\n  V29y.bGQ=", "Hello World"},
		{"lone trailing char", "SGVsbG8gV29ybGQhA", "Hello World!"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := crlf(
				`Content-Type: multipart/mixed; boundary="b"`,
				"",
				"--b",
				"Content-Type: text/plain",
				"Content-Transfer-Encoding: base64",
				"",
				tc.body,
				"--b",
				"Content-Type: application/octet-stream",
				"Content-Disposition: attachment; filename=a.bin",
				"Content-Transfer-Encoding: base64",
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
			if string(part.Data) != tc.want || msg.Attachments[0].Size != len(part.Data) {
				t.Errorf("GetPart data %q (listed size %d), want %q", part.Data, msg.Attachments[0].Size, tc.want)
			}
		})
	}
}

func TestParse_UnquotedBoundaryWithEquals(t *testing.T) {
	raw := crlf(
		"Subject: outlook",
		"Content-Type: multipart/alternative; boundary=----=_NextPart_000_0001_01D9",
		"",
		"------=_NextPart_000_0001_01D9",
		"Content-Type: text/plain; charset=iso-2022-jp",
		"",
		"\x1b$BF|K\\8l\x1b(B",
		"------=_NextPart_000_0001_01D9",
		"Content-Type: text/html; charset=iso-2022-jp",
		"",
		"<p>\x1b$BF|K\\8l\x1b(B</p>",
		"------=_NextPart_000_0001_01D9--",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if msg.TextBody != "日本語" || !strings.Contains(msg.HTMLBody, "日本語") {
		t.Errorf("TextBody = %q, HTMLBody = %q", msg.TextBody, msg.HTMLBody)
	}
}

func TestParse_AttachmentFilenameVariants(t *testing.T) {
	cases := []struct {
		name, ct, disp, want string
	}{
		{"unquoted rfc2047", `application/pdf; name==?UTF-8?B?5pel5pys6KqeLnBkZg==?=`,
			`attachment; filename==?UTF-8?B?5pel5pys6KqeLnBkZg==?=`, "日本語.pdf"},
		{"unquoted rfc2047 cp932", `application/pdf`,
			`attachment; filename==?cp932?B?k/qWe4zq?=.pdf; size=10`, "日本語.pdf"},
		{"rfc2231 iso-2022-jp", `text/plain`,
			`attachment; filename*=iso-2022-jp''%1B%24BF%7CK%5C8l%1B%28B.txt`, "日本語.txt"},
		{"rfc2231 shift_jis in name*", `text/plain; name*=shift_jis''%93%FA%96%7B%8C%EA.txt`,
			`attachment`, "日本語.txt"},
		{"rfc2231 continuations", `text/plain`,
			"attachment;\r\n filename*0*=shift_jis''%93%FA;\r\n filename*1*=%96%7B%8C%EA;\r\n filename*2=.txt", "日本語.txt"},
		{"rfc2231 utf-8 still works", `text/plain`,
			`attachment; filename*=UTF-8''%E6%97%A5%E6%9C%AC%E8%AA%9E.txt`, "日本語.txt"},
		{"unquoted with spaces", `text/plain`, `attachment; filename=my report.txt`, "my report.txt"},
		{"duplicate parameter", `text/plain; name=a.txt; name=b.txt`, `attachment`, "a.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := crlf(
				`Content-Type: multipart/mixed; boundary="b"`,
				"",
				"--b",
				"Content-Type: text/plain",
				"",
				"body",
				"--b",
				"Content-Type: "+tc.ct,
				"Content-Disposition: "+tc.disp,
				"",
				"data",
				"--b--",
			)
			msg, err := Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(msg.Attachments) != 1 || msg.Attachments[0].Filename != tc.want {
				t.Fatalf("Attachments = %+v, want filename %q", msg.Attachments, tc.want)
			}
			part, err := GetPart(raw, msg.Attachments[0].PartID)
			if err != nil || part.Filename != tc.want {
				t.Errorf("GetPart filename = %q, %v", part.Filename, err)
			}
		})
	}
}

func TestParse_InlineOnlyForImgReferences(t *testing.T) {
	raw := crlf(
		`Content-Type: multipart/related; boundary="b"`,
		"",
		"--b",
		"Content-Type: text/html; charset=utf-8",
		"",
		`<div style="background:url(cid:bg@x)"><img src="cid:Logo@Example.COM"></div>`,
		`<table background="cid:tbl@x"><tr><td>t</td></tr></table>`,
		"--b",
		"Content-Type: image/png",
		"Content-ID: <logo@example.com>",
		"",
		"PNG1",
		"--b",
		"Content-Type: image/png",
		"Content-ID: <bg@x>",
		"",
		"PNG2",
		"--b",
		"Content-Type: image/png",
		"Content-ID: <tbl@x>",
		"",
		"PNG3",
		"--b--",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Inlines) != 1 || msg.Inlines[0].CID != "logo@example.com" {
		t.Errorf("Inlines = %+v, want only the <img> one", msg.Inlines)
	}
	if len(msg.Attachments) != 2 {
		t.Errorf("Attachments = %+v, want the CSS/background-only parts", msg.Attachments)
	}
	// The client requests the CID as written in the HTML.
	data, _, err := GetPartByCID(raw, "Logo@Example.COM")
	if err != nil || string(data) != "PNG1" {
		t.Errorf("GetPartByCID (case differs) = %q, %v", data, err)
	}
	if _, _, err := GetPartByCID(raw, ""); err == nil {
		t.Error("GetPartByCID(\"\") found a part")
	}
}

func TestParse_FormatFlowed(t *testing.T) {
	raw := crlf(
		"Content-Type: text/plain; charset=utf-8; format=flowed; delsp=yes",
		"",
		"This is a long ",
		"paragraph.",
		"> quoted soft ",
		"> line",
		">> deeper",
		" >not a quote (stuffed)",
		"-- ",
		"sig",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := "This is a longparagraph.\n> quoted softline\n>> deeper\n>not a quote (stuffed)\n-- \nsig"
	if msg.TextBody != want {
		t.Errorf("TextBody = %q, want %q", msg.TextBody, want)
	}

	noDelsp := decodeFlowed("Hello \r\nworld\r\n", false)
	if noDelsp != "Hello world\n" {
		t.Errorf("decodeFlowed without delsp = %q", noDelsp)
	}
}

func TestParse_AttachedMessageFilename(t *testing.T) {
	raw := crlf(
		`Content-Type: multipart/mixed; boundary="b"`,
		"",
		"--b",
		"Content-Type: text/plain",
		"",
		"see attached",
		"--b",
		"Content-Type: message/rfc822",
		"",
		"Subject: =?UTF-8?B?5pel5pys6Kqe?= report",
		"From: x@example.com",
		"",
		"inner body",
		"--b",
		"Content-Type: message/rfc822",
		"",
		"From: y@example.com",
		"",
		"no subject",
		"--b--",
	)
	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Attachments) != 2 {
		t.Fatalf("Attachments = %+v", msg.Attachments)
	}
	if a := msg.Attachments[0]; a.Filename != "日本語 report.eml" || a.ContentType != "message/rfc822" {
		t.Errorf("first attached message = %+v", a)
	}
	if a := msg.Attachments[1]; a.Filename != "message.eml" {
		t.Errorf("second attached message = %+v", a)
	}
	part, err := GetPart(raw, "2")
	if err != nil || part.Filename != "日本語 report.eml" {
		t.Errorf("GetPart filename = %q, %v", part.Filename, err)
	}
}

func TestGetPart_StrictPartID(t *testing.T) {
	raw := buildMultipartMessage("ids", "plain", "<b>html</b>")
	for _, id := range []string{"2.1", "2abc", "+2", " 2", "0", "", "-1", "99999999999999999999"} {
		if _, err := GetPart(raw, id); err == nil {
			t.Errorf("GetPart(%q) succeeded", id)
		}
	}
	if _, err := GetPart(raw, "2"); err != nil {
		t.Errorf("GetPart(\"2\"): %v", err)
	}
}

func TestLenientParams(t *testing.T) {
	got := lenientParams(`; boundary=----=_Part_1; charset="utf-8"; Name="a \"b\".txt"`)
	if got["boundary"] != "----=_Part_1" || got["charset"] != "utf-8" || got["name"] != `a "b".txt` {
		t.Errorf("lenientParams = %#v", got)
	}
	ct, params := parseContentType(`text/plain; charset=shift_jis; format=flowed; =bad`, "")
	if ct != "text/plain" || params["charset"] != "shift_jis" || params["format"] != "flowed" {
		t.Errorf("parseContentType = %q %#v", ct, params)
	}
}
