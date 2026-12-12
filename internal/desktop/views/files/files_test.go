package filesview

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
)

type stubShell struct {
	uiMu        sync.Mutex
	mu          sync.Mutex
	section     host.Section
	toasts      []host.Toast
	invalidates int
}

func (s *stubShell) onUI(fn func()) {
	s.uiMu.Lock()
	defer s.uiMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *stubShell) Invalidate() {
	s.mu.Lock()
	s.invalidates++
	s.mu.Unlock()
}

func (s *stubShell) RunOnUI(fn func()) {
	s.onUI(fn)
}

func (s *stubShell) ShowToast(toast host.Toast) {
	s.mu.Lock()
	s.toasts = append(s.toasts, toast)
	s.mu.Unlock()
}

func (s *stubShell) snapshotToasts() []host.Toast {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.toasts)
}

func (s *stubShell) OpenHostSession(string)    {}
func (s *stubShell) OpenFileSession(string)    {}
func (s *stubShell) RevealAgentSession(string) {}
func (s *stubShell) SwitchSection(sec host.Section) {
	s.mu.Lock()
	s.section = sec
	s.mu.Unlock()
}
func (s *stubShell) CurrentSection() host.Section {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.section
}
func (s *stubShell) RequestQuit()       {}
func (s *stubShell) AnyModalOpen() bool { return false }

type stubDialogs struct {
	openFilesPaths []string
	openFilesErr   error
}

func (d *stubDialogs) OpenFile(host.OpenFileOptions) (string, error) { return "", nil }
func (d *stubDialogs) OpenFiles(host.OpenFileOptions) ([]string, error) {
	return slices.Clone(d.openFilesPaths), d.openFilesErr
}
func (d *stubDialogs) OpenDirectory(host.OpenFileOptions) (string, error) { return "", nil }
func (d *stubDialogs) SaveFile(host.SaveFileOptions) (string, error)      { return "", nil }
func (d *stubDialogs) OpenFileAsync(_ context.Context, _ host.OpenFileOptions, done func(string, error)) {
	if done != nil {
		done("", nil)
	}
}
func (d *stubDialogs) OpenFilesAsync(_ context.Context, _ host.OpenFileOptions, done func([]string, error)) {
	if done != nil {
		done(slices.Clone(d.openFilesPaths), d.openFilesErr)
	}
}
func (d *stubDialogs) OpenDirectoryAsync(_ context.Context, _ host.OpenFileOptions, done func(string, error)) {
	if done != nil {
		done("", nil)
	}
}
func (d *stubDialogs) SaveFileAsync(_ context.Context, _ host.SaveFileOptions, done func(string, error)) {
	if done != nil {
		done("", nil)
	}
}

type fakeFileClient struct {
	mu      sync.Mutex
	initial string
	stats   map[string]fileclient.Entry
	dirs    map[string][]fileclient.Entry
	removed []string
	readDir []string
	done    chan struct{}
}

func newFakeFileClient(initial string) *fakeFileClient {
	return &fakeFileClient{
		initial: initial,
		stats:   map[string]fileclient.Entry{},
		dirs:    map[string][]fileclient.Entry{},
		done:    make(chan struct{}),
	}
}

func (f *fakeFileClient) InitialPath(context.Context) (string, error) { return f.initial, nil }
func (f *fakeFileClient) ReadDir(_ context.Context, loc string) ([]fileclient.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readDir = append(f.readDir, loc)
	return slices.Clone(f.dirs[loc]), nil
}
func (f *fakeFileClient) Stat(_ context.Context, loc string) (fileclient.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.stats[loc]
	if !ok {
		return fileclient.Entry{}, os.ErrNotExist
	}
	return entry, nil
}
func (f *fakeFileClient) OpenRead(context.Context, string, int64) (io.ReadCloser, error) {
	return nil, errors.New("not implemented")
}
func (f *fakeFileClient) OpenWrite(context.Context, string, int64, bool) (io.WriteCloser, error) {
	return nil, errors.New("not implemented")
}
func (f *fakeFileClient) Mkdir(context.Context, string) error { return nil }
func (f *fakeFileClient) Rename(context.Context, string, string, ...fileclient.RenameOptions) error {
	return nil
}
func (f *fakeFileClient) Remove(_ context.Context, loc string, _ bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, loc)
	return nil
}
func (f *fakeFileClient) Done() <-chan struct{} { return f.done }
func (f *fakeFileClient) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	select {
	case <-f.done:
	default:
		close(f.done)
	}
	return nil
}

func newBootedTestApp(t *testing.T, caps coreapp.Capabilities) *coreapp.App {
	t.Helper()
	if caps.DataDir == "" {
		caps.DataDir = t.TempDir()
	}
	a := coreapp.New(caps, coreapp.DesktopProfile())
	if err := a.Boot(context.Background()); err != nil {
		t.Fatalf("Boot failed: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// Migrated from internal/desktop/ftp_files_test.go.
func TestFilePaneSelectionUsesDisplayedEntries(t *testing.T) {
	pane := newFilePane(true)
	pane.path, pane.query = "/fixture", ".TXT"
	pane.table.Sort = ui.SortOrder{Column: "name", Descending: true}
	pane.directories[pane.path] = []fileEntry{
		{name: "alpha.txt", path: "/fixture/alpha.txt"},
		{name: "hidden.log", path: "/fixture/hidden.log"},
		{name: "bravo.TXT", path: "/fixture/bravo.TXT"},
		{name: "unselected.txt", path: "/fixture/unselected.txt"},
	}
	for _, name := range []string{"alpha.txt", "hidden.log", "bravo.TXT"} {
		pane.table.Selection.Add("/fixture/" + name)
	}
	selected := pane.selectionFromEntries(pane.entries())
	want := []fileEntry{pane.directories[pane.path][2], pane.directories[pane.path][0]}
	if !slices.Equal(selected, want) {
		t.Fatalf("displayed selection = %v, want %v", selected, want)
	}
}

// Migrated from internal/desktop/ftp_files_test.go.
func TestFilePaneRowCacheIsolatedFromEntriesMutation(t *testing.T) {
	pane := newFilePane(false)
	pane.path = "/fixture"
	pane.directories[pane.path] = []fileEntry{
		{name: "alpha.txt", path: "/fixture/alpha.txt", size: 10},
		{name: "bravo.txt", path: "/fixture/bravo.txt", size: 20},
		{name: "charlie.txt", path: "/fixture/charlie.txt", size: 30},
	}
	oldEntries := pane.entries()
	snapshot := pane.rowCacheFor(oldEntries, "en-US")

	// Shrink the live directory and rebuild pane.entries(), as happens on refresh
	// while a translucent Exit ghost copy still holds the previous snapshot.
	pane.directories[pane.path] = []fileEntry{
		{name: "only.txt", path: "/fixture/only.txt", size: 1},
	}
	newEntries := pane.entries()
	if len(newEntries) != 1 {
		t.Fatalf("new entries len = %d, want 1", len(newEntries))
	}
	_, vals := snapshot.get(2)
	if len(vals) == 0 || vals[0] != "charlie.txt" {
		t.Fatalf("snapshot row 2 = %v, want charlie.txt", vals)
	}
}

func TestFileBreadcrumbSegments(t *testing.T) {
	remote := fileBreadcrumbSegments(true, "prod-sftp", "/var/log/nginx")
	wantRemote := []uikit.PathSegment{
		{Label: "prod-sftp", Target: "/"},
		{Label: "var", Target: "/var"},
		{Label: "log", Target: "/var/log"},
		{Label: "nginx", Target: "/var/log/nginx"},
	}
	if !slices.Equal(remote, wantRemote) {
		t.Fatalf("remote segments = %+v, want %+v", remote, wantRemote)
	}

	volume := filepath.VolumeName(t.TempDir())
	localRoot := volume + string(filepath.Separator)
	localPath := filepath.Join(localRoot, "tmp", "demo")
	local := fileBreadcrumbSegments(false, "local", localPath)
	wantLocal := []uikit.PathSegment{
		{Label: "tmp", Target: filepath.Join(localRoot, "tmp")},
		{Label: "demo", Target: localPath},
	}
	if volume != "" {
		wantLocal = append([]uikit.PathSegment{{Label: localRoot, Target: localRoot}}, wantLocal...)
	}
	if !slices.Equal(local, wantLocal) {
		t.Fatalf("local segments = %+v, want %+v", local, wantLocal)
	}

	emptyLocal := fileBreadcrumbSegments(false, "local", localRoot)
	if len(emptyLocal) != 1 || emptyLocal[0].Target != localRoot {
		t.Fatalf("root local segments = %+v, want single root segment", emptyLocal)
	}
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

func TestFileActionNameError(t *testing.T) {
	pane := newFilePane(true)
	pane.path = "/srv"
	pane.directories["/srv"] = []fileEntry{
		{name: "existing.txt", path: "/srv/existing.txt"},
		{name: "other.txt", path: "/srv/other.txt"},
	}
	for _, invalid := range []string{"", "   ", ".", "..", "a/b", "bad\x00name"} {
		if msg := fileActionNameError(&fileActionDialog{pane: pane, kind: "mkdir", name: invalid}); msg == "" {
			t.Errorf("expected invalid name error for %q", invalid)
		}
	}
	if msg := fileActionNameError(&fileActionDialog{pane: pane, kind: "mkdir", name: "existing.txt"}); msg == "" {
		t.Fatalf("expected duplicate error for existing mkdir target")
	}
	if msg := fileActionNameError(&fileActionDialog{pane: pane, kind: "rename", name: "existing.txt", original: "existing.txt"}); msg != "" {
		t.Fatalf("expected keeping same name on rename to succeed, got %q", msg)
	}
	if msg := fileActionNameError(&fileActionDialog{pane: pane, kind: "rename", name: "other.txt", original: "existing.txt"}); msg == "" {
		t.Fatalf("expected duplicate error when renaming onto another entry")
	}
	if msg := fileActionNameError(&fileActionDialog{pane: pane, kind: "delete", name: ""}); msg != "" {
		t.Fatalf("expected empty error for delete dialog, got %q", msg)
	}
}

func TestRemoveFileTreeDoesNotTraverseSymlinks(t *testing.T) {
	client := newFakeFileClient("/")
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
	bad := newFakeFileClient("/")
	bad.stats["/bad"] = fileclient.Entry{Name: "bad", Directory: true}
	bad.dirs["/bad"] = []fileclient.Entry{{Name: ".."}}
	if err := removeFileTree(context.Background(), bad, "/bad", 0); err == nil {
		t.Fatalf("expected error on invalid '..' entry from server")
	}
}

func TestActiveModalCoversAllFileModals(t *testing.T) {
	shell := &stubShell{section: host.SectionFiles}
	v := New(Deps{Host: shell})
	defer v.Close()

	if got := v.ActiveModal(); got != "" {
		t.Fatalf("initial ActiveModal = %q, want empty", got)
	}

	v.setDialog(&fileActionDialog{kind: "mkdir"})
	if got := v.ActiveModal(); got != "file-dialog" {
		t.Fatalf("dialog ActiveModal = %q, want file-dialog", got)
	}
	v.setDialog(nil)

	v.conflictMu.Lock()
	v.activeConflict = &fileConflict{}
	v.conflictMu.Unlock()
	if got := v.ActiveModal(); got != "file-conflict" {
		t.Fatalf("conflict ActiveModal = %q, want file-conflict", got)
	}
	v.conflictMu.Lock()
	v.activeConflict = nil
	v.conflictMu.Unlock()

	v.closeRequest = &fileSession{}
	if got := v.ActiveModal(); got != "close-file-tab" {
		t.Fatalf("closeRequest ActiveModal = %q, want close-file-tab", got)
	}
	v.closeRequest = nil
	if got := v.ActiveModal(); got != "" {
		t.Fatalf("cleared ActiveModal = %q, want empty", got)
	}
}

func TestRestoredUploadMatchesOnlyOriginalTabAndEndpoint(t *testing.T) {
	view := &fileSession{
		restoreID: "tab", connection: &fileConnectionGroup{id: "files:1"},
		endpoint: profile.Endpoint{Protocol: "sftp", Host: "example.invalid", User: "test"},
	}
	spec := svctransfer.SessionSpec{ConnectionID: "restored:2", RestoreID: "tab", Endpoint: view.endpoint}
	if !sameTransferViewSpec(view, spec) {
		t.Fatal("restored transfer did not match its original tab")
	}
	spec.RestoreID = "other"
	if sameTransferViewSpec(view, spec) {
		t.Fatal("matched another tab on the same endpoint")
	}
	spec.RestoreID = "tab"
	spec.Endpoint.PasswordRevision = "new"
	if sameTransferViewSpec(view, spec) {
		t.Fatal("matched a changed credential")
	}
}

func TestRecoverPendingConflictAndPauseOnViewClose(t *testing.T) {
	dir := t.TempDir()
	client := newFakeFileClient("/remote")
	client.stats["/remote/a"] = fileclient.Entry{Name: "a", Size: 3}
	ready := make(chan struct{})
	var v *View
	a := newBootedTestApp(t, coreapp.Capabilities{TransferOptions: &svctransfer.Options{
		OpenClient: func(ctx context.Context, _ svctransfer.SessionSpec) (fileclient.Client, error) {
			select {
			case <-ready:
				return client, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		ResolveConflict: func(ctx context.Context, req svctransfer.ConflictRequest) (svctransfer.ConflictDecision, error) {
			return v.ResolveConflict(ctx, req)
		},
	}})
	v = New(Deps{App: a, Host: &stubShell{section: host.SectionFiles}})
	defer v.Close()
	ep := profile.Endpoint{
		Config:   profile.Config{ID: "demo", Auth: "password", Files: &profile.FileOptions{Encoding: "UTF-8"}},
		Protocol: "sftp", Name: "demo", Host: "example.invalid", Port: 22, User: "test",
	}
	tab := v.newFileSession("demo", ep, false, nil, "")
	v.sessions = []*fileSession{tab}
	v.syncConflictViewState()
	source := filepath.Join(dir, "a")
	if err := os.WriteFile(source, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	svc := a.Transfer()
	task, err := svc.Enqueue(svctransfer.EnqueueRequest{
		Session: v.transferSessionSpec(tab), SourcePath: source, TargetPath: "/remote",
		Entry: fileclient.Entry{Name: "a", Size: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	// First close before the conflict arrives, then again with the prompt open.
	for i := range 2 {
		v.pushClosedTab(tab)
		v.closeSessionAt(0)
		if i == 0 {
			close(ready)
			waitCondition(t, func() bool {
				v.conflictMu.Lock()
				defer v.conflictMu.Unlock()
				return len(v.conflicts) == 1
			})
		}
		v.RecoverTransferTabs(svc.Snapshot().Tasks)
		if c := v.currentConflict(); c == nil || c.req.TaskID != task.ID {
			t.Fatalf("missing conflict on recovery #%d", i+1)
		}
	}
	v.Close()
	waitCondition(t, func() bool { return svc.ActiveCount() == 0 })
	if got, ok := svc.Task(task.ID); !ok || got.State != svctransfer.Paused {
		t.Fatalf("closing the view did not preserve the transfer: %+v", got)
	}
}

func TestResolveConflictDecisionBidirectionalCancelAndBatch(t *testing.T) {
	shell := &stubShell{section: host.SectionFiles}
	v := New(Deps{Host: shell})
	defer v.Close()

	s := v.newFileSession("", profile.Endpoint{Protocol: "sftp", Name: "srv", Host: "10.0.0.1", Port: 22, User: "root"}, true, nil, "")
	v.sessions = []*fileSession{s}
	v.active = 0
	v.syncConflictViewState()

	// 1. Resolve with Overwrite + ApplyAll.
	type res struct {
		dec svctransfer.ConflictDecision
		err error
	}
	ch1 := make(chan res, 1)
	go func() {
		dec, err := v.ResolveConflict(context.Background(), svctransfer.ConflictRequest{
			TaskID: 1, BatchID: 10, ViewID: s.restoreID, TargetDir: "/srv", Entry: fileclient.Entry{Name: "a.txt"},
		})
		ch1 <- res{dec, err}
	}()
	waitCondition(t, func() bool { return v.ActiveModal() == "file-conflict" })
	active := v.currentConflict()
	active.choice = int(svctransfer.ConflictOverwrite)
	active.applyAll = true
	v.resolveActiveConflict()
	got1 := <-ch1
	if got1.err != nil || got1.dec.Action != svctransfer.ConflictOverwrite || !got1.dec.ApplyAll {
		t.Fatalf("ResolveConflict overwrite = (%+v, %v), want Overwrite+ApplyAll", got1.dec, got1.err)
	}
	if v.ActiveModal() != "" {
		t.Fatalf("expected modal cleared after resolution, got %q", v.ActiveModal())
	}

	// 2. Bidirectional ctx cancellation unblocks caller and clears modal.
	ctx2, cancel2 := context.WithCancel(context.Background())
	ch2 := make(chan res, 1)
	go func() {
		dec, err := v.ResolveConflict(ctx2, svctransfer.ConflictRequest{
			TaskID: 2, BatchID: 20, ViewID: s.restoreID, TargetDir: "/srv", Entry: fileclient.Entry{Name: "b.txt"},
		})
		ch2 <- res{dec, err}
	}()
	waitCondition(t, func() bool { return v.ActiveModal() == "file-conflict" })
	cancel2()
	got2 := <-ch2
	if !errors.Is(got2.err, context.Canceled) {
		t.Fatalf("ResolveConflict canceled err = %v, want context.Canceled", got2.err)
	}
	waitCondition(t, func() bool { return v.ActiveModal() == "" })

	// 3. Batch cancellation unblocks sibling conflicts in the same batch.
	ch3a := make(chan res, 1)
	ch3b := make(chan res, 1)
	go func() {
		dec, err := v.ResolveConflict(context.Background(), svctransfer.ConflictRequest{
			TaskID: 3, BatchID: 30, ViewID: s.restoreID, Entry: fileclient.Entry{Name: "c1.txt"},
		})
		ch3a <- res{dec, err}
	}()
	waitCondition(t, func() bool { return v.ActiveModal() == "file-conflict" })
	go func() {
		dec, err := v.ResolveConflict(context.Background(), svctransfer.ConflictRequest{
			TaskID: 4, BatchID: 30, ViewID: s.restoreID, Entry: fileclient.Entry{Name: "c2.txt"},
		})
		ch3b <- res{dec, err}
	}()
	waitCondition(t, func() bool {
		v.conflictMu.Lock()
		defer v.conflictMu.Unlock()
		return len(v.conflicts) == 2
	})
	v.cancelActiveConflict()
	got3a, got3b := <-ch3a, <-ch3b
	if got3a.err != nil || got3a.dec.Action != svctransfer.ConflictCancel {
		t.Fatalf("batch conflict 1 = (%+v, %v), want ConflictCancel", got3a.dec, got3a.err)
	}
	if got3b.err != nil || got3b.dec.Action != svctransfer.ConflictCancel {
		t.Fatalf("batch conflict 2 = (%+v, %v), want ConflictCancel", got3b.dec, got3b.err)
	}

	// 4. Queued behind dialog promotes automatically once dialog closes.
	v.setDialog(&fileActionDialog{kind: "mkdir"})
	ch4 := make(chan res, 1)
	go func() {
		dec, err := v.ResolveConflict(context.Background(), svctransfer.ConflictRequest{
			TaskID: 5, BatchID: 40, ViewID: s.restoreID, Entry: fileclient.Entry{Name: "d.txt"},
		})
		ch4 <- res{dec, err}
	}()
	waitCondition(t, func() bool {
		v.conflictMu.Lock()
		defer v.conflictMu.Unlock()
		return len(v.conflicts) == 1
	})
	if v.ActiveModal() != "file-dialog" {
		t.Fatalf("expected file-dialog precedence, got %q", v.ActiveModal())
	}
	v.setDialog(nil)
	v.advanceConflicts()
	if v.ActiveModal() != "file-conflict" {
		t.Fatalf("expected conflict promoted after dialog closed, got %q", v.ActiveModal())
	}
	v.Close()
	got4 := <-ch4
	if got4.err != nil || got4.dec.Action != svctransfer.ConflictPause {
		t.Fatalf("Close conflict result = (%+v, %v), want ConflictPause", got4.dec, got4.err)
	}
}

func TestViewOpenHostWorkspaceSnapshotRestoreAndCloseByProfile(t *testing.T) {
	a := newBootedTestApp(t, coreapp.Capabilities{
		ConnOptions: &svcconn.Options{
			DialFTP: func(ctx context.Context, cfg fileclient.FTPConfig) (fileclient.Client, error) {
				return newFakeFileClient("/pub"), nil
			},
		},
	})
	group, err := a.Catalog().UpsertGroup(svccatalog.ScopeFiles, "", "Sites")
	if err != nil {
		t.Fatalf("UpsertGroup: %v", err)
	}
	ftpHost, err := a.Catalog().UpsertHost(svccatalog.HostRecord{
		Endpoint: profile.Endpoint{
			Protocol: "ftp",
			Name:     "files-ftp",
			Host:     "192.0.2.20",
			Port:     21,
			User:     "ftpuser",
			Config: profile.Config{
				Auth:  "anonymous",
				Files: &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "none", RemoteDir: "/pub"},
			},
		},
	}, group.ID)
	if err != nil {
		t.Fatalf("UpsertHost ftp: %v", err)
	}

	shell := &stubShell{section: host.SectionFiles}
	var activeViewsSeen map[string]bool
	var workspaceSaves int
	v := New(Deps{
		App:  a,
		Host: shell,
		OnActiveViewsChanged: func(views map[string]bool) {
			activeViewsSeen = views
		},
		SaveWorkspace: func() { workspaceSaves++ },
	})
	defer v.Close()

	var ws *workspace.Snapshot
	shell.onUI(func() {
		v.OpenHost(ftpHost.ID)
		if v.TabCount() != 1 {
			t.Fatalf("TabCount = %d, want 1", v.TabCount())
		}
		views := v.ActiveViewIDs()
		if len(views) != 1 || len(activeViewsSeen) != 1 {
			t.Fatalf("ActiveViewIDs = %v (cb=%v), want 1 entry", views, activeViewsSeen)
		}
		if workspaceSaves == 0 {
			t.Fatalf("expected SaveWorkspace callback on OpenHost")
		}
		if got := v.OpenTabCountForHost(ftpHost.ID); got != 1 {
			t.Fatalf("OpenTabCountForHost = %d, want 1", got)
		}

		// Build full workspace snapshot and verify domain validation passes.
		ws = &workspace.Snapshot{Version: 2, Section: workspace.Files, Tabs: []workspace.SavedTab{}, FileTabs: []workspace.FileTab{}}
		v.AppendWorkspaceSnapshot(ws, "")
	})
	if err := ws.Validate(map[string]bool{}); err != nil {
		t.Fatalf("workspace.Snapshot.Validate failed: %v", err)
	}
	if len(ws.FileTabs) != 1 || ws.FileTabs[0].Session.ProfileID != ftpHost.ID {
		t.Fatalf("FileTabs = %+v, want 1 tab for %q", ws.FileTabs, ftpHost.ID)
	}

	// Restore into a brand-new View and verify restoreID and paths are preserved.
	v2 := New(Deps{App: a, Host: shell})
	defer v2.Close()
	shell.onUI(func() {
		v2.RestoreWorkspace(ws)
		if v2.TabCount() != 1 {
			t.Fatalf("restored TabCount = %d, want 1", v2.TabCount())
		}
		if !v2.ActiveViewIDs()[ws.FileTabs[0].ID] {
			t.Fatalf("restored ActiveViewIDs = %v, missing %q", v2.ActiveViewIDs(), ws.FileTabs[0].ID)
		}

		// CloseByProfile closes matching tabs and purges closed history.
		v.CloseByProfile(ftpHost.ID)
		if v.TabCount() != 0 || len(v.ActiveViewIDs()) != 0 {
			t.Fatalf("expected 0 tabs after CloseByProfile, got count=%d views=%v", v.TabCount(), v.ActiveViewIDs())
		}
		if v.HasClosedTabs() {
			t.Fatalf("expected closed tab history purged for deleted profile")
		}
	})
}

func TestOpenEndpointForwardsTempPasswordAndStaysTemporary(t *testing.T) {
	var seenPassword string
	var mu sync.Mutex
	a := newBootedTestApp(t, coreapp.Capabilities{
		ConnOptions: &svcconn.Options{
			DialFTP: func(ctx context.Context, cfg fileclient.FTPConfig) (fileclient.Client, error) {
				mu.Lock()
				seenPassword = cfg.Password
				mu.Unlock()
				return newFakeFileClient("/"), nil
			},
		},
	})
	shell := &stubShell{section: host.SectionFiles}
	v := New(Deps{App: a, Host: shell})
	defer v.Close()

	shell.onUI(func() {
		v.OpenEndpoint(profile.Endpoint{
			Protocol: "ftp",
			Name:     "adhoc-ftp",
			Host:     "192.0.2.30",
			Port:     21,
			User:     "anon",
			Config: profile.Config{
				Auth:  "password",
				Files: &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "none"},
			},
		}, "s3cr3t-temp")
	})

	waitCondition(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return seenPassword == "s3cr3t-temp"
	})
	var snap WorkspaceState
	shell.onUI(func() {
		snap = v.WorkspaceSnapshot()
	})
	if len(snap.FileTabs) != 1 || !snap.FileTabs[0].Session.Temporary || snap.FileTabs[0].Session.ProfileID != "" {
		t.Fatalf("OpenEndpoint snapshot = %+v, want Temporary=true with empty ProfileID", snap.FileTabs)
	}
}

func TestClearTransientGesturesFlushesDragCallbacks(t *testing.T) {
	v := New(Deps{})
	defer v.Close()

	var flushedDir, flushedDisc, flushedCancel bool
	v.drag = &fileDrag{
		publishDirectory:  func() { flushedDir = true },
		publishDisconnect: func() { flushedDisc = true },
	}
	if !v.DeferDragAction(func() { flushedCancel = true }) {
		t.Fatalf("expected DeferDragAction to return true while drag active")
	}
	v.ClearTransientGestures()
	if !flushedDir || !flushedDisc || !flushedCancel || v.drag != nil {
		t.Fatalf("ClearTransientGestures did not flush callbacks: dir=%v disc=%v cancel=%v drag=%v", flushedDir, flushedDisc, flushedCancel, v.drag)
	}
}

func TestTransferDockFilterSummaryAndFormatting(t *testing.T) {
	tasks := []svctransfer.TaskSnapshot{
		{ID: 1, State: svctransfer.Queued, Total: 100},
		{ID: 2, State: svctransfer.Running, Transferred: 50, Total: 200, Speed: 25},
		{ID: 3, State: svctransfer.Paused, Transferred: 30, Total: 100},
		{ID: 4, State: svctransfer.Done, Transferred: 500, Total: 500},
		{ID: 5, State: svctransfer.Failed, Transferred: 10, Total: 100},
	}
	sum := summarizeTaskSnapshots(tasks)
	if sum.Queued != 1 || sum.Running != 1 || sum.Paused != 1 || sum.Done != 1 || sum.Speed != 25 || sum.Bytes != 80 || sum.Total != 400 {
		t.Fatalf("summarizeTaskSnapshots = %+v", sum)
	}
	if got := len(filteredTransfers(tasks, 0)); got != 5 {
		t.Fatalf("filter all = %d, want 5", got)
	}
	if got := len(filteredTransfers(tasks, 1)); got != 3 {
		t.Fatalf("filter in-progress = %d, want 3", got)
	}
	if got := len(filteredTransfers(tasks, 2)); got != 1 {
		t.Fatalf("filter completed = %d, want 1", got)
	}
	if frac := transferFraction(tasks[3]); frac != 1 {
		t.Fatalf("done fraction = %v, want 1", frac)
	}
	if frac := transferFraction(tasks[1]); frac != 0.25 {
		t.Fatalf("running fraction = %v, want 0.25", frac)
	}
	if got := transferBytes(1536); got != "1.5 KB" {
		t.Fatalf("transferBytes(1536) = %q, want 1.5 KB", got)
	}
}

func TestErrorsRouteToHostShowToastAndPrefsPersist(t *testing.T) {
	shell := &stubShell{section: host.SectionFiles}
	dialogs := &stubDialogs{openFilesErr: errors.New("picker boom")}
	var savedPrefs []svccatalog.FilePrefs
	dirtyCalls := 0
	v := New(Deps{
		Host:    shell,
		Dialogs: dialogs,
		SaveFilePrefs: func(p svccatalog.FilePrefs) {
			savedPrefs = append(savedPrefs, p)
		},
		OnDirty: func() { dirtyCalls++ },
	})
	defer v.Close()

	// 1. ToggleLocalPane updates prefs and invokes SaveFilePrefs + OnDirty.
	v.ToggleLocalPane()
	if len(savedPrefs) != 1 || !savedPrefs[0].LocalPaneOpen {
		t.Fatalf("savedPrefs = %+v, want LocalPaneOpen=true", savedPrefs)
	}
	if dirtyCalls == 0 {
		t.Fatalf("expected OnDirty called on preference update")
	}

	// 2. Dialog error routes to Host.ShowToast (no local notice field).
	s := v.newFileSession("", profile.Endpoint{Protocol: "sftp", Name: "srv", Host: "10.0.0.1", Port: 22, User: "u"}, true, nil, "")
	v.sessions = []*fileSession{s}
	v.chooseUpload(s)
	toasts := shell.snapshotToasts()
	if len(toasts) == 0 || toasts[0].Tone != uikit.ToneDanger {
		t.Fatalf("expected danger toast via Host.ShowToast, got %+v", toasts)
	}

	// 3. Invalid local file path stat error routes to Host.ShowToast.
	v.uploadLocalPaths(s, []string{filepath.Join(t.TempDir(), "does-not-exist")}, "/remote")
	waitCondition(t, func() bool {
		toasts = shell.snapshotToasts()
		return len(toasts) >= 2 && toasts[1].Tone == uikit.ToneDanger
	})
}

func TestLocalFilePaneReadDirectoryAndFileActions(t *testing.T) {
	dir := t.TempDir()
	shell := &stubShell{section: host.SectionFiles}
	v := New(Deps{Host: shell})
	defer v.Close()

	var s *fileSession
	shell.onUI(func() {
		s = v.newFileSession("", profile.Endpoint{Protocol: "sftp", Name: "local-test", Host: "10.0.0.1", Port: 22, User: "u"}, true, nil, "")
		s.local.path = dir
		v.sessions = []*fileSession{s}
		v.ensureLocalFiles(s)
	})

	waitCondition(t, func() bool {
		var ready bool
		shell.onUI(func() {
			ready = !s.local.loading && s.local.path == dir
		})
		return ready
	})

	// Create a folder via applyFileAction("mkdir").
	var mkdirDlg *fileActionDialog
	shell.onUI(func() {
		mkdirDlg = &fileActionDialog{session: s, pane: s.local, kind: "mkdir", name: "alpha"}
		v.setDialog(mkdirDlg)
		v.applyFileAction(mkdirDlg)
	})
	waitCondition(t, func() bool {
		var done bool
		shell.onUI(func() {
			_, err := os.Stat(filepath.Join(dir, "alpha"))
			done = err == nil && !mkdirDlg.busy && !s.local.loading
		})
		return done
	})

	// Rename folder alpha -> beta via applyFileAction("rename").
	var renameDlg *fileActionDialog
	shell.onUI(func() {
		renameDlg = &fileActionDialog{session: s, pane: s.local, kind: "rename", name: "beta", original: "alpha"}
		v.setDialog(renameDlg)
		v.applyFileAction(renameDlg)
	})
	waitCondition(t, func() bool {
		var done bool
		shell.onUI(func() {
			_, err := os.Stat(filepath.Join(dir, "beta"))
			done = err == nil && !renameDlg.busy && !s.local.loading
		})
		return done
	})

	// Delete folder beta via applyFileAction("delete").
	var delDlg *fileActionDialog
	shell.onUI(func() {
		s.local.table.Select(filepath.Join(dir, "beta"))
		delDlg = &fileActionDialog{session: s, pane: s.local, kind: "delete"}
		v.setDialog(delDlg)
		v.applyFileAction(delDlg)
	})
	waitCondition(t, func() bool {
		var done bool
		shell.onUI(func() {
			_, err := os.Stat(filepath.Join(dir, "beta"))
			done = errors.Is(err, os.ErrNotExist) && !delDlg.busy && !s.local.loading
		})
		return done
	})
}

func TestLocalFilePaneFollowsTransferDockResizeWithoutLag(t *testing.T) {
	v := New(Deps{
		ThemeEnv:     func() host.ThemeEnv { return host.ThemeEnv{ReduceMotion: "off"} },
		FormatLocale: func() string { return "en-US" },
	})
	defer v.Close()
	v.localOpen = true
	v.transfers.collapsed = false
	v.transfers.dockHeight = 140

	s := v.newFileSession("", profile.Endpoint{Protocol: "sftp", Name: "srv", Host: "10.0.0.1", Port: 22, User: "u"}, true, nil, "")
	s.state = connConnected
	v.sessions = []*fileSession{s}

	var localBounds, remoteBounds ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		root := ui.Column(c).Fill()
		root.Children(func() { v.Render(c) })
		root.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			localBounds = s.local.focus.Bounds(c)
			remoteBounds = s.remote.focus.Bounds(c)
		})
	}, 1000, 680)
	// Settle initial local-open spring.
	for range 40 {
		tt.Advance(16 * time.Millisecond)
	}
	if localBounds.H <= 0 || localBounds.H != remoteBounds.H {
		t.Fatalf("initial heights mismatch: local=%v remote=%v", localBounds, remoteBounds)
	}
	beforeH := remoteBounds.H

	// Resize transfer dock upward: both panes must track immediately without a size transition.
	v.transfers.dockHeight = 260
	tt.Frame()
	tt.Advance(16 * time.Millisecond)
	if remoteBounds.H >= beforeH {
		t.Fatalf("remote pane did not shrink after transfer dock resize: before=%.1f after=%.1f", beforeH, remoteBounds.H)
	}
	if localBounds.H != remoteBounds.H {
		t.Fatalf("local pane lagged behind transfer dock resize: local=%.1f remote=%.1f", localBounds.H, remoteBounds.H)
	}
}

func waitCondition(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition did not become true before deadline")
}
