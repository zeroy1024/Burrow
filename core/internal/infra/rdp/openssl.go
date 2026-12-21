package rdp

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"unsafe"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

// Keep in sync with native/rdp/src/transport.c. OpenSSL only sees memory
// BIOs: the existing dialer, gateways and deadlines still own the socket.
const (
	tlsCreate = iota
	tlsHandshake
	tlsRead
	tlsWrite
	tlsFeed
	tlsDrain
	tlsChain
	tlsVersion
	tlsDetail
	tlsFree
	tlsServerName
)

type opensslConn struct {
	net.Conn
	api        *library
	mu, readMu sync.Mutex
	handle     uintptr
	version    uint16
	in, out    [32 << 10]byte
	readErr    error
	received   bool
}

func (s *opensslConn) op(code int32, b []byte) int {
	return int(s.api.tls(s.handle, code, unsafe.SliceData(b), int32(len(b))))
}

func (s *opensslConn) failure(code int) error {
	var b [512]byte
	n := s.op(tlsDetail, b[:])
	if n <= 0 || n >= len(b) {
		return errors.New("OpenSSL transport error")
	}
	return transportError(code, string(b[:n]))
}

func (s *opensslConn) flush() error {
	for {
		n := s.op(tlsDrain, s.out[:])
		if n == 0 {
			return nil
		}
		if n < 0 || n > len(s.out) {
			return io.ErrUnexpectedEOF
		}
		if m, err := s.Conn.Write(s.out[:n]); err != nil {
			return err
		} else if m != n {
			return io.ErrShortWrite
		}
	}
}

// Only the reader (or the initial handshake) consumes network input. Allow
// writes while the peer is idle. Close interrupts both via the raw socket.
func (s *opensslConn) fill() error {
	if s.readErr != nil {
		return s.readErr
	}
	s.mu.Unlock()
	n, err := s.Conn.Read(s.in[:])
	s.mu.Lock()
	if s.handle == 0 {
		return net.ErrClosed
	}
	s.readErr = err
	if n == 0 {
		if err != nil {
			return err
		}
		return io.ErrNoProgress
	}
	s.received = true
	if s.op(tlsFeed, s.in[:n]) != n {
		return io.ErrShortWrite
	}
	return nil
}

func (s *opensslConn) drive(code int32, b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.handle != 0 {
		n := s.op(code, b)
		if n < 0 && n != -2 && n != -3 {
			return 0, s.failure(n)
		}
		if err := s.flush(); err != nil {
			return 0, err
		}
		switch n {
		case -2:
			if code == tlsWrite {
				return 0, errors.New("unexpected TLS renegotiation")
			}
			if err := s.fill(); err != nil {
				return 0, err
			}
		case -3:
			continue
		case 0:
			return 0, io.EOF
		default:
			return n, nil
		}
	}
	return 0, net.ErrClosed
}

func (s *opensslConn) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()
	return s.drive(tlsRead, b)
}

func (s *opensslConn) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	return s.drive(tlsWrite, b)
}

func (s *opensslConn) Close() error {
	err := s.Conn.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handle != 0 {
		s.op(tlsFree, nil)
		s.handle = 0
	}
	return err
}

func (c *Client) upgradeTLS(ctx context.Context, o Options) (*x509.Certificate, error) {
	legacy := int32(0)
	if o.Settings.LegacyTLS {
		legacy = 1
	}
	s := &opensslConn{Conn: c.raw, api: c.api, handle: c.api.tls(0, tlsCreate, nil, legacy)}
	if s.handle == 0 {
		return nil, errcode.New("rdpTLSHandshake")
	}
	c.raw, c.conn = s, s
	host := strings.Trim(o.Host, "[]")
	if net.ParseIP(host) == nil && s.op(tlsServerName, append([]byte(host), 0)) != 1 {
		return nil, errcode.New("remoteInvalidOptions")
	}
	if _, err := s.drive(tlsHandshake, nil); err != nil {
		// Some older Schannel endpoints reset after ClientHello without an alert.
		// Offer the settings link but do not infer a version mismatch or retry.
		if !s.received && legacy == 0 && (errors.Is(err, connectionReset) || o.PeerReset != nil && o.PeerReset(ctx)) {
			return nil, errcode.Wrap("rdpTLSReset", err)
		}
		return nil, err
	}
	s.version = uint16(s.op(tlsVersion, nil))
	der := make([]byte, 128<<10)
	n := s.op(tlsChain, der)
	if n <= 0 || n > len(der) {
		return nil, errcode.New("desktopCertificate")
	}
	chain, err := x509.ParseCertificates(der[:n])
	if err != nil {
		return nil, errcode.Wrap("desktopCertificate", err)
	}
	opts := remote.TLSOptions{Host: o.Host, CertificateSHA256: o.Settings.CertificateSHA256, Verify: o.Verify}
	if o.VerifyChain != nil {
		err = o.VerifyChain(ctx, der[:n])
	} else {
		err = remote.VerifyPeer(ctx, opts, chain)
	}
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return chain[0], nil
}
