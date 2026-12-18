package catalogview

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

func TestManagedTreeCacheAndMembership(t *testing.T) {
	nodes := []asset.Node{
		{ID: "a", OrgID: "engineering", Key: "1:0", Name: "Lab"},
		{ID: "b", OrgID: "ops", Key: "1:0", Name: "Lab"},
		{ID: "root", OrgID: "engineering", Key: "1", Name: "Engineering"},
		{ID: "orphan", OrgID: "engineering", Key: "2:7", Name: "Independent"},
	}
	tree, err := buildManagedTree(nodes)
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.roots) != 3 || len(tree.branches["root"].children) != 1 || tree.branches["root"].children[0] != tree.branches["a"] {
		t.Fatal("wrong parent or organization")
	}
	if _, err := buildManagedTree(append(nodes, nodes[0])); err == nil {
		t.Fatal("duplicate node accepted")
	}
	done := make(chan struct{})
	now := time.Now()
	tree.session, tree.expires = done, now.Add(treeCacheAge)
	if !tree.valid(done, now) || tree.valid(done, tree.expires) || tree.valid(make(chan struct{}), now) {
		t.Fatal("cache not scoped to session and expiration")
	}
	for _, id := range []string{"a", "b"} {
		b := tree.branches[id]
		b.page = asset.Page{Total: 1, Items: []asset.Item{{ID: "host", OrgID: b.node.OrgID}}}
	}
	tree.forget(asset.Ref{OrgID: "ops", AssetID: "host"})
	if len(tree.branches["a"].page.Items) != 1 || len(tree.branches["b"].page.Items) != 0 {
		t.Fatal("revocation crossed organizations")
	}
	close(done)
	if tree.valid(done, now) {
		t.Fatal("closed session retained access")
	}
}

func TestManagedTreeInlineExpansion(t *testing.T) {
	v := New(Deps{App: newBootedTestApp(t, nil)})
	t.Cleanup(v.Close)
	tree, err := buildManagedTree([]asset.Node{
		{ID: "root", OrgID: "one", Key: "1", Name: "Default"},
		{ID: "child", OrgID: "one", Key: "1:0", Name: "Lab"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for id, b := range tree.branches {
		b.loaded = true
		b.page = asset.Page{Total: 1, Items: []asset.Item{{Name: id + "-host", ID: id, OrgID: "one", Address: "example.test", Active: true}}}
	}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Gap(catalogRowGap).Children(func() { v.renderManagedTree(c, tree) })
	}, 260, 320)
	tt.Frame()
	expand := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
		tt.Frame()
	}
	expand("Default")
	if !tt.HasText("root-host") || !tt.HasText("Lab") || tt.HasText("child-host") {
		t.Fatal(tt.Texts())
	}
	expand("Lab")
	if !tt.HasText("child-host") || !tt.HasText("root-host") {
		t.Fatal(tt.Texts())
	}
	expand("Default")
	if tt.HasText("child-host") || tt.HasText("root-host") {
		t.Fatal(tt.Texts())
	}
	expand("Default")
	if !tt.HasText("child-host") {
		t.Fatal("child fold state was lost")
	}
}

func TestManagedLoadingKeepsFullSizeRows(t *testing.T) {
	v := New(Deps{App: newBootedTestApp(t, nil)})
	t.Cleanup(v.Close)
	v.managed.busy = true
	b := &managedBranch{node: asset.Node{ID: "root", Name: "Lab"}, open: true}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Gap(catalogRowGap).Children(func() {
			v.managedBranch(c, b, 0)
			ui.Column(c).FillWidth().Padding(0, 0, 0, catalogIndent).Children(func() {
				local := uikit.SiderRow(c, uikit.SiderRowProps{Key: "local", Title: "local-host", Subtitle: "user@host", Compact: true, Logo: func() { uikit.SiderLogo(c, "Linux", uikit.SiderServer) }})
				local.Root.Height(catalogHostHeight)
			})
		})
	}, 260, 320)
	tt.Frame()
	tt.Advance(time.Second)
	b.page.Items = []asset.Item{
		{ID: "a", Name: "managed-a", Address: "192.0.2.3", Device: asset.Device{Type: "linux"}, Active: true},
		{ID: "b", Name: "managed-b", Address: "192.0.2.4", Active: true},
	}
	b.loaded = true
	v.managed.busy = false
	tt.Frame()
	frames := 0
	for range 20 {
		tt.Advance(16 * time.Millisecond)
		a, visible := tt.Find("managed-a")
		if !visible {
			continue
		}
		b, ok := tt.Find("managed-b")
		local, found := tt.Find("local-host")
		if !ok || !found || a.X != local.X || b.X != a.X || a.H != local.H || b.H != local.H || math.Abs(float64(b.Y-a.Y-catalogHostHeight-catalogRowGap)) > 0.001 {
			t.Fatalf("managed rows changed geometry during reveal: %v %v local %v", a, b, local)
		}
		frames++
	}
	if frames < 10 {
		t.Fatalf("only %d visible frames", frames)
	}
}
