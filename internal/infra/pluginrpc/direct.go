package pluginrpc

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/internal/infra/desktoptls"
)

// The host checks the leaf and stored pin before releasing a one-use credential.
// An unsolicited or repeated callback cannot open another credential prompt.
type directCallbacks struct {
	id                string
	mu                sync.Mutex
	trust             desktoptls.Options
	password          func(context.Context) (string, error)
	checked, verified bool
	reset             atomic.Bool
}

func (a *directCallbacks) clear() {
	a.mu.Lock()
	a.trust = desktoptls.Options{}
	a.password = nil
	a.mu.Unlock()
}

func (a *directCallbacks) handle(ctx context.Context, _ *Peer, r Request, c net.Conn) (any, error) {
	if c != nil {
		return nil, plugin.ErrProtocol
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.password == nil {
		return nil, plugin.ErrProtocol
	}
	switch r.Method {
	case "rdp.reset":
		if a.id != plugin.RDP {
			return nil, plugin.ErrProtocol
		}
		return a.reset.Load(), nil
	case a.id + ".verify":
		if a.checked || a.verified {
			return nil, plugin.ErrProtocol
		}
		a.checked = true
		var der []byte
		if r.Decode(&der) != nil || len(der) == 0 || len(der) > 128<<10 {
			return nil, plugin.ErrProtocol
		}
		chain, err := x509.ParseCertificates(der)
		if err != nil {
			return nil, errcode.New("desktopCertificate")
		}
		if err = desktoptls.VerifyPeer(ctx, a.trust, chain); err != nil {
			return nil, err
		}
		a.verified = true
		return nil, nil
	case a.id + ".password":
		if !a.verified {
			return nil, plugin.ErrProtocol
		}
		ask := a.password
		a.password = nil
		return ask(ctx)
	}
	return nil, plugin.ErrProtocol
}

// A TCP reset becomes EOF on a Unix socket or named pipe. Remember only
// the reset bit for the worker while TLS negotiation is in progress.
type observedDesktopConn struct {
	net.Conn
	reset *atomic.Bool
}

func (c observedDesktopConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if errors.Is(err, tcpReset) {
		c.reset.Store(true)
	}
	return n, err
}

func openDirect(parent, setup context.Context, launcher Launcher, dial func(context.Context) (net.Conn, error), cfg any, policy *remote.Policy, callbacks *directCallbacks) (*Desktop, error) {
	id := callbacks.id
	if err := Check(launcher, id); err != nil {
		return nil, err
	}
	defer callbacks.clear()
	lifetime, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(setup, cancel)
	// Credential callbacks are valid only after route acquisition and while
	// negotiating. A handshake or transport request alone grants no secrets.
	var negotiating atomic.Bool
	p, err := launcher.Start(lifetime, id, func(ctx context.Context, p *Peer, r Request, c net.Conn) (any, error) {
		if !negotiating.Load() {
			return nil, plugin.ErrProtocol
		}
		return callbacks.handle(ctx, p, r, c)
	})
	if err != nil {
		stop()
		cancel()
		return nil, err
	}
	finish := func() { cancel(); p.Stop() }
	// The owner starts forwarding before negotiation. No worker can request
	// another address, bypass a gateway or change the passive TCP meter.
	method := p.desktopMethod(id)
	transport, err := p.Open(setup, method+".transport", nil, nil)
	if err != nil {
		stop()
		finish()
		return nil, err
	}
	conn, err := dial(setup)
	if err != nil {
		_ = transport.Close()
		stop()
		finish()
		return nil, err
	}
	p.used("route")
	go Relay(p.Context(), observedDesktopConn{conn, &callbacks.reset}, transport)
	var info DesktopInfo
	negotiating.Store(true)
	stream, err := p.Open(setup, method+".open", cfg, &info)
	negotiating.Store(false)
	if !stop() || err != nil || info.Policy.State.Epoch == 0 {
		if stream != nil {
			_ = stream.Close()
		}
		finish()
		if setup.Err() != nil {
			return nil, setup.Err()
		}
		if err == nil {
			err = plugin.ErrProtocol
		}
		return nil, err
	}
	d := newDesktop(stream, info, policy, nil, finish)
	if info.Shared {
		if p.frames == nil {
			_ = d.Close()
			return nil, plugin.ErrProtocol
		}
		d.frames = p.frames
	}
	d.audit = p.used
	return d, nil
}
