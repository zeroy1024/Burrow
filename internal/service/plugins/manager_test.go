package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/sdk/contract"
)

func TestReleasePackerKey(t *testing.T) {
	var config struct{ Updates struct{ PublicKey string } }
	b, err := os.ReadFile("../../../mygo.json")
	if err != nil || json.Unmarshal(b, &config) != nil || config.Updates.PublicKey != plugin.OfficialKey {
		t.Fatal("plugin packer key differs from updater key")
	}
	k, err := base64.StdEncoding.DecodeString(plugin.OfficialKey)
	if err != nil || len(k) != ed25519.PublicKeySize {
		t.Fatal("invalid trust root")
	}
}

func fixture(t *testing.T) (*Manager, ed25519.PrivateKey) {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	m := New(t.TempDir(), nil, nil)
	if err = m.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	return m, key
}
func sign(t *testing.T, key ed25519.PrivateKey, kind string, v any) []byte {
	t.Helper()
	b, err := plugin.Sign(key, kind, v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func release(version string) plugin.Release {
	return plugin.Release{ID: plugin.Tailscale, Target: plugin.Target(), API: plugin.Protocol, Version: version, Capability: plugin.Capability(plugin.Tailscale)}
}
func fixturePack(t *testing.T, key ed25519.PrivateKey, r plugin.Release, extra string, alter bool) (string, []byte) {
	t.Helper()
	m := plugin.Manifest{Release: r}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	add := func(name string, data []byte) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	for i, name := range r.FilesRequired() {
		value := []byte(name + r.Version)
		m.Files = append(m.Files, plugin.File{Name: name, Size: int64(len(value)), SHA256: digest(value)})
		if alter && i == 0 {
			value[0] ^= 1
		}
		add(name, value)
	}
	if key == nil {
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		add(plugin.ManifestFile, raw)
	} else {
		add(plugin.ManifestFile, sign(t, key, "manifest", m))
	}
	if extra != "" {
		add(extra, []byte("invalid"))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "offline.zip")
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path, b.Bytes()
}
func TestInstallUpdateRollbackAndUninstall(t *testing.T) {
	ctx := WithApproval(t.Context(), func(Review) bool { return true })
	m, key := fixture(t)
	id := plugin.Tailscale
	if m.Enabled(id) || m.Check(id) == nil {
		t.Fatal("fresh install enabled")
	}
	v1 := release("1.0.0")
	one, _ := fixturePack(t, key, v1, "", false)
	if err := m.Import(ctx, one); err != nil {
		t.Fatal(err)
	}
	ctx = t.Context() // An update needs consent. Re-enabling an approved revision does not.
	if !m.Enabled(id) {
		t.Fatal("missing activation")
	}
	if err := m.Change(ctx, id, "disable"); err != nil || m.Enabled(id) {
		t.Fatal(err)
	}
	m = New(filepath.Dir(m.root), nil, nil)
	if err := m.Load(ctx); err != nil || m.Enabled(id) {
		t.Fatal("disabled state lost", err)
	}
	_, data := fixturePack(t, key, release("2.1.0"), "", false)
	r := release("2.1.0")
	now := time.Now().Unix()
	index := plugin.Index{Target: plugin.Target(), Issued: now, Expires: now + 300, Artifacts: []plugin.Artifact{
		{Release: r, Archive: plugin.File{Name: r.ArchiveName(), SHA256: digest(data), Size: int64(len(data))}},
	}}
	fetch := func(_ context.Context, name string) (io.ReadCloser, error) {
		if name == plugin.IndexName(plugin.Target()) {
			return io.NopCloser(bytes.NewReader(sign(t, key, "index", index))), nil
		}
		if name != r.ArchiveName() {
			t.Fatal(name)
		}
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	var review *Review
	if err := m.Download(ctx, id, Source{Fetch: fetch}); !errors.As(err, &review) {
		t.Fatal("new revision skipped review", err)
	}
	if err := m.ConfirmInstall(ctx, id, "install", "", *review, false); err != nil {
		t.Fatal(err)
	}
	if m.Enabled(id) {
		t.Fatal("update enabled a disabled plugin")
	}
	if err := m.Change(ctx, id, "enable"); err != nil {
		t.Fatal(err)
	}
	if err := m.Import(ctx, one); !errors.Is(err, plugin.ErrInvalid) {
		t.Fatal("downgrade accepted")
	}
	if err := m.Change(ctx, id, "rollback"); err != nil {
		t.Fatal(err)
	}
	if current := m.state.Entries[id].Current; current.Version != v1.Version {
		t.Fatal("rollback failed")
	}
	index.Issued--
	if m.Refresh(ctx, Source{Fetch: fetch}) == nil {
		t.Fatal("stale signed index accepted")
	}
	ref := &instance{}
	m.running[id] = map[*instance]bool{ref: true}
	for _, action := range []string{"disable", "rollback", "uninstall"} {
		if err := m.Change(ctx, id, action); !errors.Is(err, plugin.ErrBusy) {
			t.Fatal(action, err)
		}
	}
	delete(m.running, id)
	if err := m.Change(ctx, id, "uninstall"); err != nil || m.Enabled(id) {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(m.root); err != nil || len(entries) != 1 || entries[0].Name() != "state.json" {
		t.Fatal(entries, err)
	}
	if m.Import(ctx, one) == nil {
		t.Fatal("uninstall bypassed downgrade guard")
	}
}

func TestInvalidPackageNeverReplacesWorkingVersion(t *testing.T) {
	m, key := fixture(t)
	ctx := WithApproval(t.Context(), func(Review) bool { return true })
	r := release("1.0.0")
	file, _ := fixturePack(t, key, r, "", false)
	if err := m.Import(ctx, file); err != nil {
		t.Fatal(err)
	}

	invalidTarget := r
	invalidTarget.Target = "unsupported"
	wrongAPI := r
	wrongAPI.API++
	wrongCapability := r
	wrongCapability.Capability = plugin.Capability(plugin.JumpServer)
	for _, tc := range []struct {
		key   ed25519.PrivateKey
		r     plugin.Release
		extra string
		alter bool
	}{
		{key, invalidTarget, "", false}, {key, wrongAPI, "", false}, {key, wrongCapability, "", false},
		{key, r, "../evil", false}, {key, r, "/evil", false}, {key, r, r.Executable(), false}, {key, r, "", true},
	} {
		file, _ = fixturePack(t, tc.key, tc.r, tc.extra, tc.alter)
		if err := m.Import(ctx, file); err == nil || !m.Enabled(r.ID) {
			t.Fatal("unsafe import", tc.r, tc.extra)
		}
	}
	binary := filepath.Join(m.root, m.state.Entries[r.ID].Current.Slot, r.Executable())
	if err := os.WriteFile(binary, bytes.Repeat([]byte("x"), len(r.Executable()+r.Version)), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(ctx, r.ID, nil); !errors.Is(err, plugin.ErrInvalid) || m.Enabled(r.ID) {
		t.Fatal("tampered binary", err)
	}
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func TestCatalogRejectsTamperingAndInterruptedDownloads(t *testing.T) {
	m, key := fixture(t)
	ctx := WithApproval(t.Context(), func(Review) bool { return true })
	r := release("1.2.3")
	_, bundle := fixturePack(t, key, r, "", false)
	now := time.Now().Unix()
	artifact := plugin.Artifact{Release: r, Archive: plugin.File{Name: r.ArchiveName(), SHA256: digest(bundle), Size: int64(len(bundle))}}
	index := func() plugin.Index {
		return plugin.Index{Target: plugin.Target(), Issued: now, Expires: now + 900, Artifacts: []plugin.Artifact{artifact}}
	}
	raw := sign(t, key, "index", index())
	archive := bundle
	fetch := func(_ context.Context, name string) (io.ReadCloser, error) {
		switch name {
		case plugin.IndexName(plugin.Target()):
			return io.NopCloser(bytes.NewReader(raw)), nil
		case r.ArchiveName():
			return io.NopCloser(bytes.NewReader(archive)), nil
		default:
			t.Fatal("unknown artifact requested", name)
			return nil, plugin.ErrInvalid
		}
	}
	if err := m.Refresh(ctx, Source{Fetch: fetch}); err != nil {
		t.Fatal(err)
	}
	for name, alter := range map[string]func(*plugin.Index){
		"duplicate":    func(i *plugin.Index) { i.Artifacts = append(i.Artifacts, artifact) },
		"target":       func(i *plugin.Index) { i.Target = "wrong" },
		"archive path": func(i *plugin.Index) { i.Artifacts[0].Archive.Name = "../" + r.ArchiveName() },
		"oversized":    func(i *plugin.Index) { i.Artifacts[0].Archive.Size = plugin.MaxPackage + 1 },
		"empty":        func(i *plugin.Index) { i.Artifacts = nil },
		"expired":      func(i *plugin.Index) { i.Issued -= 100; i.Expires = now },
		"future":       func(i *plugin.Index) { i.Issued += 600 },
		"protocol":     func(i *plugin.Index) { i.Artifacts[0].API++ },
	} {
		bad := index()
		alter(&bad)
		raw = sign(t, key, "index", bad)
		if err := m.Refresh(ctx, Source{Fetch: fetch}); !errors.Is(err, plugin.ErrInvalid) {
			t.Error(name, err)
		}
	}
	_, untrusted, _ := ed25519.GenerateKey(nil)
	raw = sign(t, untrusted, "index", index())
	if err := m.Refresh(ctx, Source{Fetch: fetch}); err != nil {
		t.Fatal("signing key still required", err)
	}
	raw, _ = json.Marshal(index())
	if err := m.Refresh(ctx, Source{Fetch: fetch}); err != nil {
		t.Fatal("plain catalog", err)
	}
	for _, data := range [][]byte{[]byte(`{"payload":"bad"}`), sign(t, key, "manifest", plugin.Manifest{})} {
		raw = data
		if err := m.Refresh(ctx, Source{Fetch: fetch}); !errors.Is(err, plugin.ErrInvalid) {
			t.Fatal("malformed catalog", err)
		}
	}
	raw = sign(t, key, "index", index())
	for _, invalid := range [][]byte{bundle[:len(bundle)/2], append(bytes.Clone(bundle), 1), bytes.Repeat([]byte{1}, len(bundle))} {
		archive = invalid
		if err := m.Download(ctx, r.ID, Source{Fetch: fetch}); !errors.Is(err, plugin.ErrInvalid) || m.Enabled(r.ID) {
			t.Fatal("invalid download was installed", err)
		}
	}
	if items, err := os.ReadDir(m.root); err != nil || len(items) != 1 || items[0].Name() != "state.json" {
		t.Fatal("partial downloads left files", items, err)
	}
	archive = bundle
	if err := m.Download(ctx, r.ID, Source{Fetch: fetch}); err != nil || !m.Enabled(r.ID) {
		t.Fatal("valid retry was blocked", err)
	}
}

func TestOfficialManifestTrust(t *testing.T) {
	for _, id := range plugin.IDs() {
		t.Run(id, func(t *testing.T) { testManifestTrust(t, id) })
	}
}
func testManifestTrust(t *testing.T, id string) {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	rel := plugin.Release{ID: id, Target: plugin.Target(), API: plugin.Protocol, Version: "1.0.0", Capability: plugin.Capability(id)}
	m := plugin.Manifest{Release: rel}
	for _, name := range rel.FilesRequired() {
		m.Files = append(m.Files, plugin.File{Name: name, Size: 1, SHA256: digest([]byte("x"))})
	}
	check := func(want bool) {
		t.Helper()
		raw, err := plugin.Sign(priv, "manifest", m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = readManifest(raw); (err == nil) != want {
			t.Fatalf("expected accepted=%v, got %v", want, err)
		}
	}
	check(true) // Existing V1 installations remain readable.
	d := contract.OfficialManifest(id, rel.Version)
	m.SDK = &d
	check(true)
	d.Permissions.Native = "unauthorized"
	check(false)
	d = contract.OfficialManifest(id, "2.0.0")
	check(false)
	d = contract.OfficialManifest(id, rel.Version)
	d.Providers[0].ID = "unknown"
	check(false)
}

func TestPluginConsentAndMigration(t *testing.T) {
	m, _ := fixture(t)
	ctx := t.Context()
	id := plugin.Tailscale
	path, _ := fixturePack(t, nil, release("1.0.0"), "", false)
	var r *Review
	if err := m.Import(ctx, path); !errors.As(err, &r) || r.ID != id || !r.Legacy || len(r.Declared) == 0 || m.Enabled(id) {
		t.Fatal("unapproved install", err)
	}
	r.Discard()
	if entries, err := os.ReadDir(m.root); err != nil || len(entries) != 0 {
		t.Fatal("staging leak", entries, err)
	}
	accepted := r.Receipt()
	approve := WithApproval(ctx, func(next Review) bool { return next.Receipt() == accepted })
	if err := m.Import(approve, path); err != nil {
		t.Fatal(err)
	}
	m.mark(id, nil, "tunnel", true)
	m.mark(id, nil, "other", false)
	m.flushActivityLocked()
	details, err := m.Details(id)
	if err != nil || details.Uses["tunnel"].Last == 0 || details.Uses["other"].Denied == 0 {
		t.Fatal(details, err)
	}
	rec := m.state.Entries[id]
	// Receipts from earlier hosts include a publisher field. Retain the
	// exact revision and recorded activity without relying on that field.
	rec.Current.Grant = `{"Publisher":"previous-key",` + rec.Current.Grant[1:]
	m.state.Entries[id] = rec
	if err := m.saveLocked(m.state); err != nil {
		t.Fatal(err)
	}
	if err := m.Load(ctx); err != nil || !m.Enabled(id) {
		t.Fatal("previous approval lost", err)
	}
	details, err = m.Details(id)
	if err != nil || details.Uses["tunnel"].Last == 0 || details.Uses["other"].Denied == 0 {
		t.Fatal("lost activity", err)
	}
	rec.Current.Grant = ""
	m.state.Entries[id] = rec
	if err := m.saveLocked(m.state); err != nil {
		t.Fatal(err)
	}
	if err := m.Load(ctx); err != nil || m.Enabled(id) || m.Check(id) == nil {
		t.Fatal(err)
	}
	if err := m.Change(ctx, id, "enable"); !errors.As(err, &r) || m.Enabled(id) {
		t.Fatal(err)
	}
	if err := m.Change(approve, id, "enable"); err != nil || !m.Enabled(id) {
		t.Fatal(err)
	}
	if err := m.Change(ctx, id, "uninstall"); err != nil || len(m.state.Activity) != 0 {
		t.Fatal(err)
	}
}
func TestPluginScopeChanges(t *testing.T) {
	old := Review{ID: plugin.RDP, Revision: "1", Declared: []string{"route", "display", "input"}}
	next := old
	next.Declared = []string{"display"}
	if err := next.authorize(t.Context(), old.Receipt()); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Review){
		func(r *Review) { r.Declared = []string{"display", "clipboard"} },
		func(r *Review) { r.Revision = "2" },
		func(r *Review) { r.Detected = []string{"process"} },
	} {
		r := next
		change(&r)
		if r.authorize(t.Context(), old.Receipt()) == nil {
			t.Fatal("scope silently changed", r)
		}
	}
	got := classifyImports([]string{"_connect", "_open$NOCANCEL", "_posix_spawn", "_connect"})
	if fmt.Sprint(got) != "[files network process]" {
		t.Fatal(got)
	}
}

func TestExplicitApprovalOverridesStoredGrant(t *testing.T) {
	old := Review{ID: plugin.RDP, Revision: "1", Declared: []string{"route", "display"}}
	reviewed := old
	reviewed.Revision = "2"
	reviewed.Declared = []string{"route", "display", "clipboard"}
	ctx := WithApproval(t.Context(), func(r Review) bool { return r.Receipt() == reviewed.Receipt() })
	changed := old
	changed.Revision = "3"
	if changed.authorize(ctx, old.Receipt()) == nil {
		t.Fatal("stored permissions bypassed the confirmed revision")
	}
	if err := reviewed.authorize(ctx, old.Receipt()); err != nil {
		t.Fatal(err)
	}
}
