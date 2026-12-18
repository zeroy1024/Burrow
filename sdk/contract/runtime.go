package contract

import (
	"context"
	"errors"
	"net"

	"github.com/zeroy1024/Burrow/sdk/errcode"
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

// A wire error contains a localizable code, never arbitrary exception text.
type Failure struct {
	Code errcode.Code
	Args map[string]any `json:",omitempty"`
}

func EncodeError(err error) *Failure {
	if err == nil {
		return nil
	}
	var e *errcode.Error
	switch {
	case errors.As(err, &e):
		return &Failure{Code: e.Code, Args: e.Args}
	case errors.Is(err, context.Canceled):
		return &Failure{Code: "cancel"}
	case errors.Is(err, context.DeadlineExceeded):
		return &Failure{Code: "deadline"}
	}
	return &Failure{Code: "pluginOperationFailed"}
}
func (f *Failure) Err() error {
	if f == nil {
		return nil
	}
	switch f.Code {
	case "cancel":
		return context.Canceled
	case "deadline":
		return context.DeadlineExceeded
	default:
		return &errcode.Error{Code: f.Code, Args: f.Args}
	}
}

// Node is the interface used by the three userspace mesh transports.
type Node interface {
	Status(context.Context) (Status, error)
	Dial(context.Context, string, string) (net.Conn, error)
	Stop()
}

type DialRequest struct{ Network, Address string }
