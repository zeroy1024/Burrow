package catalogview

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

// Cache only display data, scoped to the exact login. Connections always
// resolve account choices and permissions again through the application.
const treeCacheAge = 2 * time.Minute

type managedTree struct {
	identity, org string
	session       <-chan struct{}
	expires       time.Time
	roots         []*managedBranch
	branches      map[string]*managedBranch
}
type managedBranch struct {
	node         asset.Node
	children     []*managedBranch
	open, loaded bool
	loadFailed   bool
	page         asset.Page
	offset       int
}

func (t *managedTree) live() bool {
	if t.session == nil {
		return false
	}
	select {
	case <-t.session:
		return false
	default:
		return true
	}
}
func (t *managedTree) valid(session <-chan struct{}, now time.Time) bool {
	return t.session == session && t.live() && now.Before(t.expires)
}

func (t *managedTree) forget(ref asset.Ref) {
	for _, b := range t.branches {
		n := len(b.page.Items)
		b.page.Items = slices.DeleteFunc(b.page.Items, func(i asset.Item) bool { return i.ID == ref.AssetID && i.OrgID == ref.OrgID })
		b.page.Total = max(0, b.page.Total-n+len(b.page.Items))
	}
}

// JMS keys encode ancestry (1:2:3). Names can repeat and visible nodes can
// arrive before their parents or on a different page.
func buildManagedTree(nodes []asset.Node) (*managedTree, error) {
	t := &managedTree{branches: make(map[string]*managedBranch)}
	byKey := map[string]*managedBranch{}
	for _, n := range nodes {
		if n.Name == "" {
			n.Name = n.Path
		}
		if t.branches[n.ID] != nil {
			return nil, errcode.New("jmsInvalidReply")
		}
		b := &managedBranch{node: n}
		t.branches[n.ID] = b
		if n.Key != "" {
			key := n.OrgID + "/" + n.Key
			if byKey[key] != nil || len(n.Key) > 1024 {
				return nil, errcode.New("jmsInvalidReply")
			}
			byKey[key] = b
		}
	}
	for _, n := range nodes {
		b := t.branches[n.ID]
		if i := strings.LastIndexByte(n.Key, ':'); i > 0 {
			if parent := byKey[n.OrgID+"/"+n.Key[:i]]; parent != nil {
				parent.children = append(parent.children, b)
				continue
			}
		}
		t.roots = append(t.roots, b)
	}
	return t, nil
}

func (v *View) refreshManaged() {
	m := &v.managed
	if m.directory == asset.Nodes && m.query == "" {
		v.loadManagedTree()
		return
	}
	delete(v.managedTrees, m.id)
	m.tree = nil
	v.fetchAssets(0)
}

func (v *View) loadManagedTree() {
	m := &v.managed
	id, org, identity, session := m.id, m.org, m.identity, m.session
	old := m.tree
	m.tree = nil
	m.loadFailed = false
	delete(v.managedTrees, id)
	v.managedTask(false, func(ctx context.Context) (func(), error) {
		var nodes []asset.Node
		for {
			page, err := v.deps.App.ManagedAssets(ctx, id, org, asset.Query{Directory: asset.Nodes, Offset: len(nodes)})
			if err != nil {
				return nil, err
			}
			nodes = append(nodes, page.Nodes...)
			if len(nodes) >= page.Total {
				break
			}
			if len(page.Nodes) == 0 || len(nodes) >= 50000 {
				return nil, errcode.New("jmsInvalidReply")
			}
		}
		tree, err := buildManagedTree(nodes)
		if err != nil {
			return nil, err
		}
		return func() {
			tree.identity, tree.org, tree.session = identity, org, session
			if !tree.live() {
				return
			}
			tree.expires = time.Now().Add(treeCacheAge)
			if old != nil && old.session == session && old.org == org {
				for id, b := range tree.branches {
					if prior := old.branches[id]; prior != nil {
						b.open = prior.open
					}
				}
			}
			if v.managedTrees == nil {
				v.managedTrees = map[string]*managedTree{}
			}
			v.managedTrees[id] = tree
			m.loadFailed = false
			m.tree = tree
		}, nil
	}, func(err error) {
		m.loadFailed = true
		v.showManagedAssetError(id, err, func() {
			if m.id == id && m.identity == identity && m.session == session && !m.busy {
				v.refreshManaged()
			}
		})
	})
}

func (v *View) loadBranch(b *managedBranch, offset int) {
	m := &v.managed
	id, tree := m.id, m.tree
	b.loadFailed = false
	n := b.node
	q := asset.Query{Directory: asset.Nodes, NodeID: n.ID, Offset: offset}
	// Virtual folders use their dedicated endpoints. Only parents need
	// direct filtering; leaves can use the ordinary paginated asset API.
	if len(b.children) > 0 {
		q.NodeKey = n.Key
	}
	v.managedTask(false, func(ctx context.Context) (func(), error) {
		page, err := v.deps.App.ManagedAssets(ctx, id, n.OrgID, q)
		if err != nil {
			return nil, err
		}
		return func() {
			if tree != m.tree || !tree.live() {
				return
			}
			b.loaded, b.loadFailed, b.page, b.offset = true, false, page, offset
		}, nil
	}, func(err error) {
		if tree == m.tree && tree.live() && !b.loaded {
			if len(b.children) == 0 {
				b.open = false
			} else {
				b.loadFailed = true
			}
		}
		v.showManagedAssetError(id, err, func() {
			if m.id == id && m.tree == tree && tree.live() && !m.busy {
				b.open = true
				v.loadBranch(b, offset)
			}
		})
	})
}

// A branch collapses once when explicitly toggled. During loading,
// let its children fade in at their full heights instead of clipping
// each icon and both lines of text inside independently growing rows.
func (v *View) managedBranchTransition() ui.ElementTransition {
	tr := v.catalogTransition(app.ScopeSSH, catalogHostDrag)
	tr.Height = false
	return tr
}

func (v *View) managedResultTransition(c *ui.Context) ui.ElementTransition {
	anim := v.positionAnimation(uikit.Tween(v.tokens().Motion.Duration.Focus))
	enter := &ui.Motion{Y: 3}
	if v.reduceMotion(c) {
		enter.Y = 0
	}
	return ui.ElementTransition{Position: true, Animation: &anim, Enter: enter, AfterExits: true}
}

func (v *View) managedSpinner(c *ui.Context) {
	spinner := ui.Row(c).Key("managed-spinner").FillWidth().Height(catalogHostHeight).Center()
	started := ui.Local(spinner, "started", c.Now)
	if remaining := v.tokens().Motion.Duration.Lift - c.Now().Sub(*started); remaining > 0 {
		c.After(remaining)
		return
	}
	// Don't hold the results for an exit animation if the spinner
	// never appeared (fast response or a cache hit).
	anim := v.positionAnimation(uikit.Tween(v.tokens().Motion.Duration.Lift / 2))
	spinner.Transition(ui.ElementTransition{Animation: &anim, Colors: true, Exit: &ui.Motion{}})
	spinner.Children(func() {
		uikit.Spinner(c, uikit.SpinnerProps{Size: uikit.SizeSm, Tone: uikit.ToneSecondary, Label: locales.T("jmsLoad"), Motion: v.motion(c)})
	})
}

func (v *View) renderManagedTree(c *ui.Context, tree *managedTree) {
	if len(tree.roots) == 0 {
		uikit.EmptyMessage(c, locales.T("jmsEmpty"), uikit.EmptyCompact)
		return
	}
	for _, b := range tree.roots {
		v.managedBranch(c, b, 0)
	}
}

func (v *View) managedBranch(c *ui.Context, b *managedBranch, depth int) {
	m := &v.managed
	props := uikit.SiderGroupProps{Key: b.node.ID, Title: b.node.Name, Open: &b.open, Count: b.node.Count, Motion: v.motion(c)}
	// Some Core versions report zero for populated nodes.
	if props.Count == 0 {
		props.Trailing = func() {}
	}
	header := uikit.SiderGroup(c, props)
	if props.Count > 0 {
		header.Root.Description(fmt.Sprintf(locales.T("jmsNodeCount"), props.Count))
	}
	header.Root.Height(catalogGroupHeight).Transition(v.managedResultTransition(c))
	if !b.open {
		return
	}
	if header.Toggled && !m.busy && m.tree != nil && !m.tree.valid(m.session, time.Now()) {
		v.loadManagedTree()
		return
	}
	if header.Toggled {
		b.loadFailed = false
	}
	indent := catalogIndent
	if depth >= 4 {
		indent = 0
	}
	ui.Column(c).Key("contents-"+b.node.ID).FillWidth().Padding(0, 0, 0, indent).Gap(catalogRowGap).
		Transition(v.managedBranchTransition()).Children(func() {
		for _, child := range b.children {
			v.managedBranch(c, child, depth+1)
		}
		if !b.loaded {
			if b.loadFailed {
				return
			}
			if !m.busy {
				v.loadBranch(b, 0)
			}
			v.managedSpinner(c)
			return
		}
		if len(b.page.Items) == 0 && len(b.children) == 0 {
			uikit.EmptyMessage(c, locales.T("jmsEmpty"), uikit.EmptyCompact)
		}
		v.managedRows(c, b.page.Items)
		next := b.page.More || b.offset+len(b.page.Items) < b.page.Total
		if b.offset > 0 || next {
			ui.Row(c).FillWidth().Center().Children(func() {
				if uikit.IconButton(c, uikit.IconArrowLeft, uikit.IconButtonProps{Label: locales.T("jmsPrevious"), Disabled: m.busy || b.offset == 0, Size: uikit.SizeSm}).Clicked() {
					v.loadBranch(b, max(0, b.offset-app.ManagedPageSize))
				}
				if uikit.IconButton(c, uikit.IconArrowRight, uikit.IconButtonProps{Label: locales.T("jmsNext"), Disabled: m.busy || !next, Size: uikit.SizeSm}).Clicked() {
					v.loadBranch(b, b.offset+len(b.page.Items))
				}
			})
		}
	})
}

func (v *View) managedRows(c *ui.Context, items []asset.Item) {
	for _, item := range items {
		menu := []uikit.MenuEntry{{
			ID: "open", Label: locales.T("messageConnectSession"), Icon: uikit.IconServer,
			Disabled: !item.Active || v.managed.busy, OnChoose: func() { v.chooseManaged(item) },
		}}
		row := uikit.SiderRow(c, uikit.SiderRowProps{
			Key: "asset-" + item.ID, Compact: true, Title: item.Name, Subtitle: item.Address,
			Menu: menu, Motion: v.motion(c),
			Logo: func() {
				name, icon := managedDeviceIcon(item.Device)
				uikit.SiderLogo(c, name, icon)
			},
		})
		row.Root.Height(catalogHostHeight).Transition(v.managedResultTransition(c))
		if !item.Active {
			row.Root.Disabled(true)
		}
		if row.Open && item.Active && !v.managed.busy {
			v.chooseManaged(item)
		}
	}
}
