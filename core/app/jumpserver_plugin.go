//go:build !jms_oauth_lab

package app

import (
	"context"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/extension"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	api "github.com/zeroy1024/Burrow/core/internal/infra/jumpserver"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"github.com/zeroy1024/Burrow/core/internal/service/jumpserver"
)

type siteSession = jumpserver.Session
type siteTerminal = jumpserver.Terminal
type siteChallenge = jumpserver.Challenge
type savedGrant struct{}

func (a *App) readOAuth(context.Context, asset.Source) (*savedGrant, error) {
	return nil, asset.ErrLogin
}
func (a *App) restoreOAuthSources() {}
func (a *App) checkSitePlugin(route []profile.GatewayHop) error {
	return a.checkExtensionsEnabled(extension.JumpServer, route)
}
func (a *App) newSiteSession(_ context.Context, src asset.Source, dial conn.DialFunc, release func()) (*siteSession, error) {
	client, err := api.New(src, api.Dial(dial))
	if err != nil {
		return nil, err
	}
	return jumpserver.New(a.ctx, client, release), nil
}
func (a *App) authenticateSite(ctx context.Context, login *siteSession, src asset.Source, password string, prompt ManagedPrompt, launch func(string), saved *savedGrant) error {
	if launch != nil || saved != nil || src.OAuth() {
		return asset.ErrLogin
	}
	return login.Login(ctx, jumpserver.Authentication{Password: password, Prompt: prompt})
}
