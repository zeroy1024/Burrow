package filesview

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/internal/service/transfer"
)

func TestTransferCompletionPreservesPendingNavigation(t *testing.T) {
	v := New(Deps{})
	defer v.Close()
	pane := newFilePane(false)
	pane.path, pane.loading = "/old", true
	run := &fileRuntime{ctx: t.Context(), cancel: func() {}, listing: true, sequence: 1,
		navigation: fileNavigation{path: "/new", historyIndex: -1}}
	v.sessions = []*fileSession{{restoreID: "view", local: pane, remote: newFilePane(true), localRuntime: run}}
	v.OnTransferComplete(transfer.TaskSnapshot{Owner: transfer.OwnerDesktop, ViewID: "view", SourceRemote: true, TargetPath: "/old"})
	if run.navigation.path != "/new" || run.sequence != 1 {
		t.Errorf("in-flight navigation overwritten by transfer refresh: path=%q revision=%d", run.navigation.path, run.sequence)
	}
}

type blockedLinkListing struct {
	*fakeFileClient
	reading, release chan struct{}
	once             sync.Once
}

func (f *blockedLinkListing) List(ctx context.Context, location string, follow bool) (string, []app.FileItem, error) {
	if follow && location == "/home/alias" {
		location = "/home/actual"
	}
	entries, err := f.fakeFileClient.ReadDir(ctx, location)
	f.once.Do(func() {
		close(f.reading)
		select {
		case <-f.release:
		case <-ctx.Done():
		}
	})
	items := make([]app.FileItem, len(entries))
	for i, entry := range entries {
		items[i] = app.FileItem{Path: app.JoinFilePath(true, location, entry.Name), Entry: entry}
	}
	return location, items, err
}
func (f *blockedLinkListing) Apply(context.Context, app.FileAction) (string, error) {
	panic("unexpected file operation")
}

type pendingFileLink struct {
	fileBrowser
	release chan struct{}
}

func (c *pendingFileLink) List(ctx context.Context, _ string, _ bool) (string, []app.FileItem, error) {
	select {
	case <-c.release:
		return "", nil, app.ErrNotDirectory
	case <-ctx.Done():
		return "", nil, ctx.Err()
	}
}

func TestLateLinkPreviewRespectsCurrentTabAndDialog(t *testing.T) {
	for _, action := range []string{"switch", "rename", "close", "preview"} {
		t.Run(action, func(t *testing.T) {
			v := New(Deps{})
			defer v.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client := &pendingFileLink{release: make(chan struct{})}
			run := &fileRuntime{ctx: ctx, cancel: cancel, client: client}
			pane := newFilePane(true)
			session := &fileSession{local: newFilePane(false), remote: pane, runtime: run, state: connConnected}
			v.sessions = []*fileSession{session, {local: newFilePane(false), remote: newFilePane(true)}}
			link := fileEntry{path: "/home/link", symlink: true}
			v.queueDirectory(session, pane, fileNavigation{path: link.path, historyIndex: -1, link: &link})
			switch action {
			case "switch":
				v.SelectTab(1)
			case "rename":
				v.setDialog(&fileActionDialog{session: session, pane: pane, kind: "rename", name: "draft"})
			case "close":
				v.closeRequest = session
			}
			before := v.dialog
			close(client.release)
			v.workers().Wait()
			if pane.loading || run.listing {
				t.Fatal("link request did not finish")
			}
			if action == "preview" {
				if v.dialog == nil || v.dialog.kind != "preview" || v.dialog.preview.path != link.path {
					t.Fatal("missing active link preview")
				}
			} else if v.dialog != before {
				t.Fatal("a late preview took over the active workspace")
			}
		})
	}
}

func TestTransferCompletionRefreshesResolvedLinkDirectory(t *testing.T) {
	v := New(Deps{})
	defer v.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client := &blockedLinkListing{fakeFileClient: newFakeFileClient("/home"), reading: make(chan struct{}), release: make(chan struct{})}
	pane := newFilePane(true)
	pane.path = "/home/old"
	run := &fileRuntime{ctx: ctx, cancel: cancel, client: client}
	session := &fileSession{restoreID: "view", local: newFilePane(false), remote: pane, runtime: run, state: connConnected}
	v.sessions = []*fileSession{session}
	v.queueDirectory(session, pane, fileNavigation{
		path: "/home/alias", historyIndex: -1, link: &fileEntry{path: "/home/alias", symlink: true},
	})
	select {
	case <-client.reading:
	case <-ctx.Done():
		t.Fatal("link listing did not start")
	}
	client.mu.Lock()
	client.dirs["/home/actual"] = []fileclient.Entry{{Name: "uploaded.txt"}}
	client.mu.Unlock()
	v.OnTransferComplete(transfer.TaskSnapshot{
		Owner: transfer.OwnerDesktop, ViewID: "view", Session: v.transferSessionSpec(session), TargetPath: "/home/actual",
	})
	close(client.release)
	v.workers().Wait()
	if want := []string{"/home/actual", "/home/actual"}; !slices.Equal(client.readDir, want) {
		t.Fatalf("directory reads = %v, want %v", client.readDir, want)
	}
	if pane.path != "/home/actual" {
		t.Fatalf("navigation destination = %q", pane.path)
	}
}
