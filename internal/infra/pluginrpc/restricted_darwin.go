package pluginrpc

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/sdk/rpc"
)

// Keep private RPC endpoints and the minimal environment without imposing
// an OS sandbox. Only JumpServer may offer a reverse stream to the host.
func configureWorker(cmd *exec.Cmd, id string, transport *transportPolicy) (func(), error) {
	if id == plugin.RDP || id == plugin.VNC {
		cmd.Env = []string{}
		transport.restricted = true
		transport.listen = rpc.ListenLocal
		return nil, nil
	}
	tmp, err := os.MkdirTemp("/private/tmp", "brw-")
	if err != nil {
		return nil, err
	}
	cmd.Env = []string{"HOME=" + tmp, "TMPDIR=" + tmp, "TS_NO_LOGS_NO_SUPPORT=true"}
	transport.acceptStream = func(method, address string) bool {
		return id == plugin.JumpServer && method == "site.dial" && filepath.Clean(address) == address && filepath.Dir(filepath.Dir(address)) == tmp
	}
	transport.listen = func() (net.Listener, func(), error) { return rpc.ListenIn(tmp) }
	return func() { _ = os.RemoveAll(tmp) }, nil
}
