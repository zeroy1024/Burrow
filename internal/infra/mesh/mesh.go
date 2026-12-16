// Package mesh manages embedded, application-scoped overlay nodes.
package mesh

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

type Identity struct {
	Secret string
	State  []byte
	Save   func(context.Context, []byte) error
}

type Status struct {
	Ready, NeedsAuth bool
	AuthURL, NodeID  string
	VirtualIPs       []string
}

type transport interface {
	status(context.Context) (Status, error)
	dial(context.Context, string, string) (net.Conn, error)
	stop()
}

type Tunnel struct {
	node   transport
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func Open(parent context.Context, kind string, cfg profile.MeshConfig, id Identity, report func(Status)) (*Tunnel, Status, error) {
	if err := cfg.Validate(kind); err != nil {
		return nil, Status{}, err
	}
	if err := parent.Err(); err != nil {
		return nil, Status{}, err
	}
	ctx, cancel := context.WithCancel(parent)
	var node transport
	var err error
	switch kind {
	case "easytier":
		node, err = openEasy(ctx, cfg, id)
	case "zerotier":
		node, err = openZero(ctx, cfg, id)
	case "tailscale":
		node, err = openTail(ctx, cfg, id)
	}
	if err != nil {
		cancel()
		return nil, Status{}, err
	}
	t := &Tunnel{node: node, cancel: cancel, done: make(chan struct{})}
	var last Status
	for {
		current, e := node.status(ctx)
		if e != nil {
			cancel()
			node.stop()
			return nil, Status{}, e
		}
		if current.Ready {
			go t.observe(ctx, current, report)
			return t, current, nil
		}
		if !sameStatus(current, last) {
			report(current)
			last = current
		}
		select {
		case <-ctx.Done():
			cancel()
			node.stop()
			return nil, Status{}, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func sameStatus(a, b Status) bool {
	return a.Ready == b.Ready && a.NeedsAuth == b.NeedsAuth && a.NodeID == b.NodeID && a.AuthURL == b.AuthURL && slices.Equal(a.VirtualIPs, b.VirtualIPs)
}

func (t *Tunnel) observe(ctx context.Context, last Status, report func(Status)) {
	defer close(t.done)
	defer t.node.stop()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			status, err := t.node.status(ctx)
			if err != nil {
				t.cancel()
				return
			}
			if !sameStatus(status, last) {
				report(status)
				last = status
			}
		}
	}
}

func (t *Tunnel) Done() <-chan struct{} { return t.done }
func (t *Tunnel) Close()                { t.once.Do(t.cancel); <-t.done }
func (t *Tunnel) Probe(ctx context.Context) error {
	s, err := t.node.status(ctx)
	if err != nil {
		return err
	}
	if !s.Ready {
		return errcode.New("meshNotReady")
	}
	return nil
}

func (t *Tunnel) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, errcode.New("meshTCPOnly")
	}
	select {
	case <-t.done:
		return nil, net.ErrClosed
	default:
	}
	return t.node.dial(ctx, network, addr)
}

func target(network, addr string) (netip.AddrPort, error) {
	ap, e := netip.ParseAddrPort(addr)
	if e != nil || ap.Port() == 0 || ap.Addr().Zone() != "" || network == "tcp4" && !ap.Addr().Is4() || network == "tcp6" && !ap.Addr().Is6() {
		return netip.AddrPort{}, errcode.New("meshIPRequired")
	}
	return ap, nil
}
