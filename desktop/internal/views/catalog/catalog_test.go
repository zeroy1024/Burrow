package catalogview

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/testkit"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type stubShellActions struct {
	uiMu         sync.Mutex
	mu           sync.Mutex
	section      desktophost.Section
	invalidates  int
	toasts       []desktophost.Toast
	openedHosts  []string
	openedFiles  []string
	switched     []desktophost.Section
	anyModalOpen bool
}

func (s *stubShellActions) Invalidate() {
	s.mu.Lock()
	s.invalidates++
	s.mu.Unlock()
}

func (s *stubShellActions) RunOnUI(fn func()) {
	s.uiMu.Lock()
	defer s.uiMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *stubShellActions) ShowToast(t desktophost.Toast) {
	s.mu.Lock()
	s.toasts = append(s.toasts, t)
	s.mu.Unlock()
}

func (s *stubShellActions) OpenHostSession(hostID string) {
	s.mu.Lock()
	s.openedHosts = append(s.openedHosts, hostID)
	s.mu.Unlock()
}

func (s *stubShellActions) OpenFileSession(hostID string) {
	s.mu.Lock()
	s.openedFiles = append(s.openedFiles, hostID)
	s.mu.Unlock()
}

func (s *stubShellActions) RevealAgentSession(string) {}

func (s *stubShellActions) SwitchSection(sec desktophost.Section) {
	s.mu.Lock()
	s.section = sec
	s.switched = append(s.switched, sec)
	s.mu.Unlock()
}

func (s *stubShellActions) CurrentSection() desktophost.Section {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.section
}

func (s *stubShellActions) RequestQuit() {}

func (s *stubShellActions) AnyModalOpen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.anyModalOpen
}

func (s *stubShellActions) toastCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.toasts)
}

func (s *stubShellActions) lastToast() desktophost.Toast {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.toasts) == 0 {
		return desktophost.Toast{}
	}
	return s.toasts[len(s.toasts)-1]
}

var _ desktophost.ShellActions = (*stubShellActions)(nil)

func newBootedTestApp(t *testing.T, connOpts *testkit.ConnOptions) *coreapp.App {
	t.Helper()
	dir := t.TempDir()
	core := coreapp.New(coreapp.Capabilities{
		DataDir:     dir,
		ConnOptions: connOpts,
	}, coreapp.DesktopProfile())
	if err := core.Boot(t.Context()); err != nil {
		t.Fatalf("core.Boot: %v", err)
	}
	t.Cleanup(func() {
		_ = core.Close()
	})
	return core
}

func seedTestCatalog(t *testing.T, svc *testkit.CatalogService) (sshProd, sshStaging, fileProd coreapp.GroupRecord, webHost, dbHost, sftpHost coreapp.HostRecord) {
	t.Helper()
	var err error
	sshProd, err = svc.UpsertGroup(coreapp.ScopeSSH, "", "Production")
	if err != nil {
		t.Fatal(err)
	}
	sshStaging, err = svc.UpsertGroup(coreapp.ScopeSSH, "", "Staging")
	if err != nil {
		t.Fatal(err)
	}
	fileProd, err = svc.UpsertGroup(coreapp.ScopeFiles, "", "FileProd")
	if err != nil {
		t.Fatal(err)
	}

	webEP := profile.Endpoint{
		Config: profile.Config{
			ID:            "host-web-01",
			Auth:          "password",
			PasswordSaved: true,
			SSH: &profile.SSHOptions{
				KeepAlive: 30,
				Forwards: []profile.ForwardRule{
					{ID: "fwd-1", Name: "Admin", ListenHost: "127.0.0.1", LocalPort: 8080, TargetHost: "127.0.0.1", TargetPort: 80},
				},
			},
		},
		Name: "prod-web-01",
		Host: "192.0.2.10",
		Port: 22,
		User: "root",
		OS:   profile.SystemUbuntu,
	}
	webHost, err = svc.UpsertHost(coreapp.HostRecord{ID: webEP.ID, Endpoint: webEP}, sshProd.ID)
	if err != nil {
		t.Fatal(err)
	}

	dbEP := profile.Endpoint{
		Config: profile.Config{
			ID:   "host-db-01",
			Auth: "agent",
			SSH:  &profile.SSHOptions{KeepAlive: 60, Platform: string(testkit.PlatformDarwin)},
		},
		Name: "staging-db",
		Host: "192.0.2.20",
		Port: 2222,
		User: "ops",
		OS:   profile.SystemLinux,
	}
	dbHost, err = svc.UpsertHost(coreapp.HostRecord{ID: dbEP.ID, Endpoint: dbEP}, sshStaging.ID)
	if err != nil {
		t.Fatal(err)
	}

	sftpEP := profile.Endpoint{
		Config: profile.Config{
			ID:            "site-sftp-01",
			Auth:          "password",
			PasswordSaved: true,
			Files:         &profile.FileOptions{Encoding: "UTF-8", RemoteDir: "/srv/www"},
		},
		Protocol: "sftp",
		Name:     "assets-cdn",
		Host:     "192.0.2.30",
		Port:     22,
		User:     "deploy",
		OS:       profile.SystemDebian,
		System:   "Debian 12",
	}
	sftpHost, err = svc.UpsertHost(coreapp.HostRecord{ID: sftpEP.ID, Endpoint: sftpEP}, fileProd.ID)
	if err != nil {
		t.Fatal(err)
	}
	return sshProd, sshStaging, fileProd, webHost, dbHost, sftpHost
}

func TestSearchFilterAndScopeIsolation(t *testing.T) {
	core := newBootedTestApp(t, nil)
	sshProd, sshStaging, fileProd, webHost, _, _ := seedTestCatalog(t, core.Catalog())

	// Record detected Ubuntu facts for webHost so OS search matches it.
	route, err := core.Catalog().CaptureGatewayRoute(webHost.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := core.Catalog().UpdateHostFacts(testkit.HostFactsKey(route, webHost.Endpoint), coreapp.HostFacts{
		Platform:    testkit.PlatformLinux,
		OSID:        "ubuntu",
		OSName:      "Ubuntu 24.04 LTS",
		Hostname:    "prod-web-01",
		Kernel:      "6.8.0",
		CollectedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := core.Catalog().SetGroupCollapsed(sshProd.ID, true); err != nil {
		t.Fatal(err)
	}

	v := New(Deps{App: core})
	t.Cleanup(v.Close)

	// Unfiltered lists stay strictly partitioned by scope.
	if got := v.VisibleGroups(coreapp.ScopeSSH); len(got) != 2 {
		t.Fatalf("SSH VisibleGroups = %d, want 2", len(got))
	}
	if got := v.VisibleGroups(coreapp.ScopeFiles); len(got) != 1 || got[0].ID != fileProd.ID {
		t.Fatalf("Files VisibleGroups = %+v, want [%s]", got, fileProd.ID)
	}

	// Collapsed SSH group remains collapsed with empty query, auto-expands when searching.
	prodRec, _ := v.groupByID(sshProd.ID)
	if v.catalogExpanded(coreapp.ScopeSSH, prodRec) {
		t.Fatal("collapsed group expanded with empty query")
	}

	// Match by detected OS name (case-insensitive) hides non-matching Staging group.
	v.SetQuery(coreapp.ScopeSSH, "ubuntu 24.04")
	if !v.catalogExpanded(coreapp.ScopeSSH, prodRec) {
		t.Fatal("collapsed group did not auto-expand while search query is active")
	}
	if got := v.VisibleGroups(coreapp.ScopeSSH); len(got) != 1 || got[0].ID != sshProd.ID {
		t.Fatalf("VisibleGroups(ubuntu 24.04) = %+v, want [%s]", got, sshProd.ID)
	}
	if hosts := v.MatchingHosts(coreapp.ScopeSSH, sshProd.ID); len(hosts) != 1 || hosts[0].ID != webHost.ID {
		t.Fatalf("MatchingHosts(ubuntu 24.04) = %+v, want [%s]", hosts, webHost.ID)
	}

	// Match by pinned platform ("macOS") on dbHost.
	v.SetQuery(coreapp.ScopeSSH, "macos")
	if got := v.VisibleGroups(coreapp.ScopeSSH); len(got) != 1 || got[0].ID != sshStaging.ID {
		t.Fatalf("VisibleGroups(macos) = %+v, want [%s]", got, sshStaging.ID)
	}

	// SSH query does not leak into Files scope.
	if v.Query(coreapp.ScopeFiles) != "" {
		t.Fatalf("Files query = %q, want empty", v.Query(coreapp.ScopeFiles))
	}
	if hosts := v.MatchingHosts(coreapp.ScopeFiles, fileProd.ID); len(hosts) != 1 {
		t.Fatalf("Files MatchingHosts = %d, want 1", len(hosts))
	}

	// Non-matching query yields empty visible groups.
	v.SetQuery(coreapp.ScopeSSH, "definitely-not-present")
	if got := v.VisibleGroups(coreapp.ScopeSSH); len(got) != 0 {
		t.Fatalf("VisibleGroups(non-matching) = %+v, want empty", got)
	}
}

func TestDraftTestResultBelongsToItsTarget(t *testing.T) {
	for _, field := range []string{"host", "port", "user", "gateway", "key"} {
		d := hostDraft{testResult: &coreapp.ConnectionTestResult{HostFacts: &coreapp.HostFacts{}}, testVisible: true}
		d.changed("name")
		d.changed("group")
		if d.testResult == nil || !d.testVisible {
			t.Fatal("renaming or regrouping invalidated an unchanged target")
		}
		d.changed(field)
		if d.testResult != nil || d.testVisible {
			t.Errorf("retained the previous connection test after editing %s", field)
		}
	}
}

func TestSwitchingDraftKeyDiscardsPendingPassphraseEdit(t *testing.T) {
	for _, value := range []string{"unsaved", ""} {
		d := hostDraft{auth: "key", keyID: "a", passphrase: value, passphraseChanged: true}
		d.keyID = "b"
		d.changed("key")
		if got := d.input(); got.KeyID != "b" || got.Passphrase != "" || got.PassphraseChanged {
			t.Fatal("a replacement or clearing request followed a different key")
		}
	}
}

func TestHostDraftValidationAndLifecycle(t *testing.T) {
	core := newBootedTestApp(t, nil)
	sshProd, _, _, webHost, _, sftpHost := seedTestCatalog(t, core.Catalog())
	host := &stubShellActions{section: desktophost.SectionSSH}

	var quickEP profile.Endpoint
	var quickPass string
	quickCalls := 0

	v := New(Deps{
		App:  core,
		Host: host,
		OnQuickConnect: func(ep profile.Endpoint, tempPassword string) {
			quickCalls++
			quickEP = ep
			quickPass = tempPassword
		},
	})
	t.Cleanup(v.Close)

	// 1. Add SSH host draft defaults and validation.
	v.OpenAddHost(coreapp.ScopeSSH)
	d := &v.state(coreapp.ScopeSSH).draft
	if d.protocol != "SSH" || d.port != "22" || d.auth != "password" || d.group != sshProd.Name {
		t.Fatalf("unexpected SSH draft defaults: %+v", d)
	}
	if v.validateDraft(nil, coreapp.ScopeSSH, d) {
		t.Fatal("empty address should fail validation")
	}
	if d.errors["host"].Empty() {
		t.Fatal("missing host validation error")
	}

	// Invalid host, port, keepalive, healthCheck, env, duplicate name, key auth.
	d.address = "bad host with spaces"
	d.port = "70000"
	d.keepalive = "9999"
	d.healthCheck = "-5"
	d.env = []string{"INVALID_ENV"}
	d.auth = "key"
	d.keyID = "missing-key-id"
	d.name = "PROD-WEB-01" // case-insensitive duplicate in sshProd
	if v.validateDraft(nil, coreapp.ScopeSSH, d) {
		t.Fatal("invalid draft unexpectedly passed validation")
	}
	for _, field := range []string{"name", "host", "port", "key", "keepalive", "healthCheck", "env"} {
		if d.errors[field].Empty() {
			t.Fatalf("expected validation error for field %q", field)
		}
	}

	// Creating new group validation (empty + duplicate).
	d.creatingGroup = true
	d.newGroup = "  "
	if v.draftError(coreapp.ScopeSSH, d, "group").Empty() {
		t.Fatal("empty new group name should fail")
	}
	d.newGroup = "production"
	if v.draftError(coreapp.ScopeSSH, d, "group").Empty() {
		t.Fatal("duplicate new group name should fail")
	}

	// 2. Edit existing SSH host preserves forwarding rules and tracks dirty state.
	v.OpenEditHost(webHost.ID)
	d = &v.state(coreapp.ScopeSSH).draft
	if !d.editing || d.id != webHost.ID || d.dirty() {
		t.Fatalf("fresh edit draft invalid: editing=%v id=%q dirty=%v", d.editing, d.id, d.dirty())
	}
	if !v.validateDraft(nil, coreapp.ScopeSSH, d) {
		t.Fatalf("editing existing host with same name failed validation: %+v", d.errors)
	}
	d.initCommand = "tmux attach"
	if !d.dirty() {
		t.Fatal("mutating initCommand did not mark draft dirty")
	}
	ep := v.draftEndpoint(d)
	if ep.SSH == nil || len(ep.SSH.Forwards) != 1 || ep.SSH.Forwards[0].ID != "fwd-1" {
		t.Fatalf("editing SSH draft did not preserve Forwards: %+v", ep.SSH)
	}

	// 3. Files protocol switching SFTP <-> FTP adjusts default port and auth.
	v.OpenAddHost(coreapp.ScopeFiles)
	fd := &v.state(coreapp.ScopeFiles).draft
	if !fd.files || fd.protocol != "SFTP" || fd.port != "22" {
		t.Fatalf("unexpected Files draft defaults: %+v", fd)
	}
	fd.auth = "agent"
	fd.changeProtocol("FTP")
	if fd.port != "21" || fd.auth != "password" {
		t.Fatalf("SFTP->FTP transition: port=%q auth=%q, want 21/password", fd.port, fd.auth)
	}
	fd.ftpTLS = "implicit"
	if fd.defaultPort() != 990 {
		t.Fatalf("implicit FTPS defaultPort = %d, want 990", fd.defaultPort())
	}
	// FTP requires non-empty username unless anonymous.
	fd.address = "ftp.example.com"
	fd.user = ""
	if v.draftError(coreapp.ScopeFiles, fd, "user").Empty() {
		t.Fatal("FTP password auth with empty username should fail validation")
	}
	fd.auth = "anonymous"
	if !v.draftError(coreapp.ScopeFiles, fd, "user").Empty() {
		t.Fatal("FTP anonymous auth should allow empty username")
	}
	// Custom port is preserved when portEdited is true.
	fd.port = "2121"
	fd.portEdited = true
	fd.changeProtocol("SFTP")
	if fd.port != "2121" || fd.auth != "password" {
		t.Fatalf("FTP->SFTP with custom port: port=%q auth=%q, want 2121/password", fd.port, fd.auth)
	}

	// 4. Other-protocol copy (SSH -> SFTP and SFTP -> SSH) sets lazy credentialSource.
	v.OpenOtherProtocolHost(webHost.ID)
	if host.CurrentSection() != desktophost.SectionFiles {
		t.Fatalf("OpenOtherProtocolHost(SSH) section = %v, want Files", host.CurrentSection())
	}
	fd = &v.state(coreapp.ScopeFiles).draft
	if fd.editing || !fd.files || fd.address != webHost.Endpoint.Host || !fd.passwordSaved || fd.credentialSource == nil {
		t.Fatalf("OpenOtherProtocolHost(SSH) draft mismatch: %+v", fd)
	}
	v.OpenOtherProtocolHost(sftpHost.ID)
	if host.CurrentSection() != desktophost.SectionSSH {
		t.Fatalf("OpenOtherProtocolHost(SFTP) section = %v, want SSH", host.CurrentSection())
	}

	// 5. Clone host stays in same scope and preserves options.
	v.OpenCloneHost(sftpHost.ID)
	fd = &v.state(coreapp.ScopeFiles).draft
	if fd.editing || !fd.files || fd.remoteDir != "/srv/www" || fd.credentialSource == nil {
		t.Fatalf("OpenCloneHost(SFTP) draft mismatch: %+v", fd)
	}

	// 6. Quick Connect skips group/duplicate checks, dispatches callback, does not mutate catalog.
	hostsBefore := len(core.Catalog().Snapshot().Hosts)
	v.OpenQuickConnect(coreapp.ScopeSSH)
	qd := &v.state(coreapp.ScopeSSH).draft
	qd.address = "198.51.100.77"
	qd.user = "tempuser"
	qd.password = "temp-secret"
	qd.passwordChanged = true
	v.submitQuickConnect(nil, coreapp.ScopeSSH, qd)
	if quickCalls != 1 {
		t.Fatalf("OnQuickConnect calls = %d, want 1", quickCalls)
	}
	if quickEP.Host != "198.51.100.77" || quickEP.User != "tempuser" || quickPass != "temp-secret" {
		t.Fatalf("quick connect payload mismatch: ep=%+v pass=%q", quickEP, quickPass)
	}
	if qd.password != "" || !qd.closing {
		t.Fatalf("quick connect draft did not clear secret or close: pass=%q closing=%v", qd.password, qd.closing)
	}
	if len(core.Catalog().Snapshot().Hosts) != hostsBefore {
		t.Fatal("quick connect unexpectedly mutated persisted catalog")
	}
}

func TestConnectionTestAndAgentProbeNoPolling(t *testing.T) {
	dialErr := errors.New("synthetic dial refused")
	var dialCalls atomic.Int32
	core := newBootedTestApp(t, &testkit.ConnOptions{
		BaseDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialCalls.Add(1)
			return nil, dialErr
		},
	})
	seedTestCatalog(t, core.Catalog())

	var dirtyCount atomic.Int32
	host := &stubShellActions{}
	v := New(Deps{
		App:     core,
		Host:    host,
		OnDirty: func() { dirtyCount.Add(1) },
	})
	t.Cleanup(v.Close)

	v.OpenAddHost(coreapp.ScopeSSH)
	d := &v.state(coreapp.ScopeSSH).draft
	d.address = "192.0.2.99"
	d.user = "tester"
	d.password = "pw"
	d.passwordChanged = true

	// Connection test runs via App.Conn().TestConnection and pushes result through RunOnUI.
	v.startDraftTest(nil, coreapp.ScopeSSH, d)
	v.Wait()
	if dialCalls.Load() == 0 {
		t.Fatal("TestConnection did not invoke App.Conn() BaseDial")
	}
	if d.testing {
		t.Fatal("draft still marked testing after Wait")
	}
	if d.testResult == nil || d.testResult.Err == nil || !d.testVisible {
		t.Fatalf("unexpected testResult: %+v visible=%v", d.testResult, d.testVisible)
	}
	if dirtyCount.Load() == 0 {
		t.Fatal("connection test completion did not notify OnDirty")
	}

	// Canceling an in-flight test discards stale completions cleanly under -race.
	blockCh := make(chan struct{})
	releasedCh := make(chan struct{})
	coreSlow := newBootedTestApp(t, &testkit.ConnOptions{
		BaseDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			close(releasedCh)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-blockCh:
				return nil, dialErr
			}
		},
	})
	seedTestCatalog(t, coreSlow.Catalog())
	slowHost := &stubShellActions{}
	vSlow := New(Deps{App: coreSlow, Host: slowHost})
	t.Cleanup(vSlow.Close)
	vSlow.OpenAddHost(coreapp.ScopeSSH)
	sd := &vSlow.state(coreapp.ScopeSSH).draft
	sd.address = "192.0.2.100"
	sd.user = "tester"
	sd.password = "pw"
	sd.passwordChanged = true
	vSlow.startDraftTest(nil, coreapp.ScopeSSH, sd)
	if !sd.testing {
		t.Fatalf("startDraftTest did not start: errors=%+v result=%+v", sd.errors, sd.testResult)
	}
	<-releasedCh
	slowHost.RunOnUI(func() {
		sd.changed("host") // cancels in-flight test and clears testVisible
	})
	close(blockCh)
	vSlow.Wait()
	if sd.testResult != nil || sd.testing || sd.testVisible {
		t.Fatalf("stale canceled test mutated draft: result=%+v testing=%v visible=%v", sd.testResult, sd.testing, sd.testVisible)
	}

	// SSH agent probe pushes result via RunOnUI without channel polling.
	v.probeAgent = func(context.Context) (int, error) {
		return 3, nil
	}
	d.auth = "agent"
	v.startAgentProbe(coreapp.ScopeSSH, d)
	v.Wait()
	if d.agentChecking || d.agentError != nil || d.agentCount != 3 {
		t.Fatalf("agent probe state = (checking=%v count=%d err=%v), want (false, 3, nil)", d.agentChecking, d.agentCount, d.agentError)
	}
}

func TestGroupModalsAndPersistenceRollback(t *testing.T) {
	core := newBootedTestApp(t, nil)
	sshProd, sshStaging, fileProd, webHost, _, _ := seedTestCatalog(t, core.Catalog())
	host := &stubShellActions{}

	v := New(Deps{App: core, Host: host})
	t.Cleanup(v.Close)

	// Group creation validation.
	v.OpenAddGroup(coreapp.ScopeSSH)
	if _, dup, valid := v.groupDraftValidation(coreapp.ScopeSSH, "", "  "); dup || valid {
		t.Fatal("blank group name should be invalid")
	}
	if _, dup, valid := v.groupDraftValidation(coreapp.ScopeSSH, "", "production"); !dup || valid {
		t.Fatal("duplicate group name should be rejected")
	}
	if name, dup, valid := v.groupDraftValidation(coreapp.ScopeSSH, "", "  Lab  "); name != "Lab" || dup || !valid {
		t.Fatalf("valid group validation = (%q, %v, %v)", name, dup, valid)
	}

	// Failed save rolls back optimistic group creation and keeps error inside the open group dialog (no duplicate toast).
	core.SetWorkspaceSnapshot(func() workspace.Snapshot { return workspace.Snapshot{Version: -1} })
	v.submitGroupDraft(coreapp.ScopeSSH, "", "Lab")
	v.Wait()
	if _, exists := v.findGroupByName(coreapp.ScopeSSH, "Lab"); exists {
		t.Fatal("failed save did not roll back optimistic group creation")
	}
	if v.state(coreapp.ScopeSSH).groupError.Empty() {
		t.Fatal("expected groupError inside open group dialog on save failure")
	}
	if host.toastCount() != 0 {
		t.Fatalf("expected no duplicate toast while group dialog is open, got %+v", host.lastToast())
	}

	// If the dialog was dismissed before failure resolves, fall back to a danger toast.
	v.state(coreapp.ScopeSSH).groupDialogOpen = false
	v.submitGroupDraft(coreapp.ScopeSSH, "", "Lab")
	v.Wait()
	if host.toastCount() == 0 || host.lastToast().Tone != uikit.ToneDanger {
		t.Fatalf("expected danger toast fallback when group dialog is closed, got %+v", host.lastToast())
	}
	v.OpenAddGroup(coreapp.ScopeSSH)

	// Successful group creation clears query and persists.
	core.SetWorkspaceSnapshot(nil)
	v.SetQuery(coreapp.ScopeSSH, "filter")
	v.submitGroupDraft(coreapp.ScopeSSH, "", "Lab")
	v.Wait()
	if !v.state(coreapp.ScopeSSH).groupError.Empty() {
		t.Fatalf("expected groupError cleared after success, got %q", v.state(coreapp.ScopeSSH).groupError.String())
	}
	lab, exists := v.findGroupByName(coreapp.ScopeSSH, "Lab")
	if !exists {
		t.Fatal("new group Lab not created")
	}
	if v.Query(coreapp.ScopeSSH) != "" {
		t.Fatalf("query not cleared after creating group: %q", v.Query(coreapp.ScopeSSH))
	}

	// Rename validation and commit.
	v.OpenRenameGroup(lab.ID)
	if _, _, valid := v.groupDraftValidation(coreapp.ScopeSSH, lab.ID, "Lab"); valid {
		t.Fatal("unchanged group rename should be invalid")
	}
	if _, dup, valid := v.groupDraftValidation(coreapp.ScopeSSH, lab.ID, "Staging"); !dup || valid {
		t.Fatal("rename colliding with existing group should fail")
	}
	v.submitGroupDraft(coreapp.ScopeSSH, lab.ID, "Sandbox")
	v.Wait()
	if _, ok := v.findGroupByName(coreapp.ScopeSSH, "Sandbox"); !ok {
		t.Fatal("group rename to Sandbox did not apply")
	}
	// Simulate modal dismissal after groupModal.Close() completes.
	v.state(coreapp.ScopeSSH).groupDialogOpen = false
	v.state(coreapp.ScopeSSH).groupRenameID = ""

	// Cannot open delete modal for the only group in Files scope.
	v.OpenDeleteGroup(fileProd.ID)
	if got := v.ActiveModal(); got != "" {
		t.Fatalf("OpenDeleteGroup on sole group opened modal %q", got)
	}

	// Deleting sshProd moves webHost to sshStaging and cleans up UI motion/flash keys.
	v.state(coreapp.ScopeSSH).lastGroupID = sshProd.ID
	prodKey := catalogGroupKey(sshProd.ID)
	v.catalogMotion(coreapp.ScopeSSH, prodKey).count = 1
	v.state(coreapp.ScopeSSH).catalogFlash = &prodKey
	v.submitDeleteGroup(coreapp.ScopeSSH, sshProd.ID, sshStaging.ID)
	v.Wait()
	if _, ok := v.groupByID(sshProd.ID); ok {
		t.Fatal("deleted group still exists")
	}
	stagingAfter, ok := v.groupByID(sshStaging.ID)
	if !ok || !slices.Contains(stagingAfter.HostIDs, webHost.ID) {
		t.Fatalf("webHost was not moved to destination group: %+v", stagingAfter)
	}
	if v.state(coreapp.ScopeSSH).lastGroupID != sshStaging.ID {
		t.Fatalf("lastGroupID = %q, want %q", v.state(coreapp.ScopeSSH).lastGroupID, sshStaging.ID)
	}
	if v.state(coreapp.ScopeSSH).catalogFlash != nil {
		t.Fatal("catalogFlash for deleted group was not cleared")
	}
}

func TestActiveModalAndCleanup(t *testing.T) {
	core := newBootedTestApp(t, nil)
	sshProd, _, _, webHost, dbHost, sftpHost := seedTestCatalog(t, core.Catalog())

	v := New(Deps{App: core})
	t.Cleanup(v.Close)

	var registry desktophost.ModalRegistry
	registry.Register(v)
	if registry.AnyOpen() || registry.ActiveModal() != "" {
		t.Fatalf("clean view reported open modal %q", registry.ActiveModal())
	}

	// 1. Add host modal (SSH)
	v.OpenAddHost(coreapp.ScopeSSH)
	if got := registry.ActiveModal(); got != "host-dialog" {
		t.Fatalf("OpenAddHost ActiveModal = %q, want host-dialog", got)
	}
	v.state(coreapp.ScopeSSH).addHostOpen = false

	// 2. Quick connect modal (Files)
	v.OpenQuickConnect(coreapp.ScopeFiles)
	if got := registry.ActiveModal(); got != "host-dialog" {
		t.Fatalf("OpenQuickConnect ActiveModal = %q, want host-dialog", got)
	}
	v.state(coreapp.ScopeFiles).addHostOpen = false

	// 3. Delete host modal
	v.OpenDeleteHost(sftpHost.ID)
	if got := registry.ActiveModal(); got != "host-delete-dialog" {
		t.Fatalf("OpenDeleteHost ActiveModal = %q, want host-delete-dialog", got)
	}
	v.state(coreapp.ScopeFiles).addHostOpen = false

	// 4. Add group modal
	v.OpenAddGroup(coreapp.ScopeSSH)
	if got := registry.ActiveModal(); got != "group-dialog" {
		t.Fatalf("OpenAddGroup ActiveModal = %q, want group-dialog", got)
	}
	v.state(coreapp.ScopeSSH).groupDialogOpen = false

	// 5. Rename group modal
	v.OpenRenameGroup(sshProd.ID)
	if got := registry.ActiveModal(); got != "group-rename-dialog" {
		t.Fatalf("OpenRenameGroup ActiveModal = %q, want group-rename-dialog", got)
	}
	v.state(coreapp.ScopeSSH).groupDialogOpen = false
	v.state(coreapp.ScopeSSH).groupRenameID = ""

	// 6. Delete group modal
	v.OpenDeleteGroup(sshProd.ID)
	if got := registry.ActiveModal(); got != "group-delete-dialog" {
		t.Fatalf("OpenDeleteGroup ActiveModal = %q, want group-delete-dialog", got)
	}
	v.state(coreapp.ScopeSSH).groupDialogOpen = false
	v.state(coreapp.ScopeSSH).groupDeleteID = ""

	if registry.AnyOpen() {
		t.Fatalf("registry still reported open modal %q", registry.ActiveModal())
	}

	// CleanupDeletedHost closes draft editing deleted host while keeping surviving host draft open.
	v.OpenEditHost(webHost.ID)
	v.OpenEditHost(sftpHost.ID)
	delKey, survKey := catalogHostKey(webHost.ID), catalogHostKey(dbHost.ID)
	v.catalogMotion(coreapp.ScopeSSH, delKey).offset = ui.Point{Y: 12}
	v.catalogMotion(coreapp.ScopeSSH, survKey).offset = ui.Point{Y: 8}
	v.state(coreapp.ScopeSSH).catalogFlash = &delKey

	v.CleanupDeletedHost(webHost.ID)
	if v.state(coreapp.ScopeSSH).addHostOpen {
		t.Fatal("draft editing deleted SSH host was not closed")
	}
	if !v.state(coreapp.ScopeFiles).addHostOpen || v.state(coreapp.ScopeFiles).draft.id != sftpHost.ID {
		t.Fatal("unrelated Files host draft was mutated by SSH CleanupDeletedHost")
	}
	if _, exists := v.state(coreapp.ScopeSSH).catalogItems[delKey]; exists {
		t.Fatal("deleted host motion key was not removed")
	}
	if _, exists := v.state(coreapp.ScopeSSH).catalogItems[survKey]; !exists {
		t.Fatal("surviving host motion key was lost")
	}
	if v.state(coreapp.ScopeSSH).catalogFlash != nil {
		t.Fatal("flash for deleted host was not cleared")
	}

	// ClearTransientState resets offsets and flashes.
	v.ClearTransientState()
	if got := v.state(coreapp.ScopeSSH).catalogItems[survKey].offset; got != (ui.Point{}) {
		t.Fatalf("ClearTransientState did not zero row offset: %+v", got)
	}
}

func TestSidebarCollapseAndResize(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	host := &stubShellActions{}
	var dirtyCalls int
	v := New(Deps{
		Host:    host,
		OnDirty: func() { dirtyCalls++ },
	})
	t.Cleanup(v.Close)

	tok := theme.Current()
	if v.SidebarCollapsed(coreapp.ScopeSSH) || v.SidebarCollapsed(coreapp.ScopeFiles) {
		t.Fatal("sidebars should start expanded")
	}
	if got := v.SidebarWidth(coreapp.ScopeSSH); got != tok.Size.Sider {
		t.Fatalf("default SidebarWidth = %v, want %v", got, tok.Size.Sider)
	}

	// Toggle SSH sidebar independently of Files sidebar.
	v.ToggleSidebar(coreapp.ScopeSSH)
	if !v.SidebarCollapsed(coreapp.ScopeSSH) || v.SidebarCollapsed(coreapp.ScopeFiles) {
		t.Fatal("ToggleSidebar did not isolate SSH and Files collapse state")
	}
	v.FocusSearch(coreapp.ScopeSSH)
	if v.SidebarCollapsed(coreapp.ScopeSSH) {
		t.Fatal("FocusSearch did not expand collapsed sidebar")
	}

	// Resize clamps to [SiderMinWidth, SiderMaxWidth] per scope.
	v.SetSidebarWidth(coreapp.ScopeSSH, 10)
	if got := v.SidebarWidth(coreapp.ScopeSSH); got != tok.Size.SiderMinWidth {
		t.Fatalf("clamped min width = %v, want %v", got, tok.Size.SiderMinWidth)
	}
	v.SetSidebarWidth(coreapp.ScopeSSH, 9999)
	if got := v.SidebarWidth(coreapp.ScopeSSH); got != tok.Size.SiderMaxWidth {
		t.Fatalf("clamped max width = %v, want %v", got, tok.Size.SiderMaxWidth)
	}
	if got := v.SidebarWidth(coreapp.ScopeFiles); got != tok.Size.Sider {
		t.Fatalf("Files width changed when SSH resized: got %v, want %v", got, tok.Size.Sider)
	}
	if dirtyCalls == 0 {
		t.Fatal("sidebar collapse/resize did not trigger OnDirty")
	}
}

func TestDeleteSiteFlowAndTransfers(t *testing.T) {
	core := newBootedTestApp(t, nil)
	_, _, _, _, _, sftpHost := seedTestCatalog(t, core.Catalog())
	if err := core.SaveCatalogWithWorkspace(t.Context(), nil, nil); err != nil {
		t.Fatal(err)
	}

	// Enqueue a transfer while backgrounded so no network dial executes.
	core.Transfer().OnBackground(t.Context())
	task, err := core.Transfer().Enqueue(testkit.TransferEnqueueRequest{
		Context:      t.Context(),
		Owner:        testkit.TransferOwnerDesktop,
		Session:      coreapp.TransferSession{ProfileID: sftpHost.ID, ViewID: "view-1", Endpoint: sftpHost.Endpoint},
		SourceRemote: false,
		SourcePath:   filepath.Join(t.TempDir(), "file.txt"),
		TargetPath:   "/srv/www",
		Entry:        coreapp.FileEntry{Name: "file.txt", Size: 10},
		WaitDurable:  true,
	})
	if err != nil || task.ID <= 0 {
		t.Fatalf("Enqueue = (%+v, %v)", task, err)
	}

	var deletedIDs []string
	v := New(Deps{
		App:  core,
		Host: &stubShellActions{},
		OnSiteDeleted: func(hostID string) {
			deletedIDs = append(deletedIDs, hostID)
		},
	})
	t.Cleanup(v.Close)

	tasks := v.siteTransfers(sftpHost.ID)
	if len(tasks) != 1 || !transferNeedsCancellation(tasks[0]) {
		t.Fatalf("siteTransfers = %+v, expected 1 cancellable task", tasks)
	}

	// First attempt fails -> modal stays open with error banner.
	core.Transfer().SetStoreErr(errors.New("transfer storage error"))
	v.OpenDeleteHost(sftpHost.ID)
	v.confirmDeleteSite(coreapp.ScopeFiles)
	v.Wait()
	if got := v.state(coreapp.ScopeFiles).draft.deleteError.String(); !strings.Contains(got, "transfer storage error") {
		t.Fatalf("deleteError = %q, want error mentioning transfer storage error", got)
	}
	if len(deletedIDs) != 0 {
		t.Fatalf("OnSiteDeleted called on failed delete: %v", deletedIDs)
	}

	// Second attempt succeeds via real App.DeleteSite saga.
	core.Transfer().SetStoreErr(nil)
	v.confirmDeleteSite(coreapp.ScopeFiles)
	v.Wait()
	if core.Catalog().HasHost(sftpHost.ID) {
		t.Fatal("deleted host still present in catalog")
	}
	if !slices.Equal(deletedIDs, []string{sftpHost.ID}) {
		t.Fatalf("OnSiteDeleted = %v, want [%s]", deletedIDs, sftpHost.ID)
	}
}

func TestRenderSidebarAndModalsSmoke(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	core := newBootedTestApp(t, nil)
	sshProd, _, _, webHost, _, sftpHost := seedTestCatalog(t, core.Catalog())

	v := New(Deps{
		App:  core,
		Host: &stubShellActions{},
		ThemeEnv: func() desktophost.ThemeEnv {
			return desktophost.ThemeEnv{Tokens: theme.Current(), ReduceMotion: "reduce"}
		},
		OpenTabCount: func(string) int { return 2 },
	})
	t.Cleanup(v.Close)

	currentScope := coreapp.ScopeSSH
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		root := ui.Column(c).Fill()
		v.BeginFrame(c, currentScope)
		v.AnimateSidebarShown(root, currentScope)
		root.Children(func() {
			ui.Row(c).Grow(1).FillWidth().Children(func() {
				v.RenderSidebar(c, currentScope)
				ui.Box(c).Grow(1).FillHeight()
				v.RenderSidebarResizeHandle(c, currentScope)
			})
			v.RenderDragOverlay(c, currentScope)
		})
		v.RenderModals(c)
	}, 900, 640)

	// Render SSH sidebar + empty search state.
	tt.Frame()
	v.SetQuery(coreapp.ScopeSSH, "no-such-host")
	tt.Frame()
	v.SetQuery(coreapp.ScopeSSH, "")

	// Render collapsed SSH sidebar.
	v.ToggleSidebar(coreapp.ScopeSSH)
	tt.Frame()
	v.ToggleSidebar(coreapp.ScopeSSH)
	tt.Frame()

	// Render add, edit, quick-connect, delete-host, add-group, rename-group, delete-group modals.
	v.OpenAddHost(coreapp.ScopeSSH)
	tt.Frame()
	v.OpenEditHost(webHost.ID)
	tt.Frame()
	v.OpenQuickConnect(coreapp.ScopeSSH)
	tt.Frame()
	v.OpenDeleteHost(webHost.ID)
	tt.Frame()
	v.state(coreapp.ScopeSSH).addHostOpen = false

	v.OpenAddGroup(coreapp.ScopeSSH)
	tt.Frame()
	v.OpenRenameGroup(sshProd.ID)
	tt.Frame()
	v.OpenDeleteGroup(sshProd.ID)
	tt.Frame()
	v.state(coreapp.ScopeSSH).groupDialogOpen = false

	// Render Files scope sidebar + FTP modal.
	currentScope = coreapp.ScopeFiles
	v.OpenEditHost(sftpHost.ID)
	v.state(coreapp.ScopeFiles).draft.changeProtocol("FTP")
	v.state(coreapp.ScopeFiles).draft.advanced = true
	tt.Frame()
}

func TestStrictImportBoundaries(t *testing.T) {
	const modulePrefix = "github.com/zeroy1024/Burrow/"
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("unquote import in %s: %v", name, err)
			}
			if imp == "github.com/egoist/mygo" {
				t.Errorf("%s must not import root github.com/egoist/mygo", name)
			}
			if !strings.HasPrefix(imp, modulePrefix) {
				continue
			}
			rel := strings.TrimPrefix(imp, modulePrefix)
			if rel == "internal/desktop" || rel == "internal/desktop/shell" || strings.HasPrefix(rel, "internal/desktop/views/") {
				t.Errorf("%s imports forbidden package %q", name, rel)
			}
		}
	}
}

func TestHostModalValidationExpandsAndFocusesCollapsedAdvancedField(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	core := newBootedTestApp(t, nil)
	seedTestCatalog(t, core.Catalog())
	v := New(Deps{
		App:  core,
		Host: &stubShellActions{},
		ThemeEnv: func() desktophost.ThemeEnv {
			return desktophost.ThemeEnv{Tokens: theme.Current(), ReduceMotion: "reduce"}
		},
	})
	t.Cleanup(v.Close)

	v.OpenAddHost(coreapp.ScopeSSH)
	d := &v.state(coreapp.ScopeSSH).draft
	d.address = "10.0.0.5"
	d.user = "root"
	d.advanced = false
	d.env = []string{"INVALID_ENV"}

	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.RenderModals(c)
	}, 900, 560)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)

	// Confirm the advanced field handle has never been lazily created while collapsed.
	if d.handles["env"] != nil {
		t.Fatal("expected env handle to be nil before advanced section is expanded")
	}

	// Submitting must expand Advanced, create & focus the env handle, scroll it into view, and show its bubble.
	if err := tt.Click(locales.T("messageSaveOnly")); err != nil {
		t.Fatalf("click Save Only: %v", err)
	}
	tt.Advance(300 * time.Millisecond)

	if !d.advanced {
		t.Fatalf("advanced section did not auto-expand when env validation failed (errors=%+v saving=%v closing=%v issues=%+v)", d.errors, d.saving, d.closing, d.input().Issues(v.syncSnapshot()))
	}
	if d.handles["env"] == nil {
		t.Fatal("env handle was not created on validation failure")
	}
	envLabel := locales.T("messageEnvironmentVariables")
	if !tt.Focused(envLabel) {
		t.Fatalf("collapsed advanced field %q did not receive focus after submit", envLabel)
	}
	if info, ok := tt.AccessByRole(ui.RoleTextField, envLabel); !ok || info.Offscreen {
		t.Fatalf("env field Access = (%+v, ok=%v), want visible on screen", info, ok)
	}
	if !tt.HasText(locales.T("messageUseTheFormatKeyValue")) {
		t.Fatal("env validation error bubble did not appear after expanding advanced section")
	}

	// Already-focused field scrolled off-screen: submitting via Cmd+S must scroll it back into view.
	d.env = nil
	d.address = "bad host"
	d.scroll.Y = 0
	tt.Frame()
	hostLabel := locales.T("messageHost")
	if err := tt.Click(hostLabel); err != nil {
		t.Fatalf("click host input: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	d.scroll.Y = d.scroll.MaxY
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if d.scroll.Y < 40 {
		t.Fatalf("expected modal form to scroll down, got scroll.Y=%v MaxY=%v", d.scroll.Y, d.scroll.MaxY)
	}
	tt.Key(ui.Cmd, ui.KeyS)
	tt.Advance(300 * time.Millisecond)
	if info, ok := tt.AccessByRole(ui.RoleTextField, hostLabel); !ok || info.Offscreen {
		t.Fatalf("already-focused host field was not scrolled back into view on Cmd+S: (%+v, ok=%v)", info, ok)
	}
	if !tt.HasText(locales.T("messageInvalidHostFormat")) {
		t.Fatal("host error bubble did not appear after scrolling focused host back into view")
	}
}

func TestNestedGroupSidebar(t *testing.T) {
	core := newBootedTestApp(t, nil)
	root, other, files, web, _, _ := seedTestCatalog(t, core.Catalog())
	scope := coreapp.ScopeSSH
	v := New(Deps{App: core})
	t.Cleanup(v.Close)
	middle, err := core.SaveGroupIn(t.Context(), scope, "", "Lab", root.ID)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := core.SaveGroupIn(t.Context(), scope, "", "Machines", middle.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = core.MoveCatalogItem(t.Context(), coreapp.CatalogMove{HostID: web.ID, GroupID: leaf.ID}); err != nil {
		t.Fatal(err)
	}
	if err = core.SetGroupCollapsed(t.Context(), middle.ID, true); err != nil {
		t.Fatal(err)
	}
	if err = core.SetGroupCollapsed(t.Context(), root.ID, true); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, scope)
		uikit.Workspace(c, scope).Children(func() { v.RenderSidebar(c, scope) })
	}, 280, 600)
	tt.Frame()
	page := v.state(scope)
	if slices.ContainsFunc(page.catalogSlots, func(s catalogSlot) bool { return s.groupID == middle.ID || s.groupID == leaf.ID }) {
		t.Fatal("collapsed root leaked children")
	}
	v.SetQuery(scope, web.Endpoint.Name)
	tt.Frame()
	slots := page.catalogSlots
	if len(slots) != 4 || slots[0].groupID != root.ID || slots[1].indent != 12 || slots[2].indent != 24 || slots[3].indent != 36 || slots[3].key.hostID != web.ID {
		t.Fatalf("search did not reveal path: %+v", slots)
	}
	if v.groupCount(scope, middle) != 1 || v.groupTree().Path[leaf.ID] != "Production / Lab / Machines" {
		t.Fatal("missing nested count or path")
	}
	v.SetQuery(scope, "")
	if err = core.SetGroupCollapsed(t.Context(), root.ID, false); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if slices.ContainsFunc(page.catalogSlots, func(s catalogSlot) bool { return s.groupID == leaf.ID }) {
		t.Fatal("search changed nested collapse state")
	}
	drag := &catalogDragState{kind: catalogGroupDrag, key: catalogGroupKey(other.ID), groupID: other.ID}
	v.groupDrop(scope, drag, slots, slots[2].rect.Y+slots[2].rect.H/2)
	if !drag.invalidTarget {
		t.Fatal("accepted level four")
	}
	v.groupDrop(scope, drag, slots, slots[0].rect.Y+slots[0].rect.H/2)
	if drag.invalidTarget || drag.targetGroupID != root.ID || drag.targetIndex != 1 {
		t.Fatalf("wrong drop: %+v", drag)
	}
	v.groupDrop(scope, drag, slots, slots[1].rect.Y+1)
	if drag.targetGroupID != root.ID || drag.targetIndex != 0 {
		t.Fatal("edge must insert before sibling")
	}
	if err = core.MoveCatalogItem(t.Context(), coreapp.CatalogMove{GroupID: other.ID, ParentID: &drag.targetGroupID, Position: drag.targetIndex}); err != nil {
		t.Fatal(err)
	}
	if v.groupTree().Children[root.ID][0].ID != other.ID {
		t.Fatal("wrong persisted order")
	}
	if _, err = core.SaveGroupIn(t.Context(), coreapp.ScopeFiles, "", "Lab", files.ID); err != nil {
		t.Fatal(err)
	}
	if len(v.VisibleGroups(coreapp.ScopeFiles)) != 2 {
		t.Fatal("files tree missing")
	}
}

func TestHostSchemeSelectTracksGlobalMode(t *testing.T) {
	core := newBootedTestApp(t, nil)
	v := New(Deps{App: core, Host: &stubShellActions{}})
	t.Cleanup(v.Close)
	cfg := core.CatalogSnapshot().TerminalConfig
	draft := &hostDraft{}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.sessionSchemeSelect(c, draft)
	}, 480, 80)
	for _, tc := range []struct {
		mode   termtheme.Mode
		detail string
	}{
		{termtheme.Fixed("Dracula"), "Dracula"},
		{termtheme.FollowAppTheme(), cfg.FollowLight + " / " + cfg.FollowDark},
	} {
		if err := core.UpdateTerminalPrefs(coreapp.TerminalPrefsInput{
			Mode: tc.mode, Prefs: cfg.Prefs, FollowLight: cfg.FollowLight, FollowDark: cfg.FollowDark,
		}); err != nil {
			t.Fatal(err)
		}
		view.Frame()
		if !view.HasText(tc.detail) || draft.termScheme != "" {
			t.Fatalf("global %q preview = %v, override = %q", tc.mode.String(), view.Texts(), draft.termScheme)
		}
	}
}

func TestCatalogDropAtSharedRowEdge(t *testing.T) {
	size := theme.Current().Size
	var slots []catalogSlot
	y := float32(0)
	add := func(key catalogKey, group string, height float32) {
		rect := ui.Rect{Y: y, W: size.Sider, H: height}
		slots = append(slots, catalogSlot{key: key, groupID: group, rect: rect, headerRect: rect})
		y += height
	}
	add(catalogGroupKey("first"), "first", size.GroupRow)
	add(catalogGroupKey("second"), "second", size.GroupRow)
	add(catalogHostKey("host"), "second", size.CatalogRowHeight)
	add(sourceKey("jumpserver"), "", size.GroupRow)
	for _, slot := range slots {
		header := ""
		if slot.key.kind == catalogGroupDrag {
			header = slot.groupID
		}
		group, hit := catalogHostTarget(slots, ui.Point{X: size.Sider / 2, Y: slot.rect.Y})
		if group != slot.groupID || hit != header {
			t.Errorf("y=%v: group=%q header=%q, want %q and %q", slot.rect.Y, group, hit, slot.groupID, header)
		}
	}
}

func TestCatalogTreeDragAndReturn(t *testing.T) {
	core := newBootedTestApp(t, nil)
	root, other, _, web, db, _ := seedTestCatalog(t, core.Catalog())
	scope := coreapp.ScopeSSH
	child, err := core.SaveGroupIn(t.Context(), scope, "", "Child", root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = core.MoveCatalogItem(t.Context(), coreapp.CatalogMove{HostID: db.ID, GroupID: child.ID}); err != nil {
		t.Fatal(err)
	}
	host := &catalogFrameHost{pending: make(chan func(), 16)}
	v := New(Deps{App: core, Host: host})
	t.Cleanup(v.Close)
	page := v.state(scope)
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, scope)
		ui.Column(c).Fill().Children(func() {
			uikit.Workspace(c, scope).Children(func() { v.RenderSidebar(c, scope) })
			v.RenderDragOverlay(c, scope)
		})
	}, 400, 640)
	settle := func() {
		for range 100 {
			tt.Advance(16 * time.Millisecond)
		}
		tt.Frame()
	}
	tt.Frame()
	settle()
	slots := page.catalogSlots
	if len(slots) != 5 || slots[1].groupID != child.ID || slots[2].key.hostID != db.ID || slots[3].key.hostID != web.ID || slots[4].groupID != other.ID {
		t.Fatalf("wrong tree order: %+v", slots)
	}
	if slots[1].indent != slots[3].indent || slots[1].indent != catalogIndent || slots[0].indent != 0 {
		t.Fatalf("wrong tree alignment: %+v", slots)
	}
	for i, rec := range []coreapp.HostRecord{db, web} {
		slot := slots[2+i]
		name := locales.Named("uikitLabelWithDetail", "label", rec.Endpoint.Name, "detail", hostSubtitle(rec.Endpoint))
		if row, ok := tt.AccessByRole(ui.RoleListItem, name); !ok || row.Bounds != slot.rect {
			t.Fatalf("host %q rendered at %v, drag target %v", name, row.Bounds, slot.rect)
		}
	}
	for i, slot := range slots {
		want := float32(40)
		if slot.key.kind == catalogGroupDrag {
			want = 28
			if slot.headerRect.H != want || slot.headerRect.Y != slot.rect.Y {
				t.Fatalf("header hit area %d: %+v", i, slot)
			}
		}
		if slot.rect.H != want || i > 0 && slot.rect.Y-slots[i-1].rect.Y != slots[i-1].rect.H {
			t.Fatalf("wrong row geometry %d: %+v", i, slot)
		}
	}
	checkPreview := func(height float32) {
		t.Helper()
		d := page.catalogDrag
		if d == nil || d.origin.H != height || !slices.ContainsFunc(page.catalogSlots, func(s catalogSlot) bool {
			return s.placeholder && s.key == d.key && s.rect.H == height
		}) {
			t.Fatalf("expected %vpx drag and dashed placeholder, got %+v", height, page.catalogSlots)
		}
	}
	middle := func(r ui.Rect) float32 { return r.Y + r.H/2 }
	src, dst := slots[2].rect, slots[3].rect
	x := src.X + 50
	if owner, _ := catalogHostTarget(slots, ui.Point{X: x, Y: middle(dst)}); owner != root.ID {
		t.Fatal("parent host targeted nested group")
	}
	tt.Press(x, middle(src))
	tt.Move(x, middle(dst))
	tt.Advance(16 * time.Millisecond)
	if d := page.catalogDrag; d == nil || d.targetGroupID != root.ID {
		t.Fatalf("wrong host preview: %+v", d)
	} else if d.pillRect.H != v.tokens().Size.ControlLg || d.pillRect.W > uikit.DragPillMaxWidth || d.pillRect.X <= x || d.pillRect.Y <= middle(dst) {
		t.Fatalf("drag pill should stay compact and offset from pointer: pill=%+v pointer=(%v,%v)", d.pillRect, x, middle(dst))
	}
	checkPreview(40)
	tt.Key(0, ui.KeyEscape)
	tt.Release(x, middle(dst))
	settle()
	if page.catalogDrag != nil || v.hostGroupID(db.ID) != child.ID {
		t.Fatal("cancel failed")
	}

	tt.Move(x, middle(src))
	tt.Press(x, middle(src))
	tt.Move(x, middle(src)-10)
	tt.Move(x, middle(slots[0].rect))
	tt.Advance(16 * time.Millisecond)
	if d := page.catalogDrag; d == nil || d.hoverGroupID != root.ID {
		t.Fatalf("expected group highlight on header hover: %+v", d)
	}
	tt.Release(x, middle(slots[0].rect))
	v.Wait()
	host.drain()
	if d := page.catalogDrag; d == nil || d.settleBase != dst {
		t.Fatalf("wrong cross-level landing: %+v", d)
	}
	settle()
	if v.hostGroupID(db.ID) != root.ID || page.catalogDrag != nil {
		t.Fatalf("drop failed: %+v", page.catalogDrag)
	}
	// Drop a group into another group after hosts have animated closed.
	slots = page.catalogSlots
	y := middle(slots[len(slots)-1].rect)
	tt.Press(x, y)
	tt.Move(x, middle(slots[1].rect))
	settle()
	if d := page.catalogDrag; d == nil || d.targetGroupID != child.ID {
		t.Fatalf("group preview: %+v", d)
	} else if d.hoverGroupID != child.ID || d.pillRect.X <= x || d.pillRect.Y <= middle(slots[1].rect) {
		t.Fatalf("group drag pill covered hovered target: pill=%+v target=%+v", d.pillRect, slots[1].rect)
	}
	checkPreview(28)
	tt.Release(x, middle(slots[1].rect))
	v.Wait()
	host.drain()
	if d := page.catalogDrag; d == nil || d.settleBase.H != slots[1].rect.H || d.settleBase.Y != slots[1].rect.Y+slots[1].rect.H {
		t.Fatalf("wrong group landing: %+v", d)
	}
	settle()
	if g, _ := v.groupByID(other.ID); g.ParentID != child.ID || page.catalogDrag != nil {
		t.Fatalf("group drop failed: %+v %+v", g, page.catalogDrag)
	}
}

func TestCatalogDragPillAndDashedPlaceholder(t *testing.T) {
	core := newBootedTestApp(t, nil)
	scope := coreapp.ScopeSSH
	root, other, _, web, db, _ := seedTestCatalog(t, core.Catalog())
	if err := core.MoveCatalogItem(t.Context(), coreapp.CatalogMove{HostID: db.ID, GroupID: root.ID, Position: 1}); err != nil {
		t.Fatal(err)
	}
	longEP := profile.Endpoint{
		Config: profile.Config{ID: "host-long-01", Auth: "agent"},
		Name:   "very-long-production-bastion-hostname-01",
		Host:   "10.0.0.99",
		Port:   22,
		User:   "ops",
	}
	longHost, err := core.Catalog().UpsertHost(coreapp.HostRecord{ID: longEP.ID, Endpoint: longEP}, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	host := &catalogFrameHost{pending: make(chan func(), 16)}
	v := New(Deps{App: core, Host: host})
	t.Cleanup(v.Close)
	page := v.state(scope)
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, scope)
		ui.Column(c).Fill().Children(func() {
			uikit.Workspace(c, scope).Children(func() { v.RenderSidebar(c, scope) })
			v.RenderDragOverlay(c, scope)
		})
	}, 260, 260)
	settle := func() {
		for range 80 {
			tt.Advance(16 * time.Millisecond)
		}
		tt.Frame()
	}
	tt.Frame()
	settle()

	slots := page.catalogSlots
	// [root, web, db, longHost, other]
	if len(slots) != 5 || slots[1].key.hostID != web.ID || slots[2].key.hostID != db.ID || slots[3].key.hostID != longHost.ID || slots[4].groupID != other.ID {
		t.Fatalf("unexpected slots: %+v", slots)
	}
	mid := func(r ui.Rect) float32 { return r.Y + r.H/2 }
	x := slots[3].rect.X + 40

	// Drag longHost upward across web: dashed placeholder opens at index 0,
	// pill stays compact/clamped and offset from pointer, and source node stays locked.
	tt.Move(x, mid(slots[3].rect))
	tt.Press(x, mid(slots[3].rect))
	tt.Move(x, slots[1].rect.Y+4)
	tt.Advance(16 * time.Millisecond)
	tt.Advance(16 * time.Millisecond)
	d := page.catalogDrag
	if d == nil || !page.catalogSlots[1].placeholder || page.catalogSlots[1].key != d.key || page.catalogSlots[1].rect.H != slots[3].rect.H {
		t.Fatalf("expected host-height dashed placeholder at index 0, got %+v", page.catalogSlots)
	}
	if d.pillWidth <= 0 || d.pillWidth > uikit.DragPillMaxWidth {
		t.Fatalf("expected clamped pill width <= %v, got %v", uikit.DragPillMaxWidth, d.pillWidth)
	}
	if d.pillRect.X <= x || d.pillRect.Y <= slots[1].rect.Y+4 {
		t.Fatalf("expected pill offset bottom-right of pointer: pill=%+v", d.pillRect)
	}

	// Move near bottom-right window edge: pill flips inside bounds instead of clipping.
	tt.Move(248, 250)
	tt.Advance(16 * time.Millisecond)
	if d.pillRect.X+d.pillRect.W > 260 || d.pillRect.Y+d.pillRect.H > 260 || d.pillRect.X < 0 || d.pillRect.Y < 0 {
		t.Fatalf("pill clipped outside window: %+v", d.pillRect)
	}

	tt.Key(0, ui.KeyEscape)
	tt.Release(248, 250)
	v.Wait()
	host.drain()
	settle()
	if page.catalogDrag != nil {
		t.Fatalf("drag did not settle: %+v", page.catalogDrag)
	}
}

func TestCatalogGroupToggleIgnoresClickJitter(t *testing.T) {
	core := newBootedTestApp(t, nil)
	scope := coreapp.ScopeSSH
	root, _, _, _, _, _ := seedTestCatalog(t, core.Catalog())
	host := &catalogFrameHost{pending: make(chan func(), 16)}
	v := New(Deps{App: core, Host: host})
	t.Cleanup(v.Close)
	page := v.state(scope)
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, scope)
		ui.Column(c).Fill().Children(func() {
			uikit.Workspace(c, scope).Children(func() { v.RenderSidebar(c, scope) })
			v.RenderDragOverlay(c, scope)
		})
	}, 280, 400)
	tt.Frame()

	// Click the group header with sub-threshold pointer jitter (< 4px):
	// DragEnded fires on release, but it must toggle collapse instead of
	// starting a phantom drag that swallows the click.
	clickWithJitter := func(wantCollapsed bool) {
		t.Helper()
		r := page.catalogSlots[0].rect
		x, y := r.X+40, r.Y+r.H/2
		tt.Move(x, y)
		tt.Press(x, y)
		tt.Move(x+1, y+1.5)
		tt.Release(x+1, y+1.5)
		tt.Frame()
		if page.catalogDrag != nil {
			t.Fatalf("sub-threshold click jitter started a catalog drag: %+v", page.catalogDrag)
		}
		v.Wait()
		host.drain()
		tt.Frame()
		grp, ok := v.groupByID(root.ID)
		if !ok || grp.Collapsed != wantCollapsed {
			t.Fatalf("group collapsed = %v (ok=%v), want %v", grp.Collapsed, ok, wantCollapsed)
		}
	}

	clickWithJitter(true)
	clickWithJitter(false)
}

// The native host dispatches completions between frames. Keep the same
// ordering when a test releases a drag and renders its last pointer event.
type catalogFrameHost struct {
	stubShellActions
	pending chan func()
}

func (h *catalogFrameHost) RunOnUI(fn func()) { h.pending <- fn }
func (h *catalogFrameHost) drain() {
	for {
		select {
		case fn := <-h.pending:
			fn()
		default:
			return
		}
	}
}
