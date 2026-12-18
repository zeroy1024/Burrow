package catalog

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

const MaxGroupDepth = 3

// GroupTree indexes a snapshot without changing the persisted sibling order.
type GroupTree struct {
	Children map[string][]GroupRecord
	Depth    map[string]int
	Path     map[string]string
	Ordered  []GroupRecord
}

func IndexGroups(groups []GroupRecord) GroupTree {
	t := GroupTree{Children: make(map[string][]GroupRecord), Depth: make(map[string]int), Path: make(map[string]string)}
	for _, g := range groups {
		t.Children[g.ParentID] = append(t.Children[g.ParentID], g)
	}
	var visit func(string, int)
	visit = func(parent string, depth int) {
		if depth > MaxGroupDepth {
			return
		}
		for _, g := range t.Children[parent] {
			if g.ID == "" || t.Depth[g.ID] != 0 {
				continue
			}
			t.Ordered = append(t.Ordered, g)
			t.Depth[g.ID] = depth
			t.Path[g.ID] = g.Name
			if parent != "" {
				t.Path[g.ID] = t.Path[parent] + " / " + g.Name
			}
			visit(g.ID, depth+1)
		}
	}
	visit("", 1)
	return t
}

func validateGroups(groups []GroupRecord) error {
	t := IndexGroups(groups)
	if len(t.Ordered) != len(groups) {
		return errcode.New("groupInvalidParent")
	}
	type sibling struct {
		scope        Scope
		parent, name string
	}
	seen := make(map[sibling]bool, len(groups))
	for _, g := range groups {
		// Use the same Unicode equivalence classes as strings.EqualFold in the editor.
		name := strings.Map(func(r rune) rune {
			first := r
			for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
				first = min(first, next)
			}
			return first
		}, g.Name)
		key := sibling{g.Scope, g.ParentID, name}
		if seen[key] {
			return errcode.New("messageThisGroupNameAlreadyExists")
		}
		seen[key] = true
	}
	for _, g := range groups {
		for _, child := range t.Children[g.ID] {
			if child.Scope != g.Scope {
				return errcode.New("groupInvalidParent")
			}
		}
	}
	return nil
}

// CanParent checks the entire subtree, including descendants hidden by folding.
func (t GroupTree) CanParent(id, parent string) bool {
	if parent != "" && t.Depth[parent] == 0 {
		return false
	}
	var fits func(string, int) bool
	fits = func(node string, depth int) bool {
		if depth > MaxGroupDepth || node == parent && node != "" {
			return false
		}
		if node != "" {
			for _, child := range t.Children[node] {
				if !fits(child.ID, depth+1) {
					return false
				}
			}
		}
		return true
	}
	return fits(id, t.Depth[parent]+1)
}

func expandPath(groups []GroupRecord, id string) {
	for level := 0; id != "" && level < MaxGroupDepth; level++ {
		i := slices.IndexFunc(groups, func(g GroupRecord) bool { return g.ID == id })
		if i < 0 {
			return
		}
		groups[i].Collapsed = false
		id = groups[i].ParentID
	}
}

// ReorderGroups returns a validated preview. The position excludes the moving group.
func ReorderGroups(groups []GroupRecord, id, parent string, position int) ([]GroupRecord, error) {
	idx := slices.IndexFunc(groups, func(g GroupRecord) bool { return g.ID == id })
	if idx < 0 {
		return nil, errors.New("group does not exist")
	}
	result := slices.Clone(groups)
	moved := result[idx]
	result[idx].ParentID = parent
	siblings := []GroupRecord{}
	for _, g := range result {
		if g.Scope == moved.Scope && g.ParentID == parent && g.ID != id {
			siblings = append(siblings, g)
		}
	}
	siblings = slices.Insert(siblings, min(max(position, 0), len(siblings)), result[idx])
	for i, g := range result {
		if g.Scope == moved.Scope && g.ParentID == parent {
			result[i], siblings = siblings[0], siblings[1:]
		}
	}
	if err := validateGroups(result); err != nil {
		return nil, err
	}
	if moved.ParentID != parent {
		expandPath(result, parent)
	}
	return result, nil
}
