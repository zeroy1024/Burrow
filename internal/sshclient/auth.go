package sshclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func authentication(ctx context.Context, cfg Config) (ssh.AuthMethod, net.Conn, error) {
	switch cfg.Auth {
	case "password":
		return ssh.Password(cfg.Password), nil, nil
	case "key":
		if cfg.Signer != nil {
			return ssh.PublicKeys(cfg.Signer), nil, nil
		}
		keyPath := cfg.KeyPath
		if strings.HasPrefix(keyPath, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, nil, fmt.Errorf("locate SSH key directory: %w", err)
			}
			keyPath = filepath.Join(home, keyPath[2:])
		}
		if keyPath == "" {
			return nil, nil, errors.New("SSH private key path is required")
		}
		const maxPrivateKeyBytes = 1 << 20
		file, err := os.Open(keyPath)
		if err != nil {
			return nil, nil, fmt.Errorf("read SSH private key: %w", err)
		}
		data, err := io.ReadAll(io.LimitReader(file, maxPrivateKeyBytes+1))
		closeErr := file.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			clear(data)
			return nil, nil, fmt.Errorf("read SSH private key: %w", err)
		}
		defer clear(data)
		if len(data) > maxPrivateKeyBytes {
			return nil, nil, fmt.Errorf("read SSH private key: file exceeds %d bytes", maxPrivateKeyBytes)
		}
		var signer ssh.Signer
		if cfg.Passphrase == "" {
			signer, err = ssh.ParsePrivateKey(data)
		} else {
			passphrase := []byte(cfg.Passphrase)
			signer, err = ssh.ParsePrivateKeyWithPassphrase(data, passphrase)
			clear(passphrase)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("parse SSH private key: %w", err)
		}
		return ssh.PublicKeys(signer), nil, nil
	case "agent":
		conn, err := DialAgent(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("connect SSH agent: %w", err)
		}
		if err := conn.SetDeadline(time.Now().Add(2 * time.Minute)); err != nil {
			conn.Close()
			return nil, nil, fmt.Errorf("set SSH agent deadline: %w", err)
		}
		return ssh.PublicKeysCallback(agent.NewClient(conn).Signers), conn, nil
	default:
		return nil, nil, fmt.Errorf("unsupported SSH authentication method %q", cfg.Auth)
	}
}
