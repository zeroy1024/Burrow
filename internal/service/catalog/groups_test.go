package catalog

import (
	"reflect"
	"testing"
)

func TestNestedGroupBoundaries(t *testing.T) {
	s := New(Options{})
	add := func(scope Scope, name, parent string) GroupRecord {
		t.Helper()
		g, err := s.SaveGroupIn(scope, "", name, parent)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	a := add(ScopeSSH, "A", "")
	b := add(ScopeSSH, "B", "")
	files := add(ScopeFiles, "A", "")
	child := add(ScopeSSH, "Lab", a.ID)
	leaf := add(ScopeSSH, "Leaf", child.ID)
	other := add(ScopeSSH, "Lab", b.ID)
	before := s.Snapshot()
	for _, tc := range []struct{ name, parent string }{{"lab", a.ID}, {"deep", leaf.ID}, {"wrong", files.ID}, {"orphan", "missing"}} {
		if _, err := s.SaveGroupIn(ScopeSSH, "", tc.name, tc.parent); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	for _, tc := range [][2]string{{a.ID, a.ID}, {a.ID, leaf.ID}, {a.ID, b.ID}, {child.ID, b.ID}, {leaf.ID, files.ID}} {
		if err := s.MoveGroupTo(tc[0], tc[1], 0); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
	if !reflect.DeepEqual(before.Groups, s.Snapshot().Groups) {
		t.Fatal("invalid operation changed tree")
	}
	if _, err := s.RenameGroup(other.ID, "Leaf"); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveGroupTo(child.ID, b.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteGroup(child.ID, ""); err == nil {
		t.Fatal("promoted conflicting name")
	}
	if _, err := s.RenameGroup(other.ID, "Other"); err != nil {
		t.Fatal(err)
	}
	if dest, err := s.DeleteGroup(child.ID, ""); err != nil || dest != b.ID {
		t.Fatalf("delete: %s %v", dest, err)
	}
	if path := IndexGroups(s.Snapshot().Groups).Path[leaf.ID]; path != "B / Leaf" {
		t.Fatal(path)
	}
}
