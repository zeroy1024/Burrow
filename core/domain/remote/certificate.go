package remote

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

type Verify func(context.Context, string) error

type TLSOptions struct {
	Host, CertificateSHA256 string
	Verify                  Verify
	VerifyChain             func(context.Context, []byte) error
	LegacyTLS               bool
}

// VerifyPeer applies the same trust policy to TLS chains from Go and OpenSSL.
func VerifyPeer(ctx context.Context, opts TLSOptions, chain []*x509.Certificate) error {
	host := strings.Trim(opts.Host, "[]")
	if host == "" {
		return errcode.New("desktopCertificate")
	}
	pin, ask := opts.CertificateSHA256, opts.Verify
	if len(chain) == 0 {
		return errcode.New("desktopCertificate")
	}
	leaf := chain[0]
	now := time.Now()
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return errcode.New("desktopCertificateDate")
	}
	sum := sha256.Sum256(leaf.Raw)
	fingerprint := hex.EncodeToString(sum[:])
	if pin != "" {
		if !strings.EqualFold(strings.ReplaceAll(pin, ":", ""), fingerprint) {
			return errcode.New("desktopCertificateChanged")
		}
		return nil
	}
	intermediates := x509.NewCertPool()
	for _, cert := range chain[1:] {
		intermediates.AddCert(cert)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Intermediates: intermediates}); err == nil {
		return nil
	}
	if ask == nil {
		return errcode.New("desktopCertificate")
	}
	return ask(ctx, fingerprint)
}
