package sshclient

import (
	"context"
	"errors"
	"fmt"
	"net"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// HostKeyStore separates SSH verification from the app's persistence backend.
// TrustHostKey must atomically recheck before persisting an unknown key.
type HostKeyStore interface {
	CheckHostKey(context.Context, string, net.Addr, ssh.PublicKey) error
	TrustHostKey(context.Context, string, net.Addr, ssh.PublicKey) error
}

// HostKeyAlgorithmProvider is an optional extension of HostKeyStore that returns
// trusted public key algorithms for (host, port) in preference order.
type HostKeyAlgorithmProvider interface {
	HostKeyAlgorithms(ctx context.Context, host string, port int) ([]string, error)
}

// PreferredHostKeyAlgorithms returns trusted algorithms for (host, port) first,
// followed by the remaining supported host key algorithms so key changes are
// still detected during handshake verification.
func PreferredHostKeyAlgorithms(ctx context.Context, store HostKeyStore, host string, port int) []string {
	provider, ok := store.(HostKeyAlgorithmProvider)
	if !ok || provider == nil {
		return nil
	}
	trusted, err := provider.HostKeyAlgorithms(ctx, host, port)
	if err != nil || len(trusted) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(trusted)+len(ssh.SupportedAlgorithms().HostKeys))
	algos := make([]string, 0, len(trusted)+len(ssh.SupportedAlgorithms().HostKeys))
	add := func(algo string) {
		if algo == "" || seen[algo] {
			return
		}
		seen[algo] = true
		algos = append(algos, algo)
	}
	for _, algo := range trusted {
		if algo == ssh.KeyAlgoRSA {
			add(ssh.KeyAlgoRSASHA512)
			add(ssh.KeyAlgoRSASHA256)
		}
		add(algo)
	}
	for _, algo := range ssh.SupportedAlgorithms().HostKeys {
		add(algo)
	}
	return algos
}

// KnownHosts confirms only unknown hosts. Changed and revoked keys always fail;
// no transaction or database connection is held while confirm waits for the UI.
func KnownHosts(ctx context.Context, store HostKeyStore, confirm func(hostname, fingerprint, keyType string) bool) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := store.CheckHostKey(ctx, hostname, remote, key)
		var unknown *knownhosts.KeyError
		if err == nil || !errors.As(err, &unknown) || len(unknown.Want) > 0 {
			return err
		}
		if confirm == nil || !confirm(hostname, ssh.FingerprintSHA256(key), key.Type()) {
			return fmt.Errorf("SSH host key was not trusted for %s", hostname)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return store.TrustHostKey(ctx, hostname, remote, key)
	}
}
