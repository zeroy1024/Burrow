package vnc

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"image"
	"image/color"
	"io"
	"net"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/remote"
)

func TestRFBVersionsAndSecuritySelection(t *testing.T) {
	for _, minor := range []int{3, 7, 8} {
		t.Run(fmt.Sprint(minor), func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				c, err := Open(ctx, client, Options{Settings: profile.VNCOptions{Security: "none"}, Policy: remote.NewPolicy(nil)})
				if c != nil {
					c.Close()
				}
				done <- err
			}()
			banner := fmt.Sprintf("RFB 003.%03d\n", minor)
			io.WriteString(server, banner)
			if reply, err := read(server, len(banner)); err != nil || string(reply) != banner {
				t.Fatal(err, string(reply))
			}
			if minor == 3 {
				server.Write([]byte{0, 0, 0, 1})
			} else {
				server.Write([]byte{2, 2, 1})
				if choice, err := read(server, 1); err != nil || choice[0] != 1 {
					t.Fatal(err)
				}
			}
			if minor == 8 {
				server.Write(make([]byte, 4))
			}
			if share, err := read(server, 1); err != nil || share[0] != 1 {
				t.Fatal(err)
			}
			server.Write(append([]byte{0, 16, 0, 16}, make([]byte, 20)...))
			data, err := io.ReadAll(server)
			if err != nil || len(data) < 34 || data[4] != 32 || data[len(data)-10] != 3 {
				t.Fatal("format or request", err, len(data))
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestVNCNoDowngradeOrEarlyCredentials(t *testing.T) {
	for _, sec := range []string{"password", "x509-vnc", "x509-plain"} {
		client, server := net.Pipe()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		go func() {
			defer server.Close()
			io.WriteString(server, "RFB 003.008\n")
			read(server, 12)
			server.Write([]byte{1, 1})
		}()
		asked := false
		_, err := Open(ctx, client, Options{Settings: profile.VNCOptions{Security: sec}, Password: func(context.Context) (string, error) { asked = true; return "", nil }})
		cancel()
		if err != errSecurity || asked {
			t.Fatal(sec, err, asked)
		}
	}
	if err := new(Client).vncAuth("ninebytes"); err == nil {
		t.Fatal("silently truncated password")
	}
}
func TestVNCHandshakeCancellation(t *testing.T) {
	client, server := net.Pipe()
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Open(ctx, client, Options{}); err != context.Canceled {
		t.Fatal(err)
	}
}
func decoder(b []byte) *Client {
	return &Client{reader: bufio.NewReader(bytes.NewReader(b)), canvas: image.NewRGBA(image.Rect(0, 0, 2, 1))}
}
func TestRectangleDecoders(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bytes  []byte
		decode func(*Client, image.Rectangle) error
		right  color.RGBA
	}{
		{"raw", []byte{30, 20, 10, 0, 60, 50, 40, 0}, (*Client).raw, color.RGBA{40, 50, 60, 255}},
		{"hextile", []byte{14, 30, 20, 10, 0, 60, 50, 40, 0, 1, 16, 0}, (*Client).hextile, color.RGBA{40, 50, 60, 255}},
		{"tight-solid", []byte{0x80, 10, 20, 30}, (*Client).tight, color.RGBA{10, 20, 30, 255}},
		{"tight-palette", []byte{0x40, 1, 1, 10, 20, 30, 40, 50, 60, 64}, (*Client).tight, color.RGBA{40, 50, 60, 255}},
		{"tight-gradient", []byte{0x40, 2, 10, 20, 30, 30, 30, 30}, (*Client).tight, color.RGBA{40, 50, 60, 255}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := decoder(tc.bytes)
			if err := tc.decode(c, c.canvas.Rect); err != nil {
				t.Fatal(err)
			}
			if c.canvas.RGBAAt(0, 0) != (color.RGBA{10, 20, 30, 255}) || c.canvas.RGBAAt(1, 0) != tc.right {
				t.Fatal(c.canvas.Pix)
			}
			for i := range len(tc.bytes) {
				c = decoder(tc.bytes[:i])
				if tc.decode(c, c.canvas.Rect) == nil {
					t.Fatalf("accepted truncated at %d", i)
				}
			}
		})
	}
}
func TestZrleContinuousStream(t *testing.T) {
	var data bytes.Buffer
	out := zlib.NewWriter(&data)
	c := decoder(nil)
	defer c.zlib[4].reset()
	for i := range 10 {
		out.Write([]byte{1, 30, 20, byte(i)})
		out.Flush()
		b := be.AppendUint32(nil, uint32(data.Len()))
		c.reader.Reset(bytes.NewReader(append(b, data.Bytes()...)))
		data.Reset()
		if err := c.zrle(c.canvas.Rect); err != nil {
			t.Fatal(err)
		}
		if c.canvas.RGBAAt(1, 0) != (color.RGBA{byte(i), 20, 30, 255}) {
			t.Fatal(c.canvas.Pix)
		}
	}
	out.Close()
}
func TestMalformedUpdatesRejected(t *testing.T) {
	for _, tc := range []struct {
		encoding int32
		payload  []byte
	}{
		{1, []byte{0, 1, 0, 0}}, {5, []byte{14, 1, 1, 1, 0, 2, 2, 2, 0, 1, 16, 16}}, {7, []byte{0x90, 1, 0}},
		{16, []byte{127, 255, 255, 255}}, {13, nil},
	} {
		frame := []byte{0, 0, 1, 0, 0, 0, 0, 0, 2, 0, 1}
		frame = be.AppendUint32(frame, uint32(tc.encoding))
		c := decoder(append(frame, tc.payload...))
		if err := c.update(remote.NewDisplay(nil)); err == nil {
			t.Fatal(tc.encoding)
		}
	}
	for _, b := range [][]byte{{17}, {129}, {128, 0, 1, 2, 255}, {3, 0, 0, 0, 1, 1, 1, 2, 2, 2, 0xff}} {
		c := decoder(b)
		if err := c.zrleTile(c.reader, c.canvas.Rect); err == nil {
			t.Fatal(b)
		}
	}
}

// Decode into an offset tile so every codec must honor both the origin and
// the bounds of a damage rectangle, even on a truncated input.
func FuzzTile(f *testing.F) {
	f.Add(byte(0), []byte{2, 1, 2, 3, 0})
	f.Add(byte(1), []byte{0x80, 1, 2, 3})
	f.Add(byte(2), []byte{1, 1, 2, 3})
	f.Add(byte(2), []byte{128, 1, 2, 3, 14})
	f.Fuzz(func(t *testing.T, codec byte, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		c := decoder(data)
		c.canvas = image.NewRGBA(image.Rect(0, 0, 8, 6))
		tile := image.Rect(2, 1, 7, 4)
		var err error
		switch codec % 3 {
		case 0:
			err = c.hextile(tile)
		case 1:
			err = c.tight(tile)
		case 2:
			err = c.zrleTile(c.reader, tile)
		}
		for i := range c.zlib {
			c.zlib[i].reset()
		}
		for y := range c.canvas.Rect.Dy() {
			for x := range c.canvas.Rect.Dx() {
				pixel := c.canvas.RGBAAt(x, y)
				if !image.Pt(x, y).In(tile) {
					if pixel != (color.RGBA{}) {
						t.Fatal("wrote outside update", x, y)
					}
				} else if err == nil && pixel.A != 255 {
					t.Fatal("incomplete update", x, y)
				}
			}
		}
	})
}

func TestCompressedStreamCompactsOversizedBufferWithoutBreakingZlib(t *testing.T) {
	var wire bytes.Buffer
	zw := zlib.NewWriter(&wire)

	// First chunk: large incompressible payload so the stream buffer grows past maxIdleCompressedCap.
	large := make([]byte, 512<<10)
	state := uint64(0x9e3779b97f4a7c15)
	for i := range large {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		large[i] = byte(state)
	}
	if _, err := zw.Write(large); err != nil {
		t.Fatal(err)
	}
	if err := zw.Flush(); err != nil {
		t.Fatal(err)
	}
	chunk1 := append([]byte(nil), wire.Bytes()...)
	if len(chunk1) <= maxIdleCompressedCap {
		t.Fatalf("test setup expected chunk1 > %d bytes, got %d", maxIdleCompressedCap, len(chunk1))
	}
	wire.Reset()

	// Second chunk: reuses the SAME ongoing zlib dictionary after compaction.
	small := []byte("follow-up small frame after 4K downsize")
	if _, err := zw.Write(small); err != nil {
		t.Fatal(err)
	}
	if err := zw.Flush(); err != nil {
		t.Fatal(err)
	}
	chunk2 := append([]byte(nil), wire.Bytes()...)

	var cs compressedStream
	defer cs.reset()

	r, err := cs.append(bytes.NewReader(chunk1), len(chunk1))
	if err != nil {
		t.Fatal(err)
	}
	got1 := make([]byte, len(large))
	if _, err := io.ReadFull(r, got1); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got1, large) {
		t.Fatal("first decoded chunk mismatch")
	}
	if cs.data.Cap() <= maxIdleCompressedCap {
		t.Fatalf("expected pre-compact capacity > %d, got %d", maxIdleCompressedCap, cs.data.Cap())
	}
	cs.compact()
	if cs.data.Cap() > maxIdleCompressedCap {
		t.Fatalf("expected compacted capacity <= %d, got %d", maxIdleCompressedCap, cs.data.Cap())
	}

	r, err = cs.append(bytes.NewReader(chunk2), len(chunk2))
	if err != nil {
		t.Fatal(err)
	}
	got2 := make([]byte, len(small))
	if _, err := io.ReadFull(r, got2); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got2, small) {
		t.Fatalf("second decoded chunk = %q, want %q", got2, small)
	}
}
