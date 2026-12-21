package catalog

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/localfs"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"golang.org/x/crypto/ssh"
)

func testSSHHost(id, name, addr string) HostRecord {
	ep := profile.Endpoint{
		Config: profile.Config{
			ID:   id,
			Auth: "password",
			SSH:  &profile.SSHOptions{KeepAlive: 30},
		},
		Name: name,
		Host: addr,
		Port: 22,
		User: "root",
		OS:   profile.SystemLinux,
	}
	return HostRecord{ID: id, Endpoint: ep}
}

func testFileHost(id, name, addr, proto string) HostRecord {
	ep := profile.Endpoint{
		Config: profile.Config{
			ID:    id,
			Auth:  "password",
			Files: &profile.FileOptions{Encoding: "UTF-8"},
		},
		Protocol: proto,
		Name:     name,
		Host:     addr,
		Port:     22,
		User:     "ftpuser",
		OS:       profile.SystemLinux,
	}
	if proto == "ftp" {
		ep.Port = 21
		ep.Files.FTPMode = "passive"
		ep.Files.FTPTLS = "explicit"
	}
	return HostRecord{ID: id, Endpoint: ep}
}

func openTestVaultService(t *testing.T, opts Options) (*Service, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	opts.DataDir = dir
	svc := New(opts)
	if err := svc.OpenVault(t.Context(), db, dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.CloseVault() })
	if err := svc.InitVault(t.Context(), nil, nil); err != nil {
		t.Fatal(err)
	}
	return svc, db, dir
}

func generateTestEd25519PEM(t *testing.T, passphrase string) ([]byte, ssh.PublicKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase != "" {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "test@burrow", []byte(passphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(priv, "test@burrow")
	}
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(block), signer.PublicKey()
}

func TestSetHostWithEmptyIDPreservesLazyHostIndex(t *testing.T) {
	svc := New(Options{})
	// Simulate unindexed pre-populated hosts (hostIndex == nil).
	svc.mu.Lock()
	svc.hosts = []HostRecord{
		{ID: "existing-host", Endpoint: profile.Endpoint{Config: profile.Config{ID: "existing-host"}, Name: "Existing"}},
	}
	svc.hostIndex = nil
	svc.setHostLocked(HostRecord{Endpoint: profile.Endpoint{Name: "Unbound"}})
	svc.mu.Unlock()

	if !svc.HasHost("existing-host") {
		t.Fatal("existing host disappeared from hostIndex after setHostLocked with empty ID")
	}
	got, ok := svc.HostByID("existing-host")
	if !ok || got.Endpoint.Name != "Existing" {
		t.Fatalf("HostByID(existing-host) = (%+v, %v), want Existing", got, ok)
	}
	if _, ok := svc.HostByID(""); ok {
		t.Fatal("HostByID(\"\") unexpectedly matched")
	}
}

func TestHostCRUDAndStableIDAcrossMidSliceDeletion(t *testing.T) {
	svc := New(Options{})
	sshGroup, err := svc.UpsertGroup(ScopeSSH, "", "Production")
	if err != nil {
		t.Fatal(err)
	}
	fileGroup, err := svc.UpsertGroup(ScopeFiles, "", "Sites")
	if err != nil {
		t.Fatal(err)
	}

	h1, err := svc.UpsertHost(testSSHHost("", "web-01", "192.0.2.1"), sshGroup.ID)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := svc.UpsertHost(testSSHHost("", "web-02", "192.0.2.2"), sshGroup.ID)
	if err != nil {
		t.Fatal(err)
	}
	h3, err := svc.UpsertHost(testSSHHost("", "web-03", "192.0.2.3"), sshGroup.ID)
	if err != nil {
		t.Fatal(err)
	}
	f1, err := svc.UpsertHost(testFileHost("", "sftp-01", "192.0.2.10", "sftp"), fileGroup.ID)
	if err != nil {
		t.Fatal(err)
	}

	if h1.ID == "" || h2.ID == "" || h3.ID == "" || f1.ID == "" {
		t.Fatal("UpsertHost did not generate stable IDs")
	}

	// Reject cross-scope placement.
	if _, err := svc.UpsertHost(testSSHHost("", "bad-scope", "192.0.2.9"), fileGroup.ID); err == nil {
		t.Fatal("expected error placing SSH host into Files group")
	}

	// Reject invalid port and invalid host.
	bad := testSSHHost("", "bad-port", "192.0.2.9")
	bad.Endpoint.Port = 70000
	if _, err := svc.UpsertHost(bad, sshGroup.ID); err == nil {
		t.Fatal("expected error for port > 65535")
	}

	// Delete middle host and verify stable ID lookup for survivors.
	deleted, err := svc.DeleteHost(h2.ID)
	if err != nil || deleted.ID != h2.ID {
		t.Fatalf("DeleteHost(h2) = (%+v, %v)", deleted, err)
	}
	if svc.HasHost(h2.ID) {
		t.Fatal("deleted host still present")
	}
	if got, ok := svc.HostByID(h3.ID); !ok || got.Endpoint.Name != "web-03" {
		t.Fatalf("survivor h3 after mid-slice delete = (%+v, %v)", got, ok)
	}
	if got, ok := svc.HostByID(f1.ID); !ok || got.Endpoint.Protocol != "sftp" {
		t.Fatalf("survivor f1 after mid-slice delete = (%+v, %v)", got, ok)
	}

	// Update existing host and verify LatestEndpoint detects UpdatedAt change.
	origEp := h3.Endpoint
	h3Edit := h3
	h3Edit.Endpoint.Name = "web-03-renamed"
	updated, err := svc.UpsertHost(h3Edit, "")
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != h3.ID || updated.Endpoint.Name != "web-03-renamed" {
		t.Fatalf("updated host mismatch: %+v", updated)
	}
	latestEp, matchedID, changed := svc.LatestEndpoint(origEp, false)
	if !changed || matchedID != h3.ID || latestEp.Name != "web-03-renamed" {
		t.Fatalf("LatestEndpoint = (%+v, %q, %v), want changed=true", latestEp, matchedID, changed)
	}

	// Deleting a missing host fails cleanly.
	if _, err := svc.DeleteHost("nonexistent"); !errcode.IsCode(err, "sessionUnavailableForTransfer") {
		t.Fatalf("DeleteHost(nonexistent) err = %v, want sessionUnavailableForTransfer", err)
	}
}

func TestGroupOperationsRenameDeleteMoveAndHostReorder(t *testing.T) {
	svc := New(Options{})
	gProd, err := svc.UpsertGroup(ScopeSSH, "", "Prod")
	if err != nil {
		t.Fatal(err)
	}
	gPersonal, err := svc.UpsertGroup(ScopeSSH, "", defaultPersonalGroupName)
	if err != nil {
		t.Fatal(err)
	}
	gStaging, err := svc.UpsertGroup(ScopeSSH, "", "Staging")
	if err != nil {
		t.Fatal(err)
	}
	// Same group name in Files scope is allowed.
	gFiles, err := svc.UpsertGroup(ScopeFiles, "", "Prod")
	if err != nil {
		t.Fatalf("same group name in different scope should succeed: %v", err)
	}

	// Case-insensitive duplicate in same scope rejected.
	if _, err := svc.UpsertGroup(ScopeSSH, "", "prod"); !errcode.IsCode(err, "messageThisGroupNameAlreadyExists") {
		t.Fatalf("duplicate group err = %v, want messageThisGroupNameAlreadyExists", err)
	}

	// Case-only rename of self succeeds; collision with another group fails.
	renamed, err := svc.RenameGroup(gStaging.ID, "staging")
	if err != nil || renamed.Name != "staging" {
		t.Fatalf("RenameGroup self case change = (%+v, %v)", renamed, err)
	}
	if _, err := svc.RenameGroup(gStaging.ID, "PROD"); !errcode.IsCode(err, "messageThisGroupNameAlreadyExists") {
		t.Fatalf("RenameGroup collision err = %v", err)
	}

	h1, err := svc.UpsertHost(testSSHHost("", "h1", "192.0.2.1"), gProd.ID)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := svc.UpsertHost(testSSHHost("", "h2", "192.0.2.2"), gProd.ID)
	if err != nil {
		t.Fatal(err)
	}
	h3, err := svc.UpsertHost(testSSHHost("", "h3", "192.0.2.3"), gProd.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Reorder hosts within group.
	if err := svc.ReorderHosts(gProd.ID, []string{h3.ID, h1.ID, h2.ID}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReorderHosts(gProd.ID, []string{h3.ID, h3.ID, h2.ID}); err == nil {
		t.Fatal("ReorderHosts accepted duplicate IDs")
	}

	// Move host within same group & across groups.
	if err := svc.MoveHost(h3.ID, gProd.ID, 2); err != nil {
		t.Fatal(err)
	}
	if err := svc.MoveHost(h1.ID, gStaging.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := svc.MoveHost(h1.ID, gFiles.ID, 0); err == nil {
		t.Fatal("MoveHost allowed cross-scope move")
	}

	// MoveGroup reorders within SSH scope without displacing Files group slot.
	if err := svc.MoveGroup(gStaging.ID, 0); err != nil {
		t.Fatal(err)
	}
	snap := svc.Snapshot()
	if snap.Groups[0].ID != gStaging.ID || snap.Groups[3].ID != gFiles.ID {
		t.Fatalf("MoveGroup order = %+v", snap.Groups)
	}

	// DeleteGroup with empty destination prefers default personal group.
	dest, ok := svc.GroupDeleteDestination(gProd.ID)
	if !ok || dest.ID != gPersonal.ID {
		t.Fatalf("GroupDeleteDestination = (%+v, %v), want personal group", dest, ok)
	}
	movedTo, err := svc.DeleteGroup(gProd.ID, "")
	if err != nil || movedTo != gPersonal.ID {
		t.Fatalf("DeleteGroup = (%q, %v), want %q", movedTo, err, gPersonal.ID)
	}

	// Cannot delete the last group in Files scope.
	if _, err := svc.DeleteGroup(gFiles.ID, ""); err == nil {
		t.Fatal("DeleteGroup allowed deleting the only group in Files scope")
	}

	// Verify hosts from deleted group landed in personal group.
	snap = svc.Snapshot()
	idx := slices.IndexFunc(snap.Groups, func(g GroupRecord) bool { return g.ID == gPersonal.ID })
	if idx < 0 || !slices.Equal(snap.Groups[idx].HostIDs, []string{h2.ID, h3.ID}) {
		t.Fatalf("personal group hosts after delete = %+v, want [%s %s]", snap.Groups[idx].HostIDs, h2.ID, h3.ID)
	}

	if err := svc.SetGroupCollapsed(gPersonal.ID, true); err != nil {
		t.Fatal(err)
	}
	if !svc.Snapshot().Groups[idx].Collapsed {
		t.Fatal("SetGroupCollapsed did not persist")
	}
}

func TestFailedEditAndStoreCatalogRoundTrip(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "burrow.db")
	db, err := store.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	svc := New(Options{})
	g1, err := svc.UpsertGroup(ScopeSSH, "", "SSH")
	if err != nil {
		t.Fatal(err)
	}
	g2, err := svc.UpsertGroup(ScopeFiles, "", "Files")
	if err != nil {
		t.Fatal(err)
	}
	h1, err := svc.UpsertHost(testSSHHost("", "app-01", "192.0.2.11"), g1.ID)
	if err != nil {
		t.Fatal(err)
	}
	f1, err := svc.UpsertHost(testFileHost("", "files-01", "192.0.2.12", "sftp"), g2.ID)
	if err != nil {
		t.Fatal(err)
	}

	saveErr := errors.New("save failed")
	err = svc.Edit(func(draft *Service) error {
		if _, err := draft.DeleteHost(h1.ID); err != nil {
			return err
		}
		if _, err := draft.RenameGroup(g1.ID, "Edited"); err != nil {
			return err
		}
		if _, ok := svc.HostByID(h1.ID); !ok {
			t.Fatal("draft leaked before commit")
		}
		return saveErr
	})
	if err != saveErr {
		t.Fatal(err)
	}
	if got, ok := svc.HostByID(h1.ID); !ok || got.Endpoint.Name != "app-01" {
		t.Fatalf("failed edit changed hostIndex/host: (%+v, %v)", got, ok)
	}
	if svc.Snapshot().Groups[0].Name != "SSH" {
		t.Fatalf("failed edit changed group name: %+v", svc.Snapshot().Groups[0])
	}

	// Persist to SQLite and rehydrate into a brand new Service.
	encoded, err := svc.EncodeStoreCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveCatalog(t.Context(), encoded); err != nil {
		t.Fatal(err)
	}
	initial, err := ReadInitialData(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	reloaded := New(Options{})
	if err := reloaded.Load(initial); err != nil {
		t.Fatal(err)
	}
	if got, ok := reloaded.HostByID(h1.ID); !ok || got.Endpoint.Name != "app-01" {
		t.Fatalf("reloaded h1 = (%+v, %v)", got, ok)
	}
	if got, ok := reloaded.HostByID(f1.ID); !ok || got.Endpoint.Protocol != "sftp" {
		t.Fatalf("reloaded f1 = (%+v, %v)", got, ok)
	}
}

func TestGatewayDAGCycleDetectionAndRouteResolution(t *testing.T) {
	svc := New(Options{})
	sshGroup, err := svc.UpsertGroup(ScopeSSH, "", "Infra")
	if err != nil {
		t.Fatal(err)
	}

	privWG, err := profile.GenerateWireGuardKey()
	if err != nil {
		t.Fatal(err)
	}
	clientPubWG, err := profile.WireGuardPublicKey(privWG)
	if err != nil {
		t.Fatal(err)
	}
	peerPrivWG, err := profile.GenerateWireGuardKey()
	if err != nil {
		t.Fatal(err)
	}
	peerPubWG, err := profile.WireGuardPublicKey(peerPrivWG)
	if err != nil {
		t.Fatal(err)
	}

	// 1. WireGuard first hop.
	wgGW, err := svc.UpsertGateway(GatewayRecord{
		ID:   "gw-wg",
		Name: "Corp WG",
		Kind: "wireguard",
		WG: &profile.WireGuardConfig{
			Endpoint:           "198.51.100.1:51820",
			PublicKey:          peerPubWG,
			ClientPublicKey:    clientPubWG,
			Addresses:          []string{"10.0.0.2/32"},
			AllowedIPs:         []string{"10.0.0.0/24"},
			MTU:                1420,
			CredentialRevision: "rev-wg-1",
		},
	})
	if err != nil {
		t.Fatalf("UpsertGateway(wg) failed: %v", err)
	}

	// 2. SOCKS5 gateway chained over WireGuard.
	socksGW, err := svc.UpsertGateway(GatewayRecord{
		ID:         "gw-socks",
		Name:       "Corp SOCKS",
		Kind:       "socks5",
		UpstreamID: wgGW.ID,
		SOCKS: &profile.SOCKSGateway{
			Address: "10.0.0.10",
			Port:    1080,
		},
	})
	if err != nil {
		t.Fatalf("UpsertGateway(socks) failed: %v", err)
	}

	// 3. Bastion SSH host reached via SOCKS5 -> WireGuard, with extra SSH options
	// that must be stripped when captured as a jump hop.
	bastionRec := testSSHHost("host-bastion", "Bastion", "10.0.0.20")
	bastionRec.Endpoint.Gateway = socksGW.ID
	bastionRec.Endpoint.SSH = &profile.SSHOptions{
		KeepAlive:   45,
		HealthCheck: 15,
		InitCommand: "echo hi",
		Env:         []string{"FOO=bar"},
		TermScheme:  "fixed:Dracula",
	}
	bastion, err := svc.UpsertHost(bastionRec, sshGroup.ID)
	if err != nil {
		t.Fatalf("UpsertHost(bastion) failed: %v", err)
	}

	// 4. SSH jump gateway backed by Bastion.
	sshGW, err := svc.UpsertGateway(GatewayRecord{
		ID:           "gw-ssh",
		Name:         "Bastion Jump",
		Kind:         "ssh",
		SSHProfileID: bastion.ID,
	})
	if err != nil {
		t.Fatalf("UpsertGateway(ssh) failed: %v", err)
	}

	// 5. Target host reached via Bastion Jump.
	targetRec := testSSHHost("host-target", "App Server", "10.0.1.5")
	targetRec.Endpoint.Gateway = sshGW.ID
	target, err := svc.UpsertHost(targetRec, sshGroup.ID)
	if err != nil {
		t.Fatalf("UpsertHost(target) failed: %v", err)
	}

	route, err := svc.ResolveHostGatewayRoute(target.ID)
	if err != nil {
		t.Fatalf("ResolveHostGatewayRoute failed: %v", err)
	}
	if len(route) != 3 || route[0].ID != "gw-wg" || route[1].ID != "gw-socks" || route[2].ID != "gw-ssh" {
		t.Fatalf("unexpected route order: %+v", route)
	}
	if route[2].SSH == nil || route[2].SSH.Gateway != DirectGateway || route[2].SSH.SSH.InitCommand != "" || len(route[2].SSH.SSH.Env) != 0 || route[2].SSH.SSH.KeepAlive != 45 || route[2].SSH.SSH.HealthCheck != 15 {
		t.Fatalf("SSH jump hop was not properly sanitized: %+v", route[2].SSH)
	}

	// Explicit cycle: making Bastion route through gw-ssh must fail with GatewayLoopError.
	bastionLoop := bastion.Clone()
	bastionLoop.Endpoint.Gateway = sshGW.ID
	if _, err := svc.UpsertHost(bastionLoop, sshGroup.ID); err == nil {
		t.Fatal("expected cycle error when bastion routes through its own SSH gateway")
	} else {
		var loop *GatewayLoopError
		if !errors.As(err, &loop) {
			t.Fatalf("expected *GatewayLoopError, got %T: %v", err, err)
		}
	}

	// SOCKS5 self-cycle and mutual cycle must fail.
	socks2, err := svc.UpsertGateway(GatewayRecord{
		ID:         "gw-socks-2",
		Name:       "SOCKS 2",
		Kind:       "socks5",
		UpstreamID: socksGW.ID,
		SOCKS:      &profile.SOCKSGateway{Address: "10.0.0.11", Port: 1081},
	})
	if err != nil {
		t.Fatal(err)
	}
	socksCycle := socksGW.Clone()
	socksCycle.UpstreamID = socks2.ID
	if _, err := svc.UpsertGateway(socksCycle); err == nil {
		t.Fatal("expected SOCKS5 mutual cycle error")
	} else {
		var loop *GatewayLoopError
		if !errors.As(err, &loop) {
			t.Fatalf("expected *GatewayLoopError for SOCKS cycle, got %T: %v", err, err)
		}
	}

	// WireGuard cannot have an upstream gateway (must be first hop).
	if _, err := svc.UpsertGateway(GatewayRecord{
		ID:         "gw-wg-bad",
		Name:       "Bad WG",
		Kind:       "wireguard",
		UpstreamID: socksGW.ID,
		WG:         wgGW.WG,
	}); !errcode.IsCode(err, "wgRouteFirst") {
		t.Fatalf("UpsertGateway(wg with upstream) = %v, want wgRouteFirst", err)
	}

	// Default gateway self-loop fallback:
	// Set bastion to follow default ("") and make gw-ssh the default gateway.
	// Bastion following default must resolve to direct ([]), whereas a sibling host
	// following default must resolve through gw-ssh!
	bastionFollow := bastion.Clone()
	bastionFollow.Endpoint.Gateway = ""
	if _, err := svc.UpsertHost(bastionFollow, sshGroup.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetDefaultGateway(sshGW.ID); err != nil {
		t.Fatalf("SetDefaultGateway(gw-ssh) failed: %v", err)
	}
	bastionRoute, err := svc.ResolveHostGatewayRoute(bastion.ID)
	if err != nil || len(bastionRoute) != 0 {
		t.Fatalf("bastion following default self-loop should connect direct, got (%+v, %v)", bastionRoute, err)
	}
	follower, err := svc.UpsertHost(testSSHHost("host-follow", "Follower", "10.0.1.9"), sshGroup.ID)
	if err != nil {
		t.Fatal(err)
	}
	followerRoute, err := svc.ResolveHostGatewayRoute(follower.ID)
	if err != nil || len(followerRoute) != 1 || followerRoute[0].ID != sshGW.ID {
		t.Fatalf("follower route = (%+v, %v), want [gw-ssh]", followerRoute, err)
	}

	// Deleting referenced host or referenced gateway must be rejected.
	if _, err := svc.DeleteHost(bastion.ID); !errcode.IsCode(err, "messageThisHostIsReferencedByGatewayUpdateTheGatewayFirst") {
		t.Fatalf("DeleteHost(bastion) err = %v", err)
	}
	if _, err := svc.DeleteGateway(sshGW.ID); !errcode.IsCode(err, "messageTheGatewayIsStillReferenced") {
		t.Fatalf("DeleteGateway(gw-ssh) err = %v", err)
	}
	refs := svc.GatewayReferences(sshGW.ID)
	if len(refs) < 2 {
		t.Fatalf("expected default + host refs for gw-ssh, got %+v", refs)
	}

	// GatewayChain preview checks unsaved modifications without mutating state.
	preview := socks2.Clone()
	preview.Name = "Preview Name"
	chain, err := svc.GatewayChain(socks2.ID, &preview)
	if err != nil || len(chain) != 3 || chain[2].Name != "Preview Name" {
		t.Fatalf("GatewayChain preview = (%+v, %v)", chain, err)
	}
	if saved, _ := svc.GatewayByID(socks2.ID); saved.Name != "SOCKS 2" {
		t.Fatalf("GatewayChain preview mutated service state: %q", saved.Name)
	}
}

func TestPrepareWireGuardGatewayDefaultsBlankOptionalFields(t *testing.T) {
	svc, db, _ := openTestVaultService(t, Options{})
	priv, err := profile.GenerateWireGuardKey()
	if err != nil {
		t.Fatal(err)
	}
	peerPriv, err := profile.GenerateWireGuardKey()
	if err != nil {
		t.Fatal(err)
	}
	peerPub, err := profile.WireGuardPublicKey(peerPriv)
	if err != nil {
		t.Fatal(err)
	}

	gw, items, err := svc.PrepareWireGuardGateway(t.Context(), WireGuardSaveInput{
		ID:         "wg-1",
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
		t.Fatalf("PrepareWireGuardGateway failed: %v", err)
	}
	if gw.WG.Keepalive != 0 || gw.WG.ListenPort != 0 || len(items) != 1 {
		t.Fatalf("unexpected WireGuard prep: keepalive=%d listenPort=%d items=%d", gw.WG.Keepalive, gw.WG.ListenPort, len(items))
	}

	// Persist gateway & vault credential, then verify partial edit reads existing private key.
	changes, err := svc.PrepareCatalogVaultChanges(items, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertGateway(gw); err != nil {
		t.Fatal(err)
	}
	cat, err := svc.EncodeStoreCatalog()
	if err != nil {
		t.Fatal(err)
	}
	cat.VaultChanges = changes
	if err := db.SaveCatalog(t.Context(), cat); err != nil {
		t.Fatal(err)
	}

	psk, err := profile.GenerateWireGuardKey()
	if err != nil {
		t.Fatal(err)
	}
	gw2, items2, err := svc.PrepareWireGuardGateway(t.Context(), WireGuardSaveInput{
		ID:                 gw.ID,
		Name:               "WG Updated",
		Endpoint:           gw.WG.Endpoint,
		PublicKey:          gw.WG.PublicKey,
		ClientPublicKey:    gw.WG.ClientPublicKey,
		CredentialRevision: gw.WG.CredentialRevision,
		Addresses:          "10.0.0.2/32",
		AllowedIPs:         "10.0.0.0/24",
		MTU:                "1420",
		PresharedKey:       psk,
	})
	if err != nil || len(items2) != 1 || gw2.WG.ClientPublicKey != gw.WG.ClientPublicKey {
		t.Fatalf("partial WireGuard update failed: gw=%+v items=%d err=%v", gw2, len(items2), err)
	}
}

func TestVaultLockUnlockProtectionChangeAndSecretIsolation(t *testing.T) {
	svc, db, _ := openTestVaultService(t, Options{})
	st := svc.VaultStatus()
	if !st.Ready || !st.Initialized || !st.Unlocked || st.RequirePassword || st.ProtectionMode != ProtectionLocal {
		t.Fatalf("unexpected initial vault status: %+v", st)
	}

	sshGroup, err := svc.UpsertGroup(ScopeSSH, "", "Servers")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Save host with encrypted password.
	ep := testSSHHost("", "secret-host", "192.0.2.50").Endpoint
	hostChanges, err := svc.PrepareSessionSecrets(&ep, "super-secret-pw", true, "", false)
	if err != nil {
		t.Fatal(err)
	}
	hostRec, err := svc.UpsertHost(HostRecord{ID: ep.ID, Endpoint: ep}, sshGroup.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Save SOCKS5 gateway with encrypted password.
	socksGW, socksItems, socksDel, err := PrepareSOCKSGateway(SOCKSSaveInput{
		Name:            "Auth SOCKS",
		Address:         "192.0.2.60",
		Port:            1080,
		Username:        "proxyuser",
		Password:        "socks-secret",
		PasswordChanged: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	socksChanges, err := svc.PrepareCatalogVaultChanges(socksItems, socksDel)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertGateway(socksGW); err != nil {
		t.Fatal(err)
	}

	// 3. Save WireGuard gateway with private key.
	wgPriv, _ := profile.GenerateWireGuardKey()
	peerPriv, _ := profile.GenerateWireGuardKey()
	peerPub, _ := profile.WireGuardPublicKey(peerPriv)
	wgGW, wgItems, err := svc.PrepareWireGuardGateway(t.Context(), WireGuardSaveInput{
		Name:       "Secret WG",
		Endpoint:   "198.51.100.2:51820",
		PublicKey:  peerPub,
		Addresses:  "10.2.0.2/32",
		AllowedIPs: "10.2.0.0/24",
		MTU:        "1420",
		PrivateKey: wgPriv,
	})
	if err != nil {
		t.Fatal(err)
	}
	wgChanges, err := svc.PrepareCatalogVaultChanges(wgItems, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertGateway(wgGW); err != nil {
		t.Fatal(err)
	}

	// 4. Generate SSH key with passphrase remembered + Import encrypted key.
	genRes, err := svc.GenerateKey(t.Context(), GenerateKeyRequest{
		Name:               "gen-ed25519",
		KeyType:            "Ed25519",
		Comment:            "ci@burrow",
		Passphrase:         "key-pass-123",
		RememberPassphrase: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	encPEM, _ := generateTestEd25519PEM(t, "import-pass")
	if _, err := svc.ImportPrivateKey(t.Context(), ImportKeyRequest{Name: "enc-key", Data: encPEM}); err == nil {
		t.Fatal("expected *ssh.PassphraseMissingError for encrypted key without passphrase")
	} else {
		var missing *ssh.PassphraseMissingError
		if !errors.As(err, &missing) {
			t.Fatalf("expected *ssh.PassphraseMissingError, got %T: %v", err, err)
		}
	}
	impRes, err := svc.ImportPrivateKey(t.Context(), ImportKeyRequest{
		Name:               "enc-key",
		Data:               encPEM,
		Passphrase:         "import-pass",
		RememberPassphrase: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Combine all vault puts into one catalog transaction.
	combined := &store.VaultChanges{Epoch: hostChanges.Epoch}
	for _, ch := range []*store.VaultChanges{hostChanges, socksChanges, wgChanges, genRes.VaultChanges, impRes.VaultChanges} {
		combined.Put = append(combined.Put, ch.Put...)
	}
	cat, err := svc.EncodeStoreCatalog()
	if err != nil {
		t.Fatal(err)
	}
	cat.VaultChanges = combined
	if err := db.SaveCatalog(t.Context(), cat); err != nil {
		t.Fatal(err)
	}

	// Verify all secret reads succeed while unlocked.
	if pw, err := svc.SessionPassword(t.Context(), hostRec.ID); err != nil || pw != "super-secret-pw" {
		t.Fatalf("SessionPassword = (%q, %v)", pw, err)
	}
	if pw, err := svc.GatewayPassword(t.Context(), socksGW.ID); err != nil || pw != "socks-secret" {
		t.Fatalf("GatewayPassword = (%q, %v)", pw, err)
	}
	if pk, err := svc.WireGuardPrivateKey(t.Context(), wgGW.ID); err != nil || pk != wgPriv {
		t.Fatalf("WireGuardPrivateKey = (%q, %v)", pk, err)
	}
	if keyBytes, err := svc.SSHPrivateKey(t.Context(), genRes.Key.ID); err != nil || len(keyBytes) == 0 {
		t.Fatalf("SSHPrivateKey = (%d bytes, %v)", len(keyBytes), err)
	}
	if phrase, err := svc.SSHKeyPassphrase(t.Context(), genRes.Key.ID); err != nil || phrase != "key-pass-123" {
		t.Fatalf("SSHKeyPassphrase = (%q, %v)", phrase, err)
	}

	// Export private key to regular file, and reject symlink target.
	exportPath := filepath.Join(t.TempDir(), "exported.key")
	if err := svc.ExportPrivateKey(t.Context(), genRes.Key.ID, exportPath); err != nil {
		t.Fatalf("ExportPrivateKey failed: %v", err)
	}
	symPath := filepath.Join(t.TempDir(), "link.key")
	if err := os.Symlink(exportPath, symPath); err != nil {
		t.Fatal(err)
	}
	if err := svc.ExportPrivateKey(t.Context(), genRes.Key.ID, symPath); !errcode.IsCode(err, "messageTheExportDestinationMustBeARegularFile") {
		t.Fatalf("ExportPrivateKey to symlink err = %v", err)
	}
	if err := RemoveSecretFile(exportPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(exportPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("RemoveSecretFile did not delete file: %v", err)
	}

	// Enable password protection via two-phase Prepare/Apply.
	if _, err := svc.PrepareProtectionChange(ProtectionChangeRequest{
		Kind:    ProtectionEnable,
		New:     "short",
		Confirm: "short",
	}); err == nil {
		t.Fatal("expected password length validation error")
	}
	// Cancel a prepared change cleanly.
	canceledPrep, err := svc.PrepareProtectionChange(ProtectionChangeRequest{
		Kind:    ProtectionEnable,
		New:     "unlock-pass-1",
		Confirm: "unlock-pass-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !svc.VaultStatus().Changing {
		t.Fatal("expected VaultStatus.Changing == true after PrepareProtectionChange")
	}
	svc.CancelProtectionChange(canceledPrep)
	if svc.VaultStatus().Changing || !svc.VaultStatus().Ready {
		t.Fatalf("VaultStatus after CancelProtectionChange = %+v", svc.VaultStatus())
	}
	if err := svc.ApplyProtectionChange(t.Context(), canceledPrep); err == nil {
		t.Fatal("ApplyProtectionChange succeeded with canceled token")
	}

	prep, err := svc.PrepareProtectionChange(ProtectionChangeRequest{
		Kind:    ProtectionEnable,
		New:     "unlock-pass-1",
		Confirm: "unlock-pass-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyProtectionChange(t.Context(), prep); err != nil {
		t.Fatalf("ApplyProtectionChange(enable) failed: %v", err)
	}
	st = svc.VaultStatus()
	if !st.Ready || !st.Unlocked || !st.RequirePassword || st.ProtectionMode != ProtectionPassword || st.Changing {
		t.Fatalf("VaultStatus after enabling password = %+v", st)
	}

	// Wrong current password on ProtectionChange returns ErrUnlock and keeps vault unlocked.
	wrongPrep, err := svc.PrepareProtectionChange(ProtectionChangeRequest{
		Kind:    ProtectionChange,
		Current: "wrong-password",
		New:     "unlock-pass-2",
		Confirm: "unlock-pass-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyProtectionChange(t.Context(), wrongPrep); !errors.Is(err, vault.ErrUnlock) {
		t.Fatalf("ApplyProtectionChange(wrong current) err = %v, want vault.ErrUnlock", err)
	}
	if !svc.VaultStatus().Unlocked || svc.VaultStatus().Blocked {
		t.Fatalf("vault should remain unlocked after wrong current password: %+v", svc.VaultStatus())
	}

	// LockVault must deny EVERY secret read and vault preparation with vault.ErrLocked!
	svc.LockVault()
	st = svc.VaultStatus()
	if st.Unlocked || st.Ready {
		t.Fatalf("VaultStatus after LockVault = %+v, want locked", st)
	}
	if _, err := svc.ReadSecret(t.Context(), SessionCredentialKey(hostRec.ID)); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("ReadSecret while locked = %v, want vault.ErrLocked", err)
	}
	if _, err := svc.SessionPassword(t.Context(), hostRec.ID); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("SessionPassword while locked = %v, want vault.ErrLocked", err)
	}
	if _, err := svc.GatewayPassword(t.Context(), socksGW.ID); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("GatewayPassword while locked = %v, want vault.ErrLocked", err)
	}
	if _, err := svc.WireGuardPrivateKey(t.Context(), wgGW.ID); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("WireGuardPrivateKey while locked = %v, want vault.ErrLocked", err)
	}
	if _, err := svc.SSHPrivateKey(t.Context(), genRes.Key.ID); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("SSHPrivateKey while locked = %v, want vault.ErrLocked", err)
	}
	if _, err := svc.SSHKeyPassphrase(t.Context(), genRes.Key.ID); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("SSHKeyPassphrase while locked = %v, want vault.ErrLocked", err)
	}
	if _, err := svc.PrepareCatalogVaultChanges(nil, []string{SessionCredentialKey(hostRec.ID)}); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("PrepareCatalogVaultChanges while locked = %v, want vault.ErrLocked", err)
	}

	// Wrong unlock password fails cleanly; right password unlocks and restores reads.
	if err := svc.UnlockVault(t.Context(), []byte("bad-unlock")); !errors.Is(err, vault.ErrUnlock) {
		t.Fatalf("UnlockVault(wrong) = %v, want vault.ErrUnlock", err)
	}
	if svc.VaultStatus().Unlocked {
		t.Fatal("vault unlocked after wrong password")
	}
	if err := svc.UnlockVault(t.Context(), []byte("unlock-pass-1")); err != nil {
		t.Fatalf("UnlockVault(right) failed: %v", err)
	}
	if !svc.VaultStatus().Ready || !svc.VaultStatus().Unlocked {
		t.Fatalf("VaultStatus after unlock = %+v", svc.VaultStatus())
	}
	if pw, err := svc.SessionPassword(t.Context(), hostRec.ID); err != nil || pw != "super-secret-pw" {
		t.Fatalf("SessionPassword after unlock = (%q, %v)", pw, err)
	}

	// ClearStoredPasswords clears metadata and prepares vault deletions.
	clearedIDs, clearChanges, err := svc.ClearStoredPasswords(nil)
	if err != nil || !slices.Equal(clearedIDs, []string{hostRec.ID}) || len(clearChanges.Delete) != 1 {
		t.Fatalf("ClearStoredPasswords = (%v, %+v, %v)", clearedIDs, clearChanges, err)
	}
	updatedHost, _ := svc.HostByID(hostRec.ID)
	if updatedHost.Endpoint.PasswordSaved || updatedHost.Endpoint.PasswordRevision != "" {
		t.Fatalf("host password metadata not cleared: %+v", updatedHost.Endpoint)
	}

	// UpsertKey, KeyByID, and DeleteKey reference enforcement.
	keyMeta, ok := svc.KeyByID(impRes.Key.ID)
	if !ok || keyMeta.Name != "enc-key" {
		t.Fatalf("KeyByID = (%+v, %v)", keyMeta, ok)
	}
	keyMeta.Name = "enc-key-renamed"
	if _, err := svc.UpsertKey(keyMeta); err != nil {
		t.Fatalf("UpsertKey rename failed: %v", err)
	}
	keyHost := testSSHHost("", "key-bound", "192.0.2.55")
	keyHost.Endpoint.Auth = "key"
	keyHost.Endpoint.KeyID = impRes.Key.ID
	savedKeyHost, err := svc.UpsertHost(keyHost, sshGroup.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.KeyCatalogUseCount(impRes.Key.ID); got != 1 {
		t.Fatalf("KeyCatalogUseCount = %d, want 1", got)
	}
	if _, err := svc.DeleteKey(impRes.Key.ID); err == nil {
		t.Fatal("DeleteKey succeeded while key was referenced by a host")
	}
	if _, err := svc.DeleteHost(savedKeyHost.ID); err != nil {
		t.Fatal(err)
	}
	if deletedKey, err := svc.DeleteKey(impRes.Key.ID); err != nil || deletedKey.ID != impRes.Key.ID {
		t.Fatalf("DeleteKey(unreferenced) = (%+v, %v)", deletedKey, err)
	}
	if _, ok := svc.KeyByID(impRes.Key.ID); ok {
		t.Fatal("deleted key still found via KeyByID")
	}

	// Disable password protection returns to ProtectionLocal.
	disablePrep, err := svc.PrepareProtectionChange(ProtectionChangeRequest{
		Kind:    ProtectionDisable,
		Current: "unlock-pass-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyProtectionChange(t.Context(), disablePrep); err != nil {
		t.Fatalf("ApplyProtectionChange(disable) failed: %v", err)
	}
	st = svc.VaultStatus()
	if st.RequirePassword || st.ProtectionMode != ProtectionLocal || !st.Ready {
		t.Fatalf("VaultStatus after disabling password = %+v", st)
	}
}

type mockLegacyCredStore struct {
	values map[string][]byte
}

func (m mockLegacyCredStore) Get(account string) ([]byte, error) {
	v, ok := m.values[account]
	if !ok {
		return nil, ErrLegacySecretNotFound
	}
	return bytes.Clone(v), nil
}

func TestLegacyVaultMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "burrow.db")
	db, err := store.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// Create a legacy encrypted key on disk and a catalog referencing it + a saved password host.
	keyID := "legacy-key-1"
	keyPath := filepath.Join(dir, "keys", keyID)
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		t.Fatal(err)
	}
	encPEM, pub := generateTestEd25519PEM(t, "legacy-phrase")
	keyFile, err := localfs.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := keyFile.Write(encPEM)
	if err := errors.Join(writeErr, keyFile.Close()); err != nil {
		t.Fatal(err)
	}

	ep := testSSHHost("legacy-host-1", "Legacy Host", "192.0.2.70").Endpoint
	ep.PasswordSaved = true
	ep.PasswordRevision = "rev-legacy-1"
	InitializeEndpoint(&ep)
	ep.UpdatedAt = time.Now().UTC()
	epBytes, err := json.Marshal(ep)
	if err != nil {
		t.Fatal(err)
	}
	cat := store.Catalog{
		Groups:   []store.Group{{ID: "g1", Scope: "ssh", Name: "Default", Position: 0}},
		Profiles: []store.Profile{{ID: ep.ID, GroupID: "g1", Position: 0, Value: epBytes}},
		Keys: []store.Key{{
			ID:          keyID,
			Name:        "Legacy Key",
			Kind:        "Ed25519",
			Bits:        256,
			Fingerprint: ssh.FingerprintSHA256(pub),
			SecretID:    keyPath,
			CreatedAt:   time.Now().UTC().Format(time.RFC3339Nano),
			PublicKey:   ssh.MarshalAuthorizedKey(pub),
		}},
	}
	if err := db.SaveCatalog(t.Context(), cat); err != nil {
		t.Fatal(err)
	}

	// Re-open vault on pending_init (or migrate via MigrateLegacyVault which calls Initialize).
	svc := New(Options{
		DataDir:               dir,
		LegacyCredentialStore: mockLegacyCredStore{values: map[string][]byte{}},
	})
	if err := svc.OpenVault(t.Context(), db, dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.CloseVault() })

	// First attempt: missing legacy session password triggers MigrationCredentialError.
	err = svc.MigrateLegacyVault(t.Context(), db, nil)
	var missingCred *MigrationCredentialError
	if !errors.As(err, &missingCred) || missingCred.ID != SessionCredentialKey(ep.ID) {
		t.Fatalf("expected MigrationCredentialError, got %T: %v", err, err)
	}

	// Second attempt: provide session password, now missing encrypted key passphrase triggers MigrationPassphraseError.
	temp := map[string]string{
		SessionCredentialKey(ep.ID): "reentered-pw",
	}
	err = svc.MigrateLegacyVault(t.Context(), db, temp)
	var missingPhrase *MigrationPassphraseError
	if !errors.As(err, &missingPhrase) || missingPhrase.ID != keyID {
		t.Fatalf("expected MigrationPassphraseError, got %T: %v", err, err)
	}

	// Third attempt: provide both -> migration commits atomically!
	temp[keyID] = "legacy-phrase"
	if err := svc.MigrateLegacyVault(t.Context(), db, temp); err != nil {
		t.Fatalf("MigrateLegacyVault failed: %v", err)
	}
	if !svc.VaultStatus().Ready {
		t.Fatalf("vault status after migration = %+v", svc.VaultStatus())
	}

	// Load migrated catalog and verify migrated secrets read back from vault.
	initial, err := ReadInitialData(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Load(initial); err != nil {
		t.Fatal(err)
	}
	if pw, err := svc.SessionPassword(t.Context(), ep.ID); err != nil || pw != "reentered-pw" {
		t.Fatalf("migrated SessionPassword = (%q, %v)", pw, err)
	}
	if keyData, err := svc.SSHPrivateKey(t.Context(), keyID); err != nil || !bytes.Equal(keyData, encPEM) {
		t.Fatalf("migrated SSHPrivateKey mismatch: err=%v len=%d", err, len(keyData))
	}
}

func TestTerminalThemesImportDeleteAndConflicts(t *testing.T) {
	svc := New(Options{})
	raw := []byte("# source: fixture\nbackground = #123456\nforeground = #abcdef\n")

	imported, storeRec, err := svc.ImportTerminalTheme("Unnamed Custom.conf", raw, true)
	if err != nil {
		t.Fatalf("ImportTerminalTheme failed: %v", err)
	}
	if imported.Name != "Unnamed Custom" || storeRec.Filename != "Unnamed Custom.conf" || !bytes.Equal(storeRec.Source, raw) {
		t.Fatalf("unexpected imported theme: %+v / %+v", imported, storeRec)
	}
	if svc.Snapshot().TerminalConfig.Mode != termtheme.Fixed("Unnamed Custom") {
		t.Fatalf("theme was not activated: %+v", svc.Snapshot().TerminalConfig.Mode)
	}
	// Isolated service must NOT pollute global termtheme registry.
	if _, globalFound := termtheme.Lookup("Unnamed Custom"); globalFound {
		t.Fatal("isolated service polluted global termtheme registry")
	}
	// ResolveTerminalScheme resolves imported scheme cleanly.
	resolved := svc.ResolveTerminalScheme(termtheme.Fixed("Unnamed Custom"), false)
	if resolved == nil || resolved.Name != "Unnamed Custom" || termtheme.Hex(resolved.Background) != "#123456" {
		t.Fatalf("ResolveTerminalScheme = %+v", resolved)
	}

	// Identical repeat import is idempotent.
	if _, _, err := svc.ImportTerminalTheme("Unnamed Custom.conf", raw, false); err != nil {
		t.Fatalf("identical repeat import failed: %v", err)
	}

	// Different bytes with same filename rejected.
	if _, _, err := svc.ImportTerminalTheme("Unnamed Custom.conf", []byte("background = #654321\n"), false); !errcode.IsCode(err, "messageAColorSchemeFileNamedAlreadyExistsRenameItBeforeImporting") {
		t.Fatalf("conflicting bytes err = %v", err)
	}

	// Same scheme name in a different filename rejected.
	if _, _, err := svc.ImportTerminalTheme("other.conf", []byte("# name: Unnamed Custom\nbackground = #123456\n"), false); !errcode.IsCode(err, "messageColorSchemeNameIsAlreadyUsedByFile") {
		t.Fatalf("duplicate scheme name err = %v", err)
	}

	// Overwriting bundled scheme rejected.
	if _, _, err := svc.ImportTerminalTheme("dracula.conf", []byte("# name: Dracula\nbackground = #000000\n"), false); !errcode.IsCode(err, "messageBuiltInColorSchemeCannotBeOverwrittenChangeItsNameBeforeImporting") {
		t.Fatalf("bundled overwrite err = %v", err)
	}

	// Deleting bundled scheme rejected.
	if err := svc.DeleteTerminalTheme("Dracula"); !errcode.IsCode(err, "messageBuiltInSchemesCannotBeDeleted") {
		t.Fatalf("DeleteTerminalTheme(bundled) err = %v", err)
	}

	// Deleting active global theme rejected.
	if err := svc.DeleteTerminalTheme("Unnamed Custom"); !errcode.IsCode(err, "messageUsedByTheGlobalTerminal") {
		t.Fatalf("DeleteTerminalTheme(active) err = %v", err)
	}

	// Switch global mode back to follow, assign theme to a saved host -> still blocked.
	if err := svc.UpdateTerminalPrefs(TerminalPrefsInput{
		Mode:        termtheme.FollowAppTheme(),
		FollowLight: termtheme.DefaultLight,
		FollowDark:  termtheme.DefaultDark,
		Prefs:       termtheme.DefaultPrefs(),
	}); err != nil {
		t.Fatal(err)
	}
	g, _ := svc.UpsertGroup(ScopeSSH, "", "SSH")
	h := testSSHHost("", "themed", "192.0.2.33")
	h.Endpoint.SSH.TermScheme = "fixed:Unnamed Custom"
	savedHost, err := svc.UpsertHost(h, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteTerminalTheme("Unnamed Custom"); !errcode.IsCode(err, "messageUsedByASavedSession") {
		t.Fatalf("DeleteTerminalTheme(used by host) err = %v", err)
	}

	// Clear host reference -> deletion succeeds.
	savedHost.Endpoint.SSH.TermScheme = ""
	if _, err := svc.UpsertHost(savedHost, g.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteTerminalTheme("Unnamed Custom"); err != nil {
		t.Fatalf("DeleteTerminalTheme(unused) failed: %v", err)
	}
	if _, exists := svc.Snapshot().TerminalConfig.Imported["Unnamed Custom"]; exists {
		t.Fatal("deleted theme still in Snapshot")
	}
}

func TestPreferencesFilePrefsAndHostFactsUpdates(t *testing.T) {
	svc := New(Options{})

	// Preferences validation & sync.
	prefs := svc.Snapshot().Preferences
	prefs.AppTheme = "dark"
	prefs.TransferParallel = 6
	prefs.ConflictPolicy = "rename"
	prefs.TermMode = "fixed:Dracula"
	prefs.TermBackground = "card"
	prefs.Term.FontSize = 15
	prefs.Term.LineHeight = 22
	prefs.Keymap["session.new"] = "Cmd+Shift+N"
	prefs.UpdateMirror = "https://mirror.example.com/burrow/"
	if err := svc.UpdatePreferences(prefs); err != nil {
		t.Fatalf("UpdatePreferences valid failed: %v", err)
	}
	encodedPrefs, err := svc.EncodePreferences()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(encodedPrefs, []byte(`"termMode":"fixed:Dracula"`)) || !bytes.Contains(encodedPrefs, []byte(`"termBackground":"card"`)) {
		t.Fatalf("encoded prefs missing string encodings: %s", encodedPrefs)
	}

	// Reject invalid preferences (private mirror IP, bad shortcut, parallel out of bounds).
	badPrefs := prefs.Clone()
	badPrefs.UpdateMirror = "https://127.0.0.1/mirror"
	if err := svc.UpdatePreferences(badPrefs); err == nil {
		t.Fatal("expected error for loopback update mirror")
	}
	badPrefs = prefs.Clone()
	badPrefs.Keymap["session.new"] = "BadMod+Z"
	if err := svc.UpdatePreferences(badPrefs); !errcode.IsCode(err, "messageInvalidShortcut") {
		t.Fatalf("invalid shortcut err = %v", err)
	}
	badPrefs = prefs.Clone()
	badPrefs.WindowClose = "background"
	badPrefs.ShowTray = false
	if err := svc.UpdatePreferences(badPrefs); !errcode.IsCode(err, "messageBackgroundRunningRequiresTrayIcon") {
		t.Fatalf("background without tray err = %v", err)
	}

	// FilePrefs validation.
	fp := DefaultFilePrefs()
	fp.LocalPaneOpen = true
	fp.LocalRatio = 0.42
	fp.LocalPaths["host-1"] = "/tmp"
	fp.TransferFilter = 2
	fp.TransferDockHeight = 220
	if err := svc.UpdateFilePrefs(fp); err != nil {
		t.Fatalf("UpdateFilePrefs valid failed: %v", err)
	}
	badFP := fp.Clone()
	badFP.LocalRatio = 1.0
	if err := svc.UpdateFilePrefs(badFP); !errcode.IsCode(err, "messageInvalidFilePaneSettings") {
		t.Fatalf("invalid file prefs err = %v", err)
	}

	// HostFacts monotonic CollectedAt guard.
	t1 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	facts1 := hostinfo.Facts{Platform: hostinfo.Linux, Hostname: "srv1", OSID: "ubuntu", OSName: "Ubuntu 24.04", Kernel: "6.8", CollectedAt: t2}
	updated, err := svc.UpdateHostFacts("key-1", facts1)
	if err != nil || !updated {
		t.Fatalf("UpdateHostFacts(t2) = (%v, %v)", updated, err)
	}
	stale := facts1
	stale.Hostname = "older"
	stale.CollectedAt = t1
	updated, err = svc.UpdateHostFacts("key-1", stale)
	if err != nil || updated {
		t.Fatalf("stale hostFacts should be ignored, got (%v, %v)", updated, err)
	}
	gotFacts, ok := svc.HostFactsByKey("key-1")
	if !ok || gotFacts.Hostname != "srv1" {
		t.Fatalf("HostFactsByKey = (%+v, %v)", gotFacts, ok)
	}

	// HostFactsKey excludes WireGuard CredentialRevision.
	hop1 := profile.GatewayHop{ID: "wg", Kind: "wireguard", WG: &profile.WireGuardConfig{Endpoint: "1.2.3.4:51820", CredentialRevision: "rev-a"}}
	hop2 := profile.GatewayHop{ID: "wg", Kind: "wireguard", WG: &profile.WireGuardConfig{Endpoint: "1.2.3.4:51820", CredentialRevision: "rev-b"}}
	ep := testSSHHost("id-1", "srv", "10.0.0.1").Endpoint
	if HostFactsKey([]profile.GatewayHop{hop1}, ep) != HostFactsKey([]profile.GatewayHop{hop2}, ep) {
		t.Fatal("HostFactsKey should not change when WireGuard CredentialRevision changes")
	}

	// Corrupted preferences load error must block overwriting.
	if err := svc.Load(InitialData{
		HasPreferences:  true,
		PreferencesJSON: []byte(`{"version":999}`),
	}); err == nil {
		t.Fatal("expected load error for version 999")
	}
	if err := svc.UpdatePreferences(DefaultPreferences(DefaultTerminalConfig())); !errcode.IsCode(err, "messageTheOriginalSettingsCouldNotBeReadOverwritingBlocked") {
		t.Fatalf("expected overwrite block after prefs load error, got %v", err)
	}
}

func TestValidateMigrationCatalogIsolated(t *testing.T) {
	const sourceImport = "Migration Source Theme Isolated"
	const receiverImport = "Migration Receiver Theme Isolated"

	termtheme.Register(&termtheme.Scheme{Name: receiverImport})
	t.Cleanup(func() {
		_ = termtheme.Unregister(receiverImport)
	})

	for _, tt := range []struct {
		name        string
		preferences string
		wantError   bool
	}{
		{"no preferences", "", false},
		{"legacy defaults", `{"version":1}`, false},
		{"imported theme available in source", `{"termMode":"fixed:Migration Source Theme Isolated","termFollowDark":"Migration Source Theme Isolated"}`, false},
		{"receiver-only theme", `{"termMode":"fixed:Migration Receiver Theme Isolated"}`, true},
		{"invalid preferences", `{"transferParallel":0}`, true},
		{"invalid version", `{"version":2}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })

			theme := store.Theme{
				Name:     sourceImport,
				Filename: sourceImport + ".conf",
				Source:   []byte("background = #123456\nforeground = #abcdef\n"),
			}
			if err := db.SaveTheme(ctx, theme); err != nil {
				t.Fatal(err)
			}
			if tt.preferences != "" {
				if err := db.SaveSetting(ctx, "preferences", []byte(tt.preferences)); err != nil {
					t.Fatal(err)
				}
			}

			_, err = ValidateMigrationStore(ctx, db, ValidationOptions{})
			if (err != nil) != tt.wantError {
				t.Fatalf("ValidateMigrationStore returned %v, want error=%v", err, tt.wantError)
			}
			if _, registered := termtheme.Lookup(sourceImport); registered {
				t.Fatal("ValidateMigrationStore registered incoming theme into global termtheme registry")
			}
		})
	}
}

func TestSnapshotImmutability(t *testing.T) {
	svc, _, _ := openTestVaultService(t, Options{})
	g, err := svc.UpsertGroup(ScopeSSH, "", "Prod")
	if err != nil {
		t.Fatal(err)
	}
	privWG, _ := profile.GenerateWireGuardKey()
	clientPubWG, _ := profile.WireGuardPublicKey(privWG)
	peerPrivWG, _ := profile.GenerateWireGuardKey()
	peerPubWG, _ := profile.WireGuardPublicKey(peerPrivWG)
	gw, err := svc.UpsertGateway(GatewayRecord{
		ID:   "gw-wg-imm",
		Name: "WG",
		Kind: "wireguard",
		WG: &profile.WireGuardConfig{
			Endpoint:           "198.51.100.3:51820",
			PublicKey:          peerPubWG,
			ClientPublicKey:    clientPubWG,
			Addresses:          []string{"10.3.0.2/32"},
			AllowedIPs:         []string{"10.3.0.0/24"},
			DNS:                []string{"10.3.0.1"},
			MTU:                1420,
			CredentialRevision: "rev-1",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := testSSHHost("host-imm", "Immutable", "192.0.2.88")
	h.Endpoint.SSH.Env = []string{"A=1"}
	h.Endpoint.SSH.Forwards = []profile.ForwardRule{{ID: "f1", LocalPort: 8080, TargetHost: "127.0.0.1", TargetPort: 80}}
	route := []profile.GatewayHop{{ID: gw.ID, Name: gw.Name, Kind: "wireguard", WG: gw.WG}}
	h.Endpoint.GatewayRoute = &route
	if _, err := svc.UpsertHost(h, g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GenerateKey(t.Context(), GenerateKeyRequest{Name: "imm-key", KeyType: "Ed25519"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.ImportTerminalTheme("imm.conf", []byte("background = #112233\nforeground = #ddeeff\n"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateHostFacts("fk-1", hostinfo.Facts{Platform: hostinfo.Linux, Hostname: "h", OSName: "Linux", Kernel: "6.0", CollectedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	fp := DefaultFilePrefs()
	fp.LocalPaths["host-imm"] = "/var/log"
	if err := svc.UpdateFilePrefs(fp); err != nil {
		t.Fatal(err)
	}

	before := svc.Snapshot()
	mutated := svc.Snapshot()

	// Aggressively mutate every slice, map, and pointer inside mutated snapshot.
	mutated.Hosts[0].Endpoint.Name = "CORRUPTED"
	mutated.Hosts[0].Endpoint.SSH.Env[0] = "Z=9"
	mutated.Hosts[0].Endpoint.SSH.Forwards[0].LocalPort = 9999
	(*mutated.Hosts[0].Endpoint.GatewayRoute)[0].WG.Addresses[0] = "9.9.9.9/32"
	mutated.Groups[0].HostIDs[0] = "corrupted-id"
	mutated.Gateways[0].WG.AllowedIPs[0] = "0.0.0.0/0"
	mutated.Keys[0].PublicKey[0] = 'X'
	mutated.HostFacts["fk-1"] = hostinfo.Facts{Hostname: "corrupted"}
	mutated.HostFacts["injected"] = hostinfo.Facts{Hostname: "injected"}
	mutated.Preferences.Keymap["injected"] = "Cmd+K"
	mutated.Preferences.ModalAdvancedOpen["ssh"] = true
	mutated.Preferences.Term.FontFamily[0] = "Comic Sans"
	mutated.FilePrefs.LocalPaths["host-imm"] = "/corrupted"
	th := mutated.TerminalConfig.Imported["imm"]
	th.Source[0] = '!'
	th.Scheme.Name = "CORRUPTED"
	mutated.TerminalConfig.Imported["imm"] = th
	delete(mutated.TerminalConfig.Imported, "imm")

	after := svc.Snapshot()
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("mutating returned Snapshot altered service state!\nbefore=%#v\nafter=%#v", before, after)
	}
}

func TestOnDirtyInvokedOutsideMutex(t *testing.T) {
	var dirtyCalls atomic.Int64
	var lastSeenRev atomic.Uint64
	var svc *Service

	svc = New(Options{
		OnDirty: func() {
			dirtyCalls.Add(1)
			// Re-entering service read APIs inside OnDirty would deadlock if
			// OnDirty were invoked while holding s.mu!
			snap := svc.Snapshot()
			lastSeenRev.Store(snap.Rev)
			_ = svc.VaultStatus()
		},
	})

	g, err := svc.UpsertGroup(ScopeSSH, "", "Alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertHost(testSSHHost("", "n1", "192.0.2.1"), g.ID); err != nil {
		t.Fatal(err)
	}
	if dirtyCalls.Load() != 2 {
		t.Fatalf("dirtyCalls = %d, want 2", dirtyCalls.Load())
	}
	if lastSeenRev.Load() != svc.Rev() || svc.Rev() != 2 {
		t.Fatalf("rev = %d (lastSeen=%d), want 2", svc.Rev(), lastSeenRev.Load())
	}
}

func TestConcurrentReadersWritersUnderRace(t *testing.T) {
	var dirtyCount atomic.Int64
	var svc *Service
	svc = New(Options{
		OnDirty: func() {
			dirtyCount.Add(1)
			_ = svc.Rev()
		},
	})

	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := svc.OpenVault(t.Context(), db, dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.CloseVault() })
	if err := svc.InitVault(t.Context(), nil, nil); err != nil {
		t.Fatal(err)
	}

	g1, err := svc.UpsertGroup(ScopeSSH, "", "G1")
	if err != nil {
		t.Fatal(err)
	}
	g2, err := svc.UpsertGroup(ScopeSSH, "", "G2")
	if err != nil {
		t.Fatal(err)
	}

	ep := testSSHHost("race-host", "Race Host", "192.0.2.100").Endpoint
	changes, err := svc.PrepareSessionSecrets(&ep, "race-secret", true, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertHost(HostRecord{ID: ep.ID, Endpoint: ep}, g1.ID); err != nil {
		t.Fatal(err)
	}
	cat, err := svc.EncodeStoreCatalog()
	if err != nil {
		t.Fatal(err)
	}
	cat.VaultChanges = changes
	if err := db.SaveCatalog(t.Context(), cat); err != nil {
		t.Fatal(err)
	}

	// Enable password protection so LockVault + UnlockVault can race with readers safely.
	prep, err := svc.PrepareProtectionChange(ProtectionChangeRequest{
		Kind:    ProtectionEnable,
		New:     "race-unlock-pw",
		Confirm: "race-unlock-pw",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplyProtectionChange(t.Context(), prep); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	// Concurrent readers (Snapshot, HostByID, ResolveHostGatewayRoute, SessionPassword, EncodeStoreCatalog).
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				snap := svc.Snapshot()
				_ = snap.Rev
				_, _ = svc.HostByID("race-host")
				_, _ = svc.ResolveHostGatewayRoute("race-host")
				_, _ = svc.EncodeStoreCatalog()
				pw, err := svc.SessionPassword(ctx, "race-host")
				if err == nil && pw != "race-secret" {
					t.Errorf("unexpected decrypted password: %q", pw)
				}
				if err != nil && !errors.Is(err, vault.ErrLocked) {
					t.Errorf("unexpected SessionPassword error: %v", err)
				}
			}
		}()
	}

	// Concurrent catalog/prefs/facts writers.
	for i := 0; i < 3; i++ {
		worker := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				targetGroup := g1.ID
				if (worker+j)%2 == 1 {
					targetGroup = g2.ID
				}
				_ = svc.MoveHost("race-host", targetGroup, 0)
				_, _ = svc.UpdateHostFacts("race-key", hostinfo.Facts{
					Platform:    hostinfo.Linux,
					Hostname:    "race",
					OSName:      "Linux",
					Kernel:      "6.8",
					CollectedAt: time.Now().UTC(),
				})
				fp := DefaultFilePrefs()
				fp.LocalPaneOpen = j%2 == 0
				_ = svc.UpdateFilePrefs(fp)
			}
		}()
	}

	// Concurrent vault lock/unlock cycle.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 3; j++ {
			svc.LockVault()
			_ = svc.UnlockVault(ctx, []byte("race-unlock-pw"))
		}
	}()

	wg.Wait()
	if dirtyCount.Load() == 0 {
		t.Fatal("expected OnDirty calls during concurrent writes")
	}
}

func TestLoadSettingsLoadErrorsCheckThemeAndHostGatewaySelection(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	themeSrc := []byte("background = #112233\nforeground = #ddeeff\n")
	if err := db.SaveTheme(ctx, store.Theme{Name: "Early Theme", Filename: "Early Theme", Source: themeSrc}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSetting(ctx, "preferences", []byte(`{"version":1,"appTheme":"dark","termMode":"fixed:Early Theme"}`)); err != nil {
		t.Fatal(err)
	}

	data, err := ReadSettingsData(ctx, db)
	if err != nil {
		t.Fatalf("ReadSettingsData: %v", err)
	}
	svc := New(Options{})
	if err := svc.LoadSettings(data); err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	snap := svc.Snapshot()
	if snap.Preferences.AppTheme != "dark" || snap.TerminalConfig.ModeString != "fixed:Early Theme" {
		t.Fatalf("unexpected early settings snapshot: theme=%q mode=%q", snap.Preferences.AppTheme, snap.TerminalConfig.ModeString)
	}
	if errs := svc.LoadErrors(); errs.Preferences != nil || errs.Terminal != nil || errs.Catalog != nil {
		t.Fatalf("unexpected load errors: %+v", errs)
	}

	// CheckImportTerminalTheme must reject non-identical overwrite without mutating service state.
	if _, err := svc.CheckImportTerminalTheme("Early Theme", []byte("background = #445566\n")); err == nil {
		t.Fatal("expected conflict error for differing theme bytes")
	}
	if rec, err := svc.CheckImportTerminalTheme("Early Theme", themeSrc); err != nil || rec.Name != "Early Theme" {
		t.Fatalf("identical CheckImportTerminalTheme = (%+v, %v)", rec, err)
	}

	// CheckHostGatewaySelection rejects self-referencing SSH gateway cycle.
	g, err := svc.UpsertGroup(ScopeSSH, "", "SSH")
	if err != nil {
		t.Fatal(err)
	}
	h := testSSHHost("host-1", "Jump Host", "10.0.0.1")
	if _, err := svc.UpsertHost(h, g.ID); err != nil {
		t.Fatal(err)
	}
	gw, err := svc.UpsertGateway(GatewayRecord{ID: "gw-1", Name: "GW", Kind: "ssh", SSHProfileID: "host-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckHostGatewaySelection("host-1", "gateway:"+gw.ID); err == nil {
		t.Fatal("expected cycle error when selecting host's own SSH gateway")
	}
	if err := svc.CheckHostGatewaySelection("host-1", "direct"); err != nil {
		t.Fatalf("direct gateway selection failed: %v", err)
	}
}
