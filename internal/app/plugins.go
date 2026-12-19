package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/pluginrpc"
	"github.com/zeroy1024/Burrow/internal/service/plugins"
)

type PluginReview = plugins.Review

func (a *App) PluginDetails(id string) (PluginReview, error) {
	if err := a.checkBusinessReady(); err != nil {
		return PluginReview{}, err
	}
	return a.plugins.Details(id)
}

func (a *App) ConfirmPlugin(ctx context.Context, id, action, path string, accepted PluginReview) error {
	defer accepted.Discard()
	return a.pluginOperation(ctx, id, action, path, &accepted)
}

type PluginInfo = plugins.Info
type PluginImpact struct{ Gateways, Hosts, Sites int }

func (a *App) PluginEnabled(id string) bool { return a.plugins.Enabled(id) }
func (a *App) Plugins() []PluginInfo {
	return a.plugins.List(a.Preferences().UpdateChannel == "preview")
}

func (a *App) PluginOperation(ctx context.Context, id, action, path string) error {
	return a.pluginOperation(ctx, id, action, path, nil)
}

func (a *App) pluginOperation(ctx context.Context, id, action, path string, accepted *PluginReview) error {
	if err := a.checkBusinessReady(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	stop := context.AfterFunc(a.ctx, cancel)
	defer stop()
	source := plugins.Source{Preview: a.Preferences().UpdateChannel == "preview"}
	if fetch := a.caps.PluginFetch; fetch != nil {
		preview := source.Preview
		source.Fetch = func(ctx context.Context, name string) (io.ReadCloser, error) { return fetch(ctx, name, preview) }
	}
	var err error
	if accepted != nil {
		switch action {
		case "install", "import":
			err = a.plugins.ConfirmInstall(ctx, id, action, path, *accepted, source.Preview)
		case "enable", "rollback":
			approved := plugins.WithApproval(ctx, func(r plugins.Review) bool { return r.Receipt() == accepted.Receipt() })
			err = a.plugins.Change(approved, id, action)
		default:
			return plugin.ErrInvalid
		}
	} else {
		switch action {
		case "refresh":
			err = a.plugins.Refresh(ctx, source)
		case "install":
			err = a.plugins.Download(ctx, id, source)
		case "import":
			err = a.plugins.Import(ctx, path)
		case "disable", "enable", "rollback", "uninstall":
			err = a.plugins.Change(ctx, id, action)
		default:
			return plugin.ErrInvalid
		}
	}
	var review *PluginReview
	if errors.As(err, &review) {
		if ctx.Err() != nil {
			review.Discard()
			return ctx.Err()
		}
		return review
	}
	if _, ok := errcode.CodeOf(err); err != nil && !ok && !errors.Is(err, context.Canceled) {
		return errcode.Wrap("pluginOperationFailed", err)
	}
	return err
}

// PluginUsage includes inherited defaults and indirect hops, counting each
// record once per capability. It never requests secrets or starts a node.
func (a *App) PluginUsage(ctx context.Context) (map[string]PluginImpact, error) {
	if err := a.checkBusinessReady(); err != nil {
		return nil, err
	}
	sites, err := a.Sources(ctx)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]PluginImpact)
	catalog := a.CatalogSnapshot()
	for _, g := range catalog.Gateways {
		if plugin.Known(g.Kind) {
			v := counts[g.Kind]
			v.Gateways++
			counts[g.Kind] = v
		}
	}
	add := func(route []profile.GatewayHop, site bool) {
		for _, hop := range route {
			if !plugin.Known(hop.Kind) {
				continue
			}
			v := counts[hop.Kind]
			if site {
				v.Sites++
			} else {
				v.Hosts++
			}
			counts[hop.Kind] = v
			break
		}
	}
	for _, h := range catalog.Hosts {
		if id := h.Endpoint.Protocol; id == plugin.RDP || id == plugin.VNC {
			v := counts[id]
			v.Hosts++
			counts[id] = v
		}
		route, e := a.catalog.CaptureGatewayRoute(h.Endpoint)
		if e == nil {
			add(route, false)
		}
	}
	if len(sites) > 0 {
		counts[plugin.JumpServer] = PluginImpact{Sites: len(sites)}
	}
	for _, src := range sites {
		route, e := a.catalog.ResolveGatewayRoute(src.Gateway)
		if e == nil {
			add(route, true)
		}
	}
	return counts, nil
}

func (a *App) PluginCatalogError() error {
	if err := a.plugins.CatalogError(); err != nil {
		if errcode.IsCode(err, "pluginCleanupFailed") {
			return err
		}
		return errcode.Wrap("pluginCatalogFailed", err)
	}
	return nil
}

func (a *App) PluginLoadError() error {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	if a.pluginLoadErr != nil {
		return errcode.Wrap("pluginStoreFailed", a.pluginLoadErr)
	}
	return nil
}

// PluginPreflight only inspects references in the already loaded catalog.
// It needs neither the vault nor an index download during an app upgrade.
func (a *App) PluginPreflight(hasSites, firstUse bool) []string {
	snap := a.CatalogSnapshot()
	refs := map[string]bool{plugin.JumpServer: hasSites}
	for _, g := range snap.Gateways {
		refs[g.Kind] = true
	}
	for _, host := range snap.Hosts {
		if id := host.Endpoint.Protocol; id == plugin.RDP || id == plugin.VNC {
			refs[id] = true
		}
	}
	var names []string
	for _, info := range a.Plugins() {
		if !refs[info.ID] || info.Enabled && !info.Broken {
			continue
		}
		if firstUse && info.PreviouslyInstalled && !info.Broken {
			continue
		}
		names = append(names, info.Name)
	}
	return names
}

// A saved desktop or site can require two independent providers. Report
// both before looking up a password or acquiring the underlying gateway.
func (a *App) checkConnectionPlugins(primary string, route []profile.GatewayHop) error {
	var missing []string
	var issue error
	check := func(id string) {
		if err := pluginrpc.Check(a.launcher, id); err != nil {
			missing = append(missing, plugin.Name(id))
			issue = err
		}
	}
	if primary != "" {
		check(primary)
	}
	for _, hop := range route {
		if plugin.Known(hop.Kind) {
			check(hop.Kind)
		}
	}
	if len(missing) > 1 {
		return errcode.Named("pluginRequired", "names", strings.Join(missing, ", "))
	}
	return issue
}
