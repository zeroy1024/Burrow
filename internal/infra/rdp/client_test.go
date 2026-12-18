package rdp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"image"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"unicode/utf16"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
)

func TestRDPHandshakeGuidance(t *testing.T) {
	for _, cause := range []error{
		errLegacyHandshake,
		&net.OpError{Op: "remote error", Err: tls.AlertError(70)},
	} {
		if err := handshakeError(cause, false); !errcode.IsCode(err, "rdpLegacyTLSRequired") || !errors.Is(err, cause) {
			t.Fatal("missing host settings guidance", err)
		}
		if err := handshakeError(cause, true); err != cause {
			t.Fatal("already enabled", err)
		}
	}
	for _, cause := range []error{
		errors.New("tls: server selected unsupported protocol version 300"),
		errors.New("tls: server selected unsupported protocol version 303"),
		&net.OpError{Op: "local error", Err: tls.AlertError(70)},
		&net.OpError{Op: "remote error", Err: tls.AlertError(40)},
		errcode.New("desktopCertificateChanged"), context.Canceled, io.EOF,
	} {
		if err := handshakeError(cause, false); err != cause {
			t.Fatal("unrelated failure suggested weaker TLS", err)
		}
	}
	internal := &net.OpError{Op: "remote error", Err: tls.AlertError(80)}
	if err := handshakeError(internal, false); !errcode.IsCode(err, "rdpTLSHandshake") || !errors.Is(err, internal) {
		t.Fatal("internal alert misclassified", err)
	}
}

func TestNoImplicitLibrarySearch(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"", "burrow_rdp.dylib", "../burrow_rdp.so", filepath.Join(exe, "missing.dll")} {
		if lib, err := loadLibrary(p); lib != nil || err == nil {
			t.Fatal("accepted library", p)
		}
	}
}

func TestCredSSPPublicKey(t *testing.T) {
	key, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	got, err := publicKey(&x509.Certificate{RawSubjectPublicKeyInfo: raw})
	if err != nil || !bytes.Equal(got, key) {
		t.Fatal("wrong CredSSP binding", err)
	}
	for _, bad := range [][]byte{nil, raw[1:], append(raw, 0)} {
		if _, err := publicKey(&x509.Certificate{RawSubjectPublicKeyInfo: bad}); err == nil {
			t.Fatal("malformed SPKI accepted")
		}
	}
}

func TestFragmentedFrames(t *testing.T) {
	packets := [][]byte{{3, 0, 0, 7, 2, 0xf0, 0x80}, {0, 4, 0, 0}, append([]byte{0, 0x80, 131}, make([]byte, 128)...)}
	r := bufio.NewReader(iotest.OneByteReader(bytes.NewReader(bytes.Join(packets, nil))))
	var buf []byte
	for _, want := range packets {
		var err error
		buf, err = readFrame(r, buf)
		if err != nil || !bytes.Equal(buf, want) {
			t.Fatal(err, buf)
		}
	}
	if _, err := readFrame(r, buf); !errors.Is(err, io.EOF) {
		t.Fatal("trailing data", err)
	}
	for _, bad := range [][]byte{{1, 3}, {0, 2}, {3, 1, 0, 7}, {7, 0, 0, 7}, {3, 0, 0, 6}, {3, 0, 0, 7, 1}, {0, 128}, {0, 128, 3}, {0, 127, 1, 1}} {
		if _, err := readFrame(bufio.NewReader(bytes.NewReader(bad)), nil); err == nil {
			t.Fatal("malformed packet accepted", bad)
		}
	}
}

func TestNegotiationDoesNotReadTLSBytes(t *testing.T) {
	client := Client{handle: 1, api: &library{call: func(handle uintptr, op uint32, _ *byte, n uintptr, r *reply) int32 {
		if handle != 1 || op != hint {
			t.Fatal("wrong ABI operation")
		}
		if n < 4 {
			r.need = uint32(n) + 1
		} else {
			r.need = 68
		}
		return 0
	}}}
	in := bytes.NewBuffer(make([]byte, 68))
	in.WriteString("next")
	packet, err := client.readPacket(iotest.OneByteReader(in))
	if err != nil || len(packet) != 68 || in.String() != "next" {
		t.Fatal(len(packet), in.Len(), err)
	}
	for _, n := range []uint32{0, (1 << 20) + 1} {
		client.api.call = func(_ uintptr, _ uint32, _ *byte, _ uintptr, r *reply) int32 { r.need = n; return 0 }
		if _, err = client.readPacket(in); err == nil || in.Len() != 4 {
			t.Fatal("bad length accepted", n)
		}
	}
}

func TestRDPInputEncoding(t *testing.T) {
	data := appendKey(nil, remote.Input{Kind: remote.Key, Scan: 0xe01d, Down: true})
	data = appendKey(data, remote.Input{Kind: remote.Key, Keysym: 0x01004e2d})
	data = appendKey(data, remote.Input{Kind: remote.Key, Keysym: 0x0101f4ac, Down: true})
	if len(data) != 32 || data[0] != 1 || data[1] != 1 || le.Uint16(data[2:]) != 0xe01d || data[8] != 2 || data[9] != 0 || le.Uint16(data[10:]) != 0x4e2d {
		t.Fatal("wrong key encoding", data)
	}
	if r := utf16.DecodeRune(rune(le.Uint16(data[18:])), rune(le.Uint16(data[26:]))); r != 0x1f4ac {
		t.Fatal("bad surrogate pair", r)
	}
	for _, sym := range []uint32{0x0100d800, 0x01110000, 0x1f} {
		if len(appendKey(nil, remote.Input{Keysym: sym})) != 0 {
			t.Fatal("bad symbol accepted", sym)
		}
	}
	c := Client{x: 100, y: 200}
	for _, v := range []struct {
		buttons byte
		flags   uint16
		wheel   int8
	}{{0, 0x800, 0}, {1, 0x9000, 0}, {0, 0x1000, 0}, {2, 0xc000, 0}, {0, 0x4000, 0}, {4, 0xa000, 0}, {0, 0x2000, 0}, {16, 0x200, -120}, {64, 0x400, 120}} {
		packet := c.mouse(nil, v.buttons)
		if len(packet) != 8 || packet[0] != 3 || int8(packet[1]) != v.wheel || le.Uint16(packet[2:]) != 100 || le.Uint16(packet[4:]) != 200 || le.Uint16(packet[6:]) != v.flags {
			t.Fatal(v.buttons, packet)
		}
	}
}

func TestResizeWaitForReactivation(t *testing.T) {
	for _, outcome := range []string{"active", "cancel", "timeout"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var calls []uint32
				c := Client{handle: 1, policy: remote.NewPolicy(nil), activating: make(chan struct{}), held: map[uint32]remote.Input{},
					api: &library{call: func(_ uintptr, op uint32, _ *byte, _ uintptr, _ *reply) int32 {
						calls = append(calls, op)
						return 0
					}}}
				done := make(chan error, 1)
				go func() { done <- c.Send(ctx, remote.Input{Kind: remote.Key, Scan: 0x1d, Down: true}) }()
				synctest.Wait()
				if len(done) != 0 || len(calls) != 0 || len(c.held) != 0 {
					t.Fatal("key sent during reactivation")
				}
				switch outcome {
				case "active":
					c.mu.Lock()
					c.resumeInput()
					c.mu.Unlock()
				case "cancel":
					cancel()
				}
				err := <-done
				if outcome == "active" {
					if err != nil || len(calls) != 1 || calls[0] != input || len(c.held) != 1 {
						t.Fatal("key lost after resize", err, calls)
					}
				} else if err == nil || len(calls) != 0 || len(c.held) != 0 || (outcome == "cancel" && !errors.Is(err, context.Canceled)) {
					t.Fatal("input escaped canceled resize", err, calls)
				}
			})
		})
	}
}

func TestNativeFrameOwnershipAndLimits(t *testing.T) {
	d := remote.NewDisplay(nil)
	p := remote.NewPolicy(nil)
	p.SetGrants(remote.Grants{Copy: true})
	p.EnableClipboard(true)
	buf := []byte{0x23, 0x45, 0x67, 0xff, 0, 0, 0, 255}
	cur := []byte{255, 0, 0, 128}
	clip := []byte("clipboard")
	r := reply{width: 2, height: 1, right: 2, bottom: 1, pixels: &buf[0], pointer: 3, cursor: &cur[0], cw: 1, ch: 1, clipboard: &clip[0], clipLen: uintptr(len(clip))}
	if err := r.present(d, p); err != nil {
		t.Fatal(err)
	}
	clear(buf)
	clear(cur)
	clear(clip)
	cursor := d.Present(func(img *image.RGBA) {
		if img.RGBAAt(0, 0).R != 0x23 {
			t.Fatal("borrowed pixels retained")
		}
	})
	if cursor == nil || cursor.Pixels.RGBAAt(0, 0).R != 128 || d.Clipboard() != "clipboard" {
		t.Fatal("borrowed data retained")
	}
	for _, bad := range []reply{{right: 2, width: 1, height: 1, bottom: 1, pixels: &buf[0]}, {pointer: 3, cw: 513, ch: 1, cursor: &cur[0]}, {pointer: 3, cw: 1, ch: 1, hx: 1, cursor: &cur[0]}, {right: 1, bottom: 1, width: 1, height: 1}} {
		if err := bad.present(d, p); err == nil {
			t.Fatal("accepted invalid native bounds")
		}
	}
}

func FuzzReadFrame(f *testing.F) {
	f.Add([]byte{3, 0, 0, 7, 2, 0xf0, 0x80})
	f.Add([]byte{0, 4, 1, 2})
	f.Fuzz(func(t *testing.T, b []byte) {
		r := bufio.NewReader(bytes.NewReader(b))
		v, err := readFrame(r, nil)
		if err == nil && (len(v) > 65535 || len(v) < 3 || !bytes.HasPrefix(b, v)) {
			t.Fatal("framing")
		}
	})
}
