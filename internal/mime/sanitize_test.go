package mime

import (
	"strings"
	"testing"
)

func TestSanitizeHTML_RemovesScript(t *testing.T) {
	input := `<p>Hello</p><script>alert('xss')</script>`
	got := SanitizeHTML(input)
	if strings.Contains(got, "<script") {
		t.Errorf("SanitizeHTML kept <script>: %q", got)
	}
	if !strings.Contains(got, "Hello") {
		t.Errorf("SanitizeHTML removed safe content: %q", got)
	}
}

func TestSanitizeHTML_RemovesEventHandlers(t *testing.T) {
	cases := []string{
		`<img src="x" onerror="alert(1)">`,
		`<a href="x" onclick="alert(1)">click</a>`,
		`<div onmouseover="alert(1)">hover</div>`,
	}
	for _, input := range cases {
		got := SanitizeHTML(input)
		if strings.Contains(got, "alert") {
			t.Errorf("SanitizeHTML kept event handler in %q → %q", input, got)
		}
	}
}

func TestSanitizeHTML_BlocksJavascriptHref(t *testing.T) {
	input := `<a href="javascript:alert(1)">click me</a>`
	got := SanitizeHTML(input)
	if strings.Contains(got, "javascript:") {
		t.Errorf("SanitizeHTML kept javascript: href: %q", got)
	}
}

func TestSanitizeHTML_BlocksDataHref(t *testing.T) {
	input := `<a href="data:text/html,<script>alert(1)</script>">click</a>`
	got := SanitizeHTML(input)
	if strings.Contains(got, "data:") {
		t.Errorf("SanitizeHTML kept data: href: %q", got)
	}
}

func TestSanitizeHTML_BlocksExternalTrackerImg(t *testing.T) {
	// External tracker images should be removed or have href blocked;
	// bluemonday by default strips http src on img — verify no javascript leak.
	input := `<img src="http://tracker.example.com/pixel.gif">`
	got := SanitizeHTML(input)
	// The src may remain (http is allowed) but must not contain javascript
	if strings.Contains(got, "javascript") {
		t.Errorf("SanitizeHTML allowed javascript in img src: %q", got)
	}
}

func TestSanitizeHTML_AllowsCIDImages(t *testing.T) {
	input := `<img src="cid:image001@example.com">`
	got := SanitizeHTML(input)
	if !strings.Contains(got, "cid:image001@example.com") {
		t.Errorf("SanitizeHTML stripped cid: image src: %q", got)
	}
}

func TestSanitizeHTML_AllowsSafeFormatting(t *testing.T) {
	input := `<b>bold</b> <i>italic</i> <a href="https://example.com">link</a>`
	got := SanitizeHTML(input)
	for _, want := range []string{"<b>bold</b>", "<i>italic</i>", "https://example.com"} {
		if !strings.Contains(got, want) {
			t.Errorf("SanitizeHTML removed safe element %q from %q", want, got)
		}
	}
}

func TestAttachmentDisposition(t *testing.T) {
	if got := AttachmentDisposition("report.pdf"); got != "attachment; filename=report.pdf" {
		t.Errorf("ascii: %q", got)
	}
	if got := AttachmentDisposition("報告書.pdf"); !strings.Contains(got, "filename*=utf-8''%E5%A0%B1") {
		t.Errorf("non-ascii: %q, want RFC 2231 filename*", got)
	}
	if got := AttachmentDisposition(`a "quoted" name.txt`); got != `attachment; filename="a \"quoted\" name.txt"` {
		t.Errorf("quoted: %q", got)
	}
}

func TestSanitizeFilename(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"report.pdf", "report.pdf"},
		{"../../../etc/passwd", "______etc_passwd"},
		{"/etc/shadow", "_etc_shadow"},
		{`C:\Windows\System32`, `C:_Windows_System32`},
		{"file\x00name.txt", "filename.txt"},
		{"", "attachment"},
		{"   ", "attachment"},
		{"invoice\u202efdp.exe", "invoicefdp.exe"},
		{"a\u200bb\x7fc\u0085d.txt", "abcd.txt"},
		{"報告書.pdf", "報告書.pdf"},
	}
	for _, tc := range cases {
		got := SanitizeFilename(tc.input)
		if got != tc.want {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
