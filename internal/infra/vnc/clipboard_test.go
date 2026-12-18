package vnc

import (
	"bytes"
	"compress/zlib"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/remote"
)

type clipboardSink struct {
	net.Conn
	buf bytes.Buffer
}

func (s *clipboardSink) Write(p []byte) (int, error) { return s.buf.Write(p) }

func TestExtendedClipboardPolicy(t *testing.T) {
	sink := &clipboardSink{}
	c := &Client{policy: remote.NewPolicy(nil), conn: sink}
	d := remote.NewDisplay(nil)
	c.policy.SetGrants(remote.Grants{Copy: true, Paste: true})
	message := func(flags uint32, b []byte) []byte {
		t.Helper()
		sink.buf.Reset()
		if err := c.extendedMessage(d, flags, b); err != nil {
			t.Fatal(err)
		}
		return bytes.Clone(sink.buf.Bytes())
	}
	const flags = clipCaps | clipProvide | clipNotify | clipRequest | clipPeek | textFormat
	if reply := message(flags, make([]byte, 4)); len(reply) != 16 || be.Uint32(reply[8:]) != flags || !c.SupportsUnicodeClipboard() {
		t.Fatal("bad capabilities")
	}
	if len(message(clipRequest|textFormat, nil)) != 0 || len(message(clipNotify|textFormat, nil)) != 0 {
		t.Fatal("enabled without consent")
	}
	c.policy.EnableClipboard(true)
	if len(message(clipRequest|textFormat, nil)) != 0 {
		t.Fatal("unsolicited paste")
	}
	const sample = "hello\n中文\n💬"
	if err := c.sendClipboard(sample); err != nil {
		t.Fatal(err)
	}
	if len(sink.buf.Bytes()) != 12 || be.Uint32(sink.buf.Bytes()[8:]) != clipNotify|textFormat {
		t.Fatal("pasted without request")
	}
	packet := message(clipRequest|textFormat, nil)
	if len(packet) <= 12 || packet[0] != 6 || int32(be.Uint32(packet[4:])) != int32(8-len(packet)) || be.Uint32(packet[8:]) != clipProvide|textFormat {
		t.Fatal("invalid provide")
	}
	z, err := zlib.NewReader(bytes.NewReader(packet[12:]))
	if err != nil {
		t.Fatal(err)
	}
	buf, err := io.ReadAll(z)
	z.Close()
	if err != nil || len(buf) < 5 || string(buf[4:]) != strings.ReplaceAll(sample, "\n", "\r\n")+"\x00" || int(be.Uint32(buf)) != len(buf)-4 {
		t.Fatal("wrong text format")
	}
	c.policy.Pause(true)
	c.policy.Pause(false)
	if len(message(clipRequest|textFormat, nil)) != 0 {
		t.Fatal("replayed paste after pause")
	}
	if ack := message(clipNotify|textFormat, nil); len(ack) != 12 || be.Uint32(ack[8:]) != clipRequest|textFormat {
		t.Fatal("no request for new text")
	}
	message(clipProvide|textFormat, packet[12:])
	if d.Clipboard() != sample {
		t.Fatal("round trip")
	}
	c.policy.EnableClipboard(false)
	d.SetClipboard("")
	message(clipProvide|textFormat, packet[12:])
	if d.Clipboard() != "" {
		t.Fatal("received text while disabled")
	}
}

func TestClipboardRejectsBadLengthsAndData(t *testing.T) {
	for _, n := range []int32{-1, -3, -2147483648, maxClipboard + 1} {
		c := decoder(be.AppendUint32([]byte{0, 0, 0}, uint32(n)))
		if err := c.readClipboard(remote.NewDisplay(nil)); err != errProtocol {
			t.Fatal(n, err)
		}
	}
	for _, b := range [][]byte{{}, {0, 0, 0, 0}, {0, 0, 0, 1, 'a'}, {0, 0, 0, 2, 0xff, 0}, {0, 0, 0, 2, 0, 0}, {0xff, 0xff, 0xff, 0xfe}} {
		var data bytes.Buffer
		w := zlib.NewWriter(&data)
		w.Write(b)
		w.Close()
		if _, err := inflateText(data.Bytes()); err != errProtocol {
			t.Fatal("accepted malformed text")
		}
	}
	c := decoder([]byte{0, 0, 0, 0, 0, 0, 1, 0xe9})
	c.policy = remote.NewPolicy(nil)
	c.policy.SetGrants(remote.Grants{Copy: true})
	c.policy.EnableClipboard(true)
	d := remote.NewDisplay(nil)
	if err := c.readClipboard(d); err != nil || d.Clipboard() != "é" {
		t.Fatal("Latin-1", err)
	}
	if c.extendedMessage(d, clipCaps|textFormat, nil) == nil {
		t.Fatal("missing limits")
	}
	if c.extendedMessage(d, clipNotify|clipProvide, nil) == nil {
		t.Fatal("mixed actions")
	}
}
