package workspace

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

func TestRestoreVersionTwoSplit(t *testing.T) {
	const original = `{"version":2,"tabs":[{"root":{"first":{"session":{"profileId":"a","endpoint":{"name":"A","host":"a","port":22,"id":"a","auth":"agent"}}},"second":{"session":{"profileId":"b","endpoint":{"name":"B","host":"b","port":22,"id":"b","auth":"agent"}}},"stacked":true,"ratio":0.4},"focused":1,"maximized":true}],"section":0,"activeSSH":0,"activeFile":0}`
	var saved Snapshot
	if err := json.Unmarshal([]byte(original), &saved); err != nil {
		t.Fatal(err)
	}
	if err := saved.Validate(nil); err != nil {
		t.Fatal(err)
	}
	tab := RestoreTab(saved.Tabs[0], func(s *Session) *string { return &s.ProfileID })
	if *tab.Focused != "b" || !tab.Maximized || !tab.Root.Stacked || tab.Root.Ratio != .4 {
		t.Fatalf("lost saved split or focus: %+v", tab)
	}
	tab.Root = tab.Root.Remove(tab.Root.FirstSession())
	roundTrip := SaveTab(tab, func(id *string) *Session { return &Session{ProfileID: *id} })
	if roundTrip.Root.Session.ProfileID != "b" || roundTrip.Focused != 0 {
		t.Fatalf("unexpected focus after removing first pane: %+v", roundTrip)
	}
}

func TestTabsBoundsAndRestoreOrder(t *testing.T) {
	var empty Tabs[string]
	if empty.Current() != nil {
		t.Fatal("empty Current() should be nil")
	}
	empty.Remove(0)
	empty.Remove(-1)
	empty.Move(0, 1)
	empty.RestoreOrder([]*string{new("ghost")})
	if empty.Active != 0 || len(empty.Items) != 0 {
		t.Fatalf("empty RestoreOrder mutated tabs: %+v", empty)
	}

	a, b, c, d, closed := new("a"), new("b"), new("c"), new("d"), new("closed")
	tabs := Tabs[string]{Items: []*string{a, b, c}, Active: 1}
	tabs.Remove(-1)
	tabs.Remove(3)
	if len(tabs.Items) != 3 || tabs.Current() != b {
		t.Fatalf("out-of-bounds Remove modified tabs: %+v", tabs)
	}
	tabs.Move(-1, 0)
	tabs.Move(0, 5)
	tabs.Move(1, 1)
	if tabs.Current() != b {
		t.Fatalf("out-of-bounds Move modified tabs: %+v", tabs)
	}
	tabs.Move(0, 2)
	if tabs.Items[0] != b || tabs.Items[2] != a || tabs.Current() != b {
		t.Fatalf("Move(0,2) gave %+v", tabs)
	}
	tabs.Remove(0)
	if tabs.Current() != c || tabs.Active != 0 {
		t.Fatalf("Remove(0) gave %+v", tabs)
	}

	// RestoreOrder must only reorder currently live items, never resurrect closed
	// items or drop newly opened items, and must never leave Active == -1.
	tabs = Tabs[string]{Items: []*string{a, b, d}, Active: 2}
	tabs.RestoreOrder([]*string{b, closed, a, b})
	if len(tabs.Items) != 3 || tabs.Items[0] != b || tabs.Items[1] != a || tabs.Items[2] != d {
		t.Fatalf("RestoreOrder produced unexpected items: %v", tabs.Items)
	}
	if tabs.Current() != d || tabs.Active != 2 {
		t.Fatalf("RestoreOrder lost active tab: active=%d current=%v", tabs.Active, tabs.Current())
	}

	// Active out of range on RestoreOrder clamps to 0 when non-empty.
	tabs.Active = 99
	if tabs.Current() != nil {
		t.Fatal("out-of-range Active should yield nil Current()")
	}
	tabs.RestoreOrder([]*string{a, b})
	if tabs.Active != 0 || tabs.Current() != b && tabs.Current() != a {
		t.Fatalf("RestoreOrder left invalid Active=%d", tabs.Active)
	}
}

func TestLayoutNilGuardsInsertAndSaveTabFocus(t *testing.T) {
	var nilNode *Layout[string]
	nilNode.Insert(new("x"), Left)
	if nilNode.Count() != 0 || nilNode.FirstSession() != nil || nilNode.Sessions() != nil ||
		nilNode.Find(new("x")) != nil || nilNode.Remove(new("x")) != nil {
		t.Fatal("nil Layout methods should be safe no-ops")
	}

	a, b, c := new("a"), new("b"), new("c")
	branch := &Layout[string]{
		First:  &Layout[string]{Session: a},
		Second: &Layout[string]{Session: b},
		Ratio:  0.5,
	}
	// Insert on a non-leaf must be rejected.
	branch.Insert(c, Right)
	if branch.Count() != 2 || branch.Find(c) != nil {
		t.Fatalf("Insert on non-leaf mutated tree: count=%d", branch.Count())
	}

	// SaveTab clamps missing Focused to 0.
	saved := SaveTab(Tab[string]{Root: branch, Focused: c}, func(s *string) *Session {
		return &Session{ProfileID: *s}
	})
	if saved.Focused != 0 {
		t.Fatalf("SaveTab missing Focused = %d, want 0", saved.Focused)
	}

	// Single-pane tabs never persist or restore Maximized == true.
	single := &Layout[string]{Session: a}
	savedSingle := SaveTab(Tab[string]{Root: single, Focused: a, Maximized: true}, func(s *string) *Session {
		return &Session{ProfileID: *s}
	})
	if savedSingle.Maximized {
		t.Fatal("SaveTab preserved Maximized on a 1-pane tab")
	}
	savedSingle.Maximized = true
	restoredSingle := RestoreTab(savedSingle, func(s *Session) *string { return new(s.ProfileID) })
	if restoredSingle.Maximized {
		t.Fatal("RestoreTab preserved Maximized on a 1-pane tab")
	}
}

func validSnapshotFixture() Snapshot {
	sshEP := profile.Endpoint{
		Config: profile.Config{ID: "p1", Auth: "password"},
		Name:   "Web", Host: "10.0.0.1", Port: 22, User: "root", OS: profile.SystemUbuntu,
	}
	fileEP := profile.Endpoint{
		Config:   profile.Config{ID: "f1", Auth: "password", Files: &profile.FileOptions{Encoding: "UTF-8"}},
		Protocol: "sftp", Name: "Files", Host: "10.0.0.2", Port: 22, User: "deploy", OS: profile.SystemDebian,
	}
	return Snapshot{
		Version: 2,
		Section: SSH,
		Connections: []Connection{
			{ID: 1, Endpoint: sshEP},
		},
		Tabs: []SavedTab{
			{
				Root: &Layout[Session]{
					First:  &Layout[Session]{Session: &Session{ProfileID: "p1", Endpoint: sshEP, Connection: 1}},
					Second: &Layout[Session]{Session: &Session{ProfileID: "p1", Endpoint: sshEP}},
					Ratio:  0.5,
				},
				Focused: 0,
			},
		},
		FileTabs: []FileTab{
			{ID: "ft-1", Session: Session{ProfileID: "f1", Endpoint: fileEP}, LocalPath: "/tmp", RemotePath: "/srv"},
		},
	}
}

func TestSnapshotValidateErrors(t *testing.T) {
	var nilSnap *Snapshot
	if err := nilSnap.Validate(nil); err != nil {
		t.Fatalf("nil Validate = %v", err)
	}
	base := validSnapshotFixture()
	if err := base.Validate(nil); err != nil {
		t.Fatalf("valid fixture failed: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Snapshot)
		substr string
	}{
		{"version", func(s *Snapshot) { s.Version = 1 }, "version"},
		{"section", func(s *Snapshot) { s.Section = 99 }, "section"},
		{"activeSSH negative", func(s *Snapshot) { s.ActiveSSH = -1 }, "active"},
		{"activeSSH overflow", func(s *Snapshot) { s.ActiveSSH = 1 }, "active"},
		{"activeFile overflow", func(s *Snapshot) { s.ActiveFile = 1 }, "active"},
		{"conn zero id", func(s *Snapshot) { s.Connections[0].ID = 0 }, "connection id"},
		{"conn duplicate id", func(s *Snapshot) { s.Connections = append(s.Connections, s.Connections[0]) }, "connection id"},
		{"conn ftp", func(s *Snapshot) { s.Connections[0].Endpoint.Protocol = "ftp" }, "FTP"},
		{"empty name", func(s *Snapshot) { s.Tabs[0].Root.Second.Session.Endpoint.Name = " " }, "endpoint"},
		{"bad port", func(s *Snapshot) { s.Tabs[0].Root.Second.Session.Endpoint.Port = 70000 }, "endpoint"},
		{"bad os", func(s *Snapshot) { s.Tabs[0].Root.Second.Session.Endpoint.OS = profile.SystemCount }, "endpoint"},
		{"ssh protocol in file tab", func(s *Snapshot) { s.FileTabs[0].Session.Endpoint.Protocol = "ssh" }, "protocol"},
		{"sftp protocol in ssh tab", func(s *Snapshot) { s.Tabs[0].Root.Second.Session.Endpoint.Protocol = "sftp" }, "protocol"},
		{"profile id mismatch", func(s *Snapshot) { s.Tabs[0].Root.Second.Session.ProfileID = "other" }, "profile id"},
		{"missing key", func(s *Snapshot) { s.Tabs[0].Root.Second.Session.Endpoint.Auth = "key" }, "key"},
		{"unknown connection", func(s *Snapshot) { s.Tabs[0].Root.Second.Session.Connection = 99 }, "unknown connection"},
		{"route mismatch", func(s *Snapshot) {
			r := []profile.GatewayHop{{ID: "gw", Name: "gw", Kind: "socks5", SOCKS: &profile.SOCKSGateway{Address: "127.0.0.1", Port: 1080}}}
			s.Tabs[0].Root.First.Session.Endpoint.GatewayRoute = &r
		}, "gateway route"},
		{"ftp with connection", func(s *Snapshot) {
			s.FileTabs[0].Session.Endpoint.Protocol = "ftp"
			s.FileTabs[0].Session.Endpoint.Auth = "password"
			s.FileTabs[0].Session.Connection = 1
		}, "FTP workspace has an SSH connection"},
		{"nil root", func(s *Snapshot) { s.Tabs[0].Root = nil }, "layout tree"},
		{"leaf with children", func(s *Snapshot) { s.Tabs[0].Root.First.First = &Layout[Session]{} }, "child layouts"},
		{"bad ratio zero", func(s *Snapshot) { s.Tabs[0].Root.Ratio = 0 }, "ratio"},
		{"bad ratio one", func(s *Snapshot) { s.Tabs[0].Root.Ratio = 1 }, "ratio"},
		{"too many panes", func(s *Snapshot) {
			leaf := s.Tabs[0].Root.Second
			for i := 0; i < 4; i++ {
				clone := *leaf.Session
				leaf.Session = nil
				leaf.Ratio = 0.5
				leaf.First = &Layout[Session]{Session: &clone}
				leaf.Second = &Layout[Session]{Session: &clone}
				leaf = leaf.Second
			}
		}, "layout tree"},
		{"bad focused", func(s *Snapshot) { s.Tabs[0].Focused = 2 }, "focus"},
		{"missing file id", func(s *Snapshot) { s.FileTabs[0].ID = "" }, "identity"},
		{"whitespace file id", func(s *Snapshot) { s.FileTabs[0].ID = " ft-1" }, "identity"},
		{"duplicate file id", func(s *Snapshot) { s.FileTabs = append(s.FileTabs, s.FileTabs[0]) }, "identity"},
		{"nul in path", func(s *Snapshot) { s.FileTabs[0].RemotePath = "/bad\x00path" }, "NUL"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := validSnapshotFixture()
			tc.mutate(&snap)
			err := snap.Validate(nil)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.substr)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.substr)) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.substr)
			}
		})
	}
}
