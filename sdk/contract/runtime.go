package contract

import (
	"context"
	"net"
)

type Identity struct {
	Secret string
	State  []byte
	Save   func(context.Context, []byte) error `json:"-"`
}

type Status struct {
	Ready, NeedsAuth bool
	AuthURL, NodeID  string
	VirtualIPs       []string
}

// Node is the interface used by the three userspace mesh transports.
type Node interface {
	Status(context.Context) (Status, error)
	Dial(context.Context, string, string) (net.Conn, error)
	Stop()
}
