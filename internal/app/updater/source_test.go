package updater

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

// useUpdateServer routes test update hosts to a local TLS server for one test.
func useUpdateServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	previous := directTransport
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	var dialer net.Dialer
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, server.Listener.Addr().String())
	}
	directTransport = transport
	t.Cleanup(func() { directTransport = previous })
	return server
}

func TestSourceMirrorPrefixesGitHubDownloads(t *testing.T) {
	var path, agent string
	useUpdateServer(t, func(w http.ResponseWriter, r *http.Request) {
		path, agent = r.URL.Path, r.Header.Get("User-Agent")
		io.WriteString(w, "manifest")
	})
	body, err := Source{Mirror: "https://mirror.example/"}.Manifest(t.Context(), false)
	if err != nil {
		t.Fatalf("Manifest: %v", err)
	}
	data, _ := io.ReadAll(body)
	body.Close()
	want := "/https://github.com/" + Repository + "/releases/latest/download/update-" + manifestTargetFor(runtime.GOOS, runtime.GOARCH, resolveExecutable) + ".json"
	if string(data) != "manifest" || path != want || agent != "burrow-updater" {
		t.Fatalf("mirror request = %q (agent %q, body %q), want %q", path, agent, data, want)
	}
}

func TestManifestTargetDetectsUniversalMachO(t *testing.T) {
	dir := t.TempDir()
	fat32 := filepath.Join(dir, "fat32")
	fat64 := filepath.Join(dir, "fat64")
	thin := filepath.Join(dir, "thin")
	if err := os.WriteFile(fat32, []byte{0xca, 0xfe, 0xba, 0xbe, 0x00, 0x00, 0x00, 0x02}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fat64, []byte{0xca, 0xfe, 0xba, 0xbf, 0x00, 0x00, 0x00, 0x02}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(thin, []byte{0xcf, 0xfa, 0xed, 0xfe, 0x0c, 0x00, 0x00, 0x01}, 0o600); err != nil {
		t.Fatal(err)
	}

	if got := manifestTargetFor("darwin", "arm64", func() (string, error) { return fat32, nil }); got != "darwin-universal" {
		t.Fatalf("fat32 darwin target = %q, want darwin-universal", got)
	}
	if got := manifestTargetFor("darwin", "amd64", func() (string, error) { return fat64, nil }); got != "darwin-universal" {
		t.Fatalf("fat64 darwin target = %q, want darwin-universal", got)
	}
	if got := manifestTargetFor("darwin", "arm64", func() (string, error) { return thin, nil }); got != "darwin-arm64" {
		t.Fatalf("thin darwin target = %q, want darwin-arm64", got)
	}
	if got := manifestTargetFor("linux", "amd64", func() (string, error) { return fat32, nil }); got != "linux-amd64" {
		t.Fatalf("non-darwin target = %q, want linux-amd64", got)
	}
	if got := manifestTargetFor("darwin", "arm64", func() (string, error) { return "", errors.New("boom") }); got != "darwin-arm64" {
		t.Fatalf("fallback darwin target = %q, want darwin-arm64", got)
	}

	if runtime.GOOS == "darwin" {
		previous := resolveExecutable
		resolveExecutable = func() (string, error) { return fat32, nil }
		t.Cleanup(func() { resolveExecutable = previous })

		var gotPath string
		useUpdateServer(t, func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			io.WriteString(w, "{}")
		})
		body, err := (Source{}).Manifest(t.Context(), false)
		if err != nil {
			t.Fatalf("Manifest: %v", err)
		}
		body.Close()
		want := "/" + Repository + "/releases/latest/download/update-darwin-universal.json"
		if gotPath != want {
			t.Fatalf("universal Manifest request = %q, want %q", gotPath, want)
		}
	}
}

func TestSourceMirrorLeavesOtherHostsAlone(t *testing.T) {
	var path string
	useUpdateServer(t, func(w http.ResponseWriter, r *http.Request) { path = r.URL.Path })
	// Only github.com URLs are rewritten; GitHub release asset CDN URLs are fetched as given.
	body, err := Source{Mirror: "https://mirror.example"}.Open(t.Context(), "https://objects.githubusercontent.com/burrow/asset.zip")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	body.Close()
	if path != "/burrow/asset.zip" {
		t.Fatalf("request path = %q, want /burrow/asset.zip", path)
	}
}

func TestSourceRequiresHTTPSAndSuccess(t *testing.T) {
	useUpdateServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/"+Repository+"/releases" {
			io.WriteString(w, `[{"tag_name":"   "}]`)
			return
		}
		http.NotFound(w, r)
	})
	if body, err := (Source{}).Open(t.Context(), "http://github.com/"+Repository+"/releases/latest/download/asset.zip"); err == nil {
		body.Close()
		t.Fatal("downloaded an update over plain HTTP")
	} else if !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("plain HTTP error does not name the requirement: %v", err)
	}
	if body, err := (Source{}).Open(t.Context(), "https://github.com/"+Repository+"/releases/latest/download/missing.json"); err == nil {
		body.Close()
		t.Fatal("a 404 response was returned as update content")
	} else if !strings.Contains(err.Error(), "404") {
		t.Fatalf("status error does not carry the response status: %v", err)
	}
	if body, err := (Source{}).Manifest(t.Context(), true); err == nil {
		body.Close()
		t.Fatal("Manifest accepted an empty tag_name")
	}
}

func TestSourceBlocksUnsafeRedirects(t *testing.T) {
	tests := []struct {
		name     string
		location string
	}{
		{name: "https to http", location: "http://objects.githubusercontent.com/asset.zip"},
		{name: "loopback ipv4", location: "https://127.0.0.1:8443/asset.zip"},
		{name: "loopback ipv6", location: "https://[::1]:8443/asset.zip"},
		{name: "localhost", location: "https://localhost:8443/asset.zip"},
		{name: "link-local", location: "https://169.254.169.254/latest/meta-data"},
		{name: "private ipv4", location: "https://10.0.0.1/asset.zip"},
		{name: "shared address", location: "https://100.64.0.1/asset.zip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useUpdateServer(t, func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, tt.location, http.StatusFound)
			})
			if body, err := (Source{}).Open(t.Context(), "https://github.com/"+Repository+"/releases/latest/download/asset.zip"); err == nil {
				body.Close()
				t.Fatalf("redirect to %q unexpectedly succeeded", tt.location)
			}
		})
	}

	t.Run("excessive redirects", func(t *testing.T) {
		useUpdateServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://objects.githubusercontent.com/hop", http.StatusFound)
		})
		if body, err := (Source{}).Open(t.Context(), "https://github.com/"+Repository+"/releases/latest/download/asset.zip"); err == nil {
			body.Close()
			t.Fatal("more than 5 redirects unexpectedly succeeded")
		}
	})
}

func TestMirrorAndOriginValidation(t *testing.T) {
	invalidMirrors := []string{
		"http://mirror.example",
		"https://127.0.0.1:8443",
		"https://[::1]:8443",
		"https://localhost",
		"https://localhost.",
		"https://169.254.169.254",
		"https://192.168.1.10",
		"https://0.0.0.8",
		"https://100.64.0.1",
		"https://198.19.0.1",
		"https://[::ffff:100.64.0.1]",
		"https://user:pass@mirror.example",
		"https://mirror.example?token=1",
		"https://mirror.example#frag",
		"https:///missing-host",
	}
	validURL := "https://github.com/" + Repository + "/releases/latest/download/update-" + runtime.GOOS + "-" + runtime.GOARCH + ".json"
	for _, mirror := range invalidMirrors {
		prefs := svccatalog.DefaultPreferences(svccatalog.DefaultTerminalConfig())
		prefs.UpdateMirror = mirror
		if err := svccatalog.ValidatePreferences(prefs, nil, []string{"zh-Hans", "en"}); err == nil {
			t.Errorf("ValidatePreferences accepted invalid UpdateMirror %q", mirror)
		}
		if body, err := (Source{Mirror: mirror}).Open(t.Context(), validURL); err == nil {
			body.Close()
			t.Errorf("Source.Open accepted invalid mirror %q", mirror)
		}
	}

	// Untrusted manifest download URLs must be rejected before fetching.
	useUpdateServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("untrusted URL should not be fetched: %s", r.URL)
	})
	for _, badURL := range []string{
		"https://evil.example/update.zip",
		"https://github.com/other/repo/releases/latest/download/update.zip",
		"https://github.com/" + Repository + "/releases/../../other/evil",
	} {
		if body, err := (Source{}).Open(t.Context(), badURL); err == nil {
			body.Close()
			t.Errorf("Source.Open accepted untrusted URL %q", badURL)
		}
	}

	prefs := svccatalog.DefaultPreferences(svccatalog.DefaultTerminalConfig())
	prefs.UpdateMirror = "https://mirror.example/"
	if err := svccatalog.ValidatePreferences(prefs, nil, []string{"zh-Hans", "en"}); err != nil {
		t.Fatalf("ValidatePreferences rejected valid mirror: %v", err)
	}
}

func TestUpdateIPPolicy(t *testing.T) {
	for _, raw := range []string{"0.255.255.255", "100.127.255.255", "198.18.0.1", "::ffff:198.19.255.255"} {
		ip := netip.MustParseAddr(raw)
		if err := svccatalog.ValidateUpdateIP(ip); err == nil {
			t.Errorf("accepted non-public address %s", ip)
		}
	}
	for _, raw := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		ip := netip.MustParseAddr(raw)
		if err := svccatalog.ValidateUpdateIP(ip); err != nil {
			t.Errorf("public address %s rejected: %v", ip, err)
		}
	}
}

func TestSystemUpdateTransportUsesCheckedDirectRouteAndPreservesProxy(t *testing.T) {
	open := func(ctx context.Context, transport *updateProxyTransport) (io.ReadCloser, error) {
		previous := proxyTransport
		proxyTransport = func() *updateProxyTransport { return transport }
		defer func() { proxyTransport = previous }()
		source := Source{Mirror: "https://mirror.example", SystemProxy: true}
		return source.Open(ctx, GitHubBase+Repository+"/releases/latest/download/asset.zip")
	}

	t.Run("direct route", func(t *testing.T) {
		errChecked := errors.New("checked dialer reached")
		direct := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, errChecked
		}}
		rt := newUpdateProxyTransport(direct, func(*http.Request) (*url.URL, error) { return nil, nil })
		if body, err := open(t.Context(), rt); !errors.Is(err, errChecked) {
			if body != nil {
				body.Close()
			}
			t.Fatalf("direct route did not use the checked transport: %v", err)
		}
	})

	t.Run("selected local proxy", func(t *testing.T) {
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodConnect || r.Host != "mirror.example:443" {
				t.Errorf("unexpected proxy request: %s %s", r.Method, r.Host)
			}
			http.Error(w, "test proxy response", http.StatusProxyAuthRequired)
		}))
		t.Cleanup(proxy.Close)
		proxyURL, err := url.Parse(proxy.URL)
		if err != nil {
			t.Fatal(err)
		}
		lookups := 0
		rt := newUpdateProxyTransport(&http.Transport{}, func(*http.Request) (*url.URL, error) {
			lookups++
			return proxyURL, nil
		})
		if body, err := open(t.Context(), rt); err == nil || !strings.Contains(err.Error(), "Proxy Authentication Required") {
			if body != nil {
				body.Close()
			}
			t.Fatalf("expected a response from the selected proxy: %v", err)
		}
		if lookups != 1 {
			t.Fatalf("proxy selection invoked %d times, want 1", lookups)
		}
	})

	t.Run("custom ProxyLookup callback", func(t *testing.T) {
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "custom proxy", http.StatusProxyAuthRequired)
		}))
		t.Cleanup(proxy.Close)
		proxyURL, err := url.Parse(proxy.URL)
		if err != nil {
			t.Fatal(err)
		}
		var calls int
		src := Source{
			Mirror:      "https://mirror.example",
			SystemProxy: true,
			ProxyLookup: func(*http.Request) (*url.URL, error) {
				calls++
				return proxyURL, nil
			},
		}
		if body, err := src.Open(t.Context(), GitHubBase+Repository+"/releases/latest/download/asset.zip"); err == nil || !strings.Contains(err.Error(), "Proxy Authentication Required") {
			if body != nil {
				body.Close()
			}
			t.Fatalf("expected custom ProxyLookup response, got %v", err)
		}
		if calls != 1 {
			t.Fatalf("custom ProxyLookup calls = %d, want 1", calls)
		}
	})
}

func TestSourceWaitsForReadyAndTimesOutStalledBody(t *testing.T) {
	ready := make(chan struct{})
	appCtx, appCancel := context.WithCancel(t.Context())
	src := Source{Ready: ready, AppCtx: appCtx, IsReady: func() bool { return false }}

	// While locked, Manifest must wait until ready or app cancellation without hitting network.
	done := make(chan error, 1)
	go func() {
		_, err := src.Manifest(t.Context(), false)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Manifest returned early while locked: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	appCancel()
	if err := <-done; err == nil {
		t.Fatal("Manifest succeeded after app cancel while locked")
	}

	// Ready closed while IsReady returns false must return UnavailableErr / default error.
	close(ready)
	sentinel := errors.New("app locked")
	if _, err := (Source{
		Ready:          ready,
		IsReady:        func() bool { return false },
		UnavailableErr: sentinel,
	}).Manifest(t.Context(), false); !errors.Is(err, sentinel) {
		t.Fatalf("Manifest unavailable error = %v, want %v", err, sentinel)
	}
	if _, err := (Source{
		Ready:   ready,
		IsReady: func() bool { return false },
	}).Manifest(t.Context(), false); !errors.Is(err, errUpdateUnavailable) {
		t.Fatalf("Manifest default unavailable error = %v, want %v", err, errUpdateUnavailable)
	}

	// stalledReadCloser must close an idle stream after its stall timeout.
	pr, pw := io.Pipe()
	defer pw.Close()
	wrapped := newStalledReadCloser(pr, 30*time.Millisecond)
	buf := make([]byte, 8)
	if _, err := wrapped.Read(buf); err == nil {
		t.Fatal("stalledReadCloser did not abort stalled reader")
	}
}
