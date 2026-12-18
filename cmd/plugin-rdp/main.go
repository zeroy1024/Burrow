// Command plugin-rdp hosts the native codec and TLS transport for one pane.
package main

import (
	"context"
	"net"
	"os"

	"github.com/zeroy1024/Burrow/internal/infra/rdp"
	"github.com/zeroy1024/Burrow/sdk"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/desktop"
)

var dialPipe func(context.Context, string) (net.Conn, error)

func main() {
	err := sdk.ServeDesktop(sdk.DesktopProvider[contract.RDPConfig]{
		Descriptor: contract.OfficialProvider(contract.RDP), Available: rdp.Available, DialPipe: dialPipe,
		Clipboard: func(cfg contract.RDPConfig) string { return cfg.Settings.Clipboard },
		Open: func(ctx context.Context, raw net.Conn, cfg contract.RDPConfig, s sdk.DesktopSession) (desktop.DesktopDriver, error) {
			return rdp.Open(ctx, raw, rdp.Options{
				Host: cfg.Host, User: cfg.User, Settings: cfg.Settings, Policy: s.Policy,
				Password: s.Password, VerifyChain: s.VerifyChain,
				Width: cfg.Width, Height: cfg.Height, PeerReset: s.PeerReset,
			})
		},
	})
	if err != nil {
		os.Exit(1)
	}
}
