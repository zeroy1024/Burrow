package pluginrpc

import (
	"context"
	"net"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/internal/infra/desktoptls"
	"github.com/zeroy1024/Burrow/sdk/contract"
)

type RDPConfig = contract.RDPConfig

func OpenRDP(parent, setup context.Context, launcher Launcher, dial func(context.Context) (net.Conn, error), cfg RDPConfig, policy *remote.Policy, verify desktoptls.Verify, password func(context.Context) (string, error)) (*Desktop, error) {
	callbacks := &directCallbacks{id: plugin.RDP, trust: desktoptls.Options{Host: cfg.Host, CertificateSHA256: cfg.Settings.CertificateSHA256, Verify: verify}, password: password}
	return openDirect(parent, setup, launcher, dial, cfg, policy, callbacks)
}
