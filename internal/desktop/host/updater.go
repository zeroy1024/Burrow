package host

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/netproxy"
	"github.com/zeroy1024/Burrow/internal/app/updater"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
)

const (
	UpdateRepository = updater.Repository
	UpdateGitHub     = updater.GitHubBase
)

var errUpdateUnavailable = locales.Err("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

// UpdateSource serves verified GitHub Releases manifests and archives.
type UpdateSource = updater.Source

// UpdateConfig configures the updater channel, network settings, and lifecycle
// readiness gate.
type UpdateConfig = updater.Config

// ReleaseUpdate describes a newer signed release discovered by UpdaterBackend.
type ReleaseUpdate = updater.ReleaseUpdate

// UpdaterBackend abstracts the platform self-updater so UpdateManager can be
// tested or reused outside packaged MyGo builds.
type UpdaterBackend = updater.Backend

// ErrUpdatesDisabled reports that this build cannot self-update.
var ErrUpdatesDisabled = updater.ErrUpdatesDisabled

// ValidateUpdateMirror validates and normalizes an optional GitHub mirror URL.
func ValidateUpdateMirror(raw string) (string, error) {
	return updater.ValidateMirror(raw)
}

// ConfigureUpdater applies the updater channel and source to MyGo's updater so
// subsequent checks use the current preferences and OS system proxy settings.
func ConfigureUpdater(cfg UpdateConfig) {
	proxyLookup := cfg.ProxyLookup
	if proxyLookup == nil {
		proxyLookup = netproxy.Proxy
	}
	unavailableErr := cfg.UnavailableErr
	if unavailableErr == nil {
		unavailableErr = errUpdateUnavailable
	}
	mygo.Updater.SetPrereleases(cfg.Prereleases)
	mygo.Updater.SetSource(updater.Source{
		SystemProxy:    cfg.SystemProxy,
		Mirror:         cfg.Mirror,
		ProxyLookup:    proxyLookup,
		Ready:          cfg.Ready,
		AppCtx:         cfg.AppCtx,
		IsReady:        cfg.IsReady,
		UnavailableErr: unavailableErr,
	})
}

// MyGoUpdaterBackend implements UpdaterBackend using mygo.Updater.
type MyGoUpdaterBackend struct{}

// Enabled reports whether this build can update itself in place.
func (MyGoUpdaterBackend) Enabled() bool {
	return mygo.Updater.Enabled()
}

// Check queries the configured update source for a newer signed release.
func (MyGoUpdaterBackend) Check(ctx context.Context) (*ReleaseUpdate, error) {
	up, err := mygo.Updater.Check(ctx)
	if err != nil {
		if errors.Is(err, mygo.ErrUpdatesDisabled) {
			return nil, fmt.Errorf("%w: %w", updater.ErrUpdatesDisabled, err)
		}
		return nil, err
	}
	if up == nil {
		return nil, nil
	}
	return &ReleaseUpdate{
		Version: up.Version,
		Notes:   up.Notes,
		Date:    up.Date,
		Install: up.Install,
	}, nil
}

// IsDev reports whether the application is running as a development build.
func IsDev() bool {
	return mygo.IsDev()
}

// OnPowerResume registers fn to run when the system wakes from sleep.
func OnPowerResume(fn func()) (off func()) {
	return mygo.Power.OnResume(fn)
}

// OpenPluginAsset reuses the updater's proxy, mirror and validated origins.
func OpenPluginAsset(ctx context.Context, cfg UpdateConfig, name string) (io.ReadCloser, error) {
	return (updater.Source{SystemProxy: cfg.SystemProxy, Mirror: cfg.Mirror, ProxyLookup: netproxy.Proxy,
		Ready: cfg.Ready, AppCtx: cfg.AppCtx, IsReady: cfg.IsReady, UnavailableErr: errUpdateUnavailable}).ReleaseFile(ctx, cfg.Prereleases, name)
}
