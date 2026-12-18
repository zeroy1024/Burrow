package catalogview

import (
	"slices"

	"github.com/zeroy1024/Burrow/internal/app"
)

func showSourceBody(d *catalogDragState) bool {
	return d == nil || d.kind != catalogGroupDrag || d.phase != catalogDragging || d.collapseFrames < 2
}

// Local ordering remains authoritative. Keep sites in the gaps between local
// roots, ignoring removed sites and falling back to the top for missing anchors.
func (v *View) catalogRoots(tree app.GroupTree, order []app.SourcePlacement) []catalogKey {
	roots := tree.Children[""]
	local := make(map[string]bool, len(roots))
	for _, g := range roots {
		if g.Scope == app.ScopeSSH {
			local[g.ID] = true
		}
	}
	available := make(map[string]bool, len(v.managed.sources))
	for _, src := range v.managed.sources {
		available[src.ID] = true
	}
	gaps := make(map[string][]catalogKey)
	for _, p := range order {
		if !available[p.SourceID] {
			continue
		}
		delete(available, p.SourceID)
		anchor := p.AfterGroupID
		if !local[anchor] {
			anchor = ""
		}
		gaps[anchor] = append(gaps[anchor], sourceKey(p.SourceID))
	}
	keys := make([]catalogKey, 0, len(local)+len(v.managed.sources))
	for _, src := range v.managed.sources {
		if available[src.ID] {
			keys = append(keys, sourceKey(src.ID))
		}
	}
	keys = append(keys, gaps[""]...)
	for _, g := range roots {
		if local[g.ID] {
			keys = append(keys, catalogGroupKey(g.ID))
			keys = append(keys, gaps[g.ID]...)
		}
	}
	return keys
}

// Convert a mixed drop target back to a local sibling index and site anchors.
// When nesting a local root only remove it from this level.
func (v *View) moveRoot(tree app.GroupTree, key, anchor catalogKey, after, atRoot bool) ([]app.SourcePlacement, int) {
	keys := slices.DeleteFunc(v.catalogRoots(tree, v.sourceOrder), func(k catalogKey) bool { return k == key })
	if atRoot {
		i := slices.Index(keys, anchor)
		if i < 0 {
			i = len(keys)
		} else if after {
			i++
		}
		keys = slices.Insert(keys, i, key)
	}
	var order []app.SourcePlacement
	prev := ""
	index, locals := 0, 0
	for _, k := range keys {
		if k == key {
			index = locals
		}
		if k.sourceID != "" {
			order = append(order, app.SourcePlacement{SourceID: k.sourceID, AfterGroupID: prev})
		} else {
			locals++
			prev = k.groupID
		}
	}
	return order, index
}
