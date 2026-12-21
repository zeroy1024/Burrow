// Package desktoptls authenticates the peer before either protocol asks for
// credentials. A fingerprint is an explicit trust decision for one endpoint.
package desktoptls

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	desktop "github.com/zeroy1024/Burrow/core/domain/remote"

	"net"
	"strings"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

type Verify = desktop.Verify
type Options = desktop.TLSOptions

func Upgrade(ctx context.Context, conn net.Conn, opts Options) (*tls.Conn, error) {
	host := strings.Trim(opts.Host, "[]")
	if host == "" {
		return nil, errcode.New("desktopCertificate")
	}
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if opts.LegacyTLS {
		// Lower only this connection's floor. Keep the highest available
		// version, the default cipher suites and the same trust checks.
		cfg.MinVersion = tls.VersionTLS10
	}
	if opts.CertificateSHA256 != "" || opts.Verify != nil || opts.VerifyChain != nil {
		// Replace standard verification only to support an explicit pin or
		// one-session confirmation of an otherwise untrusted certificate.
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if opts.VerifyChain != nil {
				var der []byte
				for _, cert := range cs.PeerCertificates {
					if len(der)+len(cert.Raw) > 128<<10 {
						return errcode.New("desktopCertificate")
					}
					der = append(der, cert.Raw...)
				}
				return opts.VerifyChain(ctx, der)
			}
			return VerifyPeer(ctx, opts, cs.PeerCertificates)
		}
	}
	secure := tls.Client(conn, cfg)
	if err := secure.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return secure, nil
}

func VerifyPeer(ctx context.Context, opts Options, chain []*x509.Certificate) error {
	return desktop.VerifyPeer(ctx, opts, chain)
}
