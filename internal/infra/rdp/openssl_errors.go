package rdp

import (
	"crypto/tls"
	"errors"
	"net"
)

var errLegacyHandshake = errors.New("OpenSSL: incompatible TLS version or signature algorithm")

func transportError(code int, detail string) error {
	cause := errors.New("OpenSSL: " + detail)
	switch code {
	case -4:
		return errors.Join(errLegacyHandshake, cause)
	case -5:
		return &net.OpError{Op: "remote error", Err: tls.AlertError(80)}
	default:
		return cause
	}
}
