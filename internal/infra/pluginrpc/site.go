package pluginrpc

import (
	"context"
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/sdk/site"
)

type Challenge func(context.Context, asset.Challenge) (string, error)
type SiteLogin = site.SiteLogin
type SitePrompt = site.SitePrompt
type SiteRequest = site.SiteRequest
type SitePage = site.SitePage
type SiteChoice = site.SiteChoice
type SiteStream = site.SiteStream
type SiteDesktop struct {
	*Desktop
	Context context.Context
	Choice  asset.Choice
}

type Site struct {
	source   asset.Source
	process  *Process
	ctx      context.Context
	cancel   context.CancelFunc
	dial     func(context.Context, string, string) (net.Conn, error)
	identity atomic.Pointer[asset.Identity]
	sequence atomic.Uint64
	mu       sync.Mutex
	prompts  map[uint64]Challenge
	released chan error
}

func NewSite(parent, setup context.Context, launcher Launcher, src asset.Source, dial func(context.Context, string, string) (net.Conn, error), release func()) (*Site, error) {
	if src.OAuth() || src.Validate() != nil || dial == nil {
		return nil, errcode.New("jmsInvalidSource")
	}
	if err := Check(launcher, plugin.JumpServer); err != nil {
		return nil, err
	}
	src.Gateway = ""
	src.PasswordSaved = false
	s := &Site{source: src, dial: dial, prompts: make(map[uint64]Challenge), released: make(chan error, 1)}
	lifetime, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(setup, cancel)
	p, err := launcher.Start(lifetime, plugin.JumpServer, s.handle)
	if !stop() || err != nil {
		cancel()
		if p != nil {
			p.Stop()
		}
		if setup.Err() != nil {
			err = setup.Err()
		}
		return nil, err
	}
	s.process = p
	// Disconnect the UI immediately. Keep the site transport alive until
	// the worker has canceled any pending approval under its original grant.
	s.ctx, s.cancel = context.WithCancel(p.Context())
	go func() {
		<-s.ctx.Done()
		var err error
		if p.Context().Err() == nil {
			drain, end := context.WithTimeout(p.Context(), 4*time.Second)
			err = p.Call(drain, "site.logout", nil, nil)
			end()
		}
		p.Stop()
		cancel()
		release()
		s.released <- err
		close(s.released)
	}()
	return s, nil
}

func (s *Site) allowsDial(req DialRequest) bool {
	if req.Network != "tcp" && req.Network != "tcp4" && req.Network != "tcp6" {
		return false
	}
	for _, base := range []string{s.source.Site, s.source.Connector} {
		if base == "" {
			continue
		}
		u, err := url.Parse(base)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" {
			continue
		}
		port := u.Port()
		if port == "" {
			port = "443"
		}
		if strings.EqualFold(net.JoinHostPort(u.Hostname(), port), req.Address) {
			return true
		}
	}
	return false
}

func (s *Site) handle(ctx context.Context, p *Peer, r Request, c net.Conn) (any, error) {
	switch {
	case r.Method == "site.dial" && c != nil:
		var req DialRequest
		if r.Decode(&req) != nil || !s.allowsDial(req) {
			return nil, errcode.New("jmsUntrustedEndpoint")
		}
		dest, err := s.dial(ctx, req.Network, req.Address)
		if err != nil {
			return nil, errcode.New("jmsNetwork")
		}
		go Relay(p.Context(), c, dest)
		return nil, nil
	case r.Method == "site.prompt" && c == nil:
		var req SitePrompt
		if r.Decode(&req) != nil {
			return nil, plugin.ErrProtocol
		}
		s.mu.Lock()
		ask := s.prompts[req.ID]
		s.mu.Unlock()
		if ask == nil {
			return nil, context.Canceled
		}
		linked, finish := s.link(ctx)
		defer finish()
		return ask(linked, req.Challenge)
	case r.Method == "site.expired" && c == nil:
		p.Close()
		return nil, nil
	}
	return nil, plugin.ErrProtocol
}

func (s *Site) prompt(ask Challenge) (uint64, func()) {
	if ask == nil {
		return 0, func() {}
	}
	id := s.sequence.Add(1)
	s.mu.Lock()
	s.prompts[id] = ask
	s.mu.Unlock()
	return id, func() { s.mu.Lock(); delete(s.prompts, id); s.mu.Unlock() }
}

func (s *Site) Login(ctx context.Context, password string, ask Challenge) error {
	prompt, finish := s.prompt(ask)
	defer finish()
	var identity asset.Identity
	if password != "" {
		s.process.used("credentials")
	}
	if err := s.process.Call(ctx, "site.login", SiteLogin{Source: s.source, Password: password, Prompt: prompt}, &identity); err != nil {
		s.Close()
		return s.translate(err)
	}
	if !asset.ValidID(identity.ID) || ctx.Err() != nil || s.ctx.Err() != nil {
		s.Close()
		return asset.ErrLogin
	}
	s.identity.Store(&identity)
	return nil
}

func (s *Site) WhenClosed(fn func())        { context.AfterFunc(s.ctx, fn) }
func (s *Site) Done() <-chan struct{}       { return s.ctx.Done() }
func (s *Site) Close()                      { s.cancel() }
func (s *Site) SignOut(_ bool) <-chan error { s.Close(); return s.released }
func (s *Site) Active() bool {
	return s != nil && s.identity.Load() != nil && s.ctx.Err() == nil
}
func (s *Site) Identity() asset.Identity {
	if !s.Active() {
		return asset.Identity{}
	}
	id := *s.identity.Load()
	id.Organizations = slices.Clone(id.Organizations)
	return id
}

func (s *Site) translate(err error) error {
	switch {
	case errcode.IsCode(err, "jmsSignInRequired"):
		s.Close()
		return asset.ErrLogin
	case errcode.IsCode(err, "jmsAssetUnavailable"):
		return asset.ErrAssetUnavailable
	case errors.Is(err, plugin.ErrStopped) && s.identity.Load() != nil:
		return asset.ErrLogin
	}
	return err
}
func (s *Site) Browse(ctx context.Context, org string, q asset.Query) (asset.Page, error) {
	if !s.Active() {
		return asset.Page{}, asset.ErrLogin
	}
	var result SitePage
	s.process.used("assets")
	err := s.process.Call(ctx, "site.browse", SiteRequest{Org: org, Query: q}, &result)
	if err != nil {
		return asset.Page{}, s.translate(err)
	}
	if len(result.Devices) != len(result.Page.Items) {
		return asset.Page{}, plugin.ErrProtocol
	}
	for i, d := range result.Devices {
		result.Page.Items[i].Device = d
	}
	return result.Page, nil
}
func (s *Site) Choices(ctx context.Context, org, target string) ([]asset.Choice, error) {
	if !s.Active() {
		return nil, asset.ErrLogin
	}
	var result []SiteChoice
	if err := s.process.Call(ctx, "site.choices", SiteRequest{Org: org, Target: target}, &result); err != nil {
		return nil, s.translate(err)
	}
	choices := make([]asset.Choice, len(result))
	for i, d := range result {
		choices[i] = d.Choice
		choices[i].Device = d.Device
	}
	return choices, nil
}

func (s *Site) open(ctx context.Context, method string, ref asset.Ref, w, h int, ask Challenge) (net.Conn, SiteStream, error) {
	var info SiteStream
	if !s.Active() || ref.Validate() != nil || ref.SourceID != s.source.ID || ref.IdentityID != s.identity.Load().ID {
		return nil, info, asset.ErrLogin
	}
	prompt, finish := s.prompt(ask)
	defer finish()
	c, err := s.process.Open(ctx, method, SiteRequest{Ref: ref, Width: w, Height: h, Prompt: prompt}, &info)
	if err != nil {
		return nil, info, s.translate(err)
	}
	if method == "site.terminal" && info.Terminal.State.Epoch == 0 || method == "site.desktop" && info.Desktop.Policy.State.Epoch == 0 {
		_ = c.Close()
		return nil, info, plugin.ErrProtocol
	}
	if !s.Active() || info.Choice.Ref != ref || ctx.Err() != nil {
		_ = c.Close()
		return nil, info, asset.ErrLogin
	}
	info.Choice.Device = info.Device
	return c, info, nil
}

// A stream belongs to the login that authorized it, even after a re-login
// under the same identity. Canceling a pane only closes its own stream.
func (s *Site) link(ctx context.Context) (context.Context, func()) {
	linked, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	return linked, func() { stop(); cancel() }
}
func (s *Site) Terminal(ctx context.Context, ref asset.Ref, w, h int, ask Challenge, changed func()) (*Terminal, error) {
	c, info, err := s.open(ctx, "site.terminal", ref, w, h, ask)
	if err != nil {
		return nil, err
	}
	linked, finish := s.link(ctx)
	s.process.used("terminal")
	t := newTerminal(linked, c, info.Choice, w, h, info.Terminal, changed, finish)
	t.audit = s.process.used
	return t, nil
}
func (s *Site) Desktop(ctx context.Context, ref asset.Ref, w, h int, ask Challenge, changed func()) (*SiteDesktop, error) {
	c, info, err := s.open(ctx, "site.desktop", ref, w, h, ask)
	if err != nil {
		return nil, err
	}
	linked, finish := s.link(ctx)
	d := newDesktop(c, info.Desktop, nil, changed, finish)
	d.audit = s.process.used
	return &SiteDesktop{d, linked, info.Choice}, nil
}
