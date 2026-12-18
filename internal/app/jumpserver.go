package app

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"sync"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"

	"github.com/zeroy1024/Burrow/internal/infra/vault"
	"github.com/zeroy1024/Burrow/internal/service/conn"

	"github.com/zeroy1024/Burrow/internal/service/remotedesktop"
)

const sourcesKey = "jumpserver.sources"
const ManagedPageSize = asset.PageSize

var ErrManagedAssetUnavailable = asset.ErrAssetUnavailable

type managedSources struct {
	mu     sync.RWMutex
	logins map[string]*siteSession
}

func (a *App) Sources(ctx context.Context) ([]asset.Source, error) {
	if err := a.checkBusinessReady(); err != nil {
		return nil, err
	}
	db := a.Store()
	if db == nil {
		return nil, ErrNotBooted
	}
	var raw []byte
	found, err := db.ReadSetting(ctx, sourcesKey, &raw)
	if err != nil || !found {
		return nil, err
	}
	var sources []asset.Source
	if json.Unmarshal(raw, &sources) != nil {
		return nil, errcode.New("jmsInvalidSource")
	}
	ids, err := db.VaultIDs(ctx, "jumpserver/")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i := range sources {
		s := &sources[i]
		s.PasswordSaved = ids[sourceSecretID(s.ID)]
		if s.Validate() != nil || seen[s.ID] {
			return nil, errcode.New("jmsInvalidSource")
		}
		seen[s.ID] = true
	}
	return sources, nil
}

func sourceSecretID(id string) string { return "jumpserver/" + id + "/credential" }

type sourceSecret struct{ Site, Username, Password string }

func (a *App) sourcePassword(ctx context.Context, src asset.Source) (string, error) {
	vm := a.Vault()
	if vm == nil {
		return "", vault.ErrLocked
	}
	raw, err := vm.Get(ctx, sourceSecretID(src.ID))
	if err != nil {
		return "", err
	}
	defer clear(raw)
	var secret sourceSecret
	if json.Unmarshal(raw, &secret) != nil || secret.Site != src.Site || secret.Username != src.Username || secret.Password == "" || src.OAuth() {
		return "", errcode.New("jmsCredentialsRequired")
	}
	return secret.Password, nil
}

func (a *App) SaveSource(ctx context.Context, next asset.Source) (asset.Source, error) {
	return a.SaveSourceWithPassword(ctx, next, "")
}

// SaveSourceWithPassword accepts a replacement only with explicit opt-in.
// An empty replacement keeps a saved password only for the same login.
func (a *App) SaveSourceWithPassword(ctx context.Context, next asset.Source, password string) (asset.Source, error) {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	existing, err := a.Sources(ctx)
	if err != nil {
		return asset.Source{}, err
	}
	var previous asset.Source
	if next.ID == "" {
		next.ID = profile.NewID()
		existing = append(existing, next)
	} else {
		i := slices.IndexFunc(existing, func(s asset.Source) bool { return s.ID == next.ID })
		if i < 0 {
			return asset.Source{}, errcode.New("jmsInvalidSource")
		}
		// Do not redirect restored references to a different issuer.
		if existing[i].Site != next.Site {
			return asset.Source{}, errcode.New("jmsIssuerChanged")
		}
		previous = existing[i]
		existing[i] = next
	}
	if next.Validate() != nil || (!asset.JumpServerOAuth && next.OAuth()) {
		return asset.Source{}, errcode.New("jmsInvalidSource")
	}
	if _, err = a.catalog.ResolveGatewayRoute(next.Gateway); err != nil {
		return asset.Source{}, err
	}
	var items []vault.PlainItem
	if next.PasswordSaved {
		if password == "" {
			if !previous.PasswordSaved || previous.Username != next.Username {
				return asset.Source{}, errcode.New("jmsCredentialsRequired")
			}
		} else {
			raw, err := json.Marshal(sourceSecret{Site: next.Site, Username: next.Username, Password: password})
			if err != nil {
				return asset.Source{}, err
			}
			defer clear(raw)
			items = []vault.PlainItem{{ID: sourceSecretID(next.ID), Kind: "session_password", Revision: profile.NewID(), Data: raw}}
		}
	}
	if err = a.persistSources(ctx, existing, next.ID, items, previous.PasswordSaved && !next.PasswordSaved); err != nil {
		return asset.Source{}, err
	}
	return next, nil
}

func (a *App) RemoveSource(ctx context.Context, id string) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	existing, err := a.Sources(ctx)
	if err != nil {
		return err
	}
	var saved bool
	next := slices.DeleteFunc(existing, func(s asset.Source) bool {
		if s.ID != id {
			return false
		}
		saved = s.PasswordSaved
		return true
	})
	if len(next) == len(existing) {
		return errcode.New("jmsInvalidSource")
	}
	return a.persistSources(ctx, next, id, nil, saved)
}
func (a *App) persistSources(ctx context.Context, next []asset.Source, id string, items []vault.PlainItem, forget bool) error {
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	deleted := []string{oauthSecretID(id)}
	if forget {
		deleted = append(deleted, sourceSecretID(id))
	}
	changes, err := a.catalog.PrepareCatalogVaultChanges(items, deleted)
	if err != nil {
		return err
	}
	db := a.Store()
	var old *siteSession
	if err = a.writer.Submit(ctx, func(wctx context.Context) error {
		if err := db.SaveSettingWithVault(wctx, sourcesKey, data, changes); err != nil {
			return err
		}
		old = a.detachSource(id)
		return nil
	}); err != nil {
		return err
	}
	if old != nil {
		old.SignOut(true)
		a.NotifyDirty(TopicConn)
	}
	return nil
}

func (a *App) managedLogin(id string) *siteSession {
	a.managed.mu.RLock()
	defer a.managed.mu.RUnlock()
	return a.managed.logins[id]
}
func (a *App) SourceLoginPending(id string) bool {
	s := a.managedLogin(id)
	return s != nil && !s.Active()
}
func (a *App) SourceIdentity(id string) asset.Identity { return a.managedLogin(id).Identity() }

// ManagedLoginDone binds a pane's display lifetime to this exact login.
// Signing back in under the same account must not revive old terminal output.
func (a *App) ManagedLoginDone(ref asset.Ref) <-chan struct{} {
	s := a.managedLogin(ref.SourceID)
	if ref.IdentityID == "" || s.Identity().ID != ref.IdentityID {
		return nil
	}
	return s.Done()
}

func (a *App) detachSource(id string) *siteSession {
	a.managed.mu.Lock()
	defer a.managed.mu.Unlock()
	s := a.managed.logins[id]
	delete(a.managed.logins, id)
	return s
}

// LogoutSource disconnects immediately. Local erasure does not depend on
// whether the issuing site can acknowledge revocation.
func (a *App) LogoutSource(id string) <-chan error {
	if !asset.ValidID(id) {
		return nil
	}
	a.lifecycleMu.Lock()
	s := a.detachSource(id)
	done := make(chan error, 1)
	erased := a.deleteOAuth(id)
	a.lifecycleMu.Unlock()
	var revoked <-chan error
	if s != nil {
		revoked = s.SignOut(true)
		a.NotifyDirty(TopicConn)
	}
	go func() {
		defer close(done)
		err := <-erased
		if revoked != nil {
			if e := <-revoked; err == nil {
				err = e
			}
		}
		done <- err
	}()
	return done
}
func (a *App) closeManaged() []<-chan error {
	a.managed.mu.Lock()
	logins := a.managed.logins
	a.managed.logins = nil
	a.managed.mu.Unlock()
	var done []<-chan error
	for _, s := range logins {
		done = append(done, s.SignOut(false))
	}
	return done
}

// A nil gateway dialer means an explicitly resolved, empty route. A failed
// or incomplete gateway chain must never open a direct TCP connection.
func (a *App) remoteDialer(ctx context.Context, route []profile.GatewayHop) (conn.DialFunc, func(), error) {
	dial, release, err := a.conn.AcquireGatewayDialer(ctx, conn.ScopeTerminal, route, "")
	if err != nil {
		return nil, nil, err
	}
	if dial == nil {
		if len(route) != 0 {
			release()
			return nil, nil, errcode.New("messageInvalidGatewaySnapshotIdOrRoutingLoop")
		}
		dial = new(net.Dialer).DialContext
	}
	return dial, release, nil
}

func (a *App) LoginSource(ctx context.Context, id string, password string, prompt ManagedPrompt) (asset.Identity, error) {
	return a.loginSource(ctx, id, password, prompt, nil, false)
}
func (a *App) loginSource(ctx context.Context, id, password string, prompt ManagedPrompt, launch func(string), restore bool) (asset.Identity, error) {
	sources, err := a.Sources(ctx)
	if err != nil {
		return asset.Identity{}, err
	}
	index := slices.IndexFunc(sources, func(s asset.Source) bool { return s.ID == id })
	if index < 0 {
		return asset.Identity{}, errcode.New("jmsInvalidSource")
	}
	src := sources[index]
	// Legacy registrations stay readable for editing/removal, but must never
	// dial a gateway, read a token or fall back to a password implicitly.
	if !asset.JumpServerOAuth && (src.OAuth() || restore || launch != nil) {
		return asset.Identity{}, errcode.New("jmsPasswordSetup")
	}
	route, err := a.catalog.ResolveGatewayRoute(src.Gateway)
	if err != nil {
		return asset.Identity{}, err
	}
	if err := a.checkSitePlugin(route); err != nil {
		return asset.Identity{}, err
	}
	if src.OAuth() {
		if !restore && launch == nil || password != "" {
			return asset.Identity{}, errcode.New("jmsInvalidSource")
		}
	} else {
		if restore {
			return asset.Identity{}, asset.ErrLogin
		}
		launch = nil
		if password == "" && src.PasswordSaved {
			password, err = a.sourcePassword(ctx, src)
			if err != nil {
				return asset.Identity{}, err
			}
		}
	}
	dial, release, err := a.remoteDialer(ctx, route)
	if err != nil {
		return asset.Identity{}, err
	}
	login, err := a.newSiteSession(ctx, src, dial, release)
	if err != nil {
		release()
		return asset.Identity{}, err
	}
	// Publish a pending handle under the same lock as edit/delete, without
	// holding a lock over the interactive login or any gateway prompts.
	a.lifecycleMu.Lock()
	var saved *savedGrant
	current, err := a.Sources(ctx)
	if err == nil && !slices.Contains(current, src) {
		err = errcode.New("jmsInvalidSource")
	}
	if asset.JumpServerOAuth && err == nil && restore {
		saved, err = a.readOAuth(ctx, src)
	}
	if err == nil {
		a.managed.mu.Lock()
		if a.managed.logins == nil {
			a.managed.logins = map[string]*siteSession{}
		}
		old := a.managed.logins[id]
		if old != nil && restore {
			err = context.Canceled
		} else {
			if old != nil {
				old.Close()
			}
			a.managed.logins[id] = login
		}
		a.managed.mu.Unlock()
	}
	a.lifecycleMu.Unlock()
	if err != nil {
		login.Close()
		return asset.Identity{}, err
	}
	login.WhenClosed(func() {
		a.managed.mu.Lock()
		current := a.managed.logins[id] == login
		if current {
			delete(a.managed.logins, id)
		}
		a.managed.mu.Unlock()
		if current {
			a.NotifyDirty(TopicConn)
		}
	})
	a.NotifyDirty(TopicConn)
	if err = a.authenticateSite(ctx, login, src, password, prompt, launch, saved); err != nil {
		login.Close()
		return asset.Identity{}, err
	}
	if !login.Active() || a.managedLogin(id) != login {
		login.Close()
		return asset.Identity{}, context.Canceled
	}
	a.NotifyDirty(TopicConn)
	return login.Identity(), nil
}

func (a *App) ManagedAssets(ctx context.Context, id, org string, query asset.Query) (asset.Page, error) {
	if err := a.checkBusinessReady(); err != nil {
		return asset.Page{}, err
	}
	return a.managedLogin(id).Browse(ctx, org, query)
}
func (a *App) ManagedChoices(ctx context.Context, id, org, target string) ([]asset.Choice, error) {
	if err := a.checkBusinessReady(); err != nil {
		return nil, err
	}
	return a.managedLogin(id).Choices(ctx, org, target)
}

type ManagedPrompt = siteChallenge
type ManagedTerminal struct{ terminal *siteTerminal }

func (t *ManagedTerminal) Stream() ShellStream  { return t.terminal }
func (t *ManagedTerminal) Close() error         { return t.terminal.Close() }
func (t *ManagedTerminal) Choice() asset.Choice { return t.terminal.Choice }

func (a *App) OpenManagedTerminal(ctx context.Context, ref asset.Ref, cols, rows int, prompt ManagedPrompt, changed func()) (*ManagedTerminal, error) {
	if err := a.checkBusinessReady(); err != nil {
		return nil, err
	}
	stream, err := a.managedLogin(ref.SourceID).Terminal(ctx, ref, cols, rows, prompt, changed)
	if err != nil {
		return nil, err
	}
	return &ManagedTerminal{terminal: stream}, nil
}

func (a *App) OpenManagedDesktop(parent context.Context, ref asset.Ref, w, h int, prompt ManagedPrompt, notify func()) (*DesktopSession, asset.Choice, error) {
	ctx, finish, err := a.desktopContext(parent, "")
	if err != nil {
		return nil, asset.Choice{}, err
	}
	tunnel, err := a.managedLogin(ref.SourceID).Desktop(ctx, ref, w, h, prompt, notify)
	if err != nil {
		finish()
		return nil, asset.Choice{}, err
	}
	s := remotedesktop.StartMetered(tunnel.Context, tunnel, tunnel.Policy, false, notify, tunnel.Meter())
	go func() { <-s.Done(); finish() }()
	return s, tunnel.Choice, nil
}
