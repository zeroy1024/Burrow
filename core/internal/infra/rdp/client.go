package rdp

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

type Options struct {
	Host, User    string
	Width, Height int
	Settings      profile.RDPOptions
	Password      func(context.Context) (string, error)
	Verify        remote.Verify
	VerifyChain   func(context.Context, []byte) error
	PeerReset     func(context.Context) bool
	Policy        *remote.Policy
}

type Client struct {
	frames                     frameBatch
	displayCheck               *time.Timer
	logonSeen, awaitingDesktop bool
	canRefresh                 atomic.Bool
	redrawErr                  error

	deferred            [][]byte
	deferredBytes       int
	raw, conn           net.Conn
	reader              *bufio.Reader
	api                 *library
	mu                  sync.Mutex
	handle              uintptr
	policy              *remote.Policy
	state, capabilities uint32
	buttons             byte
	x, y                uint16
	held                map[uint32]remote.Input
	once                sync.Once
	activating          chan struct{}
	forceScan           bool
	scanOnly            atomic.Bool
}

var le = binary.LittleEndian

func Open(ctx context.Context, conn net.Conn, o Options) (*Client, error) {
	api, err := installed()
	if err != nil {
		conn.Close()
		return nil, err
	}
	return api.open(ctx, conn, o)
}

func appendField(b []byte, value string) []byte {
	return append(le.AppendUint16(b, uint16(len(value))), value...)
}

func (a *library) open(ctx context.Context, conn net.Conn, o Options) (*Client, error) {
	setup, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	c := &Client{api: a, conn: conn, raw: conn, policy: o.Policy, forceScan: o.Settings.PhysicalKeyboard, held: map[uint32]remote.Input{}}
	stop := context.AfterFunc(setup, func() { conn.Close() })
	err := c.connect(setup, o)
	if !stop() || setup.Err() != nil {
		err = setup.Err()
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) connect(ctx context.Context, o Options) error {
	if !remote.ValidSize(o.Width, o.Height) || o.Width < 320 || o.Height < 200 || !o.Settings.Valid() || len(o.User) > 4096 || len(o.Host) > 4096 || len(o.Settings.Domain) > 255 || o.User == "" || o.Host == "" || o.Password == nil || o.Policy == nil {
		return errcode.New("remoteInvalidOptions")
	}
	dpi := o.Settings.DPI
	if dpi == 0 {
		dpi = 100
	}
	if dpi < 100 || dpi > 200 {
		return errcode.New("remoteInvalidOptions")
	}
	flags := uint16(0)
	switch o.Settings.Security {
	case "tls":
		flags = 1
	case "", "nla":
	default:
		return errcode.New("rdpSecurity")
	}
	if c.policy.AllowsClipboard(false, "") {
		flags |= 2
	}
	if !o.Settings.ReadOnly && c.policy.AllowsClipboard(true, "") {
		flags |= 4
	}
	b := le.AppendUint16(nil, uint16(o.Width))
	b = le.AppendUint16(b, uint16(o.Height))
	b = le.AppendUint16(b, uint16(dpi))
	b = appendField(le.AppendUint16(b, flags), o.Host)
	c.handle = c.api.create(&b[0], uintptr(len(b)))
	if c.handle == 0 {
		return errcode.New("remoteInvalidOptions")
	}
	secure := false
	// NTLM CredSSP receives the challenge, then the server's public key
	// binding. A subsequent read may already be part of RDP activation.
	const (
		noNLA = iota
		awaitChallenge
		awaitBinding
	)
	nlaReply := noNLA
	for range 1024 {
		if err := ctx.Err(); err != nil {
			return err
		}
		var result reply
		var err error
		switch c.state {
		case advance:
			result, err = c.invoke(step, nil)
		case receive:
			var packet []byte
			packet, err = c.readPacket(c.conn)
			if err != nil && nlaReply != noNLA && remoteAlert(err, alertInternalError) {
				if nlaReply == awaitChallenge && len(packet) == 0 {
					return errcode.Wrap("rdpNLAStart", err)
				}
				return errcode.Wrap("rdpNLAInterrupted", err)
			}
			if err == nil {
				result, err = c.invoke(step, packet)
				if nlaReply == awaitChallenge {
					nlaReply = awaitBinding
				} else {
					nlaReply = noNLA
				}
			}
		case upgrade:
			if secure {
				return errcode.New("rdpSecurity")
			}
			result, err = c.upgrade(ctx, o)
			if o.Settings.Security != "tls" && result.state == receive {
				nlaReply = awaitChallenge
			}
			secure = true
		case active:
			if !secure {
				return errcode.New("rdpSecurity")
			}
			c.scanOnly.Store(c.forceScan || c.capabilities&1 == 0)
			c.canRefresh.Store(c.capabilities&8 != 0)
			c.reader = bufio.NewReaderSize(c.conn, 64<<10)
			return nil
		default:
			return errcode.New("rdpLogin")
		}
		if err != nil {
			return err
		}
		c.state, c.capabilities = result.state, result.capabilities
	}
	return errcode.New("rdpProtocol")
}

// CredSSP binds its exchange to the BIT STRING of SubjectPublicKeyInfo,
// without the algorithm identifier or DER wrapper.
func publicKey(cert *x509.Certificate) ([]byte, error) {
	var spki struct {
		Algorithm pkix.AlgorithmIdentifier
		Key       asn1.BitString
	}
	rest, err := asn1.Unmarshal(cert.RawSubjectPublicKeyInfo, &spki)
	if err != nil || len(rest) != 0 || spki.Key.BitLength == 0 || spki.Key.BitLength%8 != 0 {
		return nil, errcode.New("desktopCertificate")
	}
	return spki.Key.Bytes, nil
}

const (
	alertProtocolVersion tls.AlertError = 70
	alertInternalError   tls.AlertError = 80
)

// Keep the protocol alert distinct from socket errors and local failures.
func remoteAlert(err error, alert tls.AlertError) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "remote error" && op.Err != nil && op.Err.Error() == alert.Error()
}

func handshakeError(err error, legacy bool) error {

	if !legacy && (remoteAlert(err, alertProtocolVersion) ||
		errors.Is(err, errLegacyHandshake)) {
		return errcode.Wrap("rdpLegacyTLSRequired", err)
	}
	if remoteAlert(err, alertInternalError) {
		return errcode.Wrap("rdpTLSHandshake", err)
	}
	return err
}

func (c *Client) upgrade(ctx context.Context, o Options) (reply, error) {
	cert, err := c.upgradeTLS(ctx, o)
	if err != nil {
		return reply{}, handshakeError(err, o.Settings.LegacyTLS)
	}
	key, err := publicKey(cert)
	if err != nil {
		return reply{}, err
	}
	user, domain := o.User, o.Settings.Domain
	if left, right, ok := strings.Cut(user, "\\"); ok && domain == "" {
		domain, user = left, right
	}
	if user == "" || len(domain) > 255 {
		return reply{}, errcode.New("remoteInvalidOptions")
	}
	password, err := o.Password(ctx)
	if err != nil {
		return reply{}, err
	}
	if !utf8.ValidString(password) || len(password) > 65535 || strings.ContainsAny(password, "\x00\r\n") {
		return reply{}, errcode.New("remoteInvalidOptions")
	}
	data := make([]byte, 0, len(user)+len(domain)+len(password)+len(key)+6)
	data = appendField(appendField(appendField(data, user), domain), password)
	data = append(data, key...)
	defer clear(data)
	return c.invoke(tlsReady, data)
}

// Ask the current sequence for the exact length. Read no further before TLS,
// and never consume part of a subsequent CredSSP or RDP packet.
func (c *Client) readPacket(r io.Reader) ([]byte, error) {
	var prefix [32]byte
	b := prefix[:0]
	for {
		q, err := c.invoke(hint, b)
		if err != nil {
			return nil, err
		}
		n := int(q.need)
		if n == len(b) && n != 0 {
			return b, nil
		}
		if n <= len(b) || n > 1<<20 {
			return nil, errcode.New("rdpProtocol")
		}
		start := len(b)
		if n > cap(b) {
			data := make([]byte, n)
			copy(data, b)
			b = data
		} else {
			b = b[:n]
		}
		if read, err := io.ReadFull(r, b[start:]); err != nil {
			return b[:start+read], err
		}
		if n > len(prefix) {
			return b, nil
		}
	}
}

func (c *Client) write(b []byte) error {
	timer := time.AfterFunc(15*time.Second, func() { c.raw.Close() })
	defer timer.Stop()
	n, err := c.conn.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

func (c *Client) Close() error {
	c.once.Do(func() {
		// Disconnect the transport, never request a Windows logoff.
		c.raw.Close()
		c.mu.Lock()
		defer c.mu.Unlock()
		c.resumeInput()
		c.frames.cancel()
		c.cancelDisplayCheck()
		if c.handle != 0 {
			c.api.free(c.handle)
			c.handle = 0
		}
	})
	return nil
}

// The active channel uses TPKT or Fast-Path framing. Read outside the native
// handle lock so the input worker can send while the server is idle.
func readFrame(r *bufio.Reader, buf []byte) ([]byte, error) {
	h, err := r.Peek(2)
	if err != nil {
		return nil, err
	}
	var n int
	switch h[0] & 3 {
	case 3:
		h, err = r.Peek(4)
		if err != nil {
			return nil, err
		}
		n = int(binary.BigEndian.Uint16(h[2:]))
		if h[0] != 3 || h[1] != 0 || n < 7 {
			return nil, errcode.New("rdpProtocol")
		}
	case 0:
		n = int(h[1])
		if n >= 128 {
			h, err = r.Peek(3)
			if err != nil {
				return nil, err
			}
			n = int(binary.BigEndian.Uint16(h[1:]) & 0x7fff)
		}
		if n <= len(h) {
			return nil, errcode.New("rdpProtocol")
		}
	default:
		return nil, errcode.New("rdpProtocol")
	}
	if cap(buf) < n {
		buf = make([]byte, n)
	}
	_, err = io.ReadFull(r, buf[:n])
	return buf[:n], err
}

func (c *Client) Receive(ctx context.Context, d *remote.Display) error {
	c.mu.Lock()
	c.armDisplayCheck()
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.cancelDisplayCheck()
		c.mu.Unlock()
	}()
	buf := make([]byte, 65535)
	for ctx.Err() == nil {
		b, err := readFrame(c.reader, buf)
		if err != nil {
			c.mu.Lock()
			cause := c.redrawErr
			c.mu.Unlock()
			if cause != nil {
				return cause
			}
			return err
		}
		if err = c.consume(b, d); err != nil {
			return err
		}
	}
	return ctx.Err()
}
func (c *Client) deferFrame(b []byte) error {
	if len(b) == 0 || len(c.deferred) >= 256 || c.deferredBytes+len(b) > 8<<20 {
		return errcode.New("rdpProtocol")
	}
	c.deferred = append(c.deferred, append([]byte(nil), b...))
	c.deferredBytes += len(b)
	return nil
}

func (c *Client) consume(b []byte, d *remote.Display) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	// xrdp can interleave Fast-Path pointer/bitmap updates with the
	// X.224 activation exchange. Replay them against the newly sized image.
	if c.state == receive && len(b) > 0 && b[0]&3 == 0 {
		return c.deferFrame(b)
	}
	for range 512 {
		r, err := c.invoke(step, b)
		if err != nil {
			return err
		}
		if r.graphics&frameDefer != 0 {
			if c.state != receive || r.state != receive {
				return errcode.New("rdpProtocol")
			}
			return c.deferFrame(b)
		}
		previous := c.state
		c.state, c.capabilities = r.state, r.capabilities
		if previous != active && r.state == active {
			c.logonSeen, c.awaitingDesktop = false, false
			c.armDisplayCheck()
		} else if r.state != active {
			c.cancelDisplayCheck()
		}
		if err = c.output(d, r); err != nil {
			return err
		}
		switch r.state {
		case advance:
			b = nil
		case receive:
			if c.activating == nil {
				c.activating = make(chan struct{})
			}
			return nil
		case active:
			c.scanOnly.Store(c.forceScan || c.capabilities&1 == 0)
			c.canRefresh.Store(c.capabilities&8 != 0)
			c.resumeInput()
			if len(c.deferred) == 0 {
				return nil
			}
			b = c.deferred[0]
			c.deferred[0] = nil
			c.deferred = c.deferred[1:]
			c.deferredBytes -= len(b)
		case ended:
			return io.EOF
		default:
			return errcode.New("rdpProtocol")
		}
	}
	return errcode.New("rdpProtocol")
}
