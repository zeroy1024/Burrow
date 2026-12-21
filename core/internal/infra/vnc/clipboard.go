package vnc

import (
	"bytes"
	"compress/zlib"
	"io"
	"math/bits"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

// RFB Extended Clipboard. Negotiate plain text only. A server requesting the
// clipboard can only obtain the user's last explicit paste for this session.
const (
	extendedClipboard        = 0xc0a1e5ce - 1<<32
	textFormat        uint32 = 1
	clipCaps          uint32 = 1 << 24
	clipRequest       uint32 = 1 << 25
	clipPeek          uint32 = 1 << 26
	clipNotify        uint32 = 1 << 27
	clipProvide       uint32 = 1 << 28
	maxClipboard             = 1 << 20
)

type clipboardState struct {
	unicode atomic.Bool
	// Remaining fields are protected by Client.writeMu.
	flags uint32
	offer string
	epoch uint64
}

func (c *Client) SupportsUnicodeClipboard() bool { return c.clip.unicode.Load() }

func (c *Client) writeExtended(flags uint32, body []byte) error {
	b := make([]byte, 12, 12+len(body))
	b[0] = 6
	be.PutUint32(b[4:], uint32(-4-len(body)))
	be.PutUint32(b[8:], flags)
	return c.writeLocked(append(b, body...))
}

func (c *Client) sendClipboard(text string) error {
	if !c.policy.AllowsClipboard(true, text) || len(text) > maxClipboard {
		return nil
	}
	if c.SupportsUnicodeClipboard() {
		c.clip.offer = text
		c.clip.epoch = c.policy.State().Epoch
		return c.writeExtended(clipNotify|textFormat, nil)
	}
	b := make([]byte, 8, 8+len(text))
	b[0] = 6
	for _, r := range text {
		if r > 255 {
			return remote.Error("vncLatin1")
		}
		b = append(b, byte(r))
	}
	be.PutUint32(b[4:], uint32(len(b)-8))
	return c.writeLocked(b)
}

func deflateText(text string) ([]byte, error) {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write(be.AppendUint32(nil, uint32(len(text)+1))); err != nil {
		return nil, err
	}
	if _, err := io.WriteString(w, text); err != nil {
		return nil, err
	}
	if _, err := w.Write([]byte{0}); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func inflateText(data []byte) (string, error) {
	r, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", errProtocol
	}
	defer r.Close()
	// The text format is always first. TigerVNC sync-flushes its stream;
	// read the declared bytes without requiring a final checksum block.
	size, err := read(r, 4)
	if err != nil {
		return "", errProtocol
	}
	n := be.Uint32(size)
	if n == 0 || n > 2*maxClipboard+1 {
		return "", errProtocol
	}
	p, err := read(r, int(n))
	if err != nil || p[n-1] != 0 || !utf8.Valid(p) || bytes.IndexByte(p[:n-1], 0) >= 0 {
		return "", errProtocol
	}
	return strings.ReplaceAll(string(p[:n-1]), "\r\n", "\n"), nil
}

func (c *Client) readClipboard(d *remote.Display) error {
	header, err := read(c.reader, 7)
	if err != nil {
		return err
	}
	n := int64(int32(be.Uint32(header[3:])))
	if n > maxClipboard || n < -(2*maxClipboard+4096) || n < 0 && n > -4 {
		return errProtocol
	}
	length := max(n, -n)
	payload, err := read(c.reader, int(length))
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if n >= 0 {
		c.clip.offer = ""
		if !c.policy.AllowsClipboard(false, "") {
			return nil
		}
		var text strings.Builder
		for _, ch := range payload {
			text.WriteRune(rune(ch))
		}
		if c.policy.AllowsClipboard(false, text.String()) {
			d.SetClipboard(text.String())
		} else {
			d.SetClipboard("")
		}
		return nil
	}
	return c.extendedMessage(d, be.Uint32(payload), payload[4:])
}

func (c *Client) extendedMessage(d *remote.Display, flags uint32, body []byte) error {
	if flags&clipCaps != 0 {
		if len(body) != 4*bits.OnesCount16(uint16(flags)) {
			return errProtocol
		}
		c.clip.flags = flags
		c.clip.offer = ""
		const pasteFlags = textFormat | clipNotify | clipProvide
		unicode := flags&pasteFlags == pasteFlags
		if c.clip.unicode.Swap(unicode) != unicode && c.notify != nil {
			c.notify()
		}
		// A zero unsolicited size asks for notifications first.
		return c.writeExtended(clipCaps|clipRequest|clipPeek|clipNotify|clipProvide|textFormat, make([]byte, 4))
	}
	action := flags & 0xff000000
	if c.clip.flags == 0 || action != clipProvide && len(body) != 0 {
		return errProtocol
	}
	offered := c.clip.offer != "" && c.clip.epoch == c.policy.State().Epoch && c.policy.AllowsClipboard(true, c.clip.offer)
	switch action {
	case clipPeek:
		if c.clip.flags&clipNotify != 0 {
			if offered {
				return c.writeExtended(clipNotify|textFormat, nil)
			}
			return c.writeExtended(clipNotify, nil)
		}
	case clipRequest:
		if offered && flags&textFormat != 0 {
			data, err := deflateText(c.clip.offer)
			if err != nil {
				return err
			}
			return c.writeExtended(clipProvide|textFormat, data)
		}
	case clipNotify:
		d.SetClipboard("")
		if flags&textFormat != 0 {
			c.clip.offer = ""
			if c.clip.flags&clipRequest != 0 && c.policy.AllowsClipboard(false, "") {
				return c.writeExtended(clipRequest|textFormat, nil)
			}
		}
	case clipProvide:
		if flags&textFormat != 0 && c.policy.AllowsClipboard(false, "") {
			text, err := inflateText(body)
			if err != nil {
				return err
			}
			if c.policy.AllowsClipboard(false, text) {
				d.SetClipboard(text)
			} else {
				d.SetClipboard("")
			}
		}
	default:
		return errProtocol
	}
	return nil
}
