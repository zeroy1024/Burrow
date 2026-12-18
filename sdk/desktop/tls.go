package desktop

import (
	"context"
	"crypto/tls"
	"net"
	"strings"
)

// UpgradeTLS requires host approval of the actual TLS chain before the
// provider can request credentials. A worker never needs the host trust store.
func UpgradeTLS(ctx context.Context, raw net.Conn, host string, verify func(context.Context, []byte) error) (*tls.Conn, error) {
	host = strings.Trim(host, "[]")
	if host == "" || verify == nil {
		return nil, Error("desktopCertificate")
	}
	conn := tls.Client(raw, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12,
		// Burrow verifies the chain and pin in the host process.
		InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
			var der []byte
			for _, cert := range cs.PeerCertificates {
				if len(der)+len(cert.Raw) > 128<<10 {
					return Error("desktopCertificate")
				}
				der = append(der, cert.Raw...)
			}
			if len(der) == 0 {
				return Error("desktopCertificate")
			}
			return verify(ctx, der)
		}})
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return conn, nil
}
