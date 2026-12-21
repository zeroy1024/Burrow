//go:build jms_oauth_lab

package app

import (
	"context"
	"encoding/json"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	api "github.com/zeroy1024/Burrow/core/internal/infra/jumpserver"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"github.com/zeroy1024/Burrow/core/internal/service/jumpserver"
)

func (a *App) readOAuth(ctx context.Context, src asset.Source) (*api.OAuthState, error) {
	if !asset.JumpServerOAuth {
		return nil, api.ErrLogin
	}
	if err := a.writer.Flush(ctx); err != nil {
		return nil, err
	}
	vm := a.Vault()
	if vm == nil {
		return nil, vault.ErrLocked
	}
	raw, err := vm.Get(ctx, oauthSecretID(src.ID))
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	var saved api.OAuthState
	if json.Unmarshal(raw, &saved) != nil {
		return nil, api.ErrLogin
	}
	return &saved, nil
}

// Check ownership inside the serialized write. An edit or logout must win
// even when a response containing rotated credentials arrives late.
func (a *App) oauthWriter(id string, owner *jumpserver.Session) api.OAuthSave {
	return func(state *api.OAuthState) error {
		if !asset.JumpServerOAuth {
			return api.ErrLogin
		}
		vm, db := a.Vault(), a.Store()
		if vm == nil || db == nil {
			return ErrNotBooted
		}
		var items []vault.PlainItem
		var deleted []string
		key := oauthSecretID(id)
		if state == nil {
			deleted = []string{key}
		} else {
			raw, err := json.Marshal(state)
			if err != nil {
				return err
			}
			defer clear(raw)
			items = []vault.PlainItem{{ID: key, Revision: profile.NewID(), Kind: "session_password", Data: raw}}
		}
		changes, err := vm.Prepare(items, deleted)
		if err != nil {
			return err
		}
		return a.writer.Submit(context.Background(), func(ctx context.Context) error {
			if a.managedLogin(id) != owner {
				return context.Canceled
			}
			return db.SaveVaultChanges(ctx, changes)
		})
	}
}

// Only saved OAuth grants participate. Never open a browser or submit
// a stored password as part of workspace initialization.
func (a *App) restoreOAuthSources() {
	if !asset.JumpServerOAuth {
		return
	}
	db := a.Store()
	if db == nil {
		return
	}
	ids, err := db.VaultIDs(a.ctx, oauthPrefix)
	if err != nil || len(ids) == 0 {
		return
	}
	sources, err := a.Sources(a.ctx)
	if err != nil {
		return
	}
	for _, src := range sources {
		if !src.OAuth() || !ids[oauthSecretID(src.ID)] || a.managedLogin(src.ID) != nil {
			continue
		}
		go func() {
			ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
			defer cancel()
			_, _ = a.loginSource(ctx, src.ID, "", nil, nil, true)
		}()
	}
}

// OAuth integration tests have an explicitly separate, in-process client.
// These types and callbacks are absent from normal builds.
type siteSession = jumpserver.Session
type siteTerminal = jumpserver.Terminal
type siteChallenge = jumpserver.Challenge
type savedGrant = api.OAuthState

func (a *App) checkSitePlugin([]profile.GatewayHop) error { return nil }
func (a *App) newSiteSession(_ context.Context, src asset.Source, dial conn.DialFunc, release func()) (*siteSession, error) {
	client, err := api.New(src, api.Dial(dial))
	if err != nil {
		return nil, err
	}
	return jumpserver.New(a.ctx, client, release), nil
}
func (a *App) authenticateSite(ctx context.Context, login *siteSession, src asset.Source, password string, prompt ManagedPrompt, launch func(string), saved *savedGrant) error {
	var save api.OAuthSave
	if src.OAuth() {
		save = a.oauthWriter(src.ID, login)
	}
	return login.Login(ctx, jumpserver.Authentication{Password: password, Prompt: prompt, Launch: launch, Saved: saved, Save: save})
}
