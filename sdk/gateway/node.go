// Package gateway manages a single provider node inside its worker.
package gateway

import (
	"context"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/errcode"
)

type Identity = contract.Identity
type Status = contract.Status
type Factory func(context.Context, contract.MeshConfig, Identity) (contract.Node, error)

type NodeTunnel struct {
	node   contract.Node
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func Start(parent context.Context, kind string, open Factory, cfg contract.MeshConfig, id Identity, report func(Status)) (*NodeTunnel, Status, error) {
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
	t := &NodeTunnel{node: node, cancel: cancel, done: make(chan struct{})}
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

func (t *NodeTunnel) observe(ctx context.Context, last Status, report func(Status)) {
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

func (t *NodeTunnel) Done() <-chan struct{} { return t.done }
func (t *NodeTunnel) Close()                { t.once.Do(t.cancel); <-t.done }
func (t *NodeTunnel) Probe(ctx context.Context) error {
	s, err := t.node.Status(ctx)
	if err != nil {
		return err
	}
	if !s.Ready {
		return errcode.New("meshNotReady")
	}
	return nil
}

func (t *NodeTunnel) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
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
