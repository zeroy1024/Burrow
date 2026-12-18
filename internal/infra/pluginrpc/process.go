package pluginrpc

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/rpc"
)

// Launcher pins a verified version for the entire subprocess lifetime.
type Launcher interface {
	Start(ctx context.Context, id string, h Handler) (*Process, error)
}

// Check allows the host to reject an unavailable provider before prompting
// for a secret or acquiring another transport in the route.
func Check(launcher Launcher, id string) error {
	if launcher == nil {
		return plugin.Missing(id)
	}
	if m, ok := launcher.(interface{ Check(string) error }); ok {
		return m.Check(id)
	}
	return nil
}

type Process struct {
	frames   *frameReader
	audit    Audit
	provider *contract.NativeProvider
	*Peer
	pid    int
	exited chan struct{}
}

func (p *Process) matchesSDK(m *contract.Manifest) bool {
	if m == nil {
		return p.provider == nil
	}
	d := m.NativeProvider()
	if d == nil {
		return false
	}
	return p.provider != nil && *p.provider == *d
}
func (p *Process) PID() int                { return p.pid }
func (p *Process) Exited() <-chan struct{} { return p.exited }
func (p *Process) Stop()                   { p.Close(); <-p.exited }

// WithRelease makes Stop and Exited wait for the lease to be returned.
// A zero-delay reconnect can therefore acquire an exclusive node immediately.
func (p *Process) WithRelease(release func()) *Process {
	leased := &Process{frames: p.frames, audit: p.audit, provider: p.provider, Peer: p.Peer, pid: p.pid, exited: make(chan struct{})}
	go func() { <-p.Exited(); release(); close(leased.exited) }()
	return leased
}

func Launch(parent context.Context, exe, id string, h Handler) (*Process, error) {
	return launch(parent, exe, id, h, nil)
}

// LaunchManifest checks the installed SDK declaration before enabling callbacks.
// A nil SDK inside an installed manifest denotes a legacy worker.
func LaunchManifest(parent context.Context, exe string, m plugin.Manifest, h Handler) (*Process, error) {
	return launch(parent, exe, m.ID, h, &m)
}
func launch(parent context.Context, exe, id string, h Handler, manifest *plugin.Manifest) (*Process, error) {
	if !filepath.IsAbs(exe) || !plugin.Known(id) {
		return nil, plugin.ErrInvalid
	}
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	// Do not propagate application secrets, proxy overrides or loader variables.
	cmd.Env = []string{}
	for _, key := range []string{"HOME", "PATH", "TMPDIR", "TEMP", "TMP", "SystemRoot", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "LANG", "SSL_CERT_FILE", "SSL_CERT_DIR", "TS_NO_LOGS_NO_SUPPORT"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	hideWindow(cmd)
	transport := transportPolicy{manifest: manifest}
	if manifest == nil {
		return startWithTransport(parent, cmd, id, h, transport)
	}
	cleanup, err := configureWorker(cmd, id, &transport)
	if err != nil {
		return nil, err
	}
	proc, err := startWithTransport(parent, cmd, id, h, transport)
	if cleanup == nil {
		return proc, err
	}
	if err != nil {
		cleanup()
		return nil, err
	}
	return proc.WithRelease(cleanup), nil
}
func start(parent context.Context, cmd *exec.Cmd, id string, h Handler) (*Process, error) {
	return startWithTransport(parent, cmd, id, h, transportPolicy{})
}
func startWithTransport(parent context.Context, cmd *exec.Cmd, id string, h Handler, transport transportPolicy) (*Process, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return nil, err
	}
	var frames *frameReader
	if transport.manifest != nil && (id == plugin.RDP || id == plugin.VNC) && transport.manifest.SDK != nil {
		var file *os.File
		frames, file = prepareFrames(cmd)
		if file != nil {
			defer file.Close()
		}
	}
	if err = cmd.Start(); err != nil {
		if frames != nil {
			frames.close()
		}
		_ = in.Close()
		_ = out.Close()
		return nil, err
	}
	var verified atomic.Bool
	guarded := func(ctx context.Context, peer *Peer, r Request, c net.Conn) (any, error) {
		if !verified.Load() || h == nil {
			return nil, plugin.ErrProtocol
		}
		return h(ctx, peer, r, c)
	}
	p := &Process{frames: frames, Peer: newPeer(out, in, guarded, transport), pid: cmd.Process.Pid, exited: make(chan struct{})}
	stop := context.AfterFunc(parent, p.Close)
	go func() {
		defer close(p.exited)
		if frames != nil {
			defer frames.close()
		}
		defer stop()
		<-p.Done()
		_ = in.Close()
		// EOF is the graceful stop signal. Reap a worker that never responds.
		timer := time.AfterFunc(3*time.Second, func() { _ = cmd.Process.Kill() })
		_ = cmd.Wait()
		timer.Stop()
	}()
	if err = p.Handshake(parent, id); err != nil {
		p.Stop()
		return nil, err
	}
	if transport.manifest != nil && !p.matchesSDK(transport.manifest.SDK) {
		p.Stop()
		return nil, plugin.ErrProtocol
	}
	verified.Store(true)
	return p, nil
}

// Serve is retained for legacy workers and protocol fixtures.
func Serve(id string, h Handler, shutdown func()) { rpc.Serve(id, nil, h, shutdown) }
