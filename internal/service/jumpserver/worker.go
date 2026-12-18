package jumpserver

import (
	"context"

	api "github.com/zeroy1024/Burrow/internal/infra/jumpserver"
	"github.com/zeroy1024/Burrow/sdk/asset"
	"github.com/zeroy1024/Burrow/sdk/site"
)

type provider struct{ *Session }

func OpenProvider(ctx context.Context, source asset.Source, dial site.Dial) (site.Session, error) {
	client, err := api.New(source, dial)
	if err != nil {
		return nil, err
	}
	return provider{New(ctx, client, func() {})}, nil
}
func (p provider) Released() <-chan error { return p.released }
func (p provider) Login(ctx context.Context, password string, ask site.Challenge) error {
	return p.Session.Login(ctx, Authentication{Password: password, Prompt: ask})
}
func (p provider) Terminal(ctx context.Context, ref asset.Ref, w, h int, ask site.Challenge, notify func()) (site.Terminal, error) {
	t, err := p.Session.Terminal(ctx, ref, w, h, ask, notify)
	if err != nil {
		return site.Terminal{}, err
	}
	return site.Terminal{TerminalDriver: t, Choice: t.Choice, Wait: t.Wait}, nil
}
func (p provider) Desktop(ctx context.Context, ref asset.Ref, w, h int, ask site.Challenge, notify func()) (site.Desktop, error) {
	d, err := p.Session.Desktop(ctx, ref, w, h, ask, notify)
	if err != nil {
		return site.Desktop{}, err
	}
	m := d.Meter()
	return site.Desktop{DesktopDriver: d, Choice: d.Choice, Context: d.Context, Policy: d.Policy, Stats: func() (uint64, uint64) { return m.Received.Load(), m.Sent.Load() }}, nil
}
