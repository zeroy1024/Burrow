package pluginrpc

import (
	"context"
	"net"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/internal/infra/desktoptls"
	"github.com/zeroy1024/Burrow/sdk/contract"
)

type VNCConfig = contract.VNCConfig

func OpenVNC(parent, setup context.Context, launcher Launcher, dial func(context.Context) (net.Conn, error), cfg VNCConfig, policy *remote.Policy, verify desktoptls.Verify, password func(context.Context) (string, error)) (*Desktop, error) {
	callbacks := &directCallbacks{id: plugin.VNC, trust: desktoptls.Options{Host: cfg.Host, CertificateSHA256: cfg.Settings.CertificateSHA256, Verify: verify}, password: password}
	switch cfg.Settings.Security {
	case "none":
		callbacks.password = nil
	case "", "password":
		// Classic VNC authentication has no certificate exchange.
		callbacks.verified = true
	case "x509-vnc", "x509-plain":
		// VeNCrypt must submit the chain to the host first.
	default:
		return nil, plugin.ErrProtocol
	}
	return openDirect(parent, setup, launcher, dial, cfg, policy, callbacks)
}
