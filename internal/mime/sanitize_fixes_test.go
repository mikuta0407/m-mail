package mime

import (
	"strings"
	"testing"
)

func TestSanitizeHTML_BodyBackground(t *testing.T) {
	cases := []struct {
		name, in string
		want     []string
	}{
		{"bgcolor and text", `<html><body bgcolor="#eeeeee" text="navy"><p>x</p></body></html>`,
			[]string{`<div style="background-color:#eeeeee;color:navy">`, `<p>x</p></div>`}},
		{"style", `<body style="background-color: #123456; margin: 0;"><p>x</p></body>`,
			[]string{`<div style="background-color: #123456; margin: 0">`}},
		{"remote url left for client", `<body style="background:url(https://img.example/bg.png)">x</body>`,
			[]string{`background:url(https://img.example/bg.png)`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeHTML(tc.in)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("SanitizeHTML = %q, missing %q", got, w)
				}
			}
		})
	}
	for _, in := range []string{
		`<body><p>x</p></body>`,
		`<body bgcolor="red;background:url(x)" onload="alert(1)"><p>x</p></body>`,
	} {
		if got := SanitizeHTML(in); got != "<p>x</p>" {
			t.Errorf("SanitizeHTML(%q) = %q, want no wrapper", in, got)
		}
	}
	if got := SanitizeHTML(`<body style='x" onmouseover="alert(1)'>y</body>`); strings.Contains(got, `" onmouseover`) {
		t.Errorf("attribute injection: %q", got)
	}
}

func TestSanitizeHTML_LenientDataImages(t *testing.T) {
	cases := []struct{ name, src string }{
		{"line breaks", "data:image/png;base64,iVBORw0K\r\nGgoAAAAN\r\nSUhEUg=="},
		{"spaces and tabs", "data:image/png;base64,iVBORw0K Ggo\tAAAAN SUhEUg=="},
		{"missing padding", "data:image/gif;base64,R0lGODlhAQABAIAAAP"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeHTML(`<img src="` + tc.src + `" alt="a">`)
			if !strings.Contains(got, `src="data:image/`) {
				t.Errorf("SanitizeHTML = %q, data image dropped", got)
			}
		})
	}
	for _, src := range []string{
		"data:image/svg+xml;base64,PHN2Zz48L3N2Zz4",
		"data:image/png;base64,iVBO*Rw0K",
		"data:image/png;base64,iVBORw0KG",
	} {
		if got := SanitizeHTML(`<img src="` + src + `">`); strings.Contains(got, "data:") {
			t.Errorf("SanitizeHTML(%q) = %q, want it dropped", src, got)
		}
	}
}
