// Package guacamole implements the bounded text instruction stream and a
// raster desktop. It does not know about JumpServer identities or permissions.
package guacamole

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

var errcodeSession = errcode.New("guacSession")
var ErrProtocol = errcode.New("guacProtocol")
var ErrLimit = errcode.New("guacLimit")

const maxInstruction = 8 << 20

// Decoder keeps only the incomplete instruction. UTF-8 scalars (including
// supplementary codepoints) count once. Framing is independent of WebSocket
// message boundaries, and punctuation in an element has no special meaning.
type Decoder struct {
	buf                           []byte
	pos, start, digits, remaining int
	body                          bool
	fields                        []string
}

func (d *Decoder) Feed(p []byte, handle func([]string) error) error {
	if len(p) > maxInstruction || len(d.buf)+len(p) > 2*maxInstruction {
		return ErrLimit
	}
	d.buf = append(d.buf, p...)
	for d.pos < len(d.buf) {
		if d.pos >= maxInstruction {
			return ErrLimit
		}
		if !d.body {
			b := d.buf[d.pos]
			d.pos++
			if b >= '0' && b <= '9' {
				d.digits++
				if d.digits > 7 {
					return ErrLimit
				}
				d.remaining = d.remaining*10 + int(b-'0')
				if d.remaining > maxInstruction {
					return ErrLimit
				}
				continue
			}
			if b != '.' || d.digits == 0 {
				return ErrProtocol
			}
			d.start, d.digits, d.body = d.pos, 0, true
		}
		for d.remaining > 0 && d.pos < len(d.buf) {
			if d.buf[d.pos] < 128 {
				d.pos++
			} else {
				if !utf8.FullRune(d.buf[d.pos:]) {
					return nil
				}
				_, n := utf8.DecodeRune(d.buf[d.pos:])
				if n == 1 {
					return ErrProtocol
				}
				d.pos += n
			}
			d.remaining--
		}
		if d.pos == len(d.buf) {
			break
		}
		if d.pos >= maxInstruction || len(d.fields) >= 128 {
			return ErrLimit
		}
		d.fields = append(d.fields, string(d.buf[d.start:d.pos]))
		sep := d.buf[d.pos]
		d.pos++
		d.body = false
		switch sep {
		case ',':
		case ';':
			fields := d.fields
			d.fields = nil
			d.buf = d.buf[d.pos:]
			d.start, d.pos = 0, 0
			if err := handle(fields); err != nil {
				return err
			}
		default:
			return ErrProtocol
		}
	}
	if len(d.buf) == 0 && cap(d.buf) > 256<<10 {
		d.buf = nil
	}
	return nil
}

func (d *Decoder) Finish() error {
	if len(d.buf) != 0 || d.body || len(d.fields) != 0 {
		return ErrProtocol
	}
	return nil
}

func Encode(fields ...string) string {
	var b strings.Builder
	for i, s := range fields {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(utf8.RuneCountInString(s)))
		b.WriteByte('.')
		b.WriteString(s)
	}
	b.WriteByte(';')
	return b.String()
}

func number(s string) (int, error) {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil || n < -1<<20 || n > 1<<20 {
		return 0, ErrProtocol
	}
	return int(n), nil
}
func numbers(fields []string, count int) ([]int, error) {
	if len(fields) != count {
		return nil, ErrProtocol
	}
	v := make([]int, len(fields))
	for i, f := range fields {
		n, err := number(f)
		if err != nil {
			return nil, err
		}
		v[i] = n
	}
	return v, nil
}
