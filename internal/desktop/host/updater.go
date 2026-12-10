package host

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
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/netproxy"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

const (
	UpdateRepository       = "zeroy1024/Burrow"
	UpdateGitHub           = "https://github.com/"
	updateGitHubAPI        = "https://api.github.com"
	updateBodyStallTimeout = 60 * time.Second
)

var errUpdateUnavailable = locales.Err("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

// directTransport ignores both the system proxy and the proxy environment, and
// validates resolved peer IPs before dialing to block DNS-rebinding SSRF.
var directTransport = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 30 * time.Second
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dialPublicUpdateAddr(ctx, dialer, network, addr)
	}
	return transport
}()

func dialPublicUpdateAddr(ctx context.Context, dialer *net.Dialer, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if err := svccatalog.ValidateUpdateRemoteHost(host); err != nil {
		return nil, err
	}
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	var allowed []netip.Addr
	for _, ip := range ips {
		ip = ip.Unmap()
		if err := svccatalog.ValidateUpdateIP(ip); err != nil {
			return nil, err
		}
		allowed = append(allowed, ip)
	}
	if len(allowed) == 0 {
		return nil, fmt.Errorf("update host %q resolved to no addresses", host)
	}
	var lastErr error
	for _, ip := range allowed {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

type updateProxyKey struct{}

type updateProxyTransport struct {
	direct  http.RoundTripper
	proxied *http.Transport
	lookup  func(*http.Request) (*url.URL, error)
}

func newUpdateProxyTransport(direct http.RoundTripper, lookup func(*http.Request) (*url.URL, error)) *updateProxyTransport {
	proxied := http.DefaultTransport.(*http.Transport).Clone()
	proxied.ResponseHeaderTimeout = 30 * time.Second
	proxied.Proxy = func(req *http.Request) (*url.URL, error) {
		proxy, _ := req.Context().Value(updateProxyKey{}).(*url.URL)
		if proxy == nil {
			return nil, errors.New("update proxy transport requires a selected proxy")
		}
		return proxy, nil
	}
	return &updateProxyTransport{direct: direct, proxied: proxied, lookup: lookup}
}

func (t *updateProxyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	proxy, err := t.lookup(req)
	if err != nil {
		return nil, err
	}
	if proxy == nil {
		return t.direct.RoundTrip(req)
	}
	// Use the selected proxy for this request. A second lookup could return
	// DIRECT, where the transport must use the checked dialer instead.
	return t.proxied.RoundTrip(req.WithContext(context.WithValue(req.Context(), updateProxyKey{}, proxy)))
}

var proxyTransport = sync.OnceValue(func() *updateProxyTransport {
	return newUpdateProxyTransport(directTransport, netproxy.Proxy)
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

// UpdateSource serves the manifests and archives that the release workflow
// publishes to GitHub Releases. MyGo still verifies every download against
// the public key built into the app, so a mirror cannot change its content.
type UpdateSource struct {
	SystemProxy bool
	// Mirror is prefixed to github.com URLs, e.g. https://mirror.example/.
	Mirror         string
	Ready          <-chan struct{}
	AppCtx         context.Context
	IsReady        func() bool
	UnavailableErr error
}

func (s UpdateSource) waitReady(ctx context.Context) error {
	if s.Ready != nil {
		var appDone <-chan struct{}
		if s.AppCtx != nil {
			appDone = s.AppCtx.Done()
		}
		select {
		case <-s.Ready:
		case <-ctx.Done():
			return ctx.Err()
		case <-appDone:
			return s.AppCtx.Err()
		}
	}
	if s.IsReady != nil && !s.IsReady() {
		if s.UnavailableErr != nil {
			return s.UnavailableErr
		}
		return errUpdateUnavailable
	}
	return nil
}

// Manifest fetches the platform update manifest from GitHub Releases.
func (s UpdateSource) Manifest(ctx context.Context, prereleases bool) (io.ReadCloser, error) {
	if err := s.waitReady(ctx); err != nil {
		return nil, err
	}
	name := "update-" + runtime.GOOS + "-" + runtime.GOARCH + ".json"
	release := "latest/download"
	if prereleases {
		// The latest release never is a prerelease; the newest listed one may be.
		body, err := s.get(ctx, updateGitHubAPI+"/repos/"+UpdateRepository+"/releases?per_page=1")
		if err != nil {
			return nil, err
		}
		var releases []struct {
			TagName string `json:"tag_name"`
		}
		err = json.NewDecoder(io.LimitReader(body, 16<<20)).Decode(&releases)
		body.Close()
		if err != nil {
			return nil, fmt.Errorf("reading the releases of %s: %w", UpdateRepository, err)
		}
		if len(releases) == 0 || strings.TrimSpace(releases[0].TagName) == "" {
			return nil, fmt.Errorf("%s has no published release", UpdateRepository)
		}
		release = "download/" + url.PathEscape(strings.TrimSpace(releases[0].TagName))
	}
	return s.Open(ctx, UpdateGitHub+UpdateRepository+"/releases/"+release+"/"+name)
}

// Open validates and opens a release manifest or archive download stream.
func (s UpdateSource) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if err := s.waitReady(ctx); err != nil {
		return nil, err
	}
	if err := allowedUpdateAssetURL(rawURL); err != nil {
		return nil, err
	}
	mirror, err := ValidateUpdateMirror(s.Mirror)
	if err != nil {
		return nil, err
	}
	if mirror != "" && strings.HasPrefix(rawURL, UpdateGitHub) {
		rawURL = mirror + "/" + rawURL
	}
	return s.get(ctx, rawURL)
}

func (s UpdateSource) get(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	target, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if target.Scheme != "https" || target.Host == "" || target.User != nil {
		return nil, fmt.Errorf("refusing to download %s: updates need HTTPS", rawURL)
	}
	if err := svccatalog.ValidateUpdateRemoteHost(target.Host); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	// GitHub's API rejects requests without a User-Agent.
	request.Header.Set("User-Agent", "burrow-updater")
	var transport http.RoundTripper = directTransport
	if s.SystemProxy {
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

// ValidateUpdateMirror validates and normalizes an optional GitHub mirror URL.
func ValidateUpdateMirror(raw string) (string, error) {
	return svccatalog.ValidateUpdateMirror(raw)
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
		if strings.HasPrefix(u.Path, "/"+UpdateRepository+"/releases/") {
			return nil
		}
	case "objects.githubusercontent.com", "release-assets.githubusercontent.com", "github-releases.githubusercontent.com":
		return nil
	}
	return fmt.Errorf("refusing update download URL from untrusted origin %q", rawURL)
}

func checkUpdateRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 5 {
		return errors.New("stopped after 5 update redirects")
	}
	if req.URL == nil || req.URL.Scheme != "https" || req.URL.Host == "" || req.URL.User != nil {
		return fmt.Errorf("refusing update redirect to %v: updates need HTTPS", req.URL)
	}
	return svccatalog.ValidateUpdateRemoteHost(req.URL.Host)
}

// UpdateConfig configures MyGo's updater channel, network settings, and
// lifecycle readiness gate.
type UpdateConfig struct {
	Prereleases    bool
	SystemProxy    bool
	Mirror         string
	Ready          <-chan struct{}
	AppCtx         context.Context
	IsReady        func() bool
	UnavailableErr error
}

// ConfigureUpdater applies the updater channel and source so subsequent checks
// use the current preferences. An in-flight check keeps the source it started with.
func ConfigureUpdater(cfg UpdateConfig) {
	mygo.Updater.SetPrereleases(cfg.Prereleases)
	mygo.Updater.SetSource(UpdateSource{
		SystemProxy:    cfg.SystemProxy,
		Mirror:         cfg.Mirror,
		Ready:          cfg.Ready,
		AppCtx:         cfg.AppCtx,
		IsReady:        cfg.IsReady,
		UnavailableErr: cfg.UnavailableErr,
	})
}

// ErrUpdatesDisabled reports that this build cannot self-update.
var ErrUpdatesDisabled = mygo.ErrUpdatesDisabled

// ReleaseUpdate describes a newer signed release discovered by UpdaterBackend.
type ReleaseUpdate struct {
	Version string
	Notes   string
	Date    time.Time
	Install func(ctx context.Context, progress func(downloaded, total int64)) error
}

// UpdaterBackend abstracts mygo.Updater so UpdateManager can be tested without
// packaged builds or network access.
type UpdaterBackend interface {
	Enabled() bool
	Check(ctx context.Context) (*ReleaseUpdate, error)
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
	if err != nil || up == nil {
		return nil, err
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
