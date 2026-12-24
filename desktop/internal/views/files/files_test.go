package filesview

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/testkit"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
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
	stats   map[string]coreapp.FileEntry
	dirs    map[string][]coreapp.FileEntry
	removed []string
	readDir []string
	done    chan struct{}
}

func newFakeFileClient(initial string) *fakeFileClient {
	return &fakeFileClient{
		initial: initial,
		stats:   map[string]coreapp.FileEntry{},
		dirs:    map[string][]coreapp.FileEntry{},
		done:    make(chan struct{}),
	}
}

func (f *fakeFileClient) InitialPath(context.Context) (string, error) { return f.initial, nil }
func (f *fakeFileClient) ReadDir(_ context.Context, loc string) ([]coreapp.FileEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readDir = append(f.readDir, loc)
	return slices.Clone(f.dirs[loc]), nil
}
func (f *fakeFileClient) Stat(_ context.Context, loc string) (coreapp.FileEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.stats[loc]
	if !ok {
		return coreapp.FileEntry{}, os.ErrNotExist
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
func (f *fakeFileClient) Rename(context.Context, string, string, ...testkit.RenameOptions) error {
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
	selected := pane.selectionFromEntries(pane.entries(false))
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
	oldEntries := pane.entries(false)
	snapshot := pane.rowCacheFor(oldEntries, "en-US")

	// Shrink the live directory and rebuild pane.entries(false), as happens on refresh
	// while a translucent Exit ghost copy still holds the previous snapshot.
	pane.directories[pane.path] = []fileEntry{
		{name: "only.txt", path: "/fixture/only.txt", size: 1},
	}
	newEntries := pane.entries(false)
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
		wantLocal = append([]uikit.PathSegment{
			{Label: locales.T("messageThisComputer"), Target: coreapp.LocalDrivesPath},
			{Label: localRoot, Target: localRoot},
		}, wantLocal...)
	}
	if !slices.Equal(local, wantLocal) {
		t.Fatalf("local segments = %+v, want %+v", local, wantLocal)
	}

	emptyLocal := fileBreadcrumbSegments(false, "local", localRoot)
	wantEmptyLen := 1
	if volume != "" {
		wantEmptyLen = 2
	}
	if len(emptyLocal) != wantEmptyLen || emptyLocal[len(emptyLocal)-1].Target != localRoot {
		t.Fatalf("root local segments = %+v, want %d segments ending at %q", emptyLocal, wantEmptyLen, localRoot)
	}
}

func TestWindowsDriveBreadcrumbsAndTitleBarRightClearance(t *testing.T) {
	computer := "This Computer"
	winPath := localBreadcrumbSegments(`C:\Users\alice`, `\`, `C:`, computer)
	wantWin := []uikit.PathSegment{
		{Label: computer, Target: coreapp.LocalDrivesPath},
		{Label: `C:\`, Target: `C:\`},
		{Label: "Users", Target: `C:\Users`},
		{Label: "alice", Target: `C:\Users\alice`},
	}
	if !slices.Equal(winPath, wantWin) {
		t.Fatalf("windows breadcrumbs = %+v, want %+v", winPath, wantWin)
	}
	drivesRoot := localBreadcrumbSegments(coreapp.LocalDrivesPath, `\`, "", computer)
	wantDrives := []uikit.PathSegment{{Label: computer, Target: coreapp.LocalDrivesPath}}
	if !slices.Equal(drivesRoot, wantDrives) {
		t.Fatalf("drives root breadcrumbs = %+v, want %+v", drivesRoot, wantDrives)
	}

	localPane := newFilePane(false)
	if fileWritable(localPane, coreapp.LocalDrivesPath) {
		t.Fatal("LocalDrivesPath must not be writable")
	}
	if !fileWritable(localPane, `D:\`) {
		t.Fatal(`D:\ should be writable`)
	}
	_, vals := fileTableRowData(fileEntry{name: `D:\`, path: `D:\`, dir: true}, "en-US")
	if len(vals) < 3 || vals[2] != "—" {
		t.Fatalf("drive row modified column = %v, want em-dash for zero time", vals)
	}

	v := New(Deps{})
	defer v.Close()
	for i := range 8 {
		v.sessions = append(v.sessions, &fileSession{
			id:       i + 1,
			endpoint: profile.Endpoint{Name: "long-file-server-name", Host: "10.0.0.1", User: "root", Protocol: "sftp"},
			remote:   newFilePane(true),
			local:    newFilePane(false),
		})
	}
	var addBtnBounds ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.RenderTitleBar(c, TitleBarOptions{
			BuildAdd: func(c *ui.Context) {
				btn := uikit.IconButton(c, uikit.IconSVG(uikit.IconPlus), uikit.IconButtonProps{
					Key: "test-add", Label: "Add file session", Variant: uikit.IconOnWindow,
				})
				addBtnBounds = btn.Bounds()
			},
		})
	}, 720, 120)
	tt.SetTitleBar(ui.TitleBar{Right: 138, Height: 38})
	tt.Frame()
	tt.Frame()
	if addBtnBounds.W == 0 {
		t.Fatal("add button was not laid out")
	}
	if maxRight := float32(720 - 138); addBtnBounds.X+addBtnBounds.W > maxRight {
		t.Fatalf("add button right edge = %.1f overlaps system window buttons starting at %.1f", addBtnBounds.X+addBtnBounds.W, maxRight)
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

func TestActiveModalCoversAllFileModals(t *testing.T) {
	shell := &stubShell{section: host.SectionFiles}
	queue := coreapp.NewConflictQueue(nil)
	v := New(Deps{Host: shell, Conflicts: queue})
	defer v.Close()

	if got := v.ActiveModal(); got != "" {
		t.Fatalf("initial ActiveModal = %q, want empty", got)
	}

	v.setDialog(&fileActionDialog{kind: "mkdir"})
	if got := v.ActiveModal(); got != "file-dialog" {
		t.Fatalf("dialog ActiveModal = %q, want file-dialog", got)
	}
	v.setDialog(nil)

	session := v.newFileSession("", profile.Endpoint{Protocol: "sftp"}, true, nil, "")
	v.sessions = []*fileSession{session}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = queue.ResolveConflict(t.Context(), coreapp.ConflictRequest{ViewID: session.restoreID})
	}()
	waitCondition(t, func() bool { return v.ActiveModal() == "file-conflict" })
	v.answerConflict(v.currentConflict())
	<-done

	v.closeRequest = &fileSession{}
	if got := v.ActiveModal(); got != "close-file-tab" {
		t.Fatalf("closeRequest ActiveModal = %q, want close-file-tab", got)
	}
	v.closeRequest = nil
	if got := v.ActiveModal(); got != "" {
		t.Fatalf("cleared ActiveModal = %q, want empty", got)
	}
}

func TestCloseTabPreservesExistingConfirmationAndRename(t *testing.T) {
	v := New(Deps{})
	defer v.Close()
	first := v.newFileSession("", profile.Endpoint{Protocol: "sftp"}, true, nil, "")
	second := v.newFileSession("", profile.Endpoint{Protocol: "sftp"}, true, nil, "")
	first.state, second.state = connConnected, connConnected
	v.sessions = []*fileSession{first, second}
	v.RequestCloseTab(0)
	v.RequestCloseTab(1)
	if v.closeRequest != first || len(v.sessions) != 2 {
		t.Error("second close changed the subject of the visible confirmation")
	}
	v.closeRequest = nil
	draft := &fileActionDialog{session: first, pane: first.local, kind: "rename", name: "draft"}
	v.setDialog(draft)
	v.RequestCloseTab(0)
	if v.dialog != draft || v.closeRequest != nil {
		t.Error("a close request interrupted the rename")
	}
}

func TestRestoredUploadMatchesOnlyOriginalTabAndEndpoint(t *testing.T) {
	view := &fileSession{
		restoreID: "tab", connection: &fileConnectionGroup{ID: "files:1"},
		endpoint: profile.Endpoint{Protocol: "sftp", Host: "example.invalid", User: "test"},
	}
	spec := coreapp.TransferSession{ConnectionID: "restored:2", RestoreID: "tab", Endpoint: view.endpoint}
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
	client.stats["/remote/a"] = coreapp.FileEntry{Name: "a", Size: 3}
	ready := make(chan struct{})
	queue := coreapp.NewConflictQueue(nil)
	a := newBootedTestApp(t, coreapp.Capabilities{ConflictResolver: queue, TransferOptions: &testkit.TransferOptions{
		OpenClient: func(ctx context.Context, _ coreapp.TransferSession) (testkit.FileClient, error) {
			select {
			case <-ready:
				return client, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}})
	v := New(Deps{App: a, Conflicts: queue, Host: &stubShell{section: host.SectionFiles}})
	defer v.Close()
	ep := profile.Endpoint{
		Config:   profile.Config{ID: "demo", Auth: "password", Files: &profile.FileOptions{Encoding: "UTF-8"}},
		Protocol: "sftp", Name: "demo", Host: "example.invalid", Port: 22, User: "test",
	}
	tab := v.newFileSession("demo", ep, false, nil, "")
	v.sessions = []*fileSession{tab}
	source := filepath.Join(dir, "a")
	if err := os.WriteFile(source, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	svc := a.Transfer()
	task, err := svc.Enqueue(testkit.TransferEnqueueRequest{
		Session: v.transferSessionSpec(tab), SourcePath: source, TargetPath: "/remote",
		Entry: coreapp.FileEntry{Name: "a", Size: 3},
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
			waitCondition(t, func() bool { return queue.Len() == 1 })
		}
		v.RecoverTransferTabs(svc.Snapshot().Tasks)
		if c := v.currentConflict(); c == nil || c.Request.TaskID != task.ID {
			t.Fatalf("missing conflict on recovery #%d", i+1)
		}
	}
	v.Close()
	waitCondition(t, func() bool { return svc.ActiveCount() == 0 })
	if got, ok := svc.Task(task.ID); !ok || got.State != coreapp.TransferPaused {
		t.Fatalf("closing the view did not preserve the transfer: %+v", got)
	}
}

func TestConflictDialogKeepsActionsVisibleWithLongPath(t *testing.T) {
	queue := coreapp.NewConflictQueue(nil)
	defer queue.Close()
	v := New(Deps{Host: &stubShell{section: host.SectionFiles}, Conflicts: queue})
	defer v.Close()
	s := v.newFileSession("", profile.Endpoint{Protocol: "sftp", Name: "srv", Host: "192.0.2.1", Port: 22, User: "ops"}, true, nil, "")
	v.sessions, v.active = []*fileSession{s}, 0
	request := coreapp.ConflictRequest{TaskID: 1, BatchID: 10, ViewID: s.restoreID,
		TargetDir: strings.Repeat("/sub_project", 160), Entry: coreapp.FileEntry{Name: "config.env"}}
	go func() { _, _ = queue.ResolveConflict(t.Context(), request) }()
	waitCondition(t, func() bool { return v.ActiveModal() == "file-conflict" })
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.renderConflictModal(c)
	}, 1000, 640)
	tt.Advance(time.Second)
	before, _ := tt.Find(request.Entry.Name)
	tt.Scroll(480, 310, 0, 1600)
	tt.Advance(time.Second)
	after, _ := tt.Find(request.Entry.Name)
	if before.H <= 0 || after.H != 0 {
		t.Fatalf("path did not scroll past filename: %v -> %v", before, after)
	}
	for _, label := range []string{"commonCancel", "messageSkip", "messageKeepBoth", "messageOverwrite"} {
		r, ok := tt.Find(locales.T(label))
		if !ok || r.H < v.theme().Size.Control-0.01 || r.Y+r.H > 640-v.theme().Space.XL {
			t.Errorf("conflict action %s clipped at %v", label, r)
		}
	}
}

func TestConflictDialogAnswerAndCancellation(t *testing.T) {
	shell := &stubShell{section: host.SectionFiles}
	queue := coreapp.NewConflictQueue(nil)
	v := New(Deps{Host: shell, Conflicts: queue})
	defer v.Close()

	s := v.newFileSession("", profile.Endpoint{Protocol: "sftp", Name: "srv", Host: "10.0.0.1", Port: 22, User: "root"}, true, nil, "")
	v.sessions = []*fileSession{s}
	v.active = 0

	// 1. Resolve with Overwrite + ApplyAll.
	type res struct {
		dec coreapp.ConflictDecision
		err error
	}
	ch1 := make(chan res, 1)
	go func() {
		dec, err := queue.ResolveConflict(context.Background(), coreapp.ConflictRequest{
			TaskID: 1, BatchID: 10, ViewID: s.restoreID, TargetDir: "/srv", Entry: coreapp.FileEntry{Name: "a.txt"},
		})
		ch1 <- res{dec, err}
	}()
	waitCondition(t, func() bool { return v.ActiveModal() == "file-conflict" })
	active := v.currentConflict()
	active.choice = coreapp.ConflictOverwrite
	active.applyAll = true
	v.answerConflict(active)
	got1 := <-ch1
	if got1.err != nil || got1.dec.Action != coreapp.ConflictOverwrite || !got1.dec.ApplyAll {
		t.Fatalf("ResolveConflict overwrite = (%+v, %v), want Overwrite+ApplyAll", got1.dec, got1.err)
	}
	if v.ActiveModal() != "" {
		t.Fatalf("expected modal cleared after resolution, got %q", v.ActiveModal())
	}

	// 2. Bidirectional ctx cancellation unblocks caller and clears modal.
	ctx2, cancel2 := context.WithCancel(context.Background())
	ch2 := make(chan res, 1)
	go func() {
		dec, err := queue.ResolveConflict(ctx2, coreapp.ConflictRequest{
			TaskID: 2, BatchID: 20, ViewID: s.restoreID, TargetDir: "/srv", Entry: coreapp.FileEntry{Name: "b.txt"},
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

	// Queued behind a dialog until the dialog closes.
	v.setDialog(&fileActionDialog{kind: "mkdir"})
	ch4 := make(chan res, 1)
	go func() {
		dec, err := queue.ResolveConflict(context.Background(), coreapp.ConflictRequest{
			TaskID: 5, BatchID: 40, ViewID: s.restoreID, Entry: coreapp.FileEntry{Name: "d.txt"},
		})
		ch4 <- res{dec, err}
	}()
	waitCondition(t, func() bool { return queue.Len() == 1 })
	if v.ActiveModal() != "file-dialog" {
		t.Fatalf("expected file-dialog precedence, got %q", v.ActiveModal())
	}
	v.setDialog(nil)
	if v.ActiveModal() != "file-conflict" {
		t.Fatalf("expected conflict promoted after dialog closed, got %q", v.ActiveModal())
	}
	v.Close()
	got4 := <-ch4
	if got4.err != nil || got4.dec.Action != coreapp.ConflictPause {
		t.Fatalf("Close conflict result = (%+v, %v), want ConflictPause", got4.dec, got4.err)
	}
}

func TestViewOpenHostWorkspaceSnapshotRestoreAndCloseByProfile(t *testing.T) {
	a := newBootedTestApp(t, coreapp.Capabilities{
		ConnOptions: &testkit.ConnOptions{
			DialFTP: func(ctx context.Context, cfg testkit.FTPConfig) (testkit.FileClient, error) {
				return newFakeFileClient("/pub"), nil
			},
		},
	})
	group, err := a.Catalog().UpsertGroup(coreapp.ScopeFiles, "", "Sites")
	if err != nil {
		t.Fatalf("UpsertGroup: %v", err)
	}
	ftpHost, err := a.Catalog().UpsertHost(coreapp.HostRecord{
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
		ConnOptions: &testkit.ConnOptions{
			DialFTP: func(ctx context.Context, cfg testkit.FTPConfig) (testkit.FileClient, error) {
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

func TestFileDragOverlayPillFollowsPointerAndClamps(t *testing.T) {
	v := New(Deps{})
	defer v.Close()
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Box(c).Fill().Children(func() {
			if root := c.Root(); root.Valid() {
				x, y, _ := root.PointerPosition()
				v.pointer = ui.Point{X: x, Y: y}
			}
			v.RenderDragOverlay(c)
		})
	}, 260, 180)

	// Press without active dragging must not show the pill.
	v.drag = &fileDrag{
		entries: []fileEntry{
			{name: "deployment-report-2026.tar.gz"},
			{name: "config.yaml"},
			{name: "notes.txt"},
		},
	}
	v.dragActive = false
	tt.Move(40, 50)
	tt.Frame()
	if v.dragPillRect != (ui.Rect{}) {
		t.Fatalf("pill rendered before dragging became active: %+v", v.dragPillRect)
	}

	// Active drag shows compact pill offset bottom-right of pointer with +2 badge.
	v.dragActive = true
	tt.Frame()
	tt.Advance(16 * time.Millisecond)
	if v.dragPillRect.W <= 0 || v.dragPillRect.W > uikit.DragPillMaxWidth {
		t.Fatalf("unexpected pill width: %+v", v.dragPillRect)
	}
	if v.dragPillRect.X <= 40 || v.dragPillRect.Y <= 50 {
		t.Fatalf("expected pill offset bottom-right of pointer (40,50), got %+v", v.dragPillRect)
	}
	if !tt.HasText("+2") {
		t.Fatalf("expected +2 multi-file badge in drag pill, texts=%v", tt.Texts())
	}

	// Near bottom-right corner: pill flips inside window bounds.
	tt.Move(248, 170)
	tt.Frame()
	if v.dragPillRect.X < 0 || v.dragPillRect.Y < 0 || v.dragPillRect.X+v.dragPillRect.W > 260 || v.dragPillRect.Y+v.dragPillRect.H > 180 {
		t.Fatalf("file drag pill clipped outside window: %+v", v.dragPillRect)
	}

	v.ClearTransientGestures()
	tt.Frame()
	if v.dragPillRect != (ui.Rect{}) || v.dragPillWidth != 0 {
		t.Fatalf("pill state remained after ClearTransientGestures: rect=%+v width=%v", v.dragPillRect, v.dragPillWidth)
	}
}

func TestTransferDockFilterSummaryAndFormatting(t *testing.T) {
	tasks := []coreapp.TransferTask{
		{ID: 1, State: coreapp.TransferQueued, Total: 100},
		{ID: 2, State: coreapp.TransferRunning, Transferred: 50, Total: 200, Speed: 25},
		{ID: 3, State: coreapp.TransferPaused, Transferred: 30, Total: 100},
		{ID: 4, State: coreapp.TransferDone, Transferred: 500, Total: 500},
		{ID: 5, State: coreapp.TransferFailed, Transferred: 10, Total: 100},
	}
	sum := coreapp.SummarizeTransfers(tasks)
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
	var savedPrefs []coreapp.FilePrefs
	dirtyCalls := 0
	v := New(Deps{
		Host:    shell,
		Dialogs: dialogs,
		SaveFilePrefs: func(p coreapp.FilePrefs) {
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

	// 4. Unreadable subdirectory from a populated directory shows Danger Toast without burying stale pane.errorText.
	populated := t.TempDir()
	if err := os.WriteFile(filepath.Join(populated, "a.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	shell.onUI(func() {
		s.local.path = populated
		v.ensureLocalFiles(s)
	})
	waitCondition(t, func() bool {
		var loaded bool
		shell.onUI(func() { loaded = !s.local.loading && len(s.local.directories[populated]) == 1 })
		return loaded
	})
	before := len(shell.snapshotToasts())
	shell.onUI(func() {
		v.navigateFiles(s, s.local, filepath.Join(populated, "missing-subdir"))
	})
	waitCondition(t, func() bool {
		return len(shell.snapshotToasts()) > before
	})
	shell.onUI(func() {
		if !s.local.errorText.Empty() {
			t.Fatalf("expected populated pane to stay clean of stale errorText, got %q", s.local.errorText.String())
		}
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

func TestFileFilterStaysVisibleWhenOpeningLocalPane(t *testing.T) {
	v := New(Deps{FormatLocale: func() string { return "en-US" }})
	defer v.Close()
	v.localOpen = false
	s := v.newFileSession("", profile.Endpoint{Protocol: "sftp", Name: "test", Host: "sample.invalid", Port: 22}, true, nil, "")
	s.state = connConnected
	v.sessions = []*fileSession{s}
	s.remote.path = "/"
	s.remote.directories["/"] = []fileEntry{{name: "alpha", path: "/alpha"}, {name: "beta", path: "/beta"}}
	s.local.directories[s.local.path] = []fileEntry{{name: "local", path: "local"}}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() { v.renderPanels(c, s) })
	}, 1100, 580)
	tt.SetScale(1.25)
	tt.Advance(time.Second)
	if err := tt.Click(locales.T("messageSearchCurrentFolder")); err != nil {
		t.Fatal(err)
	}
	tt.Type("missing")
	tt.Advance(time.Second)
	if !tt.HasText(uikit.FormatSelection(0, 0, 0)) {
		t.Fatal("footer did not reflect the filtered count")
	}
	tt.SetSize(680, 580)
	tt.Advance(time.Second)
	tt.Type("x")
	tt.SetSize(1100, 580)
	tt.Advance(time.Second)
	tt.Type("y")
	if s.remote.query != "missingxy" {
		t.Fatalf("filter lost keyboard focus on resize, query %q", s.remote.query)
	}
	if err := tt.Click(locales.T("messageShowLocalPane")); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if s.remote.query != "missingxy" || !tt.HasText(locales.T("messageNoMatchingResults")) || tt.HasText(locales.T("messageThisFolderIsEmpty")) {
		t.Fatal("split pane lost the filter or showed an empty folder instead of no results")
	}
	if err := tt.Click(locales.T("messageClearSearch")); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if s.remote.query != "" || !tt.HasText("alpha") || !tt.HasText("beta") {
		t.Fatal("clearing the filter did not restore the file list")
	}
	if err := tt.Click(locales.T("messageCloseSearch")); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if s.remote.searchOpen {
		t.Fatal("closing compact search should restore breadcrumbs")
	}
}

func TestFileDividerMovesOnInputFrameAndCommitsRelease(t *testing.T) {
	var saved []coreapp.FilePrefs
	v := New(Deps{FormatLocale: func() string { return "en-US" }, SaveFilePrefs: func(p coreapp.FilePrefs) { saved = append(saved, p) }})
	defer v.Close()
	v.localOpen = true
	sess := v.newFileSession("", profile.Endpoint{Protocol: "sftp", Name: "test", Host: "sample.invalid", Port: 22}, true, nil, "")
	sess.state = connConnected
	v.sessions = []*fileSession{sess}
	var l, r ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		root := ui.Column(c).Fill()
		root.Children(func() { v.renderPanels(c, sess) })
		root.DrawOver(func(_ *ui.Painter, _ ui.Rect) { l = sess.local.focus.Bounds(c); r = sess.remote.focus.Bounds(c) })
	}, 1152, 540)
	tt.Frame()
	start := r.X
	x := start - 4
	tt.Press(x, 260)
	tt.Move(x+55, 260)
	if !v.resizing || r.X != start+55 || l.X+l.W+8 != r.X || len(saved) != 0 {
		t.Fatalf("first drag frame: %v %v, %d saves", l, r, len(saved))
	}
	tt.Release(x+70, 260)
	if v.resizing || r.X != start+70 || len(saved) != 1 || saved[0].LocalRatio != v.ratio {
		t.Fatalf("release: %v %v, %v", l, r, saved)
	}
	tt.Key(0, ui.KeyLeft)
	if r.X != start+60 || len(saved) != 2 {
		t.Fatalf("keyboard adjustment: %v %v", r, saved)
	}
	x = r.X - 4
	tt.Advance(time.Second)
	tt.Press(x, 260)
	tt.Release(x, 260)
	tt.Press(x, 260)
	tt.Release(x, 260)
	if v.ratio != v.theme().Opacity.SplitDefaultRatio || r.X != start {
		t.Fatalf("double click: ratio=%v x=%v", v.ratio, r.X)
	}

	// With 800 available, the 420px remote minimum caps the local pane at 380.
	tt.SetSize(808, 540)
	tt.Advance(time.Second)
	saved = nil
	x = r.X - 4
	tt.Press(x, 260)
	tt.Release(x+16, 260)
	tt.Key(0, ui.KeyRight)
	if l.W != 380 || v.ratio != .5 || len(saved) != 0 {
		t.Fatalf("blocked resize replaced the preferred ratio: local=%v ratio=%v saves=%v", l, v.ratio, saved)
	}
	tt.SetSize(1152, 540)
	tt.Advance(time.Second)
	if r.X != start {
		t.Fatalf("remote pane did not return to %g, got %g", start, r.X)
	}
}

func TestTransferDividerPreservesAutomaticAndConstrainedHeights(t *testing.T) {
	var saved []coreapp.FilePrefs
	v := New(Deps{SaveFilePrefs: func(p coreapp.FilePrefs) { saved = append(saved, p) }})
	defer v.Close()
	maxHeight := float32(264)
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() {
			ui.Spacer(c)
			v.renderTransferDock(c, maxHeight)
		})
	}, 960, 520)
	tt.Advance(time.Second)
	divider := func() ui.Rect {
		t.Helper()
		r, ok := tt.Find(locales.T("messageResizeTransferPanel"))
		if !ok || r.H <= 0 {
			t.Fatalf("missing transfer divider: %v", r)
		}
		return r
	}
	drag := func(dy float32) {
		r := divider()
		x, y := r.X+r.W/2, r.Y+r.H/2
		tt.Press(x, y)
		tt.Release(x, y+dy)
	}
	drag(16)
	tt.Key(0, ui.KeyDown)
	if v.transfers.dockHeight != 0 || len(saved) != 0 {
		t.Fatalf("blocked shrink disabled auto height: %v, %v", v.transfers.dockHeight, saved)
	}
	v.transfers.dockHeight = 392
	tt.Advance(time.Second)
	drag(-16)
	tt.Key(0, ui.KeyUp)
	if v.transfers.dockHeight != 392 || len(saved) != 0 {
		t.Fatalf("blocked growth replaced the preferred height: %v, %v", v.transfers.dockHeight, saved)
	}
	top := divider().Y
	maxHeight = 460
	tt.Frame()
	if divider().Y != top-(392-264) {
		t.Fatal("transfer dock did not restore preferred height")
	}
	tt.Key(0, ui.KeyDown)
	if len(saved) != 1 || saved[0].TransferDockHeight != 382 {
		t.Fatalf("transfer dock keyboard adjustment: %v", saved)
	}
}

func TestDrawerCloseMovesImmediatelyAndReversesWithoutJumping(t *testing.T) {
	v := New(Deps{FormatLocale: func() string { return "en-US" }, ThemeEnv: func() host.ThemeEnv { return host.ThemeEnv{ReduceMotion: "off"} }})
	defer v.Close()
	v.localOpen = true
	session := v.newFileSession("", profile.Endpoint{Protocol: "sftp", Name: "test", Host: "sample.invalid", Port: 22}, true, nil, "")
	session.state = connConnected
	v.sessions = []*fileSession{session}
	var x float32
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		root := ui.Column(c).Fill()
		root.Children(func() { v.renderPanels(c, session) })
		root.DrawOver(func(_ *ui.Painter, _ ui.Rect) { x = session.remote.focus.Bounds(c).X })
	}, 1152, 540)
	tt.Frame()
	start := x
	v.ToggleLocalPane()
	tt.Frame()
	if x <= 0 || x >= start {
		t.Fatalf("first closing frame at %v, start %v", x, start)
	}
	tt.Advance(70 * time.Millisecond)
	// Sample both directions at the same time between simulated refreshes.
	tt.Frame()
	turning := x
	v.ToggleLocalPane()
	tt.Frame()
	if x != turning {
		t.Fatalf("reversal jumped from %v to %v", turning, x)
	}
	tt.Advance(time.Second)
	if x != start {
		t.Fatalf("drawer did not reopen at %v: %v", start, x)
	}
	v.ToggleLocalPane()
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	if x != 0 {
		t.Fatalf("closing still moving after 300 ms: %v", x)
	}
}

func TestFilePaneBarsBlurUniformly(t *testing.T) {
	v := New(Deps{ThemeEnv: func() host.ThemeEnv { return host.ThemeEnv{Translucency: true} }})
	defer v.Close()
	const width, height = 96, 180
	size := v.theme().Size
	header, footer := size.FileToolbar+size.ListRow, size.StatusBar
	frame := ui.Render(func(c *ui.Context) {
		// A sharp vertical edge should be softened equally across both bars.
		c.Root().Background(ui.RGB(0, 0, 0))
		ui.Box(c).Absolute().Right(0).Top(0).Bottom(0).Width(width / 2).Background(ui.RGB(255, 255, 255))
		v.renderScrollEdge(c, header, false)
		v.renderScrollEdge(c, footer, true)
	}, width, height, 1)
	mid := int(header) / 2
	center := frame.RGBAAt(width/2, mid)
	if center.R <= frame.RGBAAt(12, mid).R || center.R >= frame.RGBAAt(width-12, mid).R {
		t.Fatalf("file header did not blur the black-to-white edge: %v", center)
	}
	for _, y := range []int{4, int(header) - 4, height - int(footer) + 4, height - 4} {
		if pixel := frame.RGBAAt(width/2, y); pixel != center {
			t.Errorf("blurred edge at y=%d = %v, want %v", y, pixel, center)
		}
	}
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

func TestHiddenFilesPersistAndRevealOnlyTheSelectedTarget(t *testing.T) {
	var saved coreapp.FilePrefs
	v := New(Deps{SaveFilePrefs: func(p coreapp.FilePrefs) { saved = p }})
	defer v.Close()
	p := newFilePane(true)
	p.path = "/"
	p.directories[p.path] = []fileEntry{{name: "visible", path: "/visible"}, {name: ".target", path: "/.target"}, {name: ".other", path: "/.other"}}
	menu := v.paneMenu(&fileSession{}, p, nil)
	item := slices.IndexFunc(menu, func(entry uikit.MenuEntry) bool { return entry.ID == "toggle-hidden" })
	if item < 0 || !*menu[item].Checked || len(p.entries(v.hideDotfiles)) != 3 {
		t.Fatal("old preferences must still show dotfiles")
	}
	p.table.Select("/.other")
	p.table.Selection.Add("/visible")
	menu[item].OnChoose()
	v.ApplyFilePrefs(saved)
	if !v.hideDotfiles || len(p.entries(v.hideDotfiles)) != 1 || p.table.Selection.Len() != 1 || !p.table.Selection.Has("/visible") {
		t.Fatal("hiding must keep only visible choices")
	}
	p.query = "other"
	p.revealEntry("/.target", v.hideDotfiles)
	p.reveal = ""
	if got := p.entries(true); len(got) != 2 || got[0].path != "/.target" || p.entriesCache.total != 2 || len(p.selection(true)) != 1 {
		t.Fatalf("revealed: %v", got)
	}
	p.table.Select("/visible")
	if got := p.entries(true); len(got) != 1 || got[0].path != "/visible" {
		t.Fatalf("deselected: %v", got)
	}
	p.query = "missing"
	if len(p.entries(true)) != 0 || p.entriesCache.total != 1 {
		t.Fatal("search must not affect the folder total")
	}
	p.table.Select("/visible")
	p.revealEntry("/moved", true)
	if p.table.Selection.Len() != 0 || p.reveal != "" || p.table.Cursor != -1 {
		t.Fatal("missing target left another file selected")
	}
}

func TestWindowsDrivesPathBlockedAsDownloadTarget(t *testing.T) {
	shell := &stubShell{section: host.SectionFiles}
	v := New(Deps{Host: shell})
	defer v.Close()

	s := v.newFileSession("", profile.Endpoint{Protocol: "sftp", Name: "srv", Host: "10.0.0.1", Port: 22, User: "u"}, true, nil, "")
	s.remote.path = "/srv"
	s.local.path = coreapp.LocalDrivesPath
	sel := []fileEntry{{name: "report.txt", path: "/srv/report.txt"}}

	menu := v.paneMenu(s, s.remote, sel)
	idx := slices.IndexFunc(menu, func(entry uikit.MenuEntry) bool { return entry.ID == "transfer" })
	if idx < 0 || !menu[idx].Disabled {
		t.Fatalf("download menu item should be disabled when local pane is at %q: %+v", coreapp.LocalDrivesPath, menu)
	}

	// Direct transfer requests targeting LocalDrivesPath must return without enqueuing.
	v.requestFileTransfer(fileDrag{session: s, remote: true, entries: sel}, s.local, coreapp.LocalDrivesPath)
	if toasts := shell.snapshotToasts(); len(toasts) != 0 {
		t.Fatalf("requestFileTransfer to %q should have been ignored, got toasts: %+v", coreapp.LocalDrivesPath, toasts)
	}

	s.local.path = `D:\`
	menu = v.paneMenu(s, s.remote, sel)
	idx = slices.IndexFunc(menu, func(entry uikit.MenuEntry) bool { return entry.ID == "transfer" })
	if idx < 0 || menu[idx].Disabled {
		t.Fatalf("download menu item should be enabled for writable drive %q: %+v", s.local.path, menu)
	}
}
