package mime

import (
	"mime"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// mediaTypeRe matches a syntactically valid type/subtype.
var mediaTypeRe = regexp.MustCompile(`^[a-z0-9!#$&^_.+-]+/[a-z0-9!#$&^_.+-]+$`)

// tokenRe matches a valid disposition type.
var tokenRe = regexp.MustCompile(`^[a-z0-9!#$&^_.+-]+$`)

// parseMediaHeader parses a Content-Type or Content-Disposition value into
// its lower-cased type and parameters. It starts with mime.ParseMediaType;
// when that rejects the value (one bad parameter makes it drop them all:
// e.g. an unquoted boundary containing '=', an unquoted RFC 2047 file
// name, a duplicate parameter) the parameters are recovered by
// lenientParams. RFC 2231 values in charsets other than UTF-8 / US-ASCII,
// which mime.ParseMediaType silently drops, are recovered as well.
// valid reports whether the type itself is well-formed.
func parseMediaHeader(raw string, isContentType bool) (string, map[string]string, bool) {
	t, params, err := mime.ParseMediaType(raw)
	if err == nil {
		if strings.Contains(raw, "*") {
			// mime.ParseMediaType drops (or, for continuations, garbles)
			// RFC 2231 values in other charsets: use ours for those.
			mine, extended := parseParams(raw)
			for k, v := range mine {
				if _, ok := params[k]; !ok || extended[k] {
					params[k] = v
				}
			}
		}
		return strings.ToLower(t), params, true
	}
	head, rest, _ := strings.Cut(raw, ";")
	t = strings.ToLower(strings.TrimSpace(head))
	re := tokenRe
	if isContentType {
		re = mediaTypeRe
	}
	return t, lenientParams(rest), re.MatchString(t)
}

// rfc2231Piece is one section of an RFC 2231 parameter ("name*0*=...").
type rfc2231Piece struct {
	index    int
	extended bool
	value    string
}

// lenientParams parses the ";"-separated parameters in s (anything before
// the first ";" is skipped) the way mail clients do in practice: values are
// quoted strings or anything up to the next ";" (so may contain '=' or
// spaces), names are case-insensitive and the first occurrence wins.
// RFC 2231 extended and continued parameters are assembled and decoded in
// any charset; an unquoted RFC 2047 value is kept for the caller to decode.
func lenientParams(s string) map[string]string {
	params, _ := parseParams(s)
	return params
}

// parseParams is lenientParams, also reporting which parameters were given
// in RFC 2231 extended / continued form.
func parseParams(s string) (map[string]string, map[string]bool) {
	params := make(map[string]string)
	extended := make(map[string]bool)
	ext := make(map[string][]rfc2231Piece)
	if i := strings.IndexByte(s, ';'); i >= 0 && !strings.Contains(s[:i], "=") {
		s = s[i:]
	}
	for {
		s = strings.TrimLeft(s, " \t\r\n;")
		if s == "" {
			break
		}
		eq := strings.IndexByte(s, '=')
		semi := strings.IndexByte(s, ';')
		if eq < 0 || (semi >= 0 && semi < eq) {
			if semi < 0 {
				break
			}
			s = s[semi:]
			continue
		}
		name := strings.ToLower(strings.TrimSpace(s[:eq]))
		s = strings.TrimLeft(s[eq+1:], " \t\r\n")
		var val string
		switch {
		case strings.HasPrefix(s, `"`):
			val, s = readQuoted(s)
		case strings.HasPrefix(s, "=?"):
			val, s = readEncodedWords(s)
		default:
			end := strings.IndexByte(s, ';')
			if end < 0 {
				end = len(s)
			}
			val, s = strings.TrimSpace(s[:end]), s[end:]
		}
		if name == "" {
			continue
		}
		if base, piece, ok := splitRFC2231Name(name); ok {
			piece.value = val
			ext[base] = append(ext[base], piece)
			continue
		}
		if _, dup := params[name]; !dup {
			params[name] = val
		}
	}
	for base, pieces := range ext {
		if v, ok := assembleRFC2231(pieces); ok {
			params[base] = v // the extended form takes precedence
			extended[base] = true
		}
	}
	return params, extended
}

// splitRFC2231Name splits "name*", "name*0" or "name*0*".
func splitRFC2231Name(name string) (string, rfc2231Piece, bool) {
	i := strings.IndexByte(name, '*')
	if i <= 0 {
		return "", rfc2231Piece{}, false
	}
	base, rest := name[:i], name[i+1:]
	if rest == "" {
		return base, rfc2231Piece{index: 0, extended: true}, true
	}
	extended := strings.HasSuffix(rest, "*")
	rest = strings.TrimSuffix(rest, "*")
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 || n > 999 {
		return "", rfc2231Piece{}, false
	}
	return base, rfc2231Piece{index: n, extended: extended}, true
}

// assembleRFC2231 joins the sections of a parameter in order and decodes
// it with the charset named by the first section.
func assembleRFC2231(pieces []rfc2231Piece) (string, bool) {
	sort.SliceStable(pieces, func(i, j int) bool { return pieces[i].index < pieces[j].index })
	if pieces[0].index != 0 {
		return "", false
	}
	var cs string
	var buf []byte
	for i, p := range pieces {
		if p.index != i {
			break // a gap: keep the sections read so far
		}
		v := p.value
		if p.extended {
			if i == 0 {
				// charset'language'value
				parts := strings.SplitN(v, "'", 3)
				if len(parts) == 3 {
					cs, v = parts[0], parts[2]
				}
			}
			buf = append(buf, percentDecode(v)...)
		} else {
			buf = append(buf, v...)
		}
	}
	return decodeCharset(buf, cs, false), true
}

// percentDecode undoes %XX escapes, keeping malformed ones literally.
func percentDecode(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if b, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				out = append(out, byte(b))
				i += 2
				continue
			}
		}
		out = append(out, s[i])
	}
	return out
}

// readQuoted reads a quoted string at the start of s (an unterminated one
// runs to the end) and returns its unescaped value and the rest of s.
func readQuoted(s string) (string, string) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch c := s[i]; c {
		case '\\':
			if i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			}
		case '"':
			return b.String(), s[i+1:]
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), ""
}

// readEncodedWords reads unquoted RFC 2047 encoded-words (whose encoded
// text may contain ';') and any text up to the next ';'.
func readEncodedWords(s string) (string, string) {
	i := 0
	for strings.HasPrefix(s[i:], "=?") {
		// =?charset?enc?text?=
		q := i + 2
		ok := true
		for range 2 {
			j := strings.IndexByte(s[q:], '?')
			if j < 0 {
				ok = false
				break
			}
			q += j + 1
		}
		if !ok {
			break
		}
		end := strings.Index(s[q:], "?=")
		if end < 0 {
			break
		}
		i = q + end + 2
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
	}
	end := strings.IndexByte(s[i:], ';')
	if end < 0 {
		end = len(s) - i
	}
	return strings.TrimSpace(s[:i+end]), s[i+end:]
}
