//go:build jumpserverintegration

// Package jumpserver creates a disposable HTTPS proxy for the integration suites.
package jumpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

// Keep the Docker network internal, including Core and Koko. A loopback TLS
// reverse proxy passes requests through stdin/stdout to those two services.
// No secret, database, workspace or cloud host is mounted inside the site.
const proxySocket = `
import os, socket, sys, threading
peer = socket.create_connection((sys.argv[1], int(sys.argv[2])), 10)
peer.settimeout(None)
def upload():
    try:
        while chunk := os.read(0,32768):
            peer.sendall(chunk)
    finally:
        peer.shutdown(socket.SHUT_RDWR)
threading.Thread(target=upload, daemon=True).start()
while chunk := peer.recv(32768):
    sys.stdout.buffer.write(chunk)
    sys.stdout.buffer.flush()
`

type Site struct {
	Project  string
	Source   asset.Source
	Server   *httptest.Server
	Password string
	cookie   http.Cookie
}

func (s *Site) dial(parent context.Context, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || addr != "core:8080" && addr != "koko:5000" {
		return nil, errors.New("unexpected fixture address")
	}
	cmd := exec.CommandContext(parent, "docker", "exec", "-i", s.Project+"-core-1", "python", "-u", "-c", proxySocket, host, port)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	conn, bridge := net.Pipe()
	go func() { _, _ = io.Copy(in, bridge); in.Close() }()
	go func() { _, _ = io.Copy(bridge, out); bridge.Close(); _ = cmd.Wait() }()
	return conn, nil
}

func (s *Site) Django(t *testing.T, file string, vars ...string) []byte {
	t.Helper()
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); os.IsNotExist(err) {
		root = filepath.Join(root, "..")
	}
	data, err := os.ReadFile(filepath.Join(root, "test", "e2e", "jumpserver-integration", file))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"exec", "-i"}
	for _, kv := range vars {
		args = append(args, "-e", kv)
	}
	args = append(args, s.Project+"-core-1", "python", "apps/manage.py", "shell", "--no-imports")
	cmd := exec.CommandContext(t.Context(), "docker", args...)
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("Django fixture %s failed: %v", file, err)
	}
	for _, line := range bytes.Split(out, []byte("\n")) {
		if v, ok := bytes.CutPrefix(line, []byte("BURROW_RESULT=")); ok {
			return v
		}
	}
	t.Fatal("site did not return its fixture result")
	return nil
}

func Start(t *testing.T) *Site      { return start(t, false) }
func StartOAuth(t *testing.T) *Site { return start(t, true) }
func start(t *testing.T, oauth bool) *Site {
	t.Helper()
	s := &Site{Project: os.Getenv("BURROW_JMS_PROJECT")}
	if !regexp.MustCompile(`^burrow-jms-[0-9a-f]{12}$`).MatchString(s.Project) {
		t.Fatal("only the disposable JumpServer project is supported")
	}
	parent, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	// Core's short HTTP keep-alive can expire during the two-second ticket
	// poll. Retire the relay's stdio-backed idle pipes before the next poll.
	transport := &http.Transport{IdleConnTimeout: time.Second, DialContext: func(_ context.Context, network, addr string) (net.Conn, error) { return s.dial(parent, addr) }}
	t.Cleanup(transport.CloseIdleConnections)
	rp := &httputil.ReverseProxy{
		Transport: transport, ErrorLog: log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			t.Logf("fixture proxy %s %s failed (%T), eof=%v", r.Method, r.URL.Path, err, errors.Is(err, io.EOF))
			w.WriteHeader(502)
		},
		Rewrite: func(r *httputil.ProxyRequest) {
			upstream := "core:8080"
			if strings.HasPrefix(r.In.URL.Path, "/koko/") {
				upstream = "koko:5000"
			}
			r.SetURL(&url.URL{Scheme: "http", Host: upstream})
			r.Out.Host = r.In.Host
			r.SetXForwarded()
		},
		ModifyResponse: func(r *http.Response) error {
			if r.StatusCode >= 300 {
				t.Logf("%s %s returned %d", r.Request.Method, r.Request.URL.Path, r.StatusCode)
			}
			return nil
		},
	}
	if oauth {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		src := asset.Source{Name: "Fixture", CallbackPort: l.Addr().(*net.TCPAddr).Port, HTTPSCallback: true}
		if err = l.Close(); err != nil {
			t.Fatal(err)
		}
		local := "http://127.0.0.1:" + strconv.Itoa(src.CallbackPort) + "/auth/callback"
		s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/burrow/auth/callback" {
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Referrer-Policy", "no-referrer")
				http.Redirect(w, r, local+"?"+r.URL.RawQuery, http.StatusFound)
				return
			}
			rp.ServeHTTP(w, r)
		}))
		t.Cleanup(s.Server.Close)
		src.Site = s.Server.URL
		var browser struct{ ID, Cookie, Value string }
		if err := json.Unmarshal(s.Django(t, "site_data.py", "TEST_CALLBACK="+src.RedirectURI()), &browser); err != nil || browser.ID == "" || browser.Value == "" {
			t.Fatal("invalid browser fixture")
		}
		src.ClientID = browser.ID
		s.cookie = http.Cookie{Name: browser.Cookie, Value: browser.Value}
		s.Source = src
		return s
	}
	s.Server = httptest.NewTLSServer(rp)
	t.Cleanup(s.Server.Close)
	var credentials struct{ Username, Password string }
	if err := json.Unmarshal(s.Django(t, "site_data.py"), &credentials); err != nil || credentials.Username == "" || credentials.Password == "" {
		t.Fatal("invalid credentials fixture")
	}
	s.Source = asset.Source{Name: "Fixture", Site: s.Server.URL, Username: credentials.Username}
	s.Password = credentials.Password
	return s
}

// Browser submits the one browser authorization request and follows only the
// site's fixed OAuth redirect and the app's IPv4 loopback callback.
func (s *Site) Browser(t *testing.T, ctx context.Context, cancel context.CancelFunc) func(string) {
	return func(auth string) {
		target, _ := url.Parse(s.Server.URL)
		final := s.Source.RedirectURI()
		loop := "127.0.0.1:" + strconv.Itoa(s.Source.CallbackPort)
		browser := &http.Client{Transport: s.Server.Client().Transport, Timeout: 20 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 2 {
				return http.ErrUseLastResponse
			}
			r.Header.Del("Cookie")
			if r.URL.Scheme == "https" && r.URL.Host == target.Host && r.URL.Path == "/burrow/auth/callback" || r.URL.Scheme == "http" && r.URL.Host == loop && r.URL.Path == "/auth/callback" {
				return nil
			}
			t.Log("unexpected path", r.URL.Path)
			return http.ErrUseLastResponse
		}}
		req, err := http.NewRequestWithContext(ctx, "GET", auth, nil)
		if err != nil || req.URL.Scheme != "https" || req.URL.Host != target.Host || req.URL.Path != "/core/auth/oauth2-provider/authorize/" || req.URL.Query().Get("redirect_uri") != final {
			t.Error("wrong registration")
			cancel()
			return
		}
		req.AddCookie(&s.cookie)
		resp, err := browser.Do(req)
		if err != nil {
			t.Error("browser authorization failed")
			cancel()
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 || resp.Request.URL.Host != loop {
			t.Errorf("OAuth did not return to Burrow, status=%d path=%s", resp.StatusCode, resp.Request.URL.Path)
			cancel()
		}
	}
}
