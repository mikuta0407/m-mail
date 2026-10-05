package mime

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/emersion/go-message"
	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/ianaindex"
	"golang.org/x/text/encoding/japanese"
)

func init() {
	// go-message decodes RFC 2047 words in Subject / address headers with
	// this; its default (go-message/charset) fails on labels such as cp932,
	// leaving the encoded-words undecoded.
	message.CharsetReader = headerCharsetReader
}

// charsetAliases maps charset labels found in real mail that neither the
// WHATWG nor the IANA index know (or map to something unhelpful) to one
// they do. The Japanese vendor variants are decoded with the closest
// standard charset: x/text's Shift_JIS is WHATWG's, i.e. windows-31j
// (CP932) including the NEC/IBM extensions, and its ISO-2022-JP / EUC-JP
// decoders cover what the CP5022x / CP51932 variants use in practice.
var charsetAliases = map[string]string{
	"cp932":          "shift_jis",
	"windows-31j":    "shift_jis",
	"ms932":          "shift_jis",
	"ms_kanji":       "shift_jis",
	"x-sjis":         "shift_jis",
	"sjis":           "shift_jis",
	"shift-jis":      "shift_jis",
	"x-ms-cp932":     "shift_jis",
	"sjis-open":      "shift_jis",
	"sjis-win":       "shift_jis",
	"shift_jis-2004": "shift_jis",
	"x-mac-japanese": "shift_jis",
	"macjapanese":    "shift_jis",

	"cp50220":             "iso-2022-jp",
	"cp50221":             "iso-2022-jp",
	"cp50222":             "iso-2022-jp",
	"iso-2022-jp-ms":      "iso-2022-jp",
	"iso-2022-jp-1":       "iso-2022-jp",
	"iso-2022-jp-2":       "iso-2022-jp",
	"iso-2022-jp-3":       "iso-2022-jp",
	"iso-2022-jp-2004":    "iso-2022-jp",
	"csiso2022jp2":        "iso-2022-jp",
	"x-windows-iso2022jp": "iso-2022-jp",
	"jis":                 "iso-2022-jp",

	"cp51932":    "euc-jp",
	"eucjp-ms":   "euc-jp",
	"euc-jp-ms":  "euc-jp",
	"eucjp-win":  "euc-jp",
	"eucjp-open": "euc-jp",
	"eucjp":      "euc-jp",
	"euc_jp":     "euc-jp",
	"x-eucjp":    "euc-jp",
	"ujis":       "euc-jp",
	"cp20932":    "euc-jp",

	"cp949":         "euc-kr",
	"uhc":           "euc-kr",
	"x-windows-949": "euc-kr",
	"ks_c_5601":     "euc-kr",
	"cp936":         "gbk",
	"x-gbk":         "gbk",
	"cp950":         "big5",
	"big5-hkscs":    "big5",
	"utf8":          "utf-8",
}

// asciiLabels are the labels of US-ASCII (RFC 2046 4.1.2 default). WHATWG
// maps them to windows-1252; mail declaring ASCII but carrying 8-bit bytes
// is nearly always UTF-8 or a Japanese charset, so they are guessed instead.
var asciiLabels = map[string]bool{
	"us-ascii": true, "ascii": true, "ansi_x3.4-1968": true, "ansi_x3.4-1986": true,
	"iso646-us": true, "iso-ir-6": true, "us": true, "cp367": true, "ibm367": true,
	"csascii": true, "iso_646.irv:1991": true, "646": true,
}

type charsetKind int

const (
	charsetUnknown charsetKind = iota
	charsetASCII
	charsetUTF8
	charsetUTF7
	charsetOther // enc is set
)

// lookupCharset resolves a charset label (as found in a Content-Type
// parameter, an RFC 2047 encoded-word or an RFC 2231 value).
func lookupCharset(label string) (encoding.Encoding, charsetKind) {
	name := strings.ToLower(strings.Trim(strings.TrimSpace(label), `"'`))
	// RFC 2231 section 5: "charset*language" in encoded-words.
	if i := strings.IndexByte(name, '*'); i >= 0 {
		name = name[:i]
	}
	if a, ok := charsetAliases[name]; ok {
		name = a
	}
	switch {
	case name == "":
		return nil, charsetUnknown
	case asciiLabels[name]:
		return nil, charsetASCII
	case name == "utf-8":
		return nil, charsetUTF8
	case name == "utf-7" || name == "unicode-1-1-utf-7" || name == "csunicode11utf7":
		return nil, charsetUTF7
	}
	if enc, err := htmlindex.Get(name); err == nil && enc != nil && enc != encoding.Replacement {
		return enc, charsetOther
	}
	if enc, err := ianaindex.MIME.Encoding(name); err == nil && enc != nil {
		return enc, charsetOther
	}
	return nil, charsetUnknown
}

// decodeCharset converts body, labelled with charset label, to UTF-8. An
// unknown label, US-ASCII or ISO-2022-JP with 8-bit bytes, falls back to
// guessing (decodeUnlabeled); invalid UTF-8 labelled UTF-8, or a body that
// is invalid in its declared charset, is tried as UTF-8 / a Japanese
// charset before invalid sequences are replaced.
func decodeCharset(body []byte, label string, isHTML bool) string {
	enc, kind := lookupCharset(label)
	switch kind {
	case charsetASCII:
		if isASCII(body) {
			return string(body)
		}
		return decodeUnlabeled(body, isHTML)
	case charsetUTF8:
		if utf8.Valid(body) {
			return string(body)
		}
		if s, ok := guessJapanese(body); ok {
			return s
		}
		return strings.ToValidUTF8(string(body), "�")
	case charsetUTF7:
		return decodeUTF7(body)
	case charsetOther:
		// ISO-2022-JP is 7-bit: 8-bit bytes mean the label is wrong.
		if enc == japanese.ISO2022JP && !isASCII(body) {
			break
		}
		s, ok := decodeWith(enc, body)
		if !ok {
			break
		}
		// x/text decoders replace invalid sequences instead of failing:
		// replacement characters that the input did not contain also
		// mean a wrong label (e.g. UTF-8 or Shift_JIS labelled EUC-JP).
		// A guess is only taken if it decodes cleanly.
		if strings.Count(s, "\uFFFD") > bytes.Count(body, []byte("\uFFFD")) {
			if g, ok := guessClean(body); ok {
				return g
			}
		}
		return s
	}
	return decodeUnlabeled(body, isHTML)
}

// guessClean is decodeUnlabeled without the fallbacks that cannot fail:
// the body as UTF-8 or a Japanese charset, if it is valid in one of them.
func guessClean(body []byte) (string, bool) {
	if !hasISO2022JPEscape(body) && utf8.Valid(body) {
		return string(body), true
	}
	return guessJapanese(body)
}

// decodeUnlabeled guesses the charset of text without a (known) charset
// label: an HTML <meta charset> declaration wins; otherwise ISO-2022-JP
// escape sequences, valid UTF-8, then the Japanese multibyte charsets are
// tried, falling back to Windows-1252.
func decodeUnlabeled(body []byte, isHTML bool) string {
	if isHTML {
		enc, name, _ := charset.DetermineEncoding(body, "text/html")
		// "windows-1252" is also DetermineEncoding's guess when nothing is
		// declared; only an explicit declaration is trusted here.
		if enc != nil && name != "utf-8" && name != "windows-1252" {
			if s, ok := decodeWith(enc, body); ok {
				return s
			}
		}
	}
	if hasISO2022JPEscape(body) {
		if s, ok := decodeWith(japanese.ISO2022JP, body); ok {
			return s
		}
	}
	if utf8.Valid(body) {
		return string(body)
	}
	if s, ok := guessJapanese(body); ok {
		return s
	}
	if s, ok := decodeWith(charmap.Windows1252, body); ok {
		return s
	}
	return strings.ToValidUTF8(string(body), "�")
}

func hasISO2022JPEscape(b []byte) bool {
	return bytes.Contains(b, []byte("\x1b$B")) || bytes.Contains(b, []byte("\x1b$@"))
}

// guessJapanese decodes b as ISO-2022-JP (if it has its escapes),
// Shift_JIS or EUC-JP, whichever decodes without invalid sequences. EUC-JP
// text usually also decodes as Shift_JIS, as half-width katakana: when
// both work, the one with fewer half-width katakana wins.
func guessJapanese(b []byte) (string, bool) {
	if hasISO2022JPEscape(b) {
		if s, ok := decodeStrict(japanese.ISO2022JP, b); ok {
			return s, true
		}
	}
	sj, okSJ := decodeStrict(japanese.ShiftJIS, b)
	eu, okEU := decodeStrict(japanese.EUCJP, b)
	switch {
	case okSJ && okEU:
		if halfwidthKana(sj) > halfwidthKana(eu) {
			return eu, true
		}
		return sj, true
	case okSJ:
		return sj, true
	case okEU:
		return eu, true
	}
	return "", false
}

func halfwidthKana(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0xFF61 && r <= 0xFF9F {
			n++
		}
	}
	return n
}

func decodeStrict(enc encoding.Encoding, b []byte) (string, bool) {
	s, ok := decodeWith(enc, b)
	if !ok || strings.ContainsRune(s, utf8.RuneError) {
		return "", false
	}
	return s, true
}

func decodeWith(enc encoding.Encoding, body []byte) (string, bool) {
	out, err := enc.NewDecoder().Bytes(body)
	if err != nil {
		return "", false
	}
	return string(out), true
}

func isASCII(b []byte) bool {
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}

// decodeUTF7 decodes RFC 2152 UTF-7, which x/text does not implement.
func decodeUTF7(b []byte) string {
	var out strings.Builder
	for i := 0; i < len(b); {
		c := b[i]
		if c != '+' {
			out.WriteByte(c)
			i++
			continue
		}
		i++
		if i < len(b) && b[i] == '-' {
			out.WriteByte('+')
			i++
			continue
		}
		j := i
		for j < len(b) && isBase64Char(b[j]) {
			j++
		}
		chunk := b[i:j]
		if len(chunk)%4 == 1 {
			chunk = chunk[:len(chunk)-1]
		}
		data := make([]byte, base64.RawStdEncoding.DecodedLen(len(chunk)))
		n, _ := base64.RawStdEncoding.Decode(data, chunk)
		data = data[:n]
		u16 := make([]uint16, len(data)/2)
		for k := range u16 {
			u16[k] = uint16(data[2*k])<<8 | uint16(data[2*k+1])
		}
		out.WriteString(string(utf16.Decode(u16)))
		i = j
		if i < len(b) && b[i] == '-' {
			i++
		}
	}
	return strings.ToValidUTF8(out.String(), "�")
}

// headerCharsetReader is a mime.WordDecoder CharsetReader that never fails:
// unknown charsets are guessed rather than leaving the word undecoded.
func headerCharsetReader(label string, input io.Reader) (io.Reader, error) {
	b, err := io.ReadAll(input)
	if err != nil {
		return nil, err
	}
	return strings.NewReader(decodeCharset(b, label, false)), nil
}

var headerWordDecoder = &mime.WordDecoder{CharsetReader: headerCharsetReader}

// DecodeHeader decodes the RFC 2047 encoded-words of a header value. Raw
// 8-bit bytes that are not UTF-8 (e.g. a Shift_JIS subject sent unencoded)
// are converted by guessing the charset first.
func DecodeHeader(s string) string {
	if !utf8.ValidString(s) {
		s = decodeUnlabeled([]byte(s), false)
	}
	s = padEncodedWords(s)
	decoded, err := headerWordDecoder.DecodeHeader(s)
	if err != nil {
		return s
	}
	return decoded
}

// encodedWordB matches an RFC 2047 "B" encoded-word.
var encodedWordB = regexp.MustCompile(`=\?[^?\s]+\?[bB]\?([^?\s]*)\?=`)

// padEncodedWords adds the missing padding to "B" encoded-words, which
// some mailers omit and mime.WordDecoder rejects (leaving them raw).
func padEncodedWords(s string) string {
	if !strings.Contains(s, "=?") {
		return s
	}
	return encodedWordB.ReplaceAllStringFunc(s, func(w string) string {
		text := encodedWordB.FindStringSubmatch(w)[1]
		if n := len(text) % 4; n >= 2 {
			return w[:len(w)-2] + strings.Repeat("=", 4-n) + "?="
		}
		return w
	})
}

// fixHeaderBytes converts raw 8-bit (non-UTF-8) values of the header fields
// that are displayed (subject, addresses, file names) to UTF-8, so that
// go-message's parsers and the JSON encoder don't turn them into U+FFFD.
// In the subject and address fields, unpadded "B" encoded-words are padded
// so that go-message's decoder accepts them (file names are decoded by
// DecodeHeader, which pads them itself).
func fixHeaderBytes(h interface {
	Values(string) []string
	Del(string)
	Add(string, string)
}) {
	for _, key := range []string{"Subject", "From", "To", "Cc", "Bcc", "Reply-To", "Content-Type", "Content-Disposition"} {
		pad := key != "Content-Type" && key != "Content-Disposition"
		vals := h.Values(key)
		fixed := make([]string, len(vals))
		changed := false
		for i, v := range vals {
			if !utf8.ValidString(v) {
				v = decodeUnlabeled([]byte(v), false)
			}
			if pad {
				v = padEncodedWords(v)
			}
			fixed[i] = v
			changed = changed || v != vals[i]
		}
		if !changed {
			continue
		}
		h.Del(key)
		for _, v := range fixed {
			h.Add(key, v)
		}
	}
}
