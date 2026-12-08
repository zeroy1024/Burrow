package filesview

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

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

func (f *blockedLinkListing) ResolveDirectory(context.Context, string) (string, error) {
	return "/home/actual", nil
}

func (f *blockedLinkListing) ReadDir(ctx context.Context, loc string) ([]fileclient.Entry, error) {
	entries, err := f.fakeFileClient.ReadDir(ctx, loc)
	f.once.Do(func() {
		close(f.reading)
		select {
		case <-f.release:
		case <-ctx.Done():
		}
	})
	return entries, err
}

func TestTransferCompletionRefreshesResolvedLinkDirectory(t *testing.T) {
	v := New(Deps{})
	defer v.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client := &blockedLinkListing{fakeFileClient: newFakeFileClient("/home"), reading: make(chan struct{}), release: make(chan struct{})}
	pane := newFilePane(true)
	pane.path = "/home/old"
	run := &fileRuntime{ctx: ctx, cancel: cancel, client: client, initial: "/home"}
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
