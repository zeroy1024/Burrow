// Package vnc implements an RFB client over an already established stream.
// See RFC 6143 and https://github.com/rfbproto/rfbproto for the extensions.
package vnc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/des"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"math/bits"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/profile"
	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

var (
	be          = binary.BigEndian
	errProtocol = remote.Error("vncProtocol")
	errBounds   = remote.Error("remoteInvalidSize")
	errSecurity = remote.Error("vncSecurity")
)

type Options struct {
	Notify      func()
	Host, User  string
	VerifyChain func(context.Context, []byte) error
	Password    func(context.Context) (string, error)
	Settings    profile.VNCOptions
	Policy      *remote.Policy
}

type Client struct {
	notify                func()
	clip                  clipboardState
	transport             net.Conn
	conn                  net.Conn
	reader                *bufio.Reader
	policy                *remote.Policy
	canvas                *image.RGBA
	screenMu              sync.Mutex
	screenID, screenFlags uint32
	resizable             bool
	zlib                  [5]compressedStream
	writeMu               sync.Mutex
	held                  map[uint32]bool
	x, y                  uint16
	buttons               byte
}

func Open(ctx context.Context, conn net.Conn, opts Options) (*Client, error) {
	// Do not buffer before the VeNCrypt switch: no byte from the TLS handshake
	// may be consumed by a plaintext reader.
	setup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(setup, func() { conn.Close() })
	if opts.Policy == nil {
		opts.Policy = remote.NewPolicy(nil)
	}
	c := &Client{notify: opts.Notify, conn: conn, transport: conn, policy: opts.Policy, held: map[uint32]bool{}}
	err := c.negotiate(setup, opts)
	if !stop() || setup.Err() != nil {
		err = setup.Err()
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	c.reader = bufio.NewReaderSize(c.conn, 64<<10)
	return c, nil
}

func read(r io.Reader, n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}

func (c *Client) write(b []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.writeLocked(b)
}
func (c *Client) writeLocked(b []byte) error {
	// SSH direct-tcpip channels need not implement deadlines. The session's
	// cancellation closes the transport as well.
	conn := c.conn
	timer := time.AfterFunc(15*time.Second, func() { conn.Close() })
	defer timer.Stop()
	n, err := conn.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}
func (c *Client) Close() error {
	err := c.transport.Close()
	c.writeMu.Lock()
	c.clip.offer = ""
	c.writeMu.Unlock()
	return err
}

func (c *Client) negotiate(ctx context.Context, o Options) error {
	banner, err := read(c.conn, 12)
	if err != nil {
		return err
	}
	if string(banner[:8]) != "RFB 003." || banner[11] != '\n' {
		return errProtocol
	}
	minor, err := strconv.Atoi(string(banner[8:11]))
	if err != nil || minor < 3 {
		return errProtocol
	}
	switch {
	case minor >= 8:
		minor = 8
	case minor >= 7:
		minor = 7
	default:
		minor = 3
	}
	if err = c.write([]byte(fmt.Sprintf("RFB 003.%03d\n", minor))); err != nil {
		return err
	}

	method := byte(2)
	switch o.Settings.Security {
	case "none":
		method = 1
	case "x509-vnc", "x509-plain":
		method = 19
	case "", "password":
	default:
		return errSecurity
	}
	if minor == 3 {
		b, err := read(c.conn, 4)
		if err != nil {
			return err
		}
		if be.Uint32(b) != uint32(method) {
			return errSecurity
		}
	} else {
		n, err := read(c.conn, 1)
		if err != nil {
			return err
		}
		types, err := read(c.conn, int(n[0]))
		if err != nil {
			return err
		}
		if !bytes.Contains(types, []byte{method}) {
			return errSecurity
		}
		if err = c.write([]byte{method}); err != nil {
			return err
		}
	}
	if method == 19 {
		if err = c.veNCrypt(ctx, o); err != nil {
			return err
		}
	}
	if method != 1 {
		if o.Password == nil {
			return errSecurity
		}
		password, err := o.Password(ctx)
		if err != nil {
			return err
		}
		if o.Settings.Security == "x509-plain" {
			if o.User == "" || len(o.User) > 4096 || len(password) > 65535 {
				return errSecurity
			}
			data := be.AppendUint32(nil, uint32(len(o.User)))
			data = be.AppendUint32(data, uint32(len(password)))
			data = append(data, o.User...)
			data = append(data, password...)
			err = c.write(data)
			clear(data)
		} else {
			err = c.vncAuth(password)
		}
		if err != nil {
			return err
		}
	}
	if minor >= 8 || method != 1 {
		result, err := read(c.conn, 4)
		if err != nil {
			return err
		}
		if be.Uint32(result) != 0 {
			return remote.Error("vncAuthFailed")
		}
	}
	if err = c.write([]byte{1}); err != nil {
		return err
	} // Always share an existing desktop.
	init, err := read(c.conn, 24)
	if err != nil {
		return err
	}
	width, height := int(be.Uint16(init)), int(be.Uint16(init[2:]))
	nameLen := be.Uint32(init[20:])
	if !remote.ValidSize(width, height) || nameLen > 1<<20 {
		return errBounds
	}
	if _, err = io.CopyN(io.Discard, c.conn, int64(nameLen)); err != nil {
		return err
	}
	c.canvas = image.NewRGBA(image.Rect(0, 0, width, height))
	// 32 bpp little-endian BGRX, depth 24.
	if err = c.write([]byte{0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 16, 8, 0, 0, 0, 0}); err != nil {
		return err
	}
	enc := []int32{1}
	switch o.Settings.Encoding {
	case "raw":
	case "hextile":
		enc = append(enc, 5)
	case "zrle":
		enc = append(enc, 16)
	case "tight":
		enc = append(enc, 7, -25)
	case "", "auto":
		enc = append(enc, 7, 16, 5, -25)
	default:
		return errProtocol
	}
	enc = append(enc, 0, -239, -223, -308, -224)
	if c.policy.AllowsClipboard(true, "") || c.policy.AllowsClipboard(false, "") {
		enc = append(enc, extendedClipboard)
	}
	b := be.AppendUint16([]byte{2, 0}, uint16(len(enc)))
	for _, e := range enc {
		b = be.AppendUint32(b, uint32(e))
	}
	if err = c.write(b); err != nil {
		return err
	}
	return c.request(false)
}

// RFB's legacy challenge-response uses an eight-byte key with reversed bits.
// Reject truncation so users cannot mistake a longer password for a stronger one.
func (c *Client) vncAuth(password string) error {
	if len(password) > 8 {
		return remote.Error("vncPasswordLength")
	}
	var key [8]byte
	for i := 0; i < len(password); i++ {
		key[i] = bits.Reverse8(password[i])
	}
	cipher, err := des.NewCipher(key[:])
	clear(key[:])
	if err != nil {
		return err
	}
	challenge, err := read(c.conn, 16)
	if err != nil {
		return err
	}
	defer clear(challenge)
	cipher.Encrypt(challenge[:8], challenge[:8])
	cipher.Encrypt(challenge[8:], challenge[8:])
	return c.write(challenge)
}

func (c *Client) veNCrypt(ctx context.Context, o Options) error {
	version, err := read(c.conn, 2)
	if err != nil {
		return err
	}
	if version[0] != 0 || version[1] < 2 {
		return errSecurity
	}
	if err = c.write([]byte{0, 2}); err != nil {
		return err
	}
	ack, err := read(c.conn, 1)
	if err != nil {
		return err
	}
	if ack[0] != 0 {
		return errSecurity
	}
	n, err := read(c.conn, 1)
	if err != nil {
		return err
	}
	types, err := read(c.conn, int(n[0])*4)
	if err != nil {
		return err
	}
	subtype := uint32(261)
	if o.Settings.Security == "x509-plain" {
		subtype = 262
	}
	found := false
	for i := 0; i < len(types); i += 4 {
		if be.Uint32(types[i:]) == subtype {
			found = true
		}
	}
	if !found {
		return errSecurity
	}
	if err = c.write(be.AppendUint32(nil, subtype)); err != nil {
		return err
	}
	accepted, err := read(c.conn, 1)
	if err != nil {
		return err
	}
	if accepted[0] != 1 {
		return errSecurity
	}
	secure, err := remote.UpgradeTLS(ctx, c.conn, o.Host, o.VerifyChain)
	if err != nil {
		return err
	}
	c.conn = secure
	return nil
}

func (c *Client) request(incremental bool) error {
	b := []byte{3, 0, 0, 0, 0, 0}
	if incremental {
		b[1] = 1
	}
	b = be.AppendUint16(b, uint16(c.canvas.Rect.Dx()))
	return c.write(be.AppendUint16(b, uint16(c.canvas.Rect.Dy())))
}

func (c *Client) Send(ctx context.Context, e remote.Input) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !c.policy.State().Active() {
		return nil
	}
	switch e.Kind {
	case remote.Key:
		if e.Keysym == 0 {
			return nil
		}
		if len(c.held) >= 256 && e.Down && !c.held[e.Keysym] {
			return errProtocol
		}
		b := []byte{4, 0, 0, 0}
		if e.Down {
			b[1] = 1
			c.held[e.Keysym] = true
		} else {
			delete(c.held, e.Keysym)
		}
		return c.writeLocked(be.AppendUint32(b, e.Keysym))
	case remote.Pointer:
		if e.X < 0 || e.Y < 0 || e.X > 65535 || e.Y > 65535 {
			return errBounds
		}
		c.x, c.y, c.buttons = uint16(e.X), uint16(e.Y), e.Buttons
		return c.writeLocked(be.AppendUint16(be.AppendUint16([]byte{5, e.Buttons}, c.x), c.y))
	case remote.Release:
		var b []byte
		for k := range c.held {
			b = be.AppendUint32(append(b, 4, 0, 0, 0), k)
		}
		clear(c.held)
		if c.buttons != 0 {
			b = be.AppendUint16(be.AppendUint16(append(b, 5, 0), c.x), c.y)
			c.buttons = 0
		}
		if len(b) > 0 {
			return c.writeLocked(b)
		}
	case remote.Clipboard:
		return c.sendClipboard(e.Text)
	case remote.Resize:
		c.screenMu.Lock()
		id, flags, enabled := c.screenID, c.screenFlags, c.resizable
		c.screenMu.Unlock()
		if !enabled || !remote.ValidSize(e.X, e.Y) {
			return nil
		}
		b := make([]byte, 24)
		b[0], b[6] = 251, 1
		be.PutUint16(b[2:], uint16(e.X))
		be.PutUint16(b[4:], uint16(e.Y))
		be.PutUint32(b[8:], id)
		copy(b[16:20], b[2:6])
		be.PutUint32(b[20:], flags)
		return c.writeLocked(b)
	}
	return nil
}

func (c *Client) Receive(ctx context.Context, d *remote.Display) error {
	defer func() {
		for i := range c.zlib {
			c.zlib[i].reset()
		}
	}()
	for ctx.Err() == nil {
		kind, err := c.reader.ReadByte()
		if err != nil {
			return err
		}
		switch kind {
		case 0:
			if err = c.update(d); err != nil {
				return err
			}
		case 1:
			header, err := read(c.reader, 5)
			if err != nil {
				return err
			}
			if _, err = io.CopyN(io.Discard, c.reader, 6*int64(be.Uint16(header[3:]))); err != nil {
				return err
			}
		case 2: // Bell
		case 3:
			if err = c.readClipboard(d); err != nil {
				return err
			}
		default:
			return errProtocol
		}
	}
	return ctx.Err()
}
