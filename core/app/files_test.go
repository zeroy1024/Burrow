package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
)

type treeClient struct {
	fileclient.Client
	stats            map[string]fileclient.Entry
	dirs             map[string][]fileclient.Entry
	readDir, removed []string
}

func newTreeClient() *treeClient {
	return &treeClient{stats: map[string]fileclient.Entry{}, dirs: map[string][]fileclient.Entry{}}
}
func (c *treeClient) Stat(_ context.Context, loc string) (fileclient.Entry, error) {
	entry, ok := c.stats[loc]
	if !ok {
		return fileclient.Entry{}, os.ErrNotExist
	}
	return entry, nil
}
func (c *treeClient) ReadDir(_ context.Context, loc string) ([]fileclient.Entry, error) {
	c.readDir = append(c.readDir, loc)
	return c.dirs[loc], nil
}
func (c *treeClient) Remove(_ context.Context, loc string, _ bool) error {
	c.removed = append(c.removed, loc)
	return nil
}

func TestRemoteFileLocation(t *testing.T) {
	cases := []struct {
		initial, loc, want string
	}{
		{"/home/deploy", "", "/home/deploy"},
		{"/home/deploy", "~", "/home/deploy"},
		{"/home/deploy", "~/releases", "/home/deploy/releases"},
		{"/home/deploy", "logs", "/home/deploy/logs"},
		{"/home/deploy", "/etc/nginx/", "/etc/nginx"},
	}
	for _, tc := range cases {
		if got := remoteFileLocation(tc.initial, tc.loc); got != tc.want {
			t.Errorf("remoteFileLocation(%q, %q) = %q, want %q", tc.initial, tc.loc, got, tc.want)
		}
	}
}

func TestRemoveFileTreeDoesNotTraverseSymlinks(t *testing.T) {
	client := newTreeClient()
	client.stats["/dir"] = fileclient.Entry{Name: "dir", Directory: true}
	client.dirs["/dir"] = []fileclient.Entry{
		{Name: "link-to-root", Directory: true, Symlink: true},
		{Name: "child.txt", Directory: false},
	}
	client.stats["/dir/link-to-root"] = fileclient.Entry{Name: "link-to-root", Directory: true, Symlink: true}
	client.stats["/dir/child.txt"] = fileclient.Entry{Name: "child.txt", Directory: false}
	client.dirs["/dir/link-to-root"] = []fileclient.Entry{{Name: "should-never-touch"}}

	if err := removeFileTree(context.Background(), client, "/dir", 0); err != nil {
		t.Fatalf("removeFileTree failed: %v", err)
	}
	if slices.Contains(client.readDir, "/dir/link-to-root") {
		t.Fatalf("removeFileTree traversed symlink directory: readDir=%v", client.readDir)
	}
	wantRemoved := []string{"/dir/link-to-root", "/dir/child.txt", "/dir"}
	if !slices.Equal(client.removed, wantRemoved) {
		t.Fatalf("removed = %v, want %v", client.removed, wantRemoved)
	}

	// Invalid server entry must abort deletion.
	bad := newTreeClient()
	bad.stats["/bad"] = fileclient.Entry{Name: "bad", Directory: true}
	bad.dirs["/bad"] = []fileclient.Entry{{Name: ".."}}
	if err := removeFileTree(context.Background(), bad, "/bad", 0); err == nil {
		t.Fatalf("expected error on invalid '..' entry from server")
	}
}

func TestFileBrowserLocalOperationsWithoutDesktop(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	b := LocalFiles()
	defer b.Close()
	if _, err := b.Apply(ctx, FileAction{Kind: "mkdir", Directory: dir, Name: "../escape"}); err == nil {
		t.Fatal("accepted a parent path")
	}
	folder, err := b.Apply(ctx, FileAction{Kind: "mkdir", Directory: dir, Name: "folder"})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(folder, "file.txt")
	if err := os.WriteFile(file, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	inspected, err := InspectLocalFiles(ctx, []string{file})
	if err != nil || len(inspected) != 1 || inspected[0].Size != 4 {
		t.Fatalf("inspect: %v, %v", inspected, err)
	}
	location, items, err := b.List(ctx, dir, false)
	if err != nil || location != dir || len(items) != 1 || !items[0].Directory || items[0].Path != folder {
		t.Fatalf("list: %v, %v, %v", location, items, err)
	}
	if _, err := b.Apply(ctx, FileAction{Kind: "delete", Directory: dir, Selected: append(items, inspected...)}); err == nil {
		t.Fatal("accepted a selection from another directory")
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal("stale selection partially deleted files")
	}
	other, err := b.Apply(ctx, FileAction{Kind: "mkdir", Directory: dir, Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Apply(ctx, FileAction{Kind: "rename", Directory: dir, Name: "other", Selected: items}); err == nil {
		t.Fatal("overwrote an existing folder")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
	renamed, err := b.Apply(ctx, FileAction{Kind: "rename", Directory: dir, Name: "renamed", Selected: items})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(renamed, "file.txt")); err != nil {
		t.Fatal(err)
	}
	_, items, err = b.List(ctx, dir, false)
	if err != nil || len(items) != 2 {
		t.Fatalf("after rename: %v, %v", items, err)
	}
	if _, err = b.Apply(ctx, FileAction{Kind: "delete", Directory: dir, Selected: items}); err != nil {
		t.Fatal(err)
	}
	if _, left, err := b.List(ctx, dir, false); err != nil || len(left) != 0 {
		t.Fatalf("after delete: %v, %v", left, err)
	}
}

func TestDrivesFromBitmask(t *testing.T) {
	mask := uint32(1<<2 | 1<<3 | 1<<25) // C, D, Z
	got := drivesFromBitmask(mask)
	want := []string{`C:\`, `D:\`, `Z:\`}
	if len(got) != len(want) {
		t.Fatalf("drivesFromBitmask len = %d, want %d (%+v)", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].Path != w || got[i].Name != w || !got[i].Directory {
			t.Fatalf("drive[%d] = %+v, want dir %q", i, got[i], w)
		}
	}
}
