package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/netproxy"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

const (
	updateRepository = "zeroy1024/Burrow"
	updateGitHub     = "https://github.com/"
	updateGitHubAPI  = "https://api.github.com"
)

const updateBodyStallTimeout = 60 * time.Second

// directTransport ignores both the system proxy and the proxy environment.
var directTransport = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 30 * time.Second
	return transport
}()

var proxyTransport = sync.OnceValue(func() *http.Transport {
	transport := netproxy.Transport().Clone()
	transport.ResponseHeaderTimeout = 30 * time.Second
	return transport
})

// stalledReadCloser aborts an update response body if no bytes arrive within
// timeout, preventing a dropped TCP connection from wedging the updater.
type stalledReadCloser struct {
	body    io.ReadCloser
	timeout time.Duration
	mu      sync.Mutex
	timer   *time.Timer
	closed  bool
}

func newStalledReadCloser(body io.ReadCloser, timeout time.Duration) io.ReadCloser {
	s := &stalledReadCloser{body: body, timeout: timeout}
	s.timer = time.AfterFunc(timeout, func() { _ = s.Close() })
	return s
}

func (s *stalledReadCloser) Read(p []byte) (int, error) {
	s.mu.Lock()
	if !s.closed && s.timer != nil {
		s.timer.Reset(s.timeout)
	}
	s.mu.Unlock()
	return s.body.Read(p)
}

func (s *stalledReadCloser) Close() error {
	s.mu.Lock()
	already := s.closed
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	if already {
		return nil
	}
	return s.body.Close()
}

// updateSource serves the manifests and archives that the release workflow
// publishes to GitHub Releases. MyGo still verifies every download against
// the public key built into the app, so a mirror cannot change its content.
type updateSource struct {
	systemProxy bool
	// mirror is prefixed to github.com URLs, e.g. https://mirror.example/.
	mirror  string
	ready   <-chan struct{}
	appCtx  context.Context
	isReady func() bool
}

func (s updateSource) waitReady(ctx context.Context) error {
	if s.ready != nil {
		var appDone <-chan struct{}
		if s.appCtx != nil {
			appDone = s.appCtx.Done()
		}
		select {
		case <-s.ready:
		case <-ctx.Done():
			return ctx.Err()
		case <-appDone:
			return s.appCtx.Err()
		}
	}
	if s.isReady != nil && !s.isReady() {
		return errAppUnavailable
	}
	return nil
}

func (s updateSource) Manifest(ctx context.Context, prereleases bool) (io.ReadCloser, error) {
	if err := s.waitReady(ctx); err != nil {
		return nil, err
	}
	name := "update-" + runtime.GOOS + "-" + runtime.GOARCH + ".json"
	release := "latest/download"
	if prereleases {
		// The latest release never is a prerelease; the newest listed one may be.
		body, err := s.get(ctx, updateGitHubAPI+"/repos/"+updateRepository+"/releases?per_page=1")
		if err != nil {
			return nil, err
		}
		var releases []struct {
			TagName string `json:"tag_name"`
		}
		err = json.NewDecoder(io.LimitReader(body, 16<<20)).Decode(&releases)
		body.Close()
		if err != nil {
			return nil, fmt.Errorf("reading the releases of %s: %w", updateRepository, err)
		}
		if len(releases) == 0 || strings.TrimSpace(releases[0].TagName) == "" {
			return nil, fmt.Errorf("%s has no published release", updateRepository)
		}
		release = "download/" + url.PathEscape(strings.TrimSpace(releases[0].TagName))
	}
	return s.Open(ctx, updateGitHub+updateRepository+"/releases/"+release+"/"+name)
}

func (s updateSource) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if err := allowedUpdateAssetURL(rawURL); err != nil {
		return nil, err
	}
	mirror, err := validateUpdateMirror(s.mirror)
	if err != nil {
		return nil, err
	}
	if mirror != "" && strings.HasPrefix(rawURL, updateGitHub) {
		rawURL = mirror + "/" + rawURL
	}
	return s.get(ctx, rawURL)
}

func (s updateSource) get(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	target, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if target.Scheme != "https" || target.Host == "" || target.User != nil {
		return nil, fmt.Errorf("refusing to download %s: updates need HTTPS", rawURL)
	}
	if err := validateUpdateRemoteHost(target.Host); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	// GitHub's API rejects requests without a User-Agent.
	request.Header.Set("User-Agent", "burrow-updater")
	transport := directTransport
	if s.systemProxy {
		transport = proxyTransport()
	}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: checkUpdateRedirect,
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("GET %s: %s", rawURL, response.Status)
	}
	return newStalledReadCloser(response.Body, updateBodyStallTimeout), nil
}

func validateUpdateMirror(raw string) (string, error) {
	mirror := strings.TrimSpace(raw)
	if mirror == "" {
		return "", nil
	}
	u, err := url.Parse(mirror)
	if err != nil {
		return "", fmt.Errorf("invalid update mirror URL: %w", err)
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid update mirror URL %q: updates need HTTPS without credentials, query, or fragment", mirror)
	}
	if err := validateUpdateRemoteHost(u.Host); err != nil {
		return "", err
	}
	return strings.TrimSuffix(mirror, "/"), nil
}

func allowedUpdateAssetURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	if u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("refusing to download %s: updates need HTTPS", rawURL)
	}
	if u.Port() != "" {
		return fmt.Errorf("refusing update download URL with explicit port %q", rawURL)
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." {
			return fmt.Errorf("refusing update download URL with traversal segment %q", rawURL)
		}
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "github.com":
		if strings.HasPrefix(u.Path, "/"+updateRepository+"/releases/") {
			return nil
		}
	case "objects.githubusercontent.com", "release-assets.githubusercontent.com", "github-releases.githubusercontent.com":
		return nil
	}
	return fmt.Errorf("refusing update download URL from untrusted origin %q", rawURL)
}

func validateUpdateRemoteHost(host string) error {
	if host == "" {
		return errors.New("update URL is missing a host")
	}
	hostname := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		hostname = h
	}
	hostname = strings.Trim(hostname, "[]")
	if strings.EqualFold(hostname, "localhost") || strings.HasSuffix(strings.ToLower(hostname), ".localhost") {
		return fmt.Errorf("refusing local update host %q", hostname)
	}
	if ip, err := netip.ParseAddr(hostname); err == nil {
		ip = ip.Unmap()
		if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() {
			return fmt.Errorf("refusing non-public update IP %s", ip)
		}
	}
	return nil
}

func checkUpdateRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 5 {
		return errors.New("stopped after 5 update redirects")
	}
	if req.URL == nil || req.URL.Scheme != "https" || req.URL.Host == "" || req.URL.User != nil {
		return fmt.Errorf("refusing update redirect to %v: updates need HTTPS", req.URL)
	}
	return validateUpdateRemoteHost(req.URL.Host)
}

// applyUpdatePreferences makes later checks use the current channel, proxy
// and mirror. A check already under way keeps the source it started with.
func (a *app) applyUpdatePreferences() {
	mygo.Updater.SetPrereleases(a.prefs.UpdateChannel == "preview")
	mygo.Updater.SetSource(updateSource{
		systemProxy: a.prefs.UpdateSystemProxy,
		mirror:      a.prefs.UpdateMirror,
		ready:       a.updateReadyCh,
		appCtx:      a.ctx,
		isReady:     a.updatesAllowed,
	})
}

func (a *app) updateSettings(c *ui.Context) {
	t := theme.Current()
	a.settingsGroup(c, "UpdateTitle", locales.T("updateTitle"), "", []settingField{
		{"UpdateCheck", locales.T("updateCheck"), fmt.Sprintf(locales.T("updateCurrentVersion"), appVersion()), "", func() {
			uikit.Button(c, locales.T("updateCheck"), uikit.ButtonProps{}).OnClick(updater.CheckForUpdates)
		}},
		{"UpdateAutomatic", locales.T("updateAutomatic"), locales.T("updateAutomaticDetail"), "", func() {

			automatic := updater.AutomaticChecks()
			if uikit.Switch(c, &automatic, uikit.ToggleProps{
				Label: locales.T("updateAutomatic"), Motion: a.motion(c),
			}).Size(t.Size.SwitchWidth, t.Size.SwitchHeight).Label(locales.T("updateAutomatic")).Changed() {
				updater.SetAutomaticChecks(automatic)
			}
		}},
		{"UpdateChannel", locales.T("updateChannel"), locales.T("updateChannelDetail"), "", func() {
			values := []string{"stable", "preview"}
			a.settingsSegment(c, "update-channel", locales.T("updateChannel"),
				[]string{locales.T("updateChannelStable"), locales.T("updateChannelPreview")},
				slices.Index(values, a.prefs.UpdateChannel), func(index int) {
					a.prefs.UpdateChannel = values[index]
					a.updatePreferencesChanged()
				})
		}},
		{"UpdateSystemProxy", locales.T("updateSystemProxy"), locales.T("updateSystemProxyDetail"), "", func() {

			if uikit.Switch(c, &a.prefs.UpdateSystemProxy, uikit.ToggleProps{
				Label: locales.T("updateSystemProxy"), Motion: a.motion(c),
			}).Size(t.Size.SwitchWidth, t.Size.SwitchHeight).Label(locales.T("updateSystemProxy")).Changed() {
				a.updatePreferencesChanged()
			}
		}},
		{"UpdateMirror", locales.T("updateMirror"), locales.T("updateMirrorDetail"), "", func() {
			if !a.settingsUI.updateMirrorLoaded {
				a.settingsUI.updateMirrorDraft = a.prefs.UpdateMirror
				a.settingsUI.updateMirrorLoaded = true
			}
			ui.Column(c).Gap(4).Width(t.Size.SettingsSelect).Children(func() {
				input := uikit.Input(c, &a.settingsUI.updateMirrorDraft, uikit.InputProps{
					Mono: true, Label: locales.T("updateMirror"), Placeholder: "https://", DeferStyle: true,
				}).FillWidth()
				_, err := validateUpdateMirror(a.settingsUI.updateMirrorDraft)
				errText := ""
				if err != nil {
					errText = locales.ErrorText(err).String()
				}
				uikit.StyleFormControl(input, errText)
				if errText != "" {
					uikit.FieldMessage(c, errText, uikit.FieldMessageProps{Tone: uikit.ToneDanger})
				} else if input.Changed() {
					_ = a.commitUpdateMirrorDraft(a.settingsUI.updateMirrorDraft)
				}
			})
		}},
	})
}

func (a *app) commitUpdateMirrorDraft(raw string) error {
	mirror, err := validateUpdateMirror(raw)
	if err != nil {
		return err
	}
	if mirror != a.prefs.UpdateMirror {
		a.prefs.UpdateMirror = mirror
		a.updatePreferencesChanged()
	}
	return nil
}

func (a *app) updatePreferencesChanged() {
	a.applyUpdatePreferences()
	a.preferencesChanged()
}
