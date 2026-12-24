package gatewayview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/extension"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/testkit"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type fakeShellActions struct {
	mu               sync.Mutex
	invalidations    int
	toasts           []host.Toast
	switchedSections []host.Section
	section          host.Section
}

func (f *fakeShellActions) Invalidate() {
	f.mu.Lock()
	f.invalidations++
	f.mu.Unlock()
}

func (f *fakeShellActions) RunOnUI(fn func()) {
	if fn != nil {
		fn()
	}
}

func (f *fakeShellActions) ShowToast(t host.Toast) {
	f.mu.Lock()
	f.toasts = append(f.toasts, t)
	f.mu.Unlock()
}

func (f *fakeShellActions) OpenHostSession(string)    {}
func (f *fakeShellActions) OpenFileSession(string)    {}
func (f *fakeShellActions) RevealAgentSession(string) {}

func (f *fakeShellActions) SwitchSection(s host.Section) {
	f.mu.Lock()
	f.section = s
	f.switchedSections = append(f.switchedSections, s)
	f.mu.Unlock()
}

func (f *fakeShellActions) CurrentSection() host.Section {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.section
}

func (f *fakeShellActions) RequestQuit()       {}
func (f *fakeShellActions) AnyModalOpen() bool { return false }

func (f *fakeShellActions) toastCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.toasts)
}

func (f *fakeShellActions) lastToast() host.Toast {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.toasts) == 0 {
		return host.Toast{}
	}
	return f.toasts[len(f.toasts)-1]
}

func (f *fakeShellActions) invalidationCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.invalidations
}

type fakeDialogs struct {
	openFileFn func(ctx context.Context, opts host.OpenFileOptions, done func(path string, err error))
}

func (d *fakeDialogs) OpenFile(host.OpenFileOptions) (string, error)      { return "", nil }
func (d *fakeDialogs) OpenFiles(host.OpenFileOptions) ([]string, error)   { return nil, nil }
func (d *fakeDialogs) OpenDirectory(host.OpenFileOptions) (string, error) { return "", nil }
func (d *fakeDialogs) SaveFile(host.SaveFileOptions) (string, error)      { return "", nil }
func (d *fakeDialogs) OpenFilesAsync(context.Context, host.OpenFileOptions, func([]string, error)) {
}
func (d *fakeDialogs) OpenDirectoryAsync(context.Context, host.OpenFileOptions, func(string, error)) {
}
func (d *fakeDialogs) SaveFileAsync(context.Context, host.SaveFileOptions, func(string, error)) {
}
func (d *fakeDialogs) OpenFileAsync(ctx context.Context, opts host.OpenFileOptions, done func(path string, err error)) {
	if d.openFileFn != nil {
		d.openFileFn(ctx, opts, done)
		return
	}
	if done != nil {
		done("", nil)
	}
}

type fakeWGTunnel struct {
	dialFn  func(ctx context.Context, network, address string) (net.Conn, error)
	probeFn func(ctx context.Context) error
	doneCh  chan struct{}
	once    sync.Once
}

func newFakeWGTunnel(dialFn func(ctx context.Context, network, address string) (net.Conn, error), probeFn func(ctx context.Context) error) *fakeWGTunnel {
	return &fakeWGTunnel{
		dialFn:  dialFn,
		probeFn: probeFn,
		doneCh:  make(chan struct{}),
	}
}

func (t *fakeWGTunnel) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if t.dialFn != nil {
		return t.dialFn(ctx, network, address)
	}
	return nil, errors.New("dial not configured")
}

func (t *fakeWGTunnel) Probe(ctx context.Context) error {
	if t.probeFn != nil {
		return t.probeFn(ctx)
	}
	return nil
}

func (t *fakeWGTunnel) Done() <-chan struct{} { return t.doneCh }
func (t *fakeWGTunnel) Close()                { t.once.Do(func() { close(t.doneCh) }) }

func bootTestApp(t *testing.T, connOpts *testkit.ConnOptions) *coreapp.App {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	core := coreapp.New(coreapp.Capabilities{
		DataDir:     t.TempDir(),
		ConnOptions: connOpts,
	}, coreapp.DesktopProfile())
	if err := core.Boot(ctx); err != nil {
		cancel()
		t.Fatalf("core.Boot failed: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = core.Close()
	})
	return core
}

func mustGenerateWGKeyPair(t *testing.T) (priv, pub string) {
	t.Helper()
	var err error
	priv, err = profile.GenerateWireGuardKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	pub, err = profile.WireGuardPublicKey(priv)
	if err != nil {
		t.Fatalf("PublicKey: %v", err)
	}
	return priv, pub
}

func addTestSSHHost(t *testing.T, core *coreapp.App, id, name, hostAddr string) coreapp.HostRecord {
	t.Helper()
	group, err := core.Catalog().UpsertGroup(coreapp.ScopeSSH, "", "SSH")
	if err != nil {
		t.Fatalf("UpsertGroup: %v", err)
	}
	rec, err := core.Catalog().UpsertHost(coreapp.HostRecord{
		ID: id,
		Endpoint: profile.Endpoint{
			Config: profile.Config{
				ID:   id,
				Auth: "agent",
				SSH:  &profile.SSHOptions{KeepAlive: 30, HealthCheck: 15},
			},
			Name: name,
			Host: hostAddr,
			Port: 22,
			User: "ops",
		},
	}, group.ID)
	if err != nil {
		t.Fatalf("UpsertHost: %v", err)
	}
	return rec
}

func TestModalGuardStates(t *testing.T) {
	core := bootTestApp(t, nil)
	addTestSSHHost(t, core, "host-1", "Bastion", "10.0.0.10")
	gw, err := core.Catalog().UpsertGateway(coreapp.GatewayRecord{
		ID:           "gw-ssh-1",
		Name:         "Jump HK",
		Kind:         "ssh",
		SSHProfileID: "host-1",
	})
	if err != nil {
		t.Fatalf("UpsertGateway: %v", err)
	}

	v := New(Deps{App: core})
	var registry host.ModalRegistry
	registry.Register(v)

	if got := v.ActiveModal(); got != "" || registry.AnyOpen() {
		t.Fatalf("clean view reported open modal %q", got)
	}

	// Partial state must never report an open modal.
	v.open, v.draft = true, nil
	if got := v.ActiveModal(); got != "" || registry.AnyOpen() {
		t.Fatalf("open without draft reported %q", got)
	}
	v.open, v.draft = false, &gatewayDraft{}
	if got := v.ActiveModal(); got != "" || registry.AnyOpen() {
		t.Fatalf("draft without open reported %q", got)
	}
	v.draft = nil

	// Unknown IDs do not open dialogs.
	v.OpenEditDialog("missing")
	if v.ActiveModal() != "" {
		t.Fatalf("OpenEditDialog(missing) opened modal %q", v.ActiveModal())
	}
	v.OpenDeleteDialog("missing")
	if v.ActiveModal() != "" {
		t.Fatalf("OpenDeleteDialog(missing) opened modal %q", v.ActiveModal())
	}

	// Add dialog (default and unknown kind clamp to "ssh").
	v.OpenAddDialogWithKind("invalid-kind")
	if got := v.ActiveModal(); got != "gateway-dialog" {
		t.Fatalf("OpenAddDialogWithKind = %q, want gateway-dialog", got)
	}
	if v.draft == nil || v.draft.value.Kind != "ssh" || v.draft.editing {
		t.Fatalf("unexpected add draft: %+v", v.draft)
	}

	// Edit dialog populates existing record.
	v.OpenEditDialog(gw.ID)
	if got := v.ActiveModal(); got != "gateway-dialog" || !registry.AnyOpen() {
		t.Fatalf("OpenEditDialog = %q, want gateway-dialog", got)
	}
	if !v.draft.editing || v.draft.value.ID != gw.ID {
		t.Fatalf("unexpected edit draft: %+v", v.draft)
	}

	// WireGuard import state reports distinct modal guard & Busy.
	v.OpenAddDialogWithKind("wireguard")
	v.draft.password = "temp-socks"
	v.draft.wg.private = "temp-priv"
	v.draft.wg.psk = "temp-psk"
	v.draft.wg.importing = true
	if got := v.ActiveModal(); got != "gateway-wireguard-import" {
		t.Fatalf("ActiveModal during WG import = %q, want gateway-wireguard-import", got)
	}
	if !v.Busy() {
		t.Fatal("Busy() = false during WG import, want true")
	}

	// ClearSecrets scrubs sensitive strings without closing the dialog.
	v.ClearSecrets()
	if v.draft.password != "" || v.draft.wg.private != "" || v.draft.wg.psk != "" {
		t.Fatalf("ClearSecrets left sensitive values: %+v", v.draft)
	}
	if !v.open {
		t.Fatal("ClearSecrets unexpectedly closed dialog")
	}

	// Delete confirmation dialog reports "gateway-delete".
	v.OpenDeleteDialog(gw.ID)
	if got := v.ActiveModal(); got != "gateway-delete" {
		t.Fatalf("OpenDeleteDialog = %q, want gateway-delete", got)
	}

	// ClearTransientState resets modal, secrets, and cached results.
	v.ClearTransientState()
	if got := v.ActiveModal(); got != "" || registry.AnyOpen() {
		t.Fatalf("ClearTransientState left active modal %q", got)
	}
}

func TestWireGuardSavePreparationAndPersistence(t *testing.T) {
	core := bootTestApp(t, nil)
	priv, clientPub := mustGenerateWGKeyPair(t)
	_, peerPub := mustGenerateWGKeyPair(t)
	psk, _ := mustGenerateWGKeyPair(t)

	// Direct preparation matches legacy blank optional field defaulting (Keepalive/ListenPort -> 0).
	prepared, items, err := core.Catalog().PrepareWireGuardGateway(t.Context(), testkit.WireGuardSaveInput{
		ID:         "wg-direct",
		Name:       "WG",
		Endpoint:   "127.0.0.1:51820",
		PublicKey:  peerPub,
		Addresses:  "10.0.0.2/32",
		AllowedIPs: "10.0.0.0/24",
		MTU:        "1420",
		Keepalive:  "  ",
		ListenPort: "",
		PrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("PrepareWireGuardGateway failed with blank optional fields: %v", err)
	}
	if prepared.WG.Keepalive != 0 || prepared.WG.ListenPort != 0 || len(items) != 1 {
		t.Fatalf("unexpected prepared WireGuard config: keepalive=%d listenPort=%d items=%d",
			prepared.WG.Keepalive, prepared.WG.ListenPort, len(items))
	}

	// Full view save workflow with validation errors followed by valid persistence.
	shell := &fakeShellActions{}
	v := New(Deps{App: core, Host: shell})
	v.OpenAddDialogWithKind("wireguard")
	d := v.draft
	d.value.Name = "Corp VPN"
	d.value.WG.Endpoint = "vpn.example.com:51820"
	d.value.WG.PublicKey = peerPub
	d.wg.addresses = "10.9.0.2/32"
	d.wg.allowed = "10.9.0.0/24"
	d.wg.dns = "10.9.0.1"
	d.wg.mtu = "not-a-number"
	d.wg.keepalive = "  "
	d.wg.listenPort = ""
	d.wg.private = priv
	d.wg.psk = psk

	// Invalid MTU surfaces error and keeps draft open.
	v.saveGateway(d)
	v.Wait()
	if d.errorText.Empty() {
		t.Fatal("expected error for invalid MTU")
	}
	if d.wg.importing {
		t.Fatal("wg.importing stayed true after validation failure")
	}

	// Valid WireGuard save persists to catalog & vault and scrubs draft secrets.
	d.errorText = locales.Text{}
	d.wg.mtu = "1420"
	if got := d.wireguardClientPublicKey(); got != clientPub {
		t.Fatalf("wireguardClientPublicKey() = %q, want %q", got, clientPub)
	}
	v.saveGateway(d)
	v.Wait()
	if !d.errorText.Empty() {
		t.Fatalf("saveGateway(wireguard) error: %s", d.errorText.String())
	}
	if d.wg.private != "" || d.wg.psk != "" {
		t.Fatal("saveGateway did not scrub draft WireGuard secrets after save")
	}
	saved, ok := core.Catalog().GatewayByID(d.value.ID)
	if !ok || saved.Kind != "wireguard" || saved.WG == nil {
		t.Fatalf("saved WireGuard gateway missing: %+v, %v", saved, ok)
	}
	if saved.WG.ClientPublicKey != clientPub || saved.WG.Keepalive != 0 || saved.WG.ListenPort != 0 {
		t.Fatalf("unexpected saved WireGuard fields: %+v", saved.WG)
	}
	cred, err := core.Catalog().WireGuardCredential(t.Context(), saved.ID)
	if err != nil {
		t.Fatalf("WireGuardCredential: %v", err)
	}
	if cred.PrivateKey != priv || cred.PresharedKey != psk {
		t.Fatalf("vault credential mismatch: got priv=%v psk=%v", cred.PrivateKey == priv, cred.PresharedKey == psk)
	}
	if v.SelectedGateway() != saved.ID {
		t.Fatalf("SelectedGateway() = %q, want %q", v.SelectedGateway(), saved.ID)
	}

	// Editing without changing private key retains derived ClientPublicKey and supports removePSK.
	v.OpenEditDialog(saved.ID)
	edit := v.draft
	if got := edit.wireguardClientPublicKey(); got != clientPub {
		t.Fatalf("edit wireguardClientPublicKey() = %q, want %q", got, clientPub)
	}
	edit.wg.removePSK = true
	v.saveGateway(edit)
	v.Wait()
	if !edit.errorText.Empty() {
		t.Fatalf("edit saveGateway error: %s", edit.errorText.String())
	}
	cred2, err := core.Catalog().WireGuardCredential(t.Context(), saved.ID)
	if err != nil {
		t.Fatalf("WireGuardCredential after removePSK: %v", err)
	}
	if cred2.PrivateKey != priv || cred2.PresharedKey != "" {
		t.Fatalf("expected private key preserved and PSK cleared, got privMatch=%v psk=%q", cred2.PrivateKey == priv, cred2.PresharedKey)
	}
}

func TestWireGuardImportFromConfFile(t *testing.T) {
	priv, clientPub := mustGenerateWGKeyPair(t)
	_, peerPub := mustGenerateWGKeyPair(t)
	psk, _ := mustGenerateWGKeyPair(t)

	dir := t.TempDir()
	confPath := filepath.Join(dir, "office-vpn.conf")
	confBody := fmt.Sprintf(`[Interface]
PrivateKey = %s
Address = 10.7.0.2/32
DNS = 10.7.0.1
MTU = 1380

[Peer]
PublicKey = %s
PresharedKey = %s
AllowedIPs = 10.7.0.0/24, 192.168.10.0/24
Endpoint = vpn.office.example:51820
PersistentKeepalive = 25
`, priv, peerPub, psk)
	if err := os.WriteFile(confPath, []byte(confBody), 0600); err != nil {
		t.Fatalf("write conf: %v", err)
	}

	badPath := filepath.Join(dir, "broken.conf")
	if err := os.WriteFile(badPath, []byte("not a valid wireguard config"), 0600); err != nil {
		t.Fatalf("write bad conf: %v", err)
	}

	var chosenPath string
	var chooseErr error
	dialogs := &fakeDialogs{
		openFileFn: func(_ context.Context, _ host.OpenFileOptions, done func(string, error)) {
			done(chosenPath, chooseErr)
		},
	}
	shell := &fakeShellActions{}
	v := New(Deps{
		App: bootTestApp(t, nil), Host: shell, Dialogs: dialogs,
		ThemeEnv: func() host.ThemeEnv { return host.ThemeEnv{ReduceMotion: "on"} },
	})

	// 1. Valid import fills blank name from filename stem and populates fields.
	chosenPath = confPath
	v.OpenAddDialogWithKind("wireguard")
	d := v.draft
	v.importWireguard(d)
	v.Wait()
	if d.wg.importing || !d.errorText.Empty() {
		t.Fatalf("import failed: importing=%v err=%q", d.wg.importing, d.errorText.String())
	}
	if d.value.Name != "office-vpn" {
		t.Fatalf("imported Name = %q, want office-vpn", d.value.Name)
	}
	if d.value.WG.Endpoint != "vpn.office.example:51820" || d.value.WG.PublicKey != peerPub || d.wg.mtu != "1380" || d.wg.keepalive != "25" {
		t.Fatalf("unexpected imported WG fields: cfg=%+v draft=%+v", d.value.WG, d.wg)
	}
	if d.wg.private != priv || d.wg.psk != psk || d.wg.removePSK {
		t.Fatalf("unexpected imported WG secrets: removePSK=%v", d.wg.removePSK)
	}
	if got := d.wireguardClientPublicKey(); got != clientPub {
		t.Fatalf("client public key = %q, want %q", got, clientPub)
	}

	// 2. Existing non-empty name is preserved on re-import.
	d.value.Name = "Custom Name"
	v.importWireguard(d)
	v.Wait()
	if d.value.Name != "Custom Name" {
		t.Fatalf("re-import overwrote custom name: %q", d.value.Name)
	}

	// 3. Invalid config reports error cleanly.
	chosenPath = badPath
	v.importWireguard(d)
	v.Wait()
	if d.wg.importing || d.errorText.Empty() {
		t.Fatalf("expected parse error for invalid conf, importing=%v", d.wg.importing)
	}

	// 4. Cancelled file dialog clears importing without error.
	d.errorText = locales.Text{}
	chosenPath = ""
	v.importWireguard(d)
	if d.wg.importing || !d.errorText.Empty() {
		t.Fatalf("cancelled picker left importing=%v err=%q", d.wg.importing, d.errorText.String())
	}

	// 5. Closing modal before async file picker returns safely drops stale completion.
	var pendingDone func(string, error)
	dialogs.openFileFn = func(_ context.Context, _ host.OpenFileOptions, done func(string, error)) {
		pendingDone = done
	}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
		v.RenderModals(c)
	}, 1000, 640)
	protocol, hasProtocol := tt.Find("WireGuard")
	button, hasButton := tt.Find(locales.T("wgImport"))
	sameRow := button.Y < protocol.Y+protocol.H && button.Y+button.H > protocol.Y
	if !hasProtocol || !hasButton || !sameRow || button.X < protocol.X+protocol.W {
		t.Fatalf("expected import beside WireGuard, got protocol %v and button %v", protocol, button)
	}
	if err := tt.Click(locales.T("wgImport")); err != nil {
		t.Fatal(err)
	}
	if !d.wg.importing || v.ActiveModal() != "gateway-wireguard-import" {
		t.Fatalf("expected importing guard active, got modal=%q", v.ActiveModal())
	}
	tt.Frame()
	if busy, ok := tt.Find(locales.T("wgImport")); !ok || busy.X != button.X || busy.W != button.W {
		t.Fatalf("import button moved while loading: %v to %v", button, busy)
	}
	v.ClearTransientState()
	pendingDone(confPath, nil)
	v.Wait()
	if v.ActiveModal() != "" || v.draft != nil {
		t.Fatalf("stale dialog completion reopened modal: %q", v.ActiveModal())
	}
}

func TestGatewayKindSwitchRestoresProxyDraft(t *testing.T) {
	core := bootTestApp(t, nil)
	upstream, err := core.SaveGateway(t.Context(), coreapp.GatewayInput{Gateway: coreapp.GatewayRecord{
		Name: "Office", Kind: "zerotier", Mesh: &profile.MeshConfig{NetworkID: "8056c2e21c000001"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := core.SaveGateway(t.Context(), coreapp.GatewayInput{
		Gateway: coreapp.GatewayRecord{
			Name: "Proxy", Kind: "socks5", UpstreamID: upstream.ID,
			SOCKS: &profile.SOCKSGateway{Address: "proxy.example.com", Username: "demo"},
		},
		Port: "1080", Authenticate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	v := New(Deps{ExtensionEnabled: func(string) bool { return true }, App: core})
	v.OpenEditDialog(proxy.ID)
	d := v.draft
	d.password = "proxy-draft"
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
		v.RenderModals(c)
	}, 1000, 640)
	switchGatewayKind(t, tt, "SOCKS5", "WireGuard")
	if d.value.Kind != "wireguard" || d.value.UpstreamID != "" || d.wg.private != "" || !tt.HasText(locales.T("wgImport")) {
		t.Fatal("WireGuard inherited the proxy's settings")
	}
	switchGatewayKind(t, tt, "WireGuard", "SOCKS5")
	if tt.HasText(locales.T("wgImport")) {
		t.Fatal("WireGuard import action remained visible after switching to SOCKS5")
	}
	if d.value.Kind != "socks5" || d.value.UpstreamID != upstream.ID || d.value.SOCKS.Address != "proxy.example.com" || d.password != "proxy-draft" {
		t.Fatal("switching back lost the proxy draft")
	}
	d.password = ""
	if d.inputValues() != d.initial {
		t.Fatal("visiting WireGuard marked an unchanged proxy as edited")
	}
}

func TestSOCKS5AndSSHValidationSaveAndRollback(t *testing.T) {
	core := bootTestApp(t, nil)
	addTestSSHHost(t, core, "ssh-src", "Jump Box", "10.0.0.5")

	v := New(Deps{App: core})
	// 1. SOCKS5 password > 255 bytes fails validation.
	v.OpenAddDialogWithKind("socks5")
	d := v.draft
	d.value.Name = "Corp Proxy"
	d.value.SOCKS = &profile.SOCKSGateway{Address: "127.0.0.1", Port: 1080, Username: "alice"}
	d.port = "1080"
	d.auth = 1
	d.password = strings.Repeat("x", 256)
	d.passwordChanged = true
	v.saveGateway(d)
	v.Wait()
	if d.errorText.Empty() {
		t.Fatal("expected error for SOCKS5 password > 255 bytes")
	}

	// 2. A storage failure leaves the live catalog intact and surfaces error.
	d.errorText = locales.Text{}
	d.password = "s3cr3t"
	core.SetWorkspaceSnapshot(func() workspace.Snapshot { return workspace.Snapshot{Version: -1} })
	v.saveGateway(d)
	v.Wait()
	if d.errorText.Empty() {
		t.Fatal("expected error on SaveCatalog failure")
	}
	if _, exists := core.Catalog().GatewayByID(d.value.ID); exists {
		t.Fatal("failed SaveCatalog did not roll back UpsertGateway")
	}

	// 3. Valid SOCKS5 save persists encrypted password in vault and clears draft password.
	v.query = "unrelated"
	v.collapsed = map[string]bool{"socks5": true}
	d.errorText = locales.Text{}
	core.SetWorkspaceSnapshot(nil)
	v.saveGateway(d)
	v.Wait()
	if !d.errorText.Empty() {
		t.Fatalf("SOCKS5 save error: %s", d.errorText.String())
	}
	if d.password != "" {
		t.Fatal("SOCKS5 draft password was not scrubbed after save")
	}
	if v.query != "" || v.collapsed["socks5"] || v.SelectedGateway() != d.value.ID {
		t.Fatal("the new gateway is hidden by the previous search or collapsed group")
	}
	pw, err := core.Catalog().GatewayPassword(t.Context(), d.value.ID)
	if err != nil || pw != "s3cr3t" {
		t.Fatalf("GatewayPassword = (%q, %v), want (s3cr3t, nil)", pw, err)
	}

	// 4. Converting SOCKS5 gateway to SSH cleans up SOCKS5 vault secret.
	v.OpenEditDialog(d.value.ID)
	edit := v.draft
	edit.value.Kind = "ssh"
	edit.value.SSHProfileID = "ssh-src"
	v.saveGateway(edit)
	v.Wait()
	if !edit.errorText.Empty() {
		t.Fatalf("SSH convert save error: %s", edit.errorText.String())
	}
	converted, ok := core.Catalog().GatewayByID(d.value.ID)
	if !ok || converted.Kind != "ssh" || converted.SOCKS != nil || converted.UpstreamID != "" {
		t.Fatalf("unexpected converted SSH gateway: %+v", converted)
	}
	if _, err := core.Catalog().ReadSecret(t.Context(), testkit.GatewayCredentialKey(d.value.ID)); !errors.Is(err, testkit.ErrVaultNotFound) {
		t.Fatalf("expected old SOCKS5 secret deleted, got err=%v", err)
	}
}

func TestDefaultGatewayToggleAndRollbackToast(t *testing.T) {
	core := bootTestApp(t, nil)
	gw, err := core.Catalog().UpsertGateway(coreapp.GatewayRecord{
		ID:    "gw-default-test",
		Name:  "Edge Proxy",
		Kind:  "socks5",
		SOCKS: &profile.SOCKSGateway{Address: "127.0.0.1", Port: 1080},
	})
	if err != nil {
		t.Fatalf("UpsertGateway: %v", err)
	}

	shell := &fakeShellActions{}
	v := New(Deps{App: core, Host: shell})
	v.setDefaultGateway(gw.ID)
	v.Wait()
	if got := core.Catalog().Snapshot().DefaultGatewayID; got != gw.ID {
		t.Fatalf("DefaultGatewayID = %q, want %q", got, gw.ID)
	}

	// Failure rolls back to previous default and emits a danger toast.
	core.SetWorkspaceSnapshot(func() workspace.Snapshot { return workspace.Snapshot{Version: -1} })
	v.setDefaultGateway("")
	v.Wait()
	if got := core.Catalog().Snapshot().DefaultGatewayID; got != gw.ID {
		t.Fatalf("failed default toggle did not roll back: got %q, want %q", got, gw.ID)
	}
	if shell.toastCount() != 1 || shell.lastToast().Tone != uikit.ToneDanger {
		t.Fatalf("expected danger toast on default save failure, got %d (%+v)", shell.toastCount(), shell.lastToast())
	}

	// Clearing default succeeds once storage recovers.
	core.SetWorkspaceSnapshot(nil)
	v.setDefaultGateway("")
	v.Wait()
	if got := core.Catalog().Snapshot().DefaultGatewayID; got != "" {
		t.Fatalf("DefaultGatewayID = %q, want empty", got)
	}
}

func TestDeleteGatewayGuardsAndCleanup(t *testing.T) {
	priv, clientPub := mustGenerateWGKeyPair(t)
	_, peerPub := mustGenerateWGKeyPair(t)

	core := bootTestApp(t, &testkit.ConnOptions{
		OpenWG: func(context.Context, profile.WireGuardConfig, testkit.WGCredential) (testkit.WGTunnel, error) {
			return newFakeWGTunnel(nil, nil), nil
		},
	})

	// Create a real WireGuard gateway with vault credential.
	wgRec, items, err := core.Catalog().PrepareWireGuardGateway(t.Context(), testkit.WireGuardSaveInput{
		ID:         "gw-wg-guard",
		Name:       "Primary WG",
		Endpoint:   "127.0.0.1:51820",
		PublicKey:  peerPub,
		Addresses:  "10.8.0.2/32",
		AllowedIPs: "10.8.0.0/24",
		MTU:        "1420",
		PrivateKey: priv,
	})
	if err != nil {
		t.Fatalf("PrepareWireGuardGateway: %v", err)
	}
	if wgRec.WG.ClientPublicKey != clientPub {
		t.Fatalf("unexpected client pubkey: %q", wgRec.WG.ClientPublicKey)
	}
	changes, err := core.Catalog().PrepareCatalogVaultChanges(items, nil)
	if err != nil {
		t.Fatalf("PrepareCatalogVaultChanges: %v", err)
	}
	if _, err := core.Catalog().UpsertGateway(wgRec); err != nil {
		t.Fatalf("UpsertGateway(wg): %v", err)
	}
	if err := core.SaveCatalogWithWorkspace(t.Context(), nil, changes); err != nil {
		t.Fatalf("SaveCatalogWithWorkspace: %v", err)
	}

	// Add all static & runtime blockers.
	if err := core.Catalog().SetDefaultGateway(wgRec.ID); err != nil {
		t.Fatalf("SetDefaultGateway: %v", err)
	}
	group, err := core.Catalog().UpsertGroup(coreapp.ScopeSSH, "", "SSH")
	if err != nil {
		t.Fatalf("UpsertGroup: %v", err)
	}
	hostRec, err := core.Catalog().UpsertHost(coreapp.HostRecord{
		ID: "h-ref",
		Endpoint: profile.Endpoint{
			Config: profile.Config{ID: "h-ref", Auth: "agent", Gateway: wgRec.ID},
			Name:   "App Server",
			Host:   "10.8.0.10",
			Port:   22,
			User:   "ops",
		},
	}, group.ID)
	if err != nil {
		t.Fatalf("UpsertHost: %v", err)
	}
	downstream, err := core.Catalog().UpsertGateway(coreapp.GatewayRecord{
		ID:         "gw-socks-child",
		Name:       "Child SOCKS",
		Kind:       "socks5",
		UpstreamID: wgRec.ID,
		SOCKS:      &profile.SOCKSGateway{Address: "10.8.0.20", Port: 1080},
	})
	if err != nil {
		t.Fatalf("UpsertGateway(child): %v", err)
	}

	if err := core.SetExtensionEnabled(t.Context(), extension.WireGuard, true); err != nil {
		t.Fatalf("SetExtensionEnabled(wireguard): %v", err)
	}
	route, err := core.Catalog().ResolveGatewayRoute(wgRec.ID)
	if err != nil {
		t.Fatalf("ResolveGatewayRoute: %v", err)
	}
	_, releaseConn, err := core.Conn().AcquireGatewayDialer(t.Context(), testkit.ConnScopeTerminal, route, "test-scope")
	if err != nil {
		t.Fatalf("AcquireGatewayDialer: %v", err)
	}

	extraRefs := RuntimeRefPresence{Terminal: true, Files: true}
	v := New(Deps{
		App: core,
		ExtraRuntimeRefs: func(id string) RuntimeRefPresence {
			if id == wgRec.ID {
				return extraRefs
			}
			return RuntimeRefPresence{}
		},
	})

	refs := v.gatewayReferences(v.syncSnapshot(), wgRec.ID)
	// Expect: default + host + downstream gateway + 3 runtime entries (conn, terminal, files) = 6.
	if len(refs) != 6 {
		t.Fatalf("gatewayReferences count = %d, want 6 (%+v)", len(refs), refs)
	}
	if !v.gatewayLive(wgRec.ID) {
		t.Fatal("gatewayLive = false while active refs exist")
	}

	// Delete must be rejected while referenced.
	v.OpenDeleteDialog(wgRec.ID)
	v.deleteGateway(v.draft)
	v.Wait()
	if v.draft.errorText.Empty() {
		t.Fatal("expected deleteGateway to fail while gateway has references")
	}
	if _, ok := core.Catalog().GatewayByID(wgRec.ID); !ok {
		t.Fatal("referenced gateway was unexpectedly deleted")
	}

	// Remove all static and runtime references one by one.
	if err := core.Catalog().SetDefaultGateway(""); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Catalog().DeleteHost(hostRec.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Catalog().DeleteGateway(downstream.ID); err != nil {
		t.Fatal(err)
	}
	releaseConn()
	extraRefs = RuntimeRefPresence{}

	if v.gatewayLive(wgRec.ID) {
		t.Fatal("gatewayLive remained true after releasing all runtime refs")
	}
	if refs := v.gatewayReferences(v.syncSnapshot(), wgRec.ID); len(refs) != 0 {
		t.Fatalf("expected 0 refs remaining, got %+v", refs)
	}

	// Now deletion succeeds and removes the WireGuard secret from the vault.
	v.SelectGateway(wgRec.ID)
	v.draft.errorText = locales.Text{}
	v.deleteGateway(v.draft)
	v.Wait()
	if !v.draft.errorText.Empty() {
		t.Fatalf("deleteGateway failed after clearing references: %s", v.draft.errorText.String())
	}
	if _, ok := core.Catalog().GatewayByID(wgRec.ID); ok {
		t.Fatal("gateway still present after deletion")
	}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 1100, 720)
	if v.SelectedGateway() != "" || !tt.HasText(locales.T("messageNoGatewaysYet")) || !tt.HasText(locales.T("messageAddGateway")) {
		t.Fatal("deleting the last gateway should clear the detail and retain the sidebar")
	}
	if _, err := core.Catalog().ReadSecret(t.Context(), testkit.WireGuardCredentialKey(wgRec.ID)); !errors.Is(err, testkit.ErrVaultNotFound) {
		t.Fatalf("expected WireGuard secret deleted from vault, got err=%v", err)
	}
}

func TestChainTestStateTransitionsUnderRace(t *testing.T) {
	priv, _ := mustGenerateWGKeyPair(t)
	_, peerPub := mustGenerateWGKeyPair(t)

	var (
		failSocks atomic.Bool
		blockMu   sync.Mutex
		blockWG   chan struct{}
		wgEntered chan struct{}
	)

	core := bootTestApp(t, &testkit.ConnOptions{
		OpenWG: func(ctx context.Context, _ profile.WireGuardConfig, _ testkit.WGCredential) (testkit.WGTunnel, error) {
			return newFakeWGTunnel(
				func(ctx context.Context, _, _ string) (net.Conn, error) {
					if failSocks.Load() {
						return nil, errors.New("socks hop unreachable")
					}
					client, server := net.Pipe()
					go func() {
						defer server.Close()
						buf := make([]byte, 3)
						if _, err := io.ReadFull(server, buf); err == nil {
							_, _ = server.Write([]byte{5, 0})
						}
					}()
					return client, nil
				},
				func(ctx context.Context) error {
					blockMu.Lock()
					ch, entered := blockWG, wgEntered
					blockMu.Unlock()
					if entered != nil {
						select {
						case entered <- struct{}{}:
						default:
						}
					}
					if ch != nil {
						select {
						case <-ch:
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					return nil
				},
			), nil
		},
	})

	wgRec, items, err := core.Catalog().PrepareWireGuardGateway(t.Context(), testkit.WireGuardSaveInput{
		ID:         "hop-wg",
		Name:       "Hop WG",
		Endpoint:   "127.0.0.1:51820",
		PublicKey:  peerPub,
		Addresses:  "10.10.0.2/32",
		AllowedIPs: "10.10.0.0/24",
		MTU:        "1420",
		PrivateKey: priv,
	})
	if err != nil {
		t.Fatal(err)
	}
	changes, err := core.Catalog().PrepareCatalogVaultChanges(items, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.Catalog().UpsertGateway(wgRec); err != nil {
		t.Fatal(err)
	}
	socksRec, err := core.Catalog().UpsertGateway(coreapp.GatewayRecord{
		ID:         "hop-socks",
		Name:       "Hop SOCKS",
		Kind:       "socks5",
		UpstreamID: wgRec.ID,
		SOCKS:      &profile.SOCKSGateway{Address: "10.10.0.5", Port: 1080},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.SaveCatalogWithWorkspace(t.Context(), nil, changes); err != nil {
		t.Fatal(err)
	}
	if err := core.SetExtensionEnabled(t.Context(), extension.WireGuard, true); err != nil {
		t.Fatal(err)
	}

	var dirtyCount atomic.Int32
	shell := &fakeShellActions{}
	v := New(Deps{
		App:     core,
		Host:    shell,
		OnDirty: func() { dirtyCount.Add(1) },
	})

	// 1. Missing gateway records immediate error cleanly.
	v.StartTest("does-not-exist")
	running, hops, rec, tested := v.gatewayTestDisplay("does-not-exist")
	if running || !tested || rec.result.Err == nil || hops.failed != -1 {
		t.Fatalf("missing gateway test state = running:%v tested:%v err:%v failed:%d", running, tested, rec.result.Err, hops.failed)
	}

	// 2. Two-hop chain success: both hops proven and link() reports OK.
	v.StartTest(socksRec.ID)
	v.Wait()
	running, hops, rec, tested = v.gatewayTestDisplay(socksRec.ID)
	if running || !tested || rec.result.Err != nil {
		t.Fatalf("2-hop test failed: running=%v tested=%v err=%v", running, tested, rec.result.Err)
	}
	if hops.proven != 2 || hops.failed != -1 {
		t.Fatalf("2-hop test hops = %+v, want proven=2 failed=-1", hops)
	}
	if link0, mark0 := hops.link(wgRec.ID); link0 != gatewayLinkOK || mark0 != gatewayLinkOK {
		t.Fatalf("hop 0 link/mark = (%v, %v), want OK", link0, mark0)
	}
	if link1, mark1 := hops.link(socksRec.ID); link1 != gatewayLinkOK || mark1 != gatewayLinkOK {
		t.Fatalf("hop 1 link/mark = (%v, %v), want OK", link1, mark1)
	}
	if dirtyCount.Load() == 0 || shell.invalidationCount() == 0 {
		t.Fatalf("expected event-driven OnDirty/Invalidate callbacks, got dirty=%d inv=%d", dirtyCount.Load(), shell.invalidationCount())
	}

	// 3. Failure at second hop marks hop 0 OK and hop 1 Fail.
	failSocks.Store(true)
	v.StartTest(socksRec.ID)
	v.Wait()
	running, hops, rec, tested = v.gatewayTestDisplay(socksRec.ID)
	if running || !tested || rec.result.Err == nil {
		t.Fatalf("expected 2nd-hop failure, got running=%v tested=%v err=%v", running, tested, rec.result.Err)
	}
	if hops.proven != 1 || hops.failed != 1 {
		t.Fatalf("2nd-hop failure hops = %+v, want proven=1 failed=1", hops)
	}
	if link0, _ := hops.link(wgRec.ID); link0 != gatewayLinkOK {
		t.Fatalf("hop 0 link = %v, want OK", link0)
	}
	if link1, mark1 := hops.link(socksRec.ID); link1 != gatewayLinkFail || mark1 != gatewayLinkFail {
		t.Fatalf("hop 1 link/mark = (%v, %v), want Fail", link1, mark1)
	}

	// 4. Blocking test + concurrent renders + cancellation + restart under -race.
	failSocks.Store(false)
	blockMu.Lock()
	blockWG = make(chan struct{})
	wgEntered = make(chan struct{}, 4)
	blockMu.Unlock()

	v.StartTest(wgRec.ID)
	select {
	case <-wgEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WG probe to start")
	}

	if !v.gatewayTestRunning(wgRec.ID) {
		t.Fatal("expected WG test to be running")
	}
	entries := core.ConnSnapshot().GatewayEntries
	if len(entries) != 1 || entries[0].GatewayID != wgRec.ID || entries[0].Status == nil || entries[0].Status.State != coreapp.TunnelOnline {
		t.Fatalf("expected a live tunnel during the gateway test, got %+v", entries)
	}
	// Verify in-flight hop link transitions while probe is active.
	inFlight := v.gatewayTestHops(wgRec.ID)
	if link, mark := inFlight.link(wgRec.ID); link != gatewayLinkFlow || mark != gatewayLinkFlow {
		t.Fatalf("in-flight WG link/mark = (%v, %v), want Flow", link, mark)
	}

	// Concurrently read display state and cancel/restart to stress race detector.
	var readers sync.WaitGroup
	stopReaders := make(chan struct{})
	for range 3 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stopReaders:
					return
				default:
					_ = v.gatewayTestRunning(wgRec.ID)
					_ = v.gatewayTestHops(wgRec.ID)
					_, _, _, _ = v.gatewayTestDisplay(wgRec.ID)
				}
			}
		}()
	}

	v.CancelTest()
	if v.gatewayTestRunning(wgRec.ID) {
		t.Fatal("CancelTest left test marked running")
	}

	// Unblock and start a fresh test; stale cancelled goroutine must not corrupt result.
	blockMu.Lock()
	close(blockWG)
	blockWG = nil
	wgEntered = nil
	blockMu.Unlock()

	v.StartTest(wgRec.ID)
	v.Wait()
	close(stopReaders)
	readers.Wait()

	running, hops, rec, tested = v.gatewayTestDisplay(wgRec.ID)
	if running || !tested || rec.result.Err != nil || hops.proven != 1 {
		t.Fatalf("restarted WG test failed: running=%v tested=%v err=%v hops=%+v", running, tested, rec.result.Err, hops)
	}
}

func TestRenderEmptyPopulatedAndModals(t *testing.T) {
	core := bootTestApp(t, nil)
	shell := &fakeShellActions{}
	var editedScope coreapp.Scope
	var editedHostID string

	v := New(Deps{ExtensionEnabled: func(string) bool { return true },
		App:  core,
		Host: shell,
		OnEditHost: func(scope coreapp.Scope, hostID string) {
			editedScope = scope
			editedHostID = hostID
		},
	})

	// The sidebar is the only add entry, even before the first gateway exists.
	emptyView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 1100, 720)
	add, hasAdd := emptyView.Find(locales.T("messageAddGateway"))
	hint, hasHint := emptyView.Find(locales.T("gatewayAddHint"))
	if !hasAdd || !hasHint || add.X+add.W > hint.X || emptyView.HasText(locales.T("messageNoMatchingGateways")) {
		t.Fatalf("expected sidebar add and an empty detail pane, got %v", emptyView.Texts())
	}
	if err := emptyView.Click(locales.T("messageAddGateway")); err != nil {
		t.Fatal(err)
	}
	if v.ActiveModal() != "" || emptyView.HasText(locales.T("gatewayJumpsAndProxies")) || emptyView.HasText(locales.T("gatewayTunnelsAndNetworks")) {
		t.Fatalf("expected a menu without headings before opening a gateway: %v", emptyView.Texts())
	}
	// Move from SSH through SOCKS5 to WireGuard, skipping the divider.
	emptyView.Key(0, ui.KeyDown)
	emptyView.Key(0, ui.KeyDown)
	emptyView.Key(0, ui.KeyEnter)
	if v.ActiveModal() != "gateway-dialog" || v.draft.value.Kind != "wireguard" || v.draft.value.WG == nil {
		t.Fatalf("keyboard selection did not open the WireGuard editor: %v", emptyView.Texts())
	}
	v.ClearTransientState()

	// 2. Populate SSH, SOCKS5, and WireGuard gateways + host reference.
	addTestSSHHost(t, core, "ssh-jump", "Jump Host", "192.0.2.10")
	priv, _ := mustGenerateWGKeyPair(t)
	_, peerPub := mustGenerateWGKeyPair(t)
	wgRec, items, err := core.Catalog().PrepareWireGuardGateway(t.Context(), testkit.WireGuardSaveInput{
		ID:         "gw-wg",
		Name:       "WireGuard Edge",
		Endpoint:   "198.51.100.1:51820",
		PublicKey:  peerPub,
		Addresses:  "10.20.0.2/32",
		AllowedIPs: "10.20.0.0/24",
		DNS:        "10.20.0.1",
		MTU:        "1420",
		PrivateKey: priv,
	})
	if err != nil {
		t.Fatal(err)
	}
	changes, err := core.Catalog().PrepareCatalogVaultChanges(items, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.Catalog().UpsertGateway(wgRec); err != nil {
		t.Fatal(err)
	}
	sshGw, err := core.Catalog().UpsertGateway(coreapp.GatewayRecord{
		ID:           "gw-ssh",
		Name:         "Bastion HK",
		Kind:         "ssh",
		SSHProfileID: "ssh-jump",
	})
	if err != nil {
		t.Fatal(err)
	}
	socksGw, err := core.Catalog().UpsertGateway(coreapp.GatewayRecord{
		ID:         "gw-socks",
		Name:       "Corp Proxy",
		Kind:       "socks5",
		UpstreamID: wgRec.ID,
		SOCKS:      &profile.SOCKSGateway{Address: "10.20.0.5", Port: 1080, Username: "alice", PasswordSaved: true, PasswordRevision: "r1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Catalog().SetDefaultGateway(sshGw.ID); err != nil {
		t.Fatal(err)
	}
	group, err := core.Catalog().UpsertGroup(coreapp.ScopeFiles, "", "Files")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.Catalog().UpsertHost(coreapp.HostRecord{
		ID: "sftp-1",
		Endpoint: profile.Endpoint{
			Config:   profile.Config{ID: "sftp-1", Auth: "agent", Gateway: sshGw.ID},
			Protocol: "sftp",
			Name:     "Release SFTP",
			Host:     "192.0.2.50",
			Port:     22,
			User:     "deploy",
		},
	}, group.ID); err != nil {
		t.Fatal(err)
	}
	if err := core.SaveCatalogWithWorkspace(t.Context(), nil, changes); err != nil {
		t.Fatal(err)
	}
	if err := core.SetExtensionEnabled(t.Context(), extension.WireGuard, true); err != nil {
		t.Fatal(err)
	}

	emptyView.Frame()
	emptyView.Advance(500 * time.Millisecond)
	if v.SelectedGateway() != "" || !emptyView.HasText(locales.T("gatewayChooseTitle")) {
		t.Fatal("a gateway opened without selecting a sidebar row")
	}
	if err := emptyView.Click(locales.T("messageSearchGateways")); err != nil {
		t.Fatal(err)
	}
	emptyView.Type("Corp")
	if _, ok := emptyView.Find(wgRec.Name); ok {
		t.Fatal("filter retained an unrelated gateway")
	}
	if err := emptyView.Click(socksGw.Name); err != nil {
		t.Fatal(err)
	}
	if v.SelectedGateway() != socksGw.ID || !emptyView.HasText(locales.T("messageSavedInVault")) {
		t.Fatal("sidebar selection did not open the gateway detail")
	}
	v.query = ""

	// Render each gateway kind detail cleanly.
	for _, tc := range []struct {
		id     string
		labels []string
	}{
		{sshGw.ID, []string{"Bastion HK", locales.T("messageDefaultGateway"), locales.T("messageSourceHost"), "Release SFTP"}},
		{socksGw.ID, []string{"Corp Proxy", locales.T("messageSavedInVault"), "WireGuard Edge"}},
		{wgRec.ID, []string{"WireGuard Edge", locales.T("wgEndpoint"), "198.51.100.1:51820"}},
	} {
		v.SelectGateway(tc.id)
		view := ui.NewTester(func(c *ui.Context) {
			uikit.Install(c)
			v.Render(c)
		}, 1200, 800)
		for _, want := range tc.labels {
			if _, ok := view.Find(want); !ok {
				t.Errorf("detail view for %s missing %q", tc.id, want)
			}
		}
	}

	// Clicking a file host reference invokes Host.SwitchSection(SectionFiles) + OnEditHost(ScopeFiles, "sftp-1").
	v.openGatewayReference(v.syncSnapshot(), gatewayRef{kind: gatewayRefHost, host: "sftp-1"})
	if shell.CurrentSection() != host.SectionFiles || editedScope != coreapp.ScopeFiles || editedHostID != "sftp-1" {
		t.Fatalf("openGatewayReference(file host) = section:%v scope:%v id:%q", shell.CurrentSection(), editedScope, editedHostID)
	}

	// Unmatched search query shows empty search message.
	v.query = "no-such-gateway-xyz"
	searchView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 1200, 800)
	if _, ok := searchView.Find(locales.T("messageNoMatchingGateways")); !ok {
		t.Errorf("search view missing %q", locales.T("messageNoMatchingGateways"))
	}
	v.query = ""

	// Render test diagnostic strip across running (including initial connecting=-1),
	// success, and failure states without panics or c.After polling.
	v.SelectGateway(socksGw.ID)
	route, err := core.Catalog().ResolveGatewayRoute(socksGw.ID)
	if err != nil {
		t.Fatal(err)
	}
	v.testMu.Lock()
	v.activeTest = &activeGatewayTest{gen: 1, gatewayID: socksGw.ID, route: route, current: -1}
	v.testMu.Unlock()
	runningView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 1200, 800)
	if _, ok := runningView.Find(locales.T("commonCancel")); !ok {
		t.Errorf("running test strip missing %q", locales.T("commonCancel"))
	}
	v.testMu.Lock()
	v.activeTest = nil
	v.testMu.Unlock()

	v.recordGatewayTest(socksGw.ID, gatewayTestRecord{
		route:  route,
		proven: len(route),
		failed: -1,
		result: connectionTestResult{
			Summary: locales.Raw("Connected (12ms)"),
			Detail:  locales.Key("messageSocks5HandshakeSucceededNoAuthenticationRequired"),
		},
	}, "Connected (12ms)")
	successView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 1200, 800)
	if _, ok := successView.Find("Connected (12ms)"); !ok {
		t.Error("success test strip missing summary")
	}

	v.recordGatewayTest(socksGw.ID, gatewayTestRecord{
		route:  route,
		proven: 1,
		failed: 1,
		result: connectionTestResult{
			Summary: locales.Key("messageGatewayConnectionFailed"),
			Detail:  locales.Raw("connection refused"),
			Err:     errors.New("connection refused"),
		},
	}, "")
	failView := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
	}, 1200, 800)
	if _, ok := failView.Find("connection refused"); !ok {
		t.Error("failure test strip missing error detail")
	}

	// 3. Render all modal variants cleanly without panics.
	renderModal := func(name string) {
		t.Helper()
		view := ui.NewTester(func(c *ui.Context) {
			uikit.Install(c)
			v.Render(c)
			v.RenderModals(c)
		}, 1200, 800)
		if _, ok := view.Find(name); !ok {
			t.Errorf("modal view missing %q", name)
		}
	}

	v.OpenEditDialog(sshGw.ID)
	renderModal(locales.T("messageEditGateway2"))

	v.OpenEditDialog(socksGw.ID)
	renderModal(locales.T("messageClearSavedPasswords"))

	v.OpenEditDialog(wgRec.ID)
	renderModal(locales.T("wgImport"))

	// Delete confirmation with references (blocked).
	v.OpenDeleteDialog(sshGw.ID)
	renderModal(locales.Named("gatewayDeleteTitle", "name", sshGw.Name))

	// Delete confirmation without references (unblocked).
	v.OpenDeleteDialog(socksGw.ID)
	renderModal(locales.T("commonDelete"))
}

func TestGatewayOverflowAtMinimumWindow(t *testing.T) {
	core := bootTestApp(t, nil)
	var first, last string
	for i := 1; i <= 20; i++ {
		upstream := last
		if i > 5 {
			upstream = first
		}
		gateway, err := core.Catalog().UpsertGateway(coreapp.GatewayRecord{
			ID: fmt.Sprintf("proxy-%d", i), Name: fmt.Sprintf("Proxy %d", i), Kind: "socks5", UpstreamID: upstream,
			SOCKS: &profile.SOCKSGateway{Address: fmt.Sprintf("192.0.2.%d", i), Port: 1080},
		})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			first = gateway.ID
		}
		if i <= 5 {
			last = gateway.ID
		}
	}
	v := New(Deps{App: core, Host: &fakeShellActions{}})
	v.SelectGateway(last)
	const width, height = 940, 588
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.Render(c)
		v.RenderModals(c)
	}, width, height)
	view.Advance(time.Second)
	if v.routeScroll.MaxX <= 0 {
		t.Fatalf("long route cannot scroll: %+v", v.routeScroll)
	}
	v.routeScroll.X = v.routeScroll.MaxX
	view.Frame()
	if target, ok := view.Find(locales.T("messageTargetHost")); !ok || target.X < 0 || target.X+target.W > width {
		t.Fatalf("route target not reachable: %+v", target)
	}
	v.SelectGateway(first)
	view.Frame()
	view.Advance(time.Second)
	if v.routeScroll.MaxX != 0 || v.routeScroll.X != 0 {
		t.Fatalf("short route should fit: %+v", v.routeScroll)
	}
	v.OpenDeleteDialog(first)
	view.Frame()
	view.Advance(time.Second)
	if v.draft.scroll.MaxY <= 0 {
		t.Fatalf("references cannot scroll: %+v", v.draft.scroll)
	}
	cancel, ok := view.Find(locales.T("commonCancel"))
	if !ok || cancel.Y+cancel.H > height {
		t.Fatalf("cancel not reachable: %+v", cancel)
	}
	v.draft.scroll.Y = v.draft.scroll.MaxY
	view.Frame()
	if after, ok := view.Find(locales.T("commonCancel")); !ok || after.Y < cancel.Y-1 || after.Y > cancel.Y+1 {
		t.Fatalf("scrolling references moved footer from %+v to %+v", cancel, after)
	}
}

func TestEmptyPluginStoreExposesOnlyBuiltins(t *testing.T) {
	t.Setenv("BURROW_DEV_PLUGIN_DIR", "")
	core := bootTestApp(t, nil)
	v := New(Deps{App: core})
	view := ui.NewTester(func(c *ui.Context) { uikit.Install(c); v.Render(c) }, 1100, 720)
	if err := view.Click(locales.T("messageAddGateway")); err != nil {
		t.Fatal(err)
	}
	view.Advance(300 * time.Millisecond)
	for _, kind := range gatewayKinds {
		want := kind == "ssh" || kind == "socks5"
		if view.HasText(gatewayKindLabel(kind)) != want {
			t.Fatal("unexpected gateway creation entry", kind, view.Texts())
		}
	}
}

func TestGatewayAddMenuSeparatesEnabledPlugins(t *testing.T) {
	v := New(Deps{App: bootTestApp(t, nil), ExtensionEnabled: func(kind string) bool {
		return kind == "zerotier" || kind == "tailscale"
	}})
	view := ui.NewTester(func(c *ui.Context) { uikit.Install(c); v.Render(c) }, 1100, 720)
	if err := view.Click(locales.T("messageAddGateway")); err != nil {
		t.Fatal(err)
	}
	view.Advance(300 * time.Millisecond)
	var rows []float32
	for _, label := range []string{"SSH", "SOCKS5", "ZeroTier", "Tailscale"} {
		r, ok := view.Find(label)
		if !ok {
			t.Fatalf("missing %q: %v", label, view.Texts())
		}
		rows = append(rows, r.Y)
	}
	step := rows[1] - rows[0]
	if step <= 0 || rows[2]-rows[1] <= step || rows[3]-rows[2] != step {
		t.Fatalf("expected one divider before ZeroTier: %v", rows)
	}
}
