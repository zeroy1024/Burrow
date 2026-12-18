package pluginrpc

import (
	"context"
	"io"
	"net"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/rpc"
)

const maxMessage = rpc.MaxMessage

type Peer = rpc.Peer
type Handler = rpc.Handler
type Request = rpc.Request
type transportPolicy struct {
	acceptStream func(string, string) bool
	manifest     *plugin.Manifest
	restricted   bool
	listen       func() (net.Listener, func(), error)
}

func newPeer(r io.Reader, w io.Writer, h Handler, t transportPolicy) *Peer {
	if t.manifest != nil && t.acceptStream == nil {
		t.acceptStream = func(method, address string) bool { return t.manifest.ID == plugin.JumpServer && method == "site.dial" }
	}
	return rpc.NewPeer(r, w, h, rpc.TransportPolicy{AcceptStream: t.acceptStream, Restricted: t.restricted, Listen: t.listen})
}
func New(r io.Reader, w io.Writer, h Handler) *Peer { return rpc.New(r, w, h) }

type handshake struct {
	Desktop  *contract.NativeProvider
	Native   *contract.NativeProvider
	ID       string
	Protocol int
}

func (p *Process) Handshake(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var got handshake
	if err := p.Call(ctx, "hello", nil, &got); err != nil {
		return err
	}
	if got.Desktop != nil {
		if got.Native != nil || got.Desktop.Type != "desktop" {
			return plugin.ErrProtocol
		}
		got.Native = got.Desktop
	}
	if got.Native != nil && (!plugin.Known(id) || *got.Native != contract.OfficialProvider(id)) {
		return plugin.ErrProtocol
	}
	p.provider = got.Native
	if !plugin.Known(id) || got.ID != id || got.Protocol != plugin.Protocol {
		return plugin.ErrProtocol
	}
	return nil
}
