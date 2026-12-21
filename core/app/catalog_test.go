package app

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
)

func TestSiteFactsFollowTheTestedTargetOnly(t *testing.T) {
	a := New(Capabilities{DataDir: t.TempDir()}, DesktopProfile())
	defer a.Close()
	if err := a.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	in := SiteInput{Group: "Prod", CreateGroup: true, Host: "one.example", Port: "22", User: "ops", Auth: "agent", KeepAlive: "30", HealthCheck: "0"}
	tested := &ConnectionTestResult{
		HostFactsKey: catalog.HostFactsKey(nil, a.SiteEndpoint(in)),
		HostFacts:    &HostFacts{Platform: "linux", Hostname: "one", OSName: "Linux", Kernel: "6.8", CollectedAt: time.Now().UTC()},
	}
	in.Name = "Renamed"
	saved, err := a.SaveSite(t.Context(), in, tested)
	if err != nil || saved.FactsError != nil {
		t.Fatalf("save site: %v, facts: %v", err, saved.FactsError)
	}
	if facts := a.SavedHostFacts(saved.Endpoint); facts == nil || facts.Hostname != "one" {
		t.Fatal("a new host lost its tested facts when assigned an ID")
	}
	in.CreateGroup, in.ID = false, saved.ID
	tested.HostFactsKey = catalog.HostFactsKey(nil, saved.Endpoint)
	in.Host = "two.example"
	if a.SiteHostFacts(a.SiteEndpoint(in), tested) != nil {
		t.Fatal("previous target appeared in the edited draft")
	}
	edited, err := a.SaveSite(t.Context(), in, tested)
	if err != nil || edited.FactsError != nil || a.SavedHostFacts(edited.Endpoint) != nil {
		t.Fatalf("previous facts followed an edited host: %v, %v", err, edited.FactsError)
	}
}

func TestCatalogFailedSaveDoesNotPublishEditedHostsOrGroups(t *testing.T) {
	a := New(Capabilities{DataDir: t.TempDir()}, PhoneProfile())
	defer func() { _ = a.Close() }()
	if err := a.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	in := SiteInput{Group: "Prod", CreateGroup: true, Host: "one.example", Port: "22", User: "ops", Auth: "agent", KeepAlive: "30", HealthCheck: "0"}
	first, err := a.SaveSite(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	in.Host, in.CreateGroup = "two.example", false
	second, err := a.SaveSite(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := a.CatalogSnapshot()
	if err := a.Store().Close(); err != nil {
		t.Fatal(err)
	}
	err = a.editCatalog(t.Context(), func(draft *catalog.Service) (*store.VaultChanges, error) {
		if _, err := draft.DeleteHost(first.ID); err != nil {
			t.Fatal(err)
		}
		id := before.Groups[0].ID
		if _, err := draft.RenameGroup(id, "changed"); err != nil {
			t.Fatal(err)
		}
		second.Endpoint.Name = "changed"
		if _, err := draft.UpsertHost(second.HostRecord, id); err != nil {
			t.Fatal(err)
		}
		return nil, nil
	})
	if err == nil {
		t.Fatal("save to closed storage succeeded")
	}
	if !reflect.DeepEqual(before, a.CatalogSnapshot()) || !a.HasHost(first.ID) {
		t.Fatal("uncommitted changes affected the catalog or host index")
	}
}

func TestCatalogSavesSerializeBeforePublication(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a := New(Capabilities{DataDir: t.TempDir()}, TabletProfile())
	defer func() { _ = a.Close() }()
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	first, err := a.SaveGroup(ctx, ScopeSSH, "", "One")
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.SaveGroup(ctx, ScopeSSH, "", "Two")
	if err != nil {
		t.Fatal(err)
	}

	// Hold the writer while one edit has prepared its draft. A second edit
	// must build on the first commit, and unrelated settings must remain live.
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	block := a.writer.SubmitAsync(ctx, func(ctx context.Context) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	prepared := make(chan struct{}, 2)
	a.SetWorkspaceSnapshot(func() workspace.Snapshot {
		prepared <- struct{}{}
		return workspace.Snapshot{Version: 2}
	})
	defer a.SetWorkspaceSnapshot(nil)
	results := make(chan error, 2)
	rename := func(id, name string) {
		_, err := a.SaveGroup(ctx, ScopeSSH, id, name)
		results <- err
	}
	go rename(first.ID, "A")
	select {
	case <-prepared:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go rename(second.ID, "B")
	snap := a.CatalogSnapshot()
	if snap.Groups[0].Name != "One" || snap.Groups[1].Name != "Two" {
		t.Fatal("an unsaved draft was visible")
	}
	prefs := snap.Preferences
	prefs.RestoreSessions = !prefs.RestoreSessions
	if err := a.UpdatePreferences(prefs); err != nil {
		t.Fatal(err)
	}
	unblock()
	if err := <-block; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	saved, err := a.Store().ReadCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := a.CatalogSnapshot()
	if saved.Groups[0].Name != "A" || saved.Groups[1].Name != "B" || got.Groups[0].Name != "A" || got.Groups[1].Name != "B" || got.Preferences.RestoreSessions != prefs.RestoreSessions {
		t.Fatal("overlapping edits lost a group rename or reverted live preferences")
	}
}

func TestSiteCopyUsesCapturedPasswordRevision(t *testing.T) {
	ctx := t.Context()
	a := New(Capabilities{DataDir: t.TempDir()}, PhoneProfile())
	defer func() { _ = a.Close() }()
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	in := NewSiteInput(ScopeSSH)
	in.Host, in.User, in.Port = "ssh.example", "tester", "2222"
	in.Env = []string{"LANG=C"}
	in.Group, in.CreateGroup = "SSH", true
	in.Password, in.PasswordChanged = "first", true
	source, err := a.SaveSite(ctx, in, nil)
	if err != nil {
		t.Fatal(err)
	}

	files := CopySiteInput(source.HostRecord, ScopeFiles, nil)
	if files.ID != "" || files.Password != "" || files.CredentialSource == nil || files.Protocol != "sftp" ||
		files.Port != "2222" || !files.PortEdited || len(files.Env) != 0 || files.Group != "" {
		t.Fatal("SSH to SFTP copy did not isolate identity, options and credentials")
	}
	files.Group, files.CreateGroup = "Files", true
	saved, err := a.SaveSite(ctx, files, nil)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID == source.ID || saved.Endpoint.PasswordRevision == source.Endpoint.PasswordRevision {
		t.Fatal("copied site shares the source credential identity")
	}

	edit := EditSiteInput(source.HostRecord, a.CatalogSnapshot().Groups)
	edit.Password, edit.PasswordChanged = "second", true
	if _, err = a.SaveSite(ctx, edit, nil); err != nil {
		t.Fatal(err)
	}
	files.Name, files.CreateGroup = "another", false
	if _, err := a.SaveSite(ctx, files, nil); err == nil {
		t.Fatal("a stale draft silently copied the replacement password")
	}
	if password, err := a.catalog.EndpointPassword(ctx, saved.Endpoint); err != nil || password != "first" {
		t.Fatal("changing the source password affected the saved SFTP copy")
	}
}

func TestNestedGroupSiteIdentityAfterRestart(t *testing.T) {
	ctx := t.Context()
	caps := Capabilities{DataDir: t.TempDir()}
	a := New(caps, DesktopProfile())
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	add := func(name, parent string) GroupRecord {
		t.Helper()
		g, err := a.SaveGroupIn(ctx, ScopeSSH, "", name, parent)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	root := add("Lab", "")
	left := add("Left", root.ID)
	right := add("Right", root.ID)
	first := add("Prod", left.ID)
	second := add("Prod", right.ID)
	in := NewSiteInput(ScopeSSH)
	in.Name, in.User, in.Host, in.GroupID = "Web", "ops", "web.example", first.ID
	saved, err := a.SaveSite(ctx, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	edit := EditSiteInput(saved.HostRecord, a.CatalogSnapshot().Groups)
	if edit.GroupID != first.ID {
		t.Fatal("wrong initial group")
	}
	edit.GroupID = second.ID
	if _, err = a.SaveSite(ctx, edit, nil); err != nil {
		t.Fatal(err)
	}
	if err = a.SetGroupCollapsed(ctx, right.ID, true); err != nil {
		t.Fatal(err)
	}
	if err = a.Close(); err != nil {
		t.Fatal(err)
	}
	a = New(caps, DesktopProfile())
	if err = a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	snap := a.CatalogSnapshot()
	tree := IndexGroups(snap.Groups)
	if tree.Path[second.ID] != "Lab / Right / Prod" || !tree.Children[root.ID][1].Collapsed || EditSiteInput(saved.HostRecord, snap.Groups).GroupID != second.ID {
		t.Fatalf("wrong restored tree: %+v", snap.Groups)
	}
	if err = a.DeleteGroup(ctx, second.ID, ""); err != nil {
		t.Fatal(err)
	}
	if EditSiteInput(saved.HostRecord, a.CatalogSnapshot().Groups).GroupID != right.ID {
		t.Fatal("direct session did not move to parent")
	}
}
