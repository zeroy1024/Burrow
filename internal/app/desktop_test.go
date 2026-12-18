package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

func remoteCore(t *testing.T, dir string) *App {
	t.Helper()
	a := New(Capabilities{DataDir: dir}, DesktopProfile())
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Boot(t.Context()); err != nil || !a.BusinessReady() {
		t.Fatal(err)
	}
	return a
}

func TestRDPLegacyTLSPerHost(t *testing.T) {
	dir := t.TempDir()
	a := remoteCore(t, dir)
	in := NewSiteInput(ScopeSSH)
	in.ChangeProtocol("rdp")
	in.Host, in.User, in.Group, in.CreateGroup = "old.test", "user", "Lab", true
	if in.RDP.LegacyTLS {
		t.Fatal("legacy TLS enabled on new host")
	}
	in.RDP.LegacyTLS = true
	old, err := a.SaveSite(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	copy := CopySiteInput(old.HostRecord, ScopeSSH, a.CatalogSnapshot().Groups)
	if copy.RDP.LegacyTLS {
		t.Fatal("copy inherited a TLS exception")
	}
	copy.Host, copy.Name = "modern.test", "Modern"
	modern, err := a.SaveSite(t.Context(), copy, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a = remoteCore(t, dir)
	for _, site := range []SavedSite{old, modern} {
		record, ok := a.Host(site.ID)
		if !ok {
			t.Fatal("missing host")
		}
		want := site.ID == old.ID
		edit := EditSiteInput(record, a.CatalogSnapshot().Groups)
		if edit.RDP.LegacyTLS != want {
			t.Fatal("wrong TLS setting after restart", edit.Host)
		}
		ep, _, err := a.QuickSite(edit)
		if err != nil || ep.RDP == nil || ep.RDP.LegacyTLS != want {
			t.Fatal("quick connect lost TLS setting", err)
		}
		if want {
			edit.RDP.LegacyTLS = false
			saved, err := a.SaveSite(t.Context(), edit, nil)
			if err != nil || saved.Endpoint.RDP.LegacyTLS {
				t.Fatal("could not revoke TLS exception", err)
			}
		}
	}
}

func TestDesktopCatalogAndCredentialBoundaries(t *testing.T) {
	dir := t.TempDir()
	a := remoteCore(t, dir)
	ctx := t.Context()
	in := NewSiteInput(ScopeSSH)
	in.Auth, in.KeyID, in.Passphrase, in.Password = "key", "old", "sample", "old-password"
	in.ChangeProtocol("rdp")
	if in.Port != "3389" || in.KeyID != "" || in.Auth != "password" || in.Password != "" || in.Passphrase != "" {
		t.Fatal("stale SSH state")
	}
	in.Host, in.Name, in.User, in.Group, in.CreateGroup = "windows.test", "Windows", "operator", "Lab", true
	in.Password, in.PasswordChanged = "sample-desktop-password", true
	in.RDP = profile.RDPOptions{Domain: "LAB", DPI: 150, DisplayOptions: profile.DisplayOptions{Mode: "fixed", Width: 2560, Height: 1440, Clipboard: "copy", CertificateSHA256: strings.Repeat("ab", 32)}}
	rdp, err := a.SaveSite(ctx, in, nil)
	if err != nil || rdp.Scope() != ScopeSSH || !rdp.Endpoint.PasswordSaved {
		t.Fatal("RDP", err)
	}
	copyInput := CopySiteInput(rdp.HostRecord, ScopeFiles, nil)
	if copyInput.CredentialSource != nil {
		t.Fatal("desktop secret crossed protocols")
	}
	in.Port, in.PortEdited, in.CreateGroup = "5912", true, false
	in.ChangeProtocol("vnc")
	if in.Port != "5912" || in.Password != "" || in.PasswordChanged {
		t.Fatal("lost custom port or carried credential")
	}
	in.Host, in.Name = "vnc.test", "VNC"
	in.Password, in.PasswordChanged = "test-vnc", true
	in.VNC = profile.VNCOptions{Security: "x509-vnc", Encoding: "tight", DisplayOptions: profile.DisplayOptions{ReadOnly: true}}
	vnc, err := a.SaveSite(ctx, in, nil)
	if err != nil || vnc.Endpoint.User != "" {
		t.Fatal("VNC", err)
	}
	for _, site := range []SavedSite{rdp, vnc} {
		if _, _, ok := a.FileHost(site.ID); ok {
			t.Fatal("file adapter accepted desktop")
		}
		if _, _, err = a.PrepareFiles(site.Endpoint, nil); err == nil {
			t.Fatal("prepared desktop as files")
		}
		if a.NewTerminalGroup(site.Endpoint).PlanError() == nil {
			t.Fatal("desktop in SSH group")
		}
		if _, err = a.SaveGateway(ctx, GatewayInput{Gateway: GatewayRecord{Name: "invalid", Kind: "ssh", SSHProfileID: site.ID}}); err == nil {
			t.Fatal("desktop accepted as gateway")
		}
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	a = remoteCore(t, dir)
	hosts := a.CatalogSnapshot()
	for _, saved := range []SavedSite{rdp, vnc} {
		rec, ok := a.Host(saved.ID)
		if !ok || !rec.Endpoint.PasswordSaved || rec.Endpoint.Display() != saved.Endpoint.Display() {
			t.Fatal("lost desktop settings")
		}
		draft := EditSiteInput(rec, hosts.Groups)
		if draft.Protocol != rec.Endpoint.Protocol || draft.Group != "Lab" || draft.Password != "" || draft.CredentialSource != nil || len(draft.Issues(hosts)) != 0 {
			t.Fatal("invalid desktop draft")
		}
		secret, err := a.Catalog().EndpointPassword(ctx, rec.Endpoint)
		if err != nil || secret == "" {
			t.Fatal("lost vault entry", err)
		}
		data, err := json.Marshal(rec)
		if err != nil || bytes.Contains(data, []byte(secret)) {
			t.Fatal("raw password in record")
		}
		draft.ChangeProtocol("ssh")
		if result := a.TestSite(ctx, draft); !errcode.IsCode(result.Err, "remoteProtocolLocked") {
			t.Fatal("tested a desktop password over SSH", result.Err)
		}
		if _, err = a.SaveSite(ctx, draft, nil); !errcode.IsCode(err, "remoteProtocolLocked") {
			t.Fatal("converted to SSH", err)
		}
	}
	in = EditSiteInput(vnc.HostRecord, hosts.Groups)
	in.VNC.Security = "none"
	in.Password = "ignored"
	_, password, err := a.QuickSite(in)
	if err != nil || password != "" {
		t.Fatal("unauthenticated VNC retained password")
	}
	noAuth, err := a.SaveSite(ctx, in, nil)
	if err != nil || noAuth.Endpoint.PasswordSaved || noAuth.Endpoint.PasswordRevision != "" {
		t.Fatal("saved password not cleared", err)
	}
	if _, err = a.Catalog().EndpointPassword(ctx, vnc.Endpoint); err == nil {
		t.Fatal("old vault revision still readable")
	}
}

func TestDesktopFormsRejectInvalidOptions(t *testing.T) {
	in := NewSiteInput(ScopeSSH)
	in.ChangeProtocol("vnc")
	in.Host, in.Password = "lab.example", "ninebytes"
	if in.Port != "5900" || in.FieldError(CatalogSnapshot{}, "password") != "vncPasswordLength" {
		t.Fatal("VNC password truncation")
	}
	in.VNC.Security = "x509-plain"
	if in.FieldError(CatalogSnapshot{}, "password") != "" || in.FieldError(CatalogSnapshot{}, "user") == "" {
		t.Fatal("wrong X509Plain rules")
	}
	in.ChangeProtocol("rdp")
	in.User = "user"
	in.RDP.CertificateSHA256 = "zz"
	if issues := in.Issues(CatalogSnapshot{}); len(issues) == 0 || issues[0].Field != "certificate" {
		t.Fatal(issues)
	}
	in.RDP.CertificateSHA256 = ""
	in.RDP.Domain = "domain\r"
	if in.FieldError(CatalogSnapshot{}, "domain") == "" {
		t.Fatal("invalid domain")
	}
}

func TestDeleteSiteCancelsOnlyMatchingDesktop(t *testing.T) {
	a := remoteCore(t, t.TempDir())
	in := NewSiteInput(ScopeSSH)
	in.ChangeProtocol("vnc")
	in.Name, in.Group, in.CreateGroup = "Test", "Lab", true
	in.Host = "desktop.invalid"
	target, err := a.SaveSite(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	match, done, err := a.desktopContext(t.Context(), target.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	other, finish, err := a.desktopContext(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	if err := a.DeleteSite(t.Context(), target.ID); err != nil {
		t.Fatal(err)
	}
	if match.Err() == nil {
		t.Fatal("deleted site still active")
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

func TestManagedSourcePersistenceAndIsolation(t *testing.T) {
	dir := t.TempDir()
	a := remoteCore(t, dir)
	ctx := t.Context()
	input := GatewayInput{Gateway: GatewayRecord{Name: "proxy", Kind: "socks5", SOCKS: &profile.SOCKSGateway{Address: "proxy.invalid"}}, Port: "1080"}
	gw, err := a.SaveGateway(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.SaveSource(ctx, asset.Source{Name: "Test", Site: "https://test.invalid", Gateway: gw.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.DeleteGateway(ctx, gw.ID, WorkspaceRefs{}); err == nil {
		t.Fatal("lost source gateway")
	}
	ref := asset.Ref{SourceID: s.ID, IdentityID: "user", OrgID: "org", AssetID: "vm", AccountID: "admin", Protocol: "rdp"}
	if _, _, err := a.OpenManagedDesktop(ctx, ref, 1280, 720, nil, nil); err == nil {
		t.Fatal("connected without login")
	}
	if _, err := a.ManagedAssets(ctx, s.ID, "org", asset.Query{}); err == nil {
		t.Fatal("read assets without login")
	}
	if a.SourceIdentity(s.ID).ID != "" {
		t.Fatal("unexpected identity")
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	a = remoteCore(t, dir)
	stored, err := a.Sources(ctx)
	if err != nil || len(stored) != 1 || stored[0] != s || len(a.CatalogSnapshot().Hosts) != 0 {
		t.Fatal("lost source or persisted asset", err)
	}
	if err = a.RemoveSource(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if err = a.DeleteGateway(ctx, gw.ID, WorkspaceRefs{}); err != nil {
		t.Fatal(err)
	}
	ref.Protocol = "ssh"
	if _, err = a.OpenManagedTerminal(ctx, ref, 80, 24, nil, nil); err == nil {
		t.Fatal("removed source still active")
	}
}

func TestV3DesktopEndpointRoundTrip(t *testing.T) {
	ep := profile.Endpoint{Name: "vnc", Protocol: "vnc", Host: "fixture.test", Port: 5900}
	profile.InitializeEndpoint(&ep)
	leaf := &workspace.Session{Endpoint: ep, ProfileID: ep.ID}
	ws := workspace.Snapshot{Version: workspace.RemoteVersion, Tabs: []workspace.SavedTab{{Root: &workspace.Layout[workspace.Session]{Session: leaf}}}}
	if err := ws.Validate(nil); err != nil {
		t.Fatal(err)
	}
	encoded, err := EncodeWorkspace(&ws)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeWorkspace(encoded)
	if err != nil || restored.Validate(nil) != nil || restored.Tabs[0].Root.Session.Endpoint.Protocol != "vnc" {
		t.Fatal("bad V3 desktop", err)
	}
	ws.Version = 2
	if ws.Validate(nil) == nil {
		t.Fatal("desktop in V2")
	}
	ws.Version = workspace.RemoteVersion
	leaf.Connection = 1
	if ws.Validate(nil) == nil {
		t.Fatal("shared desktop connection")
	}
}

func TestLegacyManagedSourcePasswordMigration(t *testing.T) {
	a := remoteCore(t, t.TempDir())
	ctx := t.Context()
	old := []byte(`[{"id":"legacy","name":"Test","site":"https://example.invalid","clientId":"old","callbackPort":14876,"httpsCallback":true}]`)
	if err := a.SaveSetting(ctx, sourcesKey, old); err != nil {
		t.Fatal(err)
	}
	sources, err := a.Sources(ctx)
	if err != nil || len(sources) != 1 || sources[0].Username != "" {
		t.Fatal("legacy source lost", err)
	}
	updated := sources[0]
	if !updated.OAuth() || !updated.HTTPSCallback || updated.CallbackPort != 14876 {
		t.Fatal("lost independent client")
	}
	updated.ClientID, updated.CallbackPort, updated.HTTPSCallback = "", 0, false
	updated.Username = "qa@example.invalid"
	if _, err = a.SaveSource(ctx, updated); err != nil {
		t.Fatal(err)
	}
	var data []byte
	found, err := a.Store().ReadSetting(ctx, sourcesKey, &data)
	if err != nil || !found {
		t.Fatal("could not read source", err)
	}
	var records []map[string]any
	if json.Unmarshal(data, &records) != nil || len(records) != 1 || len(records[0]) != 4 || records[0]["username"] != updated.Username || records[0]["id"] != "legacy" {
		t.Fatal("unexpected source fields after migration")
	}
}

func TestManagedVaultPasswordLifecycle(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	a := remoteCore(t, dir)
	const secret = "test-vault-fixture-0123"
	src, err := a.SaveSourceWithPassword(ctx, asset.Source{Name: "Example", Site: "https://example.invalid", Username: "john"}, secret)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		records, err := a.Sources(ctx)
		if err != nil || len(records) != 1 || records[0].PasswordSaved != want {
			t.Fatal("password flag", err)
		}
		var raw []byte
		if found, err := a.Store().ReadSetting(ctx, sourcesKey, &raw); err != nil || !found || bytes.Contains(raw, []byte(secret)) {
			t.Fatal("source metadata leaked a password", err)
		}
		items, err := a.Store().VaultIDs(ctx, "jumpserver/")
		if err != nil || items[sourceSecretID(src.ID)] != want {
			t.Fatal("unexpected vault contents", err)
		}
		if want {
			value, err := a.sourcePassword(ctx, records[0])
			if err != nil || value != secret {
				t.Fatal("vault read", err)
			}
		}
	}
	check(false)
	src.PasswordSaved = true
	if _, err = a.SaveSourceWithPassword(ctx, src, secret); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a = remoteCore(t, dir)
	check(true)
	wrong := src
	wrong.Username = "other"
	if _, err = a.SaveSource(ctx, wrong); err == nil {
		t.Fatal("credential crossed accounts")
	}
	if _, err = a.sourcePassword(ctx, wrong); err == nil {
		t.Fatal("password binding not checked")
	}
	check(true)
	src.PasswordSaved = false
	if _, err = a.SaveSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	check(false)
	src.PasswordSaved = true
	if _, err = a.SaveSourceWithPassword(ctx, src, secret); err != nil {
		t.Fatal(err)
	}
	if _, err = a.ClearStoredPasswords(ctx); err != nil {
		t.Fatal(err)
	}
	check(false)
	if _, err = a.SaveSourceWithPassword(ctx, src, secret); err != nil {
		t.Fatal(err)
	}
	oauth := src
	oauth.PasswordSaved = false
	oauth.Username = ""
	oauth.ClientID = "independent"
	oauth.CallbackPort = 14876
	if asset.JumpServerOAuth {
		if _, err = a.SaveSource(ctx, oauth); err != nil {
			t.Fatal(err)
		}
		check(false)
		if _, err = a.SaveSourceWithPassword(ctx, src, secret); err != nil {
			t.Fatal(err)
		}
	} else {
		if _, err = a.SaveSource(ctx, oauth); err == nil {
			t.Fatal("disabled OAuth registration accepted")
		}
		check(true)
	}
	if err = a.RemoveSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	if ids, err := a.Store().VaultIDs(ctx, "jumpserver/"); err != nil || len(ids) != 0 {
		t.Fatal("orphan credentials", err)
	}
}
