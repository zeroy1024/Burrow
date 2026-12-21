// Package overlaynode manages the in-process lifecycle, readiness polling, and
// TCP stream dialing of an embedded overlay network node (EasyTier, ZeroTier,
// or Tailscale).
package overlaynode

import (
	"context"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/contract"
)

type Identity = contract.Identity
type Status = contract.Status
type Factory func(context.Context, profile.MeshConfig, Identity) (contract.Node, error)

// Tunnel wraps a running overlay contract.Node with background status
// observation and synchronized shutdown.
type Tunnel struct {
	node   contract.Node
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func Start(parent context.Context, kind string, open Factory, cfg profile.MeshConfig, id Identity, report func(Status)) (*Tunnel, Status, error) {
	if err := cfg.Validate(kind); err != nil {
		return nil, Status{}, err
	}
	if err := parent.Err(); err != nil {
		return nil, Status{}, err
	}
	ctx, cancel := context.WithCancel(parent)
	node, err := open(ctx, cfg, id)
	if err != nil {
		cancel()
		return nil, Status{}, err
	}
	t := &Tunnel{node: node, cancel: cancel, done: make(chan struct{})}
	var last Status
	for {
		current, e := node.Status(ctx)
		if e != nil {
			cancel()
			node.Stop()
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
			node.Stop()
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
	defer t.node.Stop()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			status, err := t.node.Status(ctx)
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
	s, err := t.node.Status(ctx)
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
	return t.node.Dial(ctx, network, addr)
}
