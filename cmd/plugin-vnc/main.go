// Command plugin-vnc serves one RFB pane via the public desktop SDK.
package main

import (
	"context"
	"net"
	"os"

	"github.com/zeroy1024/Burrow/internal/infra/vnc"
	"github.com/zeroy1024/Burrow/sdk"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/desktop"
)

var dialPipe func(context.Context, string) (net.Conn, error)

func main() {
	err := sdk.ServeDesktop(sdk.DesktopProvider[contract.VNCConfig]{
		Descriptor: contract.VNCProvider(), DialPipe: dialPipe,
		Clipboard: func(cfg contract.VNCConfig) string { return cfg.Settings.Clipboard },
		Open: func(ctx context.Context, raw net.Conn, cfg contract.VNCConfig, s sdk.DesktopSession) (desktop.DesktopDriver, error) {
			if !cfg.Settings.Valid() {
				return nil, desktop.Error("remoteInvalidOptions")
			}
			return vnc.Open(ctx, raw, vnc.Options{Host: cfg.Host, User: cfg.User, Settings: cfg.Settings, Policy: s.Policy, Notify: s.Notify, Password: s.Password, VerifyChain: s.VerifyChain})
		},
	})
	if err != nil {
		os.Exit(1)
	}
}
