//go:build jumpserverintegration

package main

import (
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
)

// Match the ephemeral reverse proxy in test/fixtures/jumpserver. Only the
// explicitly tagged test executable trusts Go's test certificate.
func init() {
	s := &httptest.Server{Listener: &offlineListener{done: make(chan struct{})}, Config: &http.Server{}}
	s.StartTLS()
	defer s.Close()
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	if err := os.Setenv("GODEBUG", os.Getenv("GODEBUG")+",x509usefallbackroots=1"); err != nil {
		panic(err)
	}
	x509.SetFallbackRoots(roots)
}

// StartTLS populates the same fixture certificate without binding a socket.
type offlineListener struct{ done chan struct{} }

func (l *offlineListener) Accept() (net.Conn, error) { <-l.done; return nil, net.ErrClosed }
func (l *offlineListener) Addr() net.Addr            { return &net.TCPAddr{} }
func (l *offlineListener) Close() error {
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	return nil
}
