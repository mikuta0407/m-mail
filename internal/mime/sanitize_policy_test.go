package mime

import (
	"strings"
	"testing"
)

func TestSanitizeHTML_KeepsCommonMailFormatting(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string
	}{
		{"class", `<div class="header">x</div>`, []string{`class="header"`}},
		{"font", `<font color="#ff0000" face="Arial" size="2">red</font>`, []string{`color="#ff0000"`, `face="Arial"`, `size="2"`}},
		{"center", `<center>c</center>`, []string{`<center>c</center>`}},
		{"align on p/div/td", `<p align="center">p</p><div align="right">d</div><table align="center"><tr><td align="left">t</td></tr></table>`,
			[]string{`<p align="center">`, `<div align="right">`, `<table align="center">`, `<td align="left">`}},
		{"style on a/img/li/blockquote/pre/hr", `<a href="https://x.example" style="color:red">a</a><img src="cid:x" style="width:10px"><ul style="margin:0"><li style="color:blue">l</li></ul><blockquote style="border:0">q</blockquote><pre style="font-size:9px">p</pre><hr style="height:1px">`,
			[]string{`style="color:red"`, `style="width:10px"`, `style="margin:0"`, `style="color:blue"`, `style="border:0"`, `style="font-size:9px"`, `style="height:1px"`}},
		{"tel link", `<a href="tel:+81-3-1234-5678">call</a>`, []string{`href="tel:+81-3-1234-5678"`}},
		{"anchors", `<a name="top"></a><h2 id="sec1">s</h2><a href="#top">up</a>`, []string{`name="top"`, `id="sec1"`, `href="#top"`}},
		{"data image", `<img src="data:image/png;base64,iVBORw0KGgo=">`, []string{`src="data:image/png;base64,iVBORw0KGgo="`}},
		{"cid image", `<img src="cid:logo@example.com">`, []string{`src="cid:logo@example.com"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeHTML(tc.in)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("SanitizeHTML(%q) = %q, missing %q", tc.in, got, w)
				}
			}
		})
	}
}

func TestSanitizeHTML_StillBlocksActiveContent(t *testing.T) {
	cases := []struct {
		in, forbidden string
	}{
		{`<img src="data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=">`, "data:"},
		{`<img src="data:text/html;base64,PHNjcmlwdD4=">`, "data:"},
		{`<a href="data:text/html,<script>alert(1)</script>">x</a>`, "data:"},
		{`<a href="vbscript:msgbox">x</a>`, "vbscript"},
		{`<a href="javascript:alert(1)" class="c">x</a>`, "javascript"},
		{`<meta http-equiv="Content-Security-Policy" content="default-src *">`, "<meta"},
		{`<link rel="stylesheet" href="https://evil.example/x.css">`, "<link"},
		{`<base href="https://evil.example/">`, "<base"},
		{`<iframe src="https://evil.example/"></iframe>`, "<iframe"},
		{`<form action="https://evil.example/"><input name="p"></form>`, "<form"},
		{`<font color="red" onclick="alert(1)">x</font>`, "onclick"},
		{`<svg><style><img src=x onerror=alert(1)></style></svg>`, "<img"},
	}
	for _, tc := range cases {
		if got := SanitizeHTML(tc.in); strings.Contains(strings.ToLower(got), tc.forbidden) {
			t.Errorf("SanitizeHTML(%q) = %q, contains %q", tc.in, got, tc.forbidden)
		}
	}
}

func TestSanitizeHTML_StyleSheets(t *testing.T) {
	in := `<html><head><style type="text/css">
@import url("https://tracker.example/a.css");
@import 'https://tracker.example/b.css';
.a { color: red; background: url(https://tracker.example/p.gif) no-repeat; }
.b { background-image: url('//tracker.example/q.gif'); }
.c { background-image: url(cid:bg@example.com); }
.d { background-image: image-set("https://tracker.example/r.png" 1x); }
.e { background: url(data:image/png;base64,iVBORw0KGgo//8=); }
.f { width: expression(alert(1)); }
.g { b\61 ckground: u\72 l(https://tracker.example/s.gif); }
/* </style><script>alert(1)</script> */
.h { content: "</style><img src=x onerror=alert(1)>"; }
</style></head><body><p class="a">x</p></body></html>`
	got := SanitizeHTML(in)
	// Remote url()s are kept for the client (see
	// TestSanitizeHTML_RemoteImagesLeftForClient); @import, remote URLs
	// outside url() and escaped url()s are not.
	for _, forbidden := range []string{"a.css", "b.css", "r.png", "s.gif", "@import", "expression(", "<script", "onerror", "</style><"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("sanitized style sheet contains %q:\n%s", forbidden, got)
		}
	}
	for _, want := range []string{"<style>", ".a { color: red; background: url(https://tracker.example/p.gif) no-repeat;", "url('//tracker.example/q.gif')", "url(cid:bg@example.com)", "url(data:image/png;base64,iVBORw0KGgo//8=)", `<p class="a">x</p>`} {
		if !strings.Contains(got, want) {
			t.Errorf("sanitized output lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "</style>") != 1 {
		t.Errorf("style element not closed exactly once:\n%s", got)
	}
}

// Remote images in <img> and style attributes are kept by the server: the
// client strips them unless the user allows remote images, and its iframe
// CSP blocks anything it misses. The server must not turn them into
// something the client no longer recognises as remote.
func TestSanitizeHTML_RemoteImagesLeftForClient(t *testing.T) {
	in := `<img src="https://img.example/a.png"><div style="background:url(https://img.example/b.png)">x</div><td background="https://img.example/c.png"></td>`
	got := SanitizeHTML(in)
	for _, want := range []string{`src="https://img.example/a.png"`, `background:url(https://img.example/b.png)`} {
		if !strings.Contains(got, want) {
			t.Errorf("SanitizeHTML = %q, missing %q", got, want)
		}
	}
	for _, bad := range []string{`src="//`, `src="http://img.example/a.png" onerror`} {
		if strings.Contains(got, bad) {
			t.Errorf("SanitizeHTML = %q, contains %q", got, bad)
		}
	}
}
