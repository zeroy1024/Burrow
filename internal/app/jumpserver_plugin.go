//go:build !jms_oauth_lab

package app

import (
	"context"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/pluginrpc"
	"github.com/zeroy1024/Burrow/internal/service/conn"
)

type siteSession = pluginrpc.Site
type siteTerminal = pluginrpc.Terminal
type siteChallenge = pluginrpc.Challenge
type savedGrant struct{}

func (a *App) readOAuth(context.Context, asset.Source) (*savedGrant, error) {
	return nil, asset.ErrLogin
}
func (a *App) restoreOAuthSources() {}
func (a *App) checkSitePlugin(route []profile.GatewayHop) error {
	return a.checkConnectionPlugins(plugin.JumpServer, route)
}
func (a *App) newSiteSession(ctx context.Context, src asset.Source, dial conn.DialFunc, release func()) (*siteSession, error) {
	return pluginrpc.NewSite(a.ctx, ctx, a.launcher, src, dial, release)
}
func (a *App) authenticateSite(ctx context.Context, login *siteSession, src asset.Source, password string, prompt ManagedPrompt, launch func(string), saved *savedGrant) error {
	if launch != nil || saved != nil || src.OAuth() {
		return asset.ErrLogin
	}
	return login.Login(ctx, password, prompt)
}
