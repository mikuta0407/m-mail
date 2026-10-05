package mime

import (
	"encoding/base64"
	"io"
	"strings"
)

func isBase64Char(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/'
}

// lenientBase64Reader decodes base64 the way mail clients do: characters
// outside the alphabet (line breaks, indentation, stray punctuation) are
// skipped, decoding ends at the first '=' (padding; anything after it, such
// as "====" or a footer appended by a list server, is ignored), and a final
// group with missing padding is still decoded. Parse and GetPart both read
// parts through it, so listed sizes and downloads agree.
type lenientBase64Reader struct {
	r       io.Reader
	buf     [4096]byte
	pending []byte // alphabet characters not yet decoded (< 4 between reads)
	out     []byte // decoded bytes not yet returned
	done    bool
	err     error
}

func newLenientBase64Reader(r io.Reader) io.Reader {
	return &lenientBase64Reader{r: r}
}

func (d *lenientBase64Reader) Read(p []byte) (int, error) {
	for len(d.out) == 0 {
		if d.done {
			return 0, d.err
		}
		n, err := d.r.Read(d.buf[:])
		for _, c := range d.buf[:n] {
			if c == '=' {
				d.done = true
				break
			}
			if isBase64Char(c) {
				d.pending = append(d.pending, c)
			}
		}
		if err != nil {
			d.done = true
			d.err = err
		}
		if d.done && d.err == nil || d.err == io.EOF {
			d.err = io.EOF
		}
		k := len(d.pending) / 4 * 4
		if d.done {
			k = len(d.pending)
		}
		if k == 0 {
			continue
		}
		chunk := d.pending[:k]
		if len(chunk)%4 == 1 {
			chunk = chunk[:len(chunk)-1] // a lone sextet carries no full byte
		}
		dec := make([]byte, base64.RawStdEncoding.DecodedLen(len(chunk)))
		m, _ := base64.RawStdEncoding.Decode(dec, chunk)
		d.out = append(d.out, dec[:m]...)
		d.pending = append(d.pending[:0], d.pending[k:]...)
	}
	n := copy(p, d.out)
	d.out = d.out[n:]
	return n, nil
}

// decodeFlowed undoes RFC 3676 format=flowed: lines ending in a space are
// soft breaks joined with the next line of the same quote depth (with the
// trailing space removed if delsp=yes), and space-stuffing is removed.
// Quoted lines are re-emitted with one "> " prefix per level.
func decodeFlowed(s string, delsp bool) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	trailingNL := strings.HasSuffix(s, "\n")
	if trailingNL {
		s = s[:len(s)-1]
	}
	var out strings.Builder
	var para strings.Builder
	paraDepth, inPara := 0, false
	emit := func() {
		if paraDepth > 0 {
			out.WriteString(strings.Repeat(">", paraDepth))
			out.WriteByte(' ')
		}
		out.WriteString(para.String())
		out.WriteByte('\n')
		para.Reset()
		inPara = false
	}
	for _, line := range strings.Split(s, "\n") {
		depth := 0
		for depth < len(line) && line[depth] == '>' {
			depth++
		}
		content := strings.TrimPrefix(line[depth:], " ")
		flowed := content != "-- " && strings.HasSuffix(content, " ")
		if inPara && depth != paraDepth {
			emit() // a quote depth change ends the paragraph (RFC 3676 4.5)
		}
		paraDepth = depth
		if flowed && delsp {
			content = content[:len(content)-1]
		}
		para.WriteString(content)
		inPara = true
		if !flowed {
			emit()
		}
	}
	if inPara {
		emit()
	}
	r := out.String()
	if !trailingNL {
		r = strings.TrimSuffix(r, "\n")
	}
	return r
}
