package mime

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"io"
	"strings"
)

func isBase64Char(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/'
}

// lenientBase64Reader decodes base64 the way mail clients do: characters
// outside the alphabet (line breaks, indentation, stray punctuation) are
// skipped and a final group with missing padding is still decoded. Padding
// ('=') ends a group; decoding resumes on the next line only if it looks
// like base64 again (some mailers encode every line separately, padding
// each), so that anything else after the padding, such as "====" or a
// footer appended by a list server, is ignored. Parse and GetPart both read
// parts through it, so listed sizes and downloads agree.
type lenientBase64Reader struct {
	r       io.Reader
	buf     [4096]byte
	pending []byte // alphabet characters not yet decoded
	out     []byte // decoded bytes not yet returned
	// afterPad is set by a '=': line collects what follows it up to the
	// next line break, to decide whether decoding resumes.
	afterPad bool
	line     []byte
	done     bool
	err      error
}

// maxResumeLine bounds the text collected after padding before deciding.
const maxResumeLine = 1024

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
			if d.done {
				break
			}
			d.feed(c)
		}
		if err != nil {
			if d.afterPad && !d.done {
				d.resume()
			}
			d.done = true
			d.err = err
		}
		if d.done {
			d.flush()
			if d.err == nil {
				d.err = io.EOF
			}
			continue
		}
		k := len(d.pending) / 4 * 4
		d.decode(d.pending[:k])
		d.pending = append(d.pending[:0], d.pending[k:]...)
	}
	n := copy(p, d.out)
	d.out = d.out[n:]
	return n, nil
}

func (d *lenientBase64Reader) feed(c byte) {
	switch {
	case d.afterPad:
		if c == '\n' || len(d.line) >= maxResumeLine {
			d.resume()
			if c != '\n' && !d.done {
				d.feed(c)
			}
			return
		}
		d.line = append(d.line, c)
	case c == '=':
		d.flush()
		d.afterPad = true
	case isBase64Char(c):
		d.pending = append(d.pending, c)
	}
}

// resume decides, at the end of the line following padding, whether
// decoding goes on: blank lines (or more padding) wait for the next line,
// a base64 line (or the start of an overlong unwrapped one) is decoded,
// and anything else ends decoding.
func (d *lenientBase64Reader) resume() {
	full := len(d.line) >= maxResumeLine
	seg := append([]byte(nil), bytes.TrimSpace(bytes.TrimLeft(bytes.TrimSpace(d.line), "="))...)
	d.line = d.line[:0]
	switch {
	case len(seg) == 0:
		return
	case !isBase64Line(seg) && !(full && isBase64Run(seg)):
		d.done = true
		return
	}
	d.afterPad = false
	for _, c := range seg {
		d.feed(c)
	}
}

// isBase64Line reports whether s is a padded base64 text: whole groups of
// alphabet characters, possibly ending in padding.
func isBase64Line(s []byte) bool {
	if len(s)%4 != 0 {
		return false
	}
	return isBase64Run(bytes.TrimRight(s, "="))
}

func isBase64Run(s []byte) bool {
	if len(s) == 0 {
		return false
	}
	for _, c := range s {
		if !isBase64Char(c) {
			return false
		}
	}
	return true
}

// flush decodes everything pending, as the final (possibly unpadded) group.
func (d *lenientBase64Reader) flush() {
	d.decode(d.pending)
	d.pending = d.pending[:0]
}

func (d *lenientBase64Reader) decode(chunk []byte) {
	if len(chunk)%4 == 1 {
		chunk = chunk[:len(chunk)-1] // a lone sextet carries no full byte
	}
	if len(chunk) == 0 {
		return
	}
	dec := make([]byte, base64.RawStdEncoding.DecodedLen(len(chunk)))
	m, _ := base64.RawStdEncoding.Decode(dec, chunk)
	d.out = append(d.out, dec[:m]...)
}

// lenientQPReader decodes quoted-printable the way mail clients do. Unlike
// mime/quotedprintable, which stops with an error, it passes through what
// RFC 2045 forbids but mail contains: raw control characters (ESC in
// ISO-2022-JP text, form feeds), 8-bit bytes, and a '=' that starts neither
// an escape nor a soft line break. As RFC 2045 6.7 requires, trailing
// whitespace is removed from each line.
type lenientQPReader struct {
	br  *bufio.Reader
	out []byte
	err error
}

func newLenientQPReader(r io.Reader) io.Reader {
	return &lenientQPReader{br: bufio.NewReader(r)}
}

func (d *lenientQPReader) Read(p []byte) (int, error) {
	for len(d.out) == 0 {
		if d.err != nil {
			return 0, d.err
		}
		line, err := d.br.ReadBytes('\n')
		d.err = err
		eol := ""
		switch {
		case bytes.HasSuffix(line, []byte("\r\n")):
			eol, line = "\r\n", line[:len(line)-2]
		case bytes.HasSuffix(line, []byte("\n")):
			eol, line = "\n", line[:len(line)-1]
		}
		d.decodeLine(line, eol)
	}
	n := copy(p, d.out)
	d.out = d.out[n:]
	return n, nil
}

// decodeLine decodes one line, given without its line break eol ("" for a
// last line without one).
func (d *lenientQPReader) decodeLine(line []byte, eol string) {
	line = bytes.TrimRight(line, " \t")
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c != '=':
			d.out = append(d.out, c)
		case i == len(line)-1:
			return // soft line break: the line break is dropped too
		case i+2 < len(line) && isHex(line[i+1]) && isHex(line[i+2]):
			d.out = append(d.out, unhex(line[i+1])<<4|unhex(line[i+2]))
			i += 2
		default:
			d.out = append(d.out, c)
		}
	}
	d.out = append(d.out, eol...)
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'A' && c <= 'F' || c >= 'a' && c <= 'f'
}

func unhex(c byte) byte {
	switch {
	case c >= 'a':
		return c - 'a' + 10
	case c >= 'A':
		return c - 'A' + 10
	}
	return c - '0'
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
