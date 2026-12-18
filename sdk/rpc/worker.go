package rpc

import (
	"context"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/sdk/contract"
)

// Serve owns stdout. Workers never print diagnostics on the protocol pipe.
func Serve(id string, descriptor *contract.NativeProvider, h Handler, shutdown func()) {
	var mu sync.Mutex
	greeted := false
	p := New(os.Stdin, os.Stdout, func(ctx context.Context, p *Peer, r Request, c net.Conn) (any, error) {
		mu.Lock()
		if !greeted {
			if r.Method != "hello" || c != nil {
				mu.Unlock()
				p.Close()
				return nil, contract.ErrProtocol
			}
			greeted = true
			mu.Unlock()
			return struct {
				ID       string
				Protocol int
				Native   *contract.NativeProvider
			}{id, contract.Protocol, descriptor}, nil
		}
		mu.Unlock()
		if r.Method == "hello" || strings.TrimSpace(r.Method) == "" {
			return nil, contract.ErrProtocol
		}
		return h(ctx, p, r, c)
	})
	<-p.Done()
	if shutdown != nil {
		done := make(chan struct{})
		go func() { defer close(done); shutdown() }()
		select {
		case <-done:
		case <-time.After(2500 * time.Millisecond):
		}
	}
}
