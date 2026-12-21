package updater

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
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

const (
	Repository = "zeroy1024/Burrow"
	GitHubBase = "https://github.com/"

	githubAPI        = "https://api.github.com"
	bodyStallTimeout = 60 * time.Second
)

// ErrUpdatesDisabled reports that this build cannot self-update.
var ErrUpdatesDisabled = errors.New("updates are disabled in this build")

var errUpdateUnavailable = errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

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
	if err := app.ValidateUpdateRemoteHost(host); err != nil {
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
		if err := app.ValidateUpdateIP(ip); err != nil {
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

var sharedProxiedTransport = func() *http.Transport {
	proxied := http.DefaultTransport.(*http.Transport).Clone()
	proxied.ResponseHeaderTimeout = 30 * time.Second
	proxied.Proxy = func(req *http.Request) (*url.URL, error) {
		proxy, _ := req.Context().Value(updateProxyKey{}).(*url.URL)
		if proxy == nil {
			return nil, errors.New("update proxy transport requires a selected proxy")
		}
		return proxy, nil
	}
	return proxied
}()

type updateProxyTransport struct {
	direct  http.RoundTripper
	proxied *http.Transport
	lookup  func(*http.Request) (*url.URL, error)
}

func newUpdateProxyTransport(direct http.RoundTripper, lookup func(*http.Request) (*url.URL, error)) *updateProxyTransport {
	return &updateProxyTransport{direct: direct, proxied: sharedProxiedTransport, lookup: lookup}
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
	return newUpdateProxyTransport(directTransport, http.ProxyFromEnvironment)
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

// Source serves the manifests and archives that the release workflow publishes
// to GitHub Releases. The platform updater backend still verifies every
// download against its built-in public key, so a mirror cannot alter content.
type Source struct {
	SystemProxy bool
	// Mirror is prefixed to github.com URLs, e.g. https://mirror.example/.
	Mirror string
	// ProxyLookup optionally overrides system proxy resolution when SystemProxy
	// is enabled. When nil, http.ProxyFromEnvironment is used.
	ProxyLookup    func(*http.Request) (*url.URL, error)
	Ready          <-chan struct{}
	AppCtx         context.Context
	IsReady        func() bool
	UnavailableErr error
}

func (s Source) waitReady(ctx context.Context) error {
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

var resolveExecutable = os.Executable

func isUniversalMachO(path string) bool {
	if path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return magic == [4]byte{0xca, 0xfe, 0xba, 0xbe} ||
		magic == [4]byte{0xbe, 0xba, 0xfe, 0xca} ||
		magic == [4]byte{0xca, 0xfe, 0xba, 0xbf} ||
		magic == [4]byte{0xbf, 0xba, 0xfe, 0xca}
}

func manifestTargetFor(goos, goarch string, executable func() (string, error)) string {
	if goos == "darwin" && executable != nil {
		if path, err := executable(); err == nil && isUniversalMachO(path) {
			return "darwin-universal"
		}
	}
	return goos + "-" + goarch
}

// Manifest fetches the platform update manifest from GitHub Releases.
func (s Source) Manifest(ctx context.Context, prereleases bool) (io.ReadCloser, error) {
	return s.ReleaseFile(ctx, prereleases, "update-"+manifestTargetFor(runtime.GOOS, runtime.GOARCH, resolveExecutable)+".json")
}

// ReleaseFile resolves a host-selected artifact under the configured release channel.
func (s Source) ReleaseFile(ctx context.Context, prereleases bool, name string) (io.ReadCloser, error) {
	if name == "" || strings.ContainsAny(name, "/\\?#%") || name == "." || name == ".." {
		return nil, errors.New("invalid release file")
	}
	if err := s.waitReady(ctx); err != nil {
		return nil, err
	}
	release := "latest/download"
	if prereleases {
		// The latest release never is a prerelease; the newest listed one may be.
		body, err := s.get(ctx, githubAPI+"/repos/"+Repository+"/releases?per_page=1")
		if err != nil {
			return nil, err
		}
		var releases []struct {
			TagName string `json:"tag_name"`
		}
		err = json.NewDecoder(io.LimitReader(body, 16<<20)).Decode(&releases)
		body.Close()
		if err != nil {
			return nil, fmt.Errorf("reading the releases of %s: %w", Repository, err)
		}
		if len(releases) == 0 || strings.TrimSpace(releases[0].TagName) == "" {
			return nil, fmt.Errorf("%s has no published release", Repository)
		}
		release = "download/" + url.PathEscape(strings.TrimSpace(releases[0].TagName))
	}
	return s.Open(ctx, GitHubBase+Repository+"/releases/"+release+"/"+name)
}

// Open validates and opens a release manifest or archive download stream.
func (s Source) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if err := s.waitReady(ctx); err != nil {
		return nil, err
	}
	if err := allowedUpdateAssetURL(rawURL); err != nil {
		return nil, err
	}
	mirror, err := ValidateMirror(s.Mirror)
	if err != nil {
		return nil, err
	}
	if mirror != "" && strings.HasPrefix(rawURL, GitHubBase) {
		rawURL = mirror + "/" + rawURL
	}
	return s.get(ctx, rawURL)
}

func (s Source) get(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	target, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if target.Scheme != "https" || target.Host == "" || target.User != nil {
		return nil, fmt.Errorf("refusing to download %s: updates need HTTPS", rawURL)
	}
	if err := app.ValidateUpdateRemoteHost(target.Host); err != nil {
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
		if s.ProxyLookup != nil {
			transport = newUpdateProxyTransport(directTransport, s.ProxyLookup)
		} else {
			transport = proxyTransport()
		}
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
	return newStalledReadCloser(response.Body, bodyStallTimeout), nil
}

// ValidateMirror validates and normalizes an optional GitHub mirror URL.
func ValidateMirror(raw string) (string, error) {
	return app.ValidateUpdateMirror(raw)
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
		if strings.HasPrefix(u.Path, "/"+Repository+"/releases/") {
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
	return app.ValidateUpdateRemoteHost(req.URL.Host)
}

// Config describes the updater channel, network settings, and lifecycle
// readiness gate applied to a platform updater backend.
type Config struct {
	Prereleases    bool
	SystemProxy    bool
	Mirror         string
	ProxyLookup    func(*http.Request) (*url.URL, error)
	Ready          <-chan struct{}
	AppCtx         context.Context
	IsReady        func() bool
	UnavailableErr error
}

// ReleaseUpdate describes a newer signed release discovered by Backend.
type ReleaseUpdate struct {
	Version string
	Notes   string
	Date    time.Time
	Install func(ctx context.Context, progress func(downloaded, total int64)) error
}

// Backend abstracts platform-specific update discovery and in-place binary
// installation.
type Backend interface {
	Enabled() bool
	Check(ctx context.Context) (*ReleaseUpdate, error)
}

// DisabledBackend is the default no-op Backend used when a host or build does
// not provide self-update capability.
type DisabledBackend struct{}

// Enabled always returns false.
func (DisabledBackend) Enabled() bool { return false }

// Check always returns ErrUpdatesDisabled.
func (DisabledBackend) Check(context.Context) (*ReleaseUpdate, error) {
	return nil, ErrUpdatesDisabled
}
