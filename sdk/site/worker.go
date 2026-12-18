package site

import (
	"context"
	"net"
	"sync"

	"github.com/zeroy1024/Burrow/sdk/asset"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/desktop"
	"github.com/zeroy1024/Burrow/sdk/rpc"
)

func promptFor(p *rpc.Peer, id uint64) Challenge {
	if id == 0 {
		return nil
	}
	return func(ctx context.Context, challenge asset.Challenge) (string, error) {
		var answer string
		err := p.Call(ctx, "site.prompt", SitePrompt{ID: id, Challenge: challenge}, &answer)
		return answer, err
	}
}

func describeChoice(c asset.Choice) SiteChoice {
	return SiteChoice{Choice: c, Device: c.Device}
}

type worker struct {
	mu      sync.Mutex
	login   Session
	factory Factory
	closing bool
}

func Serve(id string, factory Factory) {
	descriptor := contract.OfficialProvider(id)
	if descriptor.Type != "asset" || factory == nil {
		return
	}
	w := &worker{factory: factory}
	rpc.Serve(id, &descriptor, w.handle, func() {
		w.mu.Lock()
		s := w.login
		w.mu.Unlock()
		if s != nil {
			<-s.SignOut(true)
		}
	})
}

func (w *worker) handle(ctx context.Context, p *rpc.Peer, r rpc.Request, c net.Conn) (any, error) {
	if r.Method == "site.logout" && c == nil {
		w.mu.Lock()
		w.closing = true
		s := w.login
		w.mu.Unlock()
		if s != nil {
			select {
			case err := <-s.SignOut(true):
				return nil, err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, nil
	}
	if r.Method == "site.login" && c == nil {
		var req SiteLogin
		if r.Decode(&req) != nil || req.Source.OAuth() {
			return nil, contract.ErrProtocol
		}
		s, err := w.factory(p.Context(), req.Source, func(ctx context.Context, network, address string) (net.Conn, error) {
			return p.Open(ctx, "site.dial", contract.DialRequest{Network: network, Address: address}, nil)
		})
		if err != nil {
			return nil, err
		}
		if s == nil {
			return nil, contract.ErrProtocol
		}
		w.mu.Lock()
		if w.login != nil || w.closing {
			w.mu.Unlock()
			s.SignOut(false)
			return nil, contract.ErrProtocol
		}

		w.login = s
		w.mu.Unlock()
		if err := s.Login(ctx, req.Password, promptFor(p, req.Prompt)); err != nil {
			return nil, err
		}
		s.WhenClosed(func() {
			w.mu.Lock()
			closing := w.closing
			w.mu.Unlock()
			if !closing {
				<-s.Released()
				_ = p.Call(p.Context(), "site.expired", nil, nil)
			}
		})
		return s.Identity(), nil
	}
	w.mu.Lock()
	s := w.login
	w.mu.Unlock()
	if s == nil || !s.Active() {
		return nil, asset.ErrLogin
	}
	var req SiteRequest
	if err := r.Decode(&req); err != nil {
		return nil, err
	}
	switch {
	case r.Method == "site.browse" && c == nil:
		page, err := s.Browse(ctx, req.Org, req.Query)
		if err != nil {
			return nil, err
		}
		out := SitePage{Page: page, Devices: make([]asset.Device, len(page.Items))}
		for i, item := range page.Items {
			out.Devices[i] = item.Device
		}
		return out, nil
	case r.Method == "site.choices" && c == nil:
		choices, err := s.Choices(ctx, req.Org, req.Target)
		if err != nil {
			return nil, err
		}
		out := make([]SiteChoice, len(choices))
		for i, choice := range choices {
			out[i] = describeChoice(choice)
		}
		return out, nil
	case c != nil && (r.Method == "site.terminal" || r.Method == "site.desktop"):
		return openStream(s, ctx, p, c, r.Method, req)
	}
	return nil, contract.ErrProtocol
}

func openStream(s Session, setup context.Context, p *rpc.Peer, c net.Conn, method string, req SiteRequest) (SiteStream, error) {
	var out SiteStream
	if req.Ref.Validate() != nil || req.Width < 1 || req.Height < 1 || req.Width > 65535 || req.Height > 65535 {
		return out, contract.ErrProtocol
	}
	ctx, cancel := context.WithCancel(p.Context())
	stop := context.AfterFunc(setup, cancel)
	defer stop()
	wake := make(desktop.Wake, 1)
	prompt := promptFor(p, req.Prompt)
	if method == "site.terminal" {
		t, err := s.Terminal(ctx, req.Ref, req.Width, req.Height, prompt, wake.Notify)
		if err != nil {
			cancel()
			return out, err
		}
		if !stop() {
			cancel()
			_ = t.Close()
			return out, context.Canceled
		}
		out.SiteChoice = describeChoice(t.Choice)
		out.Terminal = t.Policy().Authorization()
		StreamTerminal(p.Context(), c, t, wake)
		go func() { _ = t.Wait(); cancel() }()
		return out, nil
	}
	d, err := s.Desktop(ctx, req.Ref, req.Width, req.Height, prompt, wake.Notify)
	if err != nil {
		cancel()
		return out, err
	}
	if !stop() {
		cancel()
		_ = d.Close()
		return out, context.Canceled
	}
	context.AfterFunc(d.Context, cancel)
	out.SiteChoice = describeChoice(d.Choice)
	out.Desktop, _ = desktop.StreamDesktop(d.Context, c, d, d.Policy, d.Stats, wake, desktop.EncodeError)
	return out, nil
}
