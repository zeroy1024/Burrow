package desktoptls

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

func certificate(t *testing.T, start, end time.Time) (tls.Certificate, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(23), NotBefore: start, NotAfter: end, DNSNames: []string{"fixture.invalid"}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	raw, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	fingerprint := sha256.Sum256(raw)
	return tls.Certificate{Certificate: [][]byte{raw}, PrivateKey: priv}, hex.EncodeToString(fingerprint[:])
}

func TestDesktopTLSVersions(t *testing.T) {
	cert, pin := certificate(t, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	for _, tc := range []struct {
		name   string
		max    uint16
		legacy bool
	}{
		{"default/1.0", tls.VersionTLS10, false},
		{"legacy/1.0", tls.VersionTLS10, true},
		{"default/1.1", tls.VersionTLS11, false},
		{"legacy/1.1", tls.VersionTLS11, true},
		{"default/1.2", tls.VersionTLS12, false},
		{"legacy/1.2", tls.VersionTLS12, true},
		{"default/1.3", tls.VersionTLS13, false},
		{"legacy/1.3", tls.VersionTLS13, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			raw, peer := net.Pipe()
			defer raw.Close()
			done := make(chan error, 1)
			go func() {
				defer peer.Close()
				server := tls.Server(peer, &tls.Config{
					Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS10, MaxVersion: tc.max,
				})
				done <- server.HandshakeContext(ctx)
			}()
			c, err := Upgrade(ctx, raw, Options{Host: "fixture.invalid", CertificateSHA256: pin, LegacyTLS: tc.legacy})
			raw.Close()
			serverErr := <-done
			if !tc.legacy && tc.max < tls.VersionTLS12 {
				if c != nil || err == nil || serverErr == nil || ctx.Err() != nil {
					t.Fatal("expected immediate protocol rejection", err, serverErr)
				}
				return
			}
			if err != nil || serverErr != nil || c.ConnectionState().Version != tc.max {
				t.Fatal("expected highest mutually supported version", err, serverErr)
			}
		})
	}
}

func TestDesktopCertificatePolicy(t *testing.T) {
	for _, tc := range []string{"untrusted", "ask", "decline", "pin", "changed", "future", "expired", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			start, end := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
			if tc == "future" {
				start = time.Now().Add(time.Minute)
			}
			if tc == "expired" {
				end = time.Now().Add(-time.Minute)
			}
			cert, pin := certificate(t, start, end)
			raw, peer := net.Pipe()
			defer raw.Close()
			defer peer.Close()
			done := make(chan error, 1)
			go func() {
				defer peer.Close()
				s := tls.Server(peer, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
				done <- s.HandshakeContext(ctx)
			}()
			pinned := ""
			asked := 0
			var verify Verify = func(ctx context.Context, got string) error {
				asked++
				if got != pin {
					t.Error("wrong SHA-256 fingerprint")
				}
				if tc == "decline" {
					return context.Canceled
				}
				return ctx.Err()
			}
			switch tc {
			case "pin", "future", "expired":
				pinned = strings.ToUpper(pin[:2] + ":" + pin[2:])
			case "changed":
				pinned = strings.Repeat("11", 32)
			case "untrusted":
				verify = nil
			case "cancel":
				cancel()
			}
			c, err := Upgrade(ctx, raw, Options{Host: "fixture.invalid", CertificateSHA256: pinned, Verify: verify})
			raw.Close()
			serverErr := <-done
			if tc == "pin" || tc == "ask" {
				if err != nil || serverErr != nil || c == nil || !c.ConnectionState().HandshakeComplete {
					t.Fatal("TLS handshake", err, serverErr)
				}
			} else if err == nil || c != nil {
				t.Fatal("accepted untrusted certificate")
			}
			want := 0
			if tc == "ask" || tc == "decline" {
				want = 1
			}
			if asked != want {
				t.Fatal("wrong confirmation count", asked)
			}
			switch tc {
			case "changed", "expired", "future":
				key := errcode.Code("desktopCertificateDate")
				if tc == "changed" {
					key = "desktopCertificateChanged"
				}
				var code *errcode.Error
				if !errors.As(err, &code) || code.Code != key {
					t.Fatal(err)
				}
			case "decline", "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
		})
	}
}
