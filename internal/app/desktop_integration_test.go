//go:build desktopintegration

package app

import (
	"context"
	"crypto/rand"
	"errors"
	"image"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/internal/service/conn"
	"github.com/zeroy1024/Burrow/test/fixtures/desktop"
)

type fixtureTrust struct{ fingerprint string }

// The runner executes this binary once before staging the RDP library. The
// absent component must fail before an outgoing connection or credential use.
func TestDesktopMissingComponent(t *testing.T) {
	a := remoteCore(t, t.TempDir())
	probe, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, proto := range []string{"rdp", "vnc"} {
		ep := profile.Endpoint{Name: "Lab", Protocol: proto, Host: "127.0.0.1", Port: probe.Addr().(*net.TCPAddr).Port}
		if proto == "rdp" {
			ep.User = "desktop"
		}
		profile.InitializeEndpoint(&ep)
		if h, err := a.OpenDesktop(ctx, DesktopOptions{Endpoint: ep}); h != nil || !errcode.IsCode(err, "pluginMissing") {
			t.Fatal("wrong missing component result", proto, err)
		}
	}
	if err := probe.SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if c, err := probe.Accept(); err == nil {
		c.Close()
		t.Fatal("network contacted without the component")
	} else if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
		t.Fatal(err)
	}
	a.desktops.mu.Lock()
	pending := len(a.desktops.active)
	a.desktops.mu.Unlock()
	if pending != 0 {
		t.Fatal("failed attempt was not released")
	}
}

func TestDeleteSiteCancelsVNCNegotiation(t *testing.T) {
	a := remoteCore(t, t.TempDir())
	in := NewSiteInput(ScopeSSH)
	in.ChangeProtocol("vnc")
	in.Name, in.Group, in.CreateGroup = "Test", "Lab", true
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	in.Host, in.Port, _ = net.SplitHostPort(listener.Addr().String())
	target, err := a.SaveSite(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	other, finish, err := a.desktopContext(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	result := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() { _, err := a.OpenDesktop(ctx, DesktopOptions{Endpoint: target.Endpoint}); result <- err }()
	listener.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	c, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := a.DeleteSite(t.Context(), target.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("deleted site connected")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked negotiation outlived deletion")
	}
	if other.Err() != nil {
		t.Fatal("other desktop closed")
	}
	a.CloseInteractiveSessions()
	select {
	case <-other.Done():
	case <-time.After(time.Second):
		t.Fatal("append-only session registry")
	}
}

func TestVNCPluginDirect(t *testing.T) {
	t.Setenv("BURROW_DEV_PLUGIN_CATALOG_ONLY", "1")
	a := remoteCore(t, t.TempDir())
	var review *PluginReview
	if err := a.PluginOperation(t.Context(), "vnc", "install", ""); !errors.As(err, &review) || a.PluginEnabled("vnc") {
		t.Fatal("missing consent", err)
	}
	if err := a.ConfirmPlugin(t.Context(), "vnc", "install", "", *review); err != nil {
		t.Fatal(err)
	}
	for _, info := range a.Plugins() {
		if info.Installed != (info.ID == "vnc") {
			t.Fatal("expected VNC alone", info)
		}
	}
	f := desktop.Start(t, "tiger")
	desktop.Docker(t, "exec", f.ID, "sh", "-c", `for i in $(seq 1 100);do if grep -qi ':170C .* 0A ' /proc/net/tcp;then exit 0;fi;sleep .1;done;exit 1`)
	address, port, err := net.SplitHostPort(f.Address)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	ep := profile.Endpoint{Name: "VNC", Protocol: "vnc", Host: address, Port: n}
	profile.InitializeEndpoint(&ep)
	ep.VNC.Clipboard = "both"
	ctx2, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	h, err := a.OpenDesktop(ctx2, DesktopOptions{Endpoint: ep, Password: f.Password})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { h.Close(); h.Wait() }()
	send := func(e remote.Input) {
		t.Helper()
		if !h.Send(e) {
			t.Fatal("input rejected", e.Kind)
		}
	}
	wait := func(match func() bool) {
		t.Helper()
		for !match() {
			select {
			case <-h.Done():
				t.Fatal("closed early", h.Wait())
			case <-ctx2.Done():
				t.Fatal("VNC timeout", h.Display().Size())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	wait(func() bool { return h.Display().Size() == image.Pt(1024, 768) })
	send(remote.Input{Kind: remote.Pointer, X: 121, Y: 183})
	desktop.Docker(t, "exec", "-e", "DISPLAY=:1", f.ID, "sh", "-ec", `for i in $(seq 1 40);do eval "$(xdotool getmouselocation --shell)"; if [ "$X" = 121 ] && [ "$Y" = 183 ];then exit 0;fi;sleep .05;done;exit 1`)
	desktop.Docker(t, "exec", "-d", "-e", "DISPLAY=:1", f.ID, "sh", "-c", `exec stdbuf -oL xev -name BurrowEvents -event keyboard >/tmp/inputs`)
	desktop.Docker(t, "exec", "-e", "DISPLAY=:1", f.ID, "sh", "-c", `for i in $(seq 1 80);do id=$(xdotool search --name BurrowEvents | head -1); if [ -n "$id" ] && xdotool windowmap "$id" windowfocus "$id" 2>/dev/null && [ "$(xdotool getwindowfocus -f)" = "$id" ];then exit 0;fi;sleep .05;done;xwininfo -name BurrowEvents >&2;xdotool getwindowfocus -f >&2;exit 1`)
	for _, down := range []bool{true, false} {
		send(remote.Input{Kind: remote.Key, Keysym: 'x', Down: down})
	}
	desktop.Docker(t, "exec", f.ID, "sh", "-c", `for i in $(seq 1 40);do if grep -q KeyRelease /tmp/inputs && grep -q 'keysym 0x78' /tmp/inputs;then exit 0;fi;sleep .05;done;exit 1`)
	wait(h.SupportsUnicodeClipboard)
	send(remote.Input{Kind: remote.Clipboard, Text: "to-asset-中文"})
	desktop.Docker(t, "exec", "-u", "desktop", "-e", "DISPLAY=:1", f.ID, "sh", "-c", `for i in $(seq 1 30);do if [ "$(python3 /usr/local/bin/clipboard.py 2>/dev/null)" = "to-asset-中文" ];then exit 0;fi;sleep .1;done;exit 1`)
	desktop.Docker(t, "exec", "-d", "-u", "desktop", "-e", "DISPLAY=:1", f.ID, "python3", "/usr/local/bin/clipboard.py", "from-asset-测试")
	wait(func() bool { return h.Display().Clipboard() == "from-asset-测试" })
	send(remote.Input{Kind: remote.Resize, X: 960, Y: 640})
	wait(func() bool { return h.Display().Size() == image.Pt(960, 640) })
	h.Close()
	if err := h.Wait(); err != nil {
		t.Fatal(err)
	}
	details, err := a.PluginDetails("vnc")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"route", "display", "input", "clipboard"} {
		if details.Uses[key].Last == 0 {
			t.Error("missing activity", key, details.Uses)
		}
	}
	if err := a.PluginOperation(t.Context(), "vnc", "uninstall", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.OpenDesktop(ctx2, DesktopOptions{Endpoint: ep}); !errcode.IsCode(err, "pluginMissing") {
		t.Fatal("uninstalled VNC still available", err)
	}
	t.Log("standalone VNC install, first frame, keyboard, pointer, Unicode clipboard, resize and uninstall verified")
}

func (p fixtureTrust) PromptHostKey(ctx context.Context, req conn.HostKeyPromptRequest) (conn.HostKeyDecision, error) {
	return conn.HostKeyDecision{Trusted: !req.Certificate && req.Fingerprint == p.fingerprint}, ctx.Err()
}
func (p fixtureTrust) PromptAuth(context.Context, conn.AuthPromptRequest) (conn.AuthPromptReply, error) {
	return conn.AuthPromptReply{}, errors.New("unexpected password prompt")
}

// Only the SSH server has a loopback host port. Desktop names exist only
// on the private network, so direct TCP cannot satisfy this test.
func TestDesktopSSHGateway(t *testing.T)   { testDesktopSSHGateway(t, []string{"vnc", "rdp"}) }
func TestVNCPluginSSHGateway(t *testing.T) { testDesktopSSHGateway(t, []string{"vnc"}) }

func testDesktopSSHGateway(t *testing.T, protocols []string) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	docker := func(args ...string) string { t.Helper(); return desktop.Docker(t, args...) }
	network := "burrow-gateway-" + strings.ToLower(rand.Text()[:12])
	docker("network", "create", "--internal", network)
	t.Cleanup(func() { docker("network", "remove", network) })
	start := func(args ...string) string {
		t.Helper()
		id := docker(append([]string{"run", "--rm", "-d"}, args...)...)
		t.Cleanup(func() { docker("stop", "-t", "1", id) })
		return id
	}
	shell, fingerprint := desktop.SSH(t)
	sshID := shell.ID
	docker("network", "connect", network, sshID)
	host, port, err := net.SplitHostPort(shell.Address)
	if err != nil {
		t.Fatal(err)
	}
	a := New(Capabilities{DataDir: t.TempDir(), Prompter: fixtureTrust{fingerprint}}, DesktopProfile())
	t.Cleanup(func() { _ = a.Close() })
	if err = a.Boot(ctx); err != nil || !a.BusinessReady() {
		t.Fatal("app not ready", err)
	}
	in := NewSiteInput(ScopeSSH)
	in.Name, in.Host, in.Port, in.User = "Test jump", host, port, "burrow"
	in.CreateGroup, in.Group = true, "Gateway test"
	in.Password, in.PasswordChanged = shell.Password, true
	sshSite, err := a.SaveSite(ctx, in, nil)
	if err != nil {
		t.Fatal("save SSH", err)
	}
	gateway, err := a.SaveGateway(ctx, GatewayInput{Gateway: GatewayRecord{Kind: "ssh", Name: "Test gateway", SSHProfileID: sshSite.ID}})
	if err != nil {
		t.Fatal("save gateway", err)
	}
	var sessions []*DesktopSession
	for _, proto := range protocols {
		backend, portHex, cert := "tiger-tls", "170C", "/tmp/server.crt"
		if proto == "rdp" {
			backend, portHex, cert = "xrdp", "0D3D", "/etc/xrdp/cert.pem"
		}
		pass := rand.Text()[:8]
		alias := network + "-" + proto + ".test"
		id := start("--network", network, "--network-alias", alias, "-e", "DESKTOP_PASSWORD="+pass, "-e", "BACKEND="+backend, "burrow/integration-desktop:local")
		docker("exec", id, "sh", "-ec", `for i in $(seq 1 100); do if grep -qi ':`+portHex+` .* 0A ' /proc/net/tcp*;then exit 0;fi;sleep .1;done;exit 1`)
		hash := strings.Fields(docker("exec", id, "sh", "-ec", "openssl x509 -in "+cert+" -outform DER | sha256sum"))[0]
		input := NewSiteInput(ScopeSSH)
		input.ChangeProtocol(proto)
		input.Name, input.Host, input.User, input.Gateway, input.Group = proto, alias, "desktop", gateway.ID, in.Group
		input.Password, input.PasswordChanged = pass, true
		opts := profile.DisplayOptions{Mode: "fixed", Width: 1024, Height: 768, CertificateSHA256: hash}
		input.RDP = profile.RDPOptions{Security: "tls", DisplayOptions: opts}
		input.VNC = profile.VNCOptions{Security: "x509-vnc", DisplayOptions: opts}
		saved, err := a.SaveSite(ctx, input, nil)
		if err != nil {
			t.Fatal("save", proto, err)
		}
		if !saved.Endpoint.PasswordSaved {
			t.Fatal("missing vault credential")
		}
		bad := profile.CloneEndpoint(saved.Endpoint)
		bad.Gateway = "missing-route"
		if _, err = a.FreezeDesktop(bad); err == nil {
			t.Fatal("missing route allowed")
		}
		session, err := a.OpenDesktop(ctx, DesktopOptions{Endpoint: saved.Endpoint})
		if err != nil {
			t.Fatal("open", proto, err)
		}
		sessions = append(sessions, session)
		t.Cleanup(func() { session.Close(); session.Wait() })
		for session.Display().Size() != image.Pt(1024, 768) {
			select {
			case <-session.Done():
				t.Fatal("desktop ended", proto, session.Wait())
			case <-ctx.Done():
				t.Fatal("no desktop", proto)
			case <-time.After(10 * time.Millisecond):
			}
		}
		rx, tx := session.Traffic()
		if rx == 0 || tx == 0 || session.SampleLatency() || session.LatencyMS() != -1 {
			t.Fatal("wrong gateway metrics", proto, rx, tx, session.LatencyMS())
		}
		t.Log("verified private desktop over SSH", proto)
	}
	refs := func(want int) {
		t.Helper()
		for stop := time.Now().Add(2 * time.Second); ; {
			n := a.conn.RefCount(conn.RefFilter{GatewayID: gateway.ID})
			if n == want && a.ActiveGatewayIDs()[gateway.ID] == (want > 0) {
				return
			}
			if time.Now().After(stop) {
				t.Fatalf("gateway lease count %d, want %d", n, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	refs(len(protocols))
	// Assert sharing at the actual server, independently of the lease count.
	established := docker("exec", sshID, "sh", "-ec", `awk '$2 ~ /:0016$/ && $4 == "01" {n++} END {print n+0}' /proc/net/tcp /proc/net/tcp6`)
	if established != "1" {
		t.Fatal("SSH connections", established)
	}
	_ = sessions[0].Close()
	if err := sessions[0].Wait(); err != nil {
		t.Fatal(err)
	}
	if len(protocols) == 1 {
		refs(0)
		return
	}
	refs(1)
	select {
	case <-sessions[1].Done():
		t.Fatal("shared route torn down too early")
	default:
	}
	a.CloseInteractiveSessions()
	select {
	case <-sessions[1].Done():
	case <-ctx.Done():
		t.Fatal("interactive session still live")
	}
	refs(0)
	t.Log("shared SSH transport and lease cleanup verified")
}

// The SDK invocation broker limits do not apply to a routed desktop session.
func TestVNCPluginPersistentTLS(t *testing.T) {
	a := remoteCore(t, t.TempDir())
	f := desktop.Start(t, "tiger-tls")
	desktop.Docker(t, "exec", f.ID, "sh", "-ec", `for i in $(seq 1 100);do if grep -qi ':170C .* 0A ' /proc/net/tcp;then exit 0;fi;sleep .1;done;exit 1`)
	pin := strings.Fields(desktop.Docker(t, "exec", f.ID, "sh", "-ec", "openssl x509 -in /tmp/server.crt -outform DER | sha256sum"))[0]
	address, port, err := net.SplitHostPort(f.Address)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	ep := profile.Endpoint{Name: "TLS", Protocol: "vnc", Host: address, Port: n}
	profile.InitializeEndpoint(&ep)
	ep.VNC.Security = "x509-vnc"
	ep.VNC.Encoding = "raw"
	ep.VNC.CertificateSHA256 = strings.Repeat("00", 32)
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	if _, err = a.OpenDesktop(ctx, DesktopOptions{Endpoint: ep, Password: f.Password}); !errcode.IsCode(err, "desktopCertificateChanged") {
		t.Fatal("wrong pin accepted or lost specific error", err)
	}
	ep.VNC.CertificateSHA256 = pin
	h, err := a.OpenDesktop(ctx, DesktopOptions{Endpoint: ep, Password: f.Password})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { h.Close(); h.Wait() }()
	wait := func(size image.Point) {
		t.Helper()
		for h.Display().Size() != size {
			select {
			case <-h.Done():
				t.Fatal("premature close", h.Wait())
			case <-ctx.Done():
				t.Fatal("frame timeout", h.Display().Size())
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	wait(image.Pt(1024, 768))
	select {
	case <-time.After(31 * time.Second):
	case <-h.Done():
		t.Fatal("desktop expired", h.Wait())
	}
	if !h.Send(remote.Input{Kind: remote.Resize, X: 960, Y: 640}) {
		t.Fatal("resize rejected")
	}
	wait(image.Pt(960, 640))
	rx, tx := h.Traffic()
	if rx <= 4<<20 || tx == 0 {
		t.Fatal("missing traffic", rx, tx)
	}
	t.Log("verified pinned VeNCrypt beyond 30s and 4 MiB", rx, tx)
	if err = a.LockVault(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("desktop survived lock")
	}
}
