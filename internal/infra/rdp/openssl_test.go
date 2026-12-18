//go:build desktopintegration || rdptls

package rdp

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

func TestOpenSSLTransport(t *testing.T) {
	api, err := loadLibrary(os.Getenv("BURROW_RDP_LIB"))
	if err != nil {
		t.Fatal(err)
	}
	// httptest provides an ephemeral server with a known RSA certificate.
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	identity := fixture.TLS.Certificates[0]
	config := &tls.Config{
		Certificates: []tls.Certificate{identity},
		MinVersion:   tls.VersionTLS10, MaxVersion: tls.VersionTLS10,
		CipherSuites: []uint16{tls.TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA},
	}
	for _, mode := range []string{"exact", "changed", "prompt", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			client, err := net.DialTimeout("tcp4", listener.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			raw, err := listener.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			deadline := time.Now().Add(5 * time.Second)
			client.SetDeadline(deadline)
			raw.SetDeadline(deadline)
			const message = "complete negotiation message"
			done := make(chan error, 1)
			go func() {
				defer raw.Close()
				server := tls.Server(raw, config)
				if err := server.Handshake(); err != nil {
					done <- err
					return
				}
				buf := make([]byte, 256)
				n, err := server.Read(buf)
				if err != nil {
					done <- err
					return
				}
				if string(buf[:n]) != message {
					done <- fmt.Errorf("expected one complete record, received %d bytes", n)
					return
				}
				_, err = server.Write([]byte("accepted"))
				done <- err
			}()
			pin := fmt.Sprintf("%x", sha256.Sum256(identity.Certificate[0]))
			opts := Options{Host: "fixture.invalid", Settings: profile.RDPOptions{LegacyTLS: true}}
			opts.Settings.CertificateSHA256 = pin
			if mode == "changed" {
				opts.Settings.CertificateSHA256 = strings.Repeat("00", 32)
			}
			verified := 0
			if mode == "prompt" {
				opts.Settings.CertificateSHA256 = ""
				opts.Verify = func(_ context.Context, fp string) error {
					verified++
					if fp != pin {
						return errors.New("wrong fingerprint")
					}
					return nil
				}
			}
			c := &Client{raw: client, api: api}
			_, err = c.upgradeTLS(t.Context(), opts)
			conn := c.conn
			defer c.Close()
			if mode == "changed" {
				c.Close()
				if !errcode.IsCode(err, "desktopCertificateChanged") {
					t.Fatal(err)
				}
				if <-done == nil {
					t.Fatal("data sent to unverified peer")
				}
				return
			}
			if mode == "prompt" && verified != 1 {
				t.Fatal("missing confirmation")
			}
			if err != nil {
				t.Fatal(err)
			}
			read := make(chan error, 1)
			go func() {
				buf := make([]byte, len("accepted"))
				_, err := io.ReadFull(conn, buf)
				if err == nil && string(buf) != "accepted" {
					err = errors.New("wrong response")
				}
				read <- err
			}()
			if mode == "cancel" {
				conn.Close()
				if err := <-read; !errors.Is(err, net.ErrClosed) {
					t.Fatal("read not canceled", err)
				}
				if <-done == nil {
					t.Fatal("unexpected application data")
				}
				return
			}
			if _, err := conn.Write([]byte(message)); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if err := <-read; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A reset immediately after ClientHello carries no TLS alert. It can lead to
// settings once, but it must never change policy or fetch a password.
type resetPeer struct{ net.Conn }

func (resetPeer) Write(p []byte) (int, error) { return len(p), nil }
func (resetPeer) Read([]byte) (int, error)    { return 0, connectionReset }

func TestOpenSSLReset(t *testing.T) {
	api, err := loadLibrary(os.Getenv("BURROW_RDP_LIB"))
	if err != nil {
		t.Fatal(err)
	}
	for _, legacy := range []bool{false, true} {
		a, b := net.Pipe()
		c := &Client{raw: resetPeer{a}, api: api}
		_, err := c.upgradeTLS(t.Context(), Options{Host: "fixture.invalid", Settings: profile.RDPOptions{LegacyTLS: legacy}})
		c.Close()
		b.Close()
		if !errors.Is(err, connectionReset) || errcode.IsCode(err, "rdpTLSReset") == legacy {
			t.Fatalf("legacy %t: %v", legacy, err)
		}
	}
}

// The legacy switch widens the range on a single connection. It must not
// lower the selected version on a modern host or leak to the next client.
func TestOpenSSLVersions(t *testing.T) {
	api, err := loadLibrary(os.Getenv("BURROW_RDP_LIB"))
	if err != nil {
		t.Fatal(err)
	}
	fixture := httptest.NewTLSServer(nil)
	defer fixture.Close()
	identity := fixture.TLS.Certificates[0]
	for _, tc := range []struct {
		version         uint16
		legacy, allowed bool
	}{
		{tls.VersionTLS13, true, true},
		{tls.VersionTLS12, false, true},
		{tls.VersionTLS11, true, true},
		{tls.VersionTLS11, false, false},
		{tls.VersionTLS10, true, true},
		{tls.VersionTLS10, false, false},
	} {
		t.Run(fmt.Sprintf("%s/legacy=%t", tls.VersionName(tc.version), tc.legacy), func(t *testing.T) {
			a, b := net.Pipe()
			deadline := time.Now().Add(5 * time.Second)
			a.SetDeadline(deadline)
			b.SetDeadline(deadline)
			c := &Client{api: api, raw: a}
			defer c.Close()
			done := make(chan error, 1)
			go func() {
				defer b.Close()
				server := tls.Server(b, &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tc.version, Certificates: []tls.Certificate{identity}, SessionTicketsDisabled: true})
				err := server.Handshake()
				if err == nil && server.ConnectionState().ServerName != "fixture.invalid" {
					err = errors.New("missing SNI")
				}
				done <- err
			}()
			opts := Options{Host: "fixture.invalid", Settings: profile.RDPOptions{LegacyTLS: tc.legacy}}
			opts.Settings.CertificateSHA256 = fmt.Sprintf("%x", sha256.Sum256(identity.Certificate[0]))
			_, err := c.upgradeTLS(t.Context(), opts)
			if !tc.allowed {
				if !errcode.IsCode(handshakeError(err, false), "rdpLegacyTLSRequired") {
					t.Fatal("expected legacy guidance", err)
				}
				c.Close()
				if <-done == nil {
					t.Fatal("unexpected handshake")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if got := c.conn.(*opensslConn).version; got != tc.version {
				t.Fatal("unexpected version", got)
			}
		})
	}
}
