package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
)

func TestMCPCompletionCannotOvertakeRunningNotification(t *testing.T) {
	remote := newMemRemoteFS()
	remote.putFile("/remote/small.txt", []byte("one"))
	local := t.TempDir()
	runningStarted := make(chan struct{})
	releaseRunning := make(chan struct{})
	states := make(chan State, 3)
	svc := New(Options{
		MaxConcurrent: 1,
		OpenClient: func(ctx context.Context, _ SessionSpec) (fileclient.Client, error) {
			select {
			case <-runningStarted:
				return remote.client(), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		OnMCPStateChange: func(task TaskSnapshot, _ error) {
			if task.State == Running {
				close(runningStarted)
				<-releaseRunning
			}
			states <- task.State
		},
	})
	defer svc.Close()
	release := sync.OnceFunc(func() { close(releaseRunning) })
	defer release()

	enqueued := make(chan error, 1)
	go func() {
		_, err := svc.Enqueue(EnqueueRequest{
			Owner:          OwnerMCP,
			Session:        testSessionSpec("profile", "", "sftp", local),
			SourceRemote:   true,
			SourcePath:     "/remote/small.txt",
			TargetPath:     local,
			Entry:          fileclient.Entry{Name: "small.txt", Size: 3},
			ConflictPolicy: "overwrite",
			MCP: &MCPMeta{
				KeyID: "key", OperationID: "op", ConnectionID: "profile", Identity: "fixture", LocalRoot: local,
			},
		})
		enqueued <- err
	}()
	select {
	case <-runningStarted:
	case err := <-enqueued:
		t.Fatalf("enqueue returned before the Running hook: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("waiting for the Running hook")
	}
	finished := make(chan struct{})
	go func() {
		svc.workers.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("the transfer worker did not finish while the earlier hook was blocked")
	}
	if got, err := os.ReadFile(filepath.Join(local, "small.txt")); err != nil || string(got) != "one" {
		t.Fatalf("transfer did not commit: %q, %v", got, err)
	}
	release()
	if err := <-enqueued; err != nil {
		t.Fatal(err)
	}
	var got []State
	for len(states) > 0 {
		got = append(got, <-states)
	}
	if want := []State{Queued, Running, Done}; !slices.Equal(got, want) {
		t.Fatalf("MCP state delivery = %v, want %v", got, want)
	}
}

// ---------- Deterministic In-Memory Remote Client ----------

type memRemoteFS struct {
	mu        sync.Mutex
	files     map[string][]byte
	modes     map[string]fs.FileMode
	dirs      map[string]bool
	removeErr error

	onOpenRead  func(ctx context.Context, name string) error
	onOpenWrite func(ctx context.Context, name string) error
	onWrite     func(ctx context.Context, name string, data []byte) error
	onRemove    func(ctx context.Context, name string, dir bool) error
}

func newMemRemoteFS() *memRemoteFS {
	return &memRemoteFS{
		files: make(map[string][]byte),
		modes: make(map[string]fs.FileMode),
		dirs:  map[string]bool{"/": true, "/remote": true},
	}
}

func (m *memRemoteFS) putFile(name string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	name = path.Clean(name)
	for dir := path.Dir(name); dir != "/" && dir != "."; dir = path.Dir(dir) {
		m.dirs[dir] = true
	}
	m.files[name] = append([]byte(nil), data...)
}

func (m *memRemoteFS) getFile(name string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.files[path.Clean(name)]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), data...), true
}

func (m *memRemoteFS) listFiles() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.files))
	for name := range m.files {
		out = append(out, name)
	}
	return out
}

func (m *memRemoteFS) client() *memRemoteClient {
	return &memRemoteClient{fs: m, done: make(chan struct{})}
}

type memRemoteClient struct {
	fs     *memRemoteFS
	done   chan struct{}
	closed atomic.Bool
}

func (c *memRemoteClient) InitialPath(context.Context) (string, error) { return "/remote", nil }

func (c *memRemoteClient) ReadDir(_ context.Context, dir string) ([]fileclient.Entry, error) {
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	dir = path.Clean(dir)
	if !c.fs.dirs[dir] {
		return nil, fs.ErrNotExist
	}
	seen := map[string]bool{}
	var entries []fileclient.Entry
	for name, data := range c.fs.files {
		if path.Dir(name) == dir && !seen[name] {
			seen[name] = true
			entries = append(entries, fileclient.Entry{
				Name:      path.Base(name),
				Size:      int64(len(data)),
				Mode:      0644,
				ModeKnown: true,
			})
		}
	}
	for d := range c.fs.dirs {
		if d != dir && path.Dir(d) == dir && !seen[d] {
			seen[d] = true
			entries = append(entries, fileclient.Entry{
				Name:      path.Base(d),
				Directory: true,
				Mode:      fs.ModeDir | 0755,
				ModeKnown: true,
			})
		}
	}
	return entries, nil
}

func (c *memRemoteClient) Stat(_ context.Context, name string) (fileclient.Entry, error) {
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	name = path.Clean(name)
	if data, ok := c.fs.files[name]; ok {
		mode := c.fs.modes[name]
		if mode == 0 {
			mode = 0644
		}
		return fileclient.Entry{
			Name:      path.Base(name),
			Size:      int64(len(data)),
			Mode:      mode,
			ModeKnown: true,
		}, nil
	}
	if c.fs.dirs[name] {
		return fileclient.Entry{
			Name:      path.Base(name),
			Directory: true,
			Mode:      fs.ModeDir | 0755,
			ModeKnown: true,
		}, nil
	}
	return fileclient.Entry{}, fs.ErrNotExist
}

func (c *memRemoteClient) OpenRead(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	c.fs.mu.Lock()
	hook := c.fs.onOpenRead
	data, ok := c.fs.files[path.Clean(name)]
	if ok {
		data = append([]byte(nil), data...)
	}
	c.fs.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, name); err != nil {
			return nil, err
		}
	}
	if !ok {
		return nil, fs.ErrNotExist
	}
	if offset < 0 || offset > int64(len(data)) {
		return nil, fs.ErrInvalid
	}
	return io.NopCloser(bytes.NewReader(data[offset:])), nil
}

func (c *memRemoteClient) OpenWrite(ctx context.Context, name string, offset int64, truncate bool) (io.WriteCloser, error) {
	c.fs.mu.Lock()
	hook := c.fs.onOpenWrite
	writeHook := c.fs.onWrite
	c.fs.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, name); err != nil {
			return nil, err
		}
	}
	c.fs.mu.Lock()
	name = path.Clean(name)
	if truncate {
		c.fs.files[name] = nil
	} else if int64(len(c.fs.files[name])) != offset {
		c.fs.mu.Unlock()
		return nil, fileclient.ErrResumeUnsupported
	}
	c.fs.mu.Unlock()
	return &memRemoteWriter{ctx: ctx, fs: c.fs, name: name, onWrite: writeHook}, nil
}

type memRemoteWriter struct {
	ctx     context.Context
	fs      *memRemoteFS
	name    string
	onWrite func(ctx context.Context, name string, data []byte) error
}

func (w *memRemoteWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if w.onWrite != nil {
		if err := w.onWrite(w.ctx, w.name, p); err != nil {
			return 0, err
		}
	}
	w.fs.mu.Lock()
	w.fs.files[w.name] = append(w.fs.files[w.name], p...)
	w.fs.mu.Unlock()
	return len(p), nil
}

func (w *memRemoteWriter) Close() error { return nil }

func (c *memRemoteClient) Mkdir(_ context.Context, name string) error {
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	name = path.Clean(name)
	if _, exists := c.fs.files[name]; exists {
		return fs.ErrExist
	}
	if c.fs.dirs[name] {
		return fs.ErrExist
	}
	c.fs.dirs[name] = true
	return nil
}

func (c *memRemoteClient) Rename(_ context.Context, from, to string, opts ...fileclient.RenameOptions) error {
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	from, to = path.Clean(from), path.Clean(to)
	data, ok := c.fs.files[from]
	if !ok {
		return fs.ErrNotExist
	}
	if len(opts) > 0 && opts[0].NoReplace {
		if _, exists := c.fs.files[to]; exists {
			return fs.ErrExist
		}
	}
	c.fs.files[to] = data
	delete(c.fs.files, from)
	return nil
}

func (c *memRemoteClient) Remove(ctx context.Context, name string, dir bool) error {
	c.fs.mu.Lock()
	hook := c.fs.onRemove
	removeErr := c.fs.removeErr
	c.fs.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, name, dir); err != nil {
			return err
		}
	}
	if removeErr != nil {
		return removeErr
	}
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	name = path.Clean(name)
	if dir {
		delete(c.fs.dirs, name)
	} else {
		delete(c.fs.files, name)
	}
	return nil
}

func (c *memRemoteClient) Chmod(_ context.Context, name string, mode fs.FileMode) error {
	c.fs.mu.Lock()
	defer c.fs.mu.Unlock()
	name = path.Clean(name)
	if _, ok := c.fs.files[name]; !ok {
		return fs.ErrNotExist
	}
	c.fs.modes[name] = mode.Perm()
	return nil
}

func (c *memRemoteClient) Done() <-chan struct{} { return c.done }

func (c *memRemoteClient) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		close(c.done)
	}
	return nil
}

// ---------- Test Fixtures & Helpers ----------

func testEndpoint(id, protocol string) profile.Endpoint {
	auth := "password"
	var files *profile.FileOptions
	if protocol == "ftp" {
		files = &profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "none"}
	} else {
		files = &profile.FileOptions{Encoding: "UTF-8"}
	}
	return profile.Endpoint{
		Config: profile.Config{
			ID:    id,
			Auth:  auth,
			Files: files,
		},
		Protocol: protocol,
		Name:     "server-" + id,
		Host:     id + ".example.com",
		Port:     22,
		User:     "tester",
	}
}

func testSessionSpec(profileID, viewID, protocol, localDir string) SessionSpec {
	return SessionSpec{
		ProfileID: profileID,
		ViewID:    viewID,
		RestoreID: viewID,
		Endpoint:  testEndpoint(profileID, protocol),
		LocalDir:  localDir,
		RemoteDir: "/remote",
	}
}

func writeTempFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.WriteFile(full, data, 0600); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

// ---------- Tests ----------

func TestDesktopAndMCPUnifiedQueueLifecycleAndQuiesce(t *testing.T) {
	remote := newMemRemoteFS()
	localDir := t.TempDir()
	uploadA := writeTempFile(t, localDir, "desktop-a.txt", []byte("hello desktop"))
	uploadB := writeTempFile(t, localDir, "desktop-b.txt", []byte("second desktop"))
	mcpFileA := writeTempFile(t, localDir, "mcp-a.txt", []byte("mcp payload a"))
	mcpFileB := writeTempFile(t, localDir, "mcp-b.txt", []byte("mcp payload b"))
	failFile := writeTempFile(t, localDir, "retry.txt", []byte("retry payload"))

	gate := make(chan struct{})
	started := make(chan string, 16)
	var failOnce atomic.Bool
	failOnce.Store(true)

	remote.onOpenWrite = func(ctx context.Context, name string) error {
		started <- name
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	var (
		mcpAccepting atomic.Bool
		svc          *Service
		dirtyCount   atomic.Int64
		completedIDs sync.Map
		mcpFinished  sync.Map
	)
	mcpAccepting.Store(true)

	svc = New(Options{
		MaxConcurrent: 1,
		OpenClient: func(ctx context.Context, spec SessionSpec) (fileclient.Client, error) {
			if spec.ProfileID == "fail-once" && failOnce.CompareAndSwap(true, false) {
				return nil, errors.New("transient dial error")
			}
			// Verify OpenClient is never invoked under Service.mu.
			_ = svc.Snapshot()
			return remote.client(), nil
		},
		OnDirty: func() {
			// Calling Snapshot inside OnDirty would deadlock if Service.mu were held.
			_ = svc.Snapshot()
			dirtyCount.Add(1)
		},
		OnTaskComplete: func(task TaskSnapshot) {
			_ = svc.Snapshot()
			completedIDs.Store(task.ID, task)
		},
		OnMCPFinish: func(task TaskSnapshot, err error) {
			_ = svc.Snapshot()
			mcpFinished.Store(task.ID, task.State)
		},
		MCPAccepting: func() bool { return mcpAccepting.Load() },
	})
	defer svc.Close()

	specDesktop := testSessionSpec("p-desk", "view-1", "sftp", localDir)
	specMCP := testSessionSpec("p-mcp", "", "sftp", localDir)

	// 1. Enqueue desktop task 1 (starts immediately and blocks on gate).
	t1, err := svc.Enqueue(EnqueueRequest{
		Owner:          OwnerDesktop,
		Session:        specDesktop,
		SourcePath:     uploadA,
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "desktop-a.txt", Size: int64(len("hello desktop"))},
		ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("enqueue t1: %v", err)
	}
	<-started

	// 2. Enqueue desktop task 2 (stays Queued behind t1).
	t2, err := svc.Enqueue(EnqueueRequest{
		Owner:          OwnerDesktop,
		Session:        testSessionSpec("p-desk", "view-2", "sftp", localDir),
		SourcePath:     uploadB,
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "desktop-b.txt", Size: int64(len("second desktop"))},
		ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("enqueue t2: %v", err)
	}

	// 3. Enqueue MCP tasks for key-a and key-b plus a CleanupOnly task for key-a.
	mcpA, err := svc.Enqueue(EnqueueRequest{
		Owner:          OwnerMCP,
		Session:        specMCP,
		SourcePath:     mcpFileA,
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "mcp-a.txt", Size: int64(len("mcp payload a"))},
		ConflictPolicy: "overwrite",
		MCP: &MCPMeta{
			KeyID:        "key-a",
			OperationID:  "op-a",
			ConnectionID: "p-mcp",
			Identity:     "id-1",
			LocalRoot:    localDir,
			Conflict:     "overwrite",
		},
	})
	if err != nil {
		t.Fatalf("enqueue mcpA: %v", err)
	}
	mcpB, err := svc.Enqueue(EnqueueRequest{
		Owner:          OwnerMCP,
		Session:        specMCP,
		SourcePath:     mcpFileB,
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "mcp-b.txt", Size: int64(len("mcp payload b"))},
		ConflictPolicy: "overwrite",
		MCP: &MCPMeta{
			KeyID:        "key-b",
			OperationID:  "op-b",
			ConnectionID: "p-mcp",
			Identity:     "id-1",
			LocalRoot:    localDir,
			Conflict:     "overwrite",
		},
	})
	if err != nil {
		t.Fatalf("enqueue mcpB: %v", err)
	}

	cleanupJob := &Job{
		SourcePath: mcpFileA,
		TargetPath: "/remote",
		Name:       "mcp-a.txt",
		Temporary:  map[string]struct{}{"/remote/.burrow-0123456789abcdef0123456789abcdef.part": {}},
	}
	cleanupTask, err := svc.EnqueueCleanup(CleanupRequest{
		Session: specMCP,
		Job:     cleanupJob,
		MCP: MCPMeta{
			KeyID:        "key-a",
			OperationID:  "op-clean",
			ConnectionID: "p-mcp",
			Identity:     "id-1",
			LocalRoot:    localDir,
		},
		Cause: errors.New("write interrupted"),
	})
	if err != nil {
		t.Fatalf("enqueue cleanup: %v", err)
	}

	// 4. QuiesceByMCPKey("key-a", true): pauses mcpA only, leaving desktop, mcpB, and cleanupTask untouched.
	if err := svc.QuiesceByMCPKey("key-a", true); err != nil {
		t.Fatalf("QuiesceByMCPKey pause: %v", err)
	}
	gotA, _ := svc.Task(mcpA.ID)
	gotB, _ := svc.Task(mcpB.ID)
	gotClean, _ := svc.Task(cleanupTask.ID)
	gotT2, _ := svc.Task(t2.ID)
	if gotA.State != Paused {
		t.Fatalf("mcpA state = %v, want Paused", gotA.State)
	}
	if gotB.State != Queued {
		t.Fatalf("mcpB state = %v, want Queued", gotB.State)
	}
	if gotClean.State != Failed || !gotClean.CleanupPending || !gotClean.MCPCleanupOnly {
		t.Fatalf("cleanupTask unexpectedly changed: %+v", gotClean)
	}
	if gotT2.State != Queued {
		t.Fatalf("desktop t2 state = %v, want Queued", gotT2.State)
	}

	if err := svc.Remove(t2.ID, OwnerMCP); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("MCP removal accepted a desktop task: %v", err)
	}

	// 5. While MCP is disabled, resuming mcpA fails with structured errcode.
	mcpAccepting.Store(false)
	if err := svc.Resume(mcpA.ID, OwnerMCP); !errcode.IsCode(err, "messageTheMcpServiceIsOffThisTaskCannotBeResumed") {
		t.Fatalf("Resume while MCP off = %v, want messageTheMcpServiceIsOffThisTaskCannotBeResumed", err)
	}
	mcpAccepting.Store(true)

	// 6. QuiesceByMCPKey("key-a", false): cancels/removes mcpA while keeping mcpB & cleanupTask.
	if err := svc.QuiesceByMCPKey("key-a", false); err != nil {
		t.Fatalf("QuiesceByMCPKey cancel: %v", err)
	}
	if _, exists := svc.Task(mcpA.ID); exists {
		t.Fatalf("expected mcpA to be removed after cancel")
	}
	if _, exists := svc.Task(cleanupTask.ID); !exists {
		t.Fatalf("expected cleanupTask to remain after QuiesceByMCPKey")
	}

	// 7. Pause t1 while running, verify it pauses cleanly, then resume it.
	if err := svc.Pause(t1.ID, OwnerDesktop); err != nil {
		t.Fatalf("pause t1: %v", err)
	}
	waitForCondition(t, 3*time.Second, "t1 paused and idle", func() bool {
		snap, ok := svc.Task(t1.ID)
		return ok && snap.State == Paused && !snap.Active
	})

	// Remove t2 while queued/running.
	if err := svc.Remove(t2.ID, OwnerDesktop); err != nil {
		t.Fatalf("remove t2: %v", err)
	}

	// Release gate and let t1 + mcpB + retry task finish.
	close(gate)
	if err := svc.Resume(t1.ID, OwnerDesktop); err != nil {
		t.Fatalf("resume t1: %v", err)
	}

	// Enqueue a task that fails on first OpenClient and succeeds on Retry.
	tRetry, err := svc.Enqueue(EnqueueRequest{
		Owner:          OwnerDesktop,
		Session:        testSessionSpec("fail-once", "view-1", "sftp", localDir),
		SourcePath:     failFile,
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "retry.txt", Size: int64(len("retry payload"))},
		ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("enqueue tRetry: %v", err)
	}

	waitForCondition(t, 5*time.Second, "tRetry failed", func() bool {
		snap, ok := svc.Task(tRetry.ID)
		return ok && snap.State == Failed && snap.FailureNotice
	})
	svc.AckFailureNotice(tRetry.ID)
	if snap, _ := svc.Task(tRetry.ID); snap.FailureNotice {
		t.Fatalf("FailureNotice should be cleared after AckFailureNotice")
	}
	if err := svc.Retry(tRetry.ID, OwnerDesktop); err != nil {
		t.Fatalf("retry tRetry: %v", err)
	}

	waitForCondition(t, 5*time.Second, "t1, tRetry, mcpB finished", func() bool {
		s1, ok1 := svc.Task(t1.ID)
		sr, okr := svc.Task(tRetry.ID)
		_, okb := svc.Task(mcpB.ID) // completed MCP tasks auto-remove from active queue
		return ok1 && s1.State == Done &&
			okr && sr.State == Done &&
			!okb
	})

	if got, ok := remote.getFile("/remote/desktop-a.txt"); !ok || string(got) != "hello desktop" {
		t.Fatalf("remote desktop-a.txt = %q (ok=%v)", got, ok)
	}
	if got, ok := remote.getFile("/remote/mcp-b.txt"); !ok || string(got) != "mcp payload b" {
		t.Fatalf("remote mcp-b.txt = %q (ok=%v)", got, ok)
	}
	if got, ok := remote.getFile("/remote/retry.txt"); !ok || string(got) != "retry payload" {
		t.Fatalf("remote retry.txt = %q (ok=%v)", got, ok)
	}
	if state, ok := mcpFinished.Load(mcpB.ID); !ok || state != Done {
		t.Fatalf("OnMCPFinish for mcpB = (%v, %v), want Done", state, ok)
	}
	if _, ok := completedIDs.Load(t1.ID); !ok {
		t.Fatalf("OnTaskComplete was not called for t1")
	}

	// ClearFinished(view-1) removes done tasks for view-1 only.
	svc.ClearFinished("view-1")
	if len(svc.TasksForView("view-1")) != 0 {
		t.Fatalf("expected 0 tasks left for view-1 after ClearFinished")
	}
	if dirtyCount.Load() == 0 {
		t.Fatalf("expected OnDirty to fire")
	}
}

func TestConcurrencyLimitRespected(t *testing.T) {
	remote := newMemRemoteFS()
	localDir := t.TempDir()

	var current, peak atomic.Int32
	gate := make(chan struct{})
	reachedLimit := make(chan struct{}, 1)

	remote.onOpenWrite = func(ctx context.Context, name string) error {
		active := current.Add(1)
		for {
			prev := peak.Load()
			if active <= prev || peak.CompareAndSwap(prev, active) {
				break
			}
		}
		if active == 2 {
			select {
			case reachedLimit <- struct{}{}:
			default:
			}
		}
		defer current.Add(-1)
		select {
		case <-gate:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	svc := New(Options{
		MaxConcurrent: 2,
		OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
			return remote.client(), nil
		},
	})
	defer svc.Close()

	spec := testSessionSpec("p-limit", "view-limit", "sftp", localDir)
	entries := make([]EnqueueEntry, 6)
	for i := range entries {
		name := fmt.Sprintf("file-%d.txt", i)
		p := writeTempFile(t, localDir, name, []byte(fmt.Sprintf("payload-%d", i)))
		entries[i] = EnqueueEntry{
			SourcePath: p,
			Entry:      fileclient.Entry{Name: name, Size: int64(len(fmt.Sprintf("payload-%d", i)))},
		}
	}
	tasks, err := svc.EnqueueBatch(EnqueueBatchRequest{
		Owner:          OwnerDesktop,
		Session:        spec,
		TargetPath:     "/remote",
		Entries:        entries,
		ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("EnqueueBatch: %v", err)
	}
	if len(tasks) != 6 {
		t.Fatalf("enqueued %d tasks, want 6", len(tasks))
	}

	select {
	case <-reachedLimit:
	case <-time.After(3 * time.Second):
		t.Fatalf("did not reach MaxConcurrent=2")
	}
	// Give scheduler a brief moment to verify it never exceeds MaxConcurrent=2.
	time.Sleep(30 * time.Millisecond)
	if got := peak.Load(); got > 2 {
		t.Fatalf("peak concurrent workers = %d, exceeded MaxConcurrent=2", got)
	}
	if snap := svc.Snapshot(); snap.Summary.Running != 2 || snap.Summary.Queued != 4 {
		t.Fatalf("summary = %+v, want Running=2 Queued=4", snap.Summary)
	}

	close(gate)
	waitForCondition(t, 5*time.Second, "all 6 tasks done", func() bool {
		return svc.Snapshot().Summary.Done == 6
	})
	if got := peak.Load(); got != 2 {
		t.Fatalf("peak concurrent workers = %d, want exactly 2", got)
	}
}

func TestCancelByProfileWaitsForActiveWorkerDrain(t *testing.T) {
	remote := newMemRemoteFS()
	localDir := t.TempDir()
	fileA := writeTempFile(t, localDir, "a.bin", []byte("profile-a data"))
	fileB := writeTempFile(t, localDir, "b.bin", []byte("profile-b data"))

	workerEntered := make(chan struct{})
	workerCanceled := make(chan struct{})
	allowWorkerExit := make(chan struct{})
	allowBFinish := make(chan struct{})

	remote.onWrite = func(ctx context.Context, name string, data []byte) error {
		if strings.Contains(name, ".part") {
			// Distinguish profile-a vs profile-b by payload content.
			if bytes.Contains(data, []byte("profile-a")) {
				close(workerEntered)
				<-ctx.Done()
				close(workerCanceled)
				<-allowWorkerExit
				return ctx.Err()
			}
			<-allowBFinish
		}
		return nil
	}

	var persistCount atomic.Int32
	svc := New(Options{
		MaxConcurrent: 4,
		OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
			return remote.client(), nil
		},
		OnPersist: func(ctx context.Context, payload PersistPayload) error {
			persistCount.Add(1)
			return nil
		},
	})
	defer svc.Close()

	specA := testSessionSpec("profile-a", "view-a", "sftp", localDir)
	specB := testSessionSpec("profile-b", "view-b", "sftp", localDir)

	if _, err := svc.Enqueue(EnqueueRequest{
		Owner:          OwnerDesktop,
		Session:        specA,
		SourcePath:     fileA,
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "a.bin", Size: int64(len("profile-a data"))},
		ConflictPolicy: "overwrite",
	}); err != nil {
		t.Fatalf("enqueue A: %v", err)
	}
	if _, err := svc.Enqueue(EnqueueRequest{
		Owner:          OwnerDesktop,
		Session:        specB,
		SourcePath:     fileB,
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "b.bin", Size: int64(len("profile-b data"))},
		ConflictPolicy: "overwrite",
	}); err != nil {
		t.Fatalf("enqueue B: %v", err)
	}

	<-workerEntered

	cancelDone := make(chan error, 1)
	go func() {
		cancelDone <- svc.CancelByProfile(context.Background(), "profile-a")
	}()

	// Worker for profile-a must be cancelled, and CancelByProfile must still be waiting.
	<-workerCanceled
	select {
	case err := <-cancelDone:
		t.Fatalf("CancelByProfile returned prematurely before active worker drained: %v", err)
	default:
	}

	// New Enqueue for profile-a must be rejected while draining.
	if _, err := svc.Enqueue(EnqueueRequest{
		Owner:          OwnerDesktop,
		Session:        specA,
		SourcePath:     fileA,
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "a.bin", Size: int64(len("profile-a data"))},
		ConflictPolicy: "overwrite",
	}); !errcode.IsCode(err, "sessionUnavailableForTransfer") {
		t.Fatalf("Enqueue while draining = %v, want sessionUnavailableForTransfer", err)
	}

	// Release worker A; cleanup runs automatically and CancelByProfile drains cleanly.
	close(allowWorkerExit)
	select {
	case err := <-cancelDone:
		if err != nil {
			t.Fatalf("CancelByProfile failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("CancelByProfile timed out waiting for worker drain")
	}

	if svc.HasActiveForProfile("profile-a") {
		t.Fatalf("profile-a still has active tasks after CancelByProfile")
	}
	if persistCount.Load() == 0 {
		t.Fatalf("expected OnPersist to be called during CancelByProfile")
	}

	// Profile-b must complete unaffected.
	close(allowBFinish)
	waitForCondition(t, 5*time.Second, "profile-b done", func() bool {
		return svc.Snapshot().Summary.Done == 1
	})
	if got, ok := remote.getFile("/remote/b.bin"); !ok || string(got) != "profile-b data" {
		t.Fatalf("remote b.bin = %q (ok=%v)", got, ok)
	}
}

func TestCancelByProfileReportsCleanupBlocked(t *testing.T) {
	remote := newMemRemoteFS()
	localDir := t.TempDir()
	fileA := writeTempFile(t, localDir, "blocked.bin", []byte("partial temp data"))

	wrotePart := make(chan struct{})
	remote.onWrite = func(ctx context.Context, name string, _ []byte) error {
		if strings.Contains(name, ".part") {
			// Write one byte first so the staging file exists on remote, then block until cancel.
			remote.mu.Lock()
			remote.files[path.Clean(name)] = append(remote.files[path.Clean(name)], 'x')
			remote.mu.Unlock()
			close(wrotePart)
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	remote.removeErr = errors.New("permission denied removing staging part")

	svc := New(Options{
		MaxConcurrent: 2,
		OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
			return remote.client(), nil
		},
	})
	defer svc.Close()

	if _, err := svc.Enqueue(EnqueueRequest{
		Owner:          OwnerDesktop,
		Session:        testSessionSpec("profile-blocked", "view-1", "sftp", localDir),
		SourcePath:     fileA,
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "blocked.bin", Size: int64(len("partial temp data"))},
		ConflictPolicy: "overwrite",
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	<-wrotePart

	err := svc.CancelByProfile(context.Background(), "profile-blocked")
	if !errcode.IsCode(err, "sessionTransferCleanupBlocked") {
		t.Fatalf("CancelByProfile = %v, want sessionTransferCleanupBlocked", err)
	}
}

func TestResumedConflictSurvivesPreviousRunFinishing(t *testing.T) {
	s := New(Options{})
	defer s.Close()
	s.OnBackground(t.Context()) // Keep the requeued task from starting a new worker.
	task := &Task[SessionSpec]{Session: &SessionSpec{}}
	s.queue.Enqueue(task, s.queue.NewBatch(0))
	run := task.Begin(t.Context(), false)
	s.activeWorkers++
	if !task.Pause() || !task.Resume() {
		t.Fatal("could not requeue the interrupted task")
	}
	s.finishTask(task, run, false, ErrConflictCanceled)
	if got, ok := s.Task(task.ID); !ok || got.State != Queued {
		t.Fatalf("previous run removed the resumed task: %+v", got)
	}
}

func TestConflictResolutionCtxCancelTimeoutAndPrepareQuit(t *testing.T) {
	t.Run("TimeoutCancelsPromptAndTask", func(t *testing.T) {
		remote := newMemRemoteFS()
		remote.putFile("/remote/dup.txt", []byte("existing"))
		localDir := t.TempDir()
		src := writeTempFile(t, localDir, "dup.txt", []byte("new-content"))

		promptCanceled := make(chan error, 1)
		svc := New(Options{
			MaxConcurrent:   2,
			ConflictTimeout: 60 * time.Millisecond,
			OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
				return remote.client(), nil
			},
			ResolveConflict: func(ctx context.Context, req ConflictRequest) (ConflictDecision, error) {
				<-ctx.Done()
				promptCanceled <- ctx.Err()
				return ConflictDecision{}, ctx.Err()
			},
		})
		defer svc.Close()

		task, err := svc.Enqueue(EnqueueRequest{
			Owner:          OwnerDesktop,
			Session:        testSessionSpec("p-conf", "view-1", "sftp", localDir),
			SourcePath:     src,
			TargetPath:     "/remote",
			Entry:          fileclient.Entry{Name: "dup.txt", Size: int64(len("new-content"))},
			ConflictPolicy: "", // ask
		})
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}

		select {
		case err := <-promptCanceled:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("prompt ctx err = %v, want DeadlineExceeded", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("ResolveConflict ctx was not canceled on ConflictTimeout")
		}

		// Conflict timeout returns ErrConflictCanceled so task is removed cleanly.
		waitForCondition(t, 3*time.Second, "timed-out conflict task removed", func() bool {
			_, ok := svc.Task(task.ID)
			return !ok
		})
		// Existing destination must remain intact.
		if got, _ := remote.getFile("/remote/dup.txt"); string(got) != "existing" {
			t.Fatalf("existing file overwritten: %q", got)
		}
	})

	t.Run("PrepareQuitCancelsPromptPreservesPausedAndPersists", func(t *testing.T) {
		remote := newMemRemoteFS()
		remote.putFile("/remote/quit.txt", []byte("existing"))
		localDir := t.TempDir()
		src := writeTempFile(t, localDir, "quit.txt", []byte("new-content"))

		promptEntered := make(chan struct{})
		promptCtxDone := make(chan error, 1)
		var lastSaved *SavedSnapshot
		var saveMu sync.Mutex

		svc := New(Options{
			MaxConcurrent: 2,
			OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
				return remote.client(), nil
			},
			ResolveConflict: func(ctx context.Context, req ConflictRequest) (ConflictDecision, error) {
				close(promptEntered)
				<-ctx.Done()
				promptCtxDone <- ctx.Err()
				return ConflictDecision{}, ctx.Err()
			},
			OnPersist: func(ctx context.Context, payload PersistPayload) error {
				saveMu.Lock()
				lastSaved = payload.Snapshot
				saveMu.Unlock()
				return nil
			},
		})
		defer svc.Close()

		task, err := svc.Enqueue(EnqueueRequest{
			Owner:          OwnerDesktop,
			Session:        testSessionSpec("p-quit", "view-quit", "sftp", localDir),
			SourcePath:     src,
			TargetPath:     "/remote",
			Entry:          fileclient.Entry{Name: "quit.txt", Size: int64(len("new-content"))},
			ConflictPolicy: "", // ask
		})
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		<-promptEntered

		if err := svc.PrepareQuit(context.Background()); err != nil {
			t.Fatalf("PrepareQuit: %v", err)
		}

		select {
		case err := <-promptCtxDone:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("prompt ctx err = %v, want Canceled", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("ResolveConflict ctx was not canceled by PrepareQuit")
		}

		snap := svc.Snapshot()
		if !snap.Quitting {
			t.Fatalf("expected Snapshot.Quitting == true")
		}
		got, ok := svc.Task(task.ID)
		if !ok || got.State != Paused || got.Active {
			t.Fatalf("expected paused inactive task after PrepareQuit, got ok=%v task=%+v", ok, got)
		}
		saveMu.Lock()
		saved := lastSaved
		saveMu.Unlock()
		if saved == nil || len(saved.Tasks) != 1 || saved.Tasks[0].State != Paused {
			t.Fatalf("final persisted snapshot = %+v, want 1 paused task", saved)
		}
	})

	t.Run("ApplyAllResolvesSiblingPromptInBatch", func(t *testing.T) {
		remote := newMemRemoteFS()
		remote.putFile("/remote/one.txt", []byte("old-1"))
		remote.putFile("/remote/two.txt", []byte("old-2"))
		localDir := t.TempDir()
		f1 := writeTempFile(t, localDir, "one.txt", []byte("new-1"))
		f2 := writeTempFile(t, localDir, "two.txt", []byte("new-2"))

		bothEntered := make(chan struct{})
		var entered atomic.Int32
		releaseFirst := make(chan struct{})
		secondCtxDone := make(chan struct{})

		svc := New(Options{
			MaxConcurrent: 2,
			OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
				return remote.client(), nil
			},
			ResolveConflict: func(ctx context.Context, req ConflictRequest) (ConflictDecision, error) {
				n := entered.Add(1)
				if n == 2 {
					close(bothEntered)
				}
				if n == 1 {
					<-releaseFirst
					return ConflictDecision{Action: ConflictOverwrite, ApplyAll: true}, nil
				}
				// Second concurrent conflict should be auto-dismissed via ctx when ApplyAll triggers.
				<-ctx.Done()
				close(secondCtxDone)
				return ConflictDecision{}, ctx.Err()
			},
		})
		defer svc.Close()

		_, err := svc.EnqueueBatch(EnqueueBatchRequest{
			Owner:      OwnerDesktop,
			Session:    testSessionSpec("p-batch", "view-b", "sftp", localDir),
			TargetPath: "/remote",
			Entries: []EnqueueEntry{
				{SourcePath: f1, Entry: fileclient.Entry{Name: "one.txt", Size: 5}},
				{SourcePath: f2, Entry: fileclient.Entry{Name: "two.txt", Size: 5}},
			},
		})
		if err != nil {
			t.Fatalf("EnqueueBatch: %v", err)
		}

		<-bothEntered
		close(releaseFirst)

		select {
		case <-secondCtxDone:
		case <-time.After(3 * time.Second):
			t.Fatalf("sibling conflict prompt was not dismissed after ApplyAll")
		}

		waitForCondition(t, 2*time.Second, "both batch tasks overwritten", func() bool {
			snap := svc.Snapshot()
			if snap.Summary.Running == 0 && snap.Summary.Queued == 0 && snap.Summary.Done != 2 {
				t.Fatalf("tasks finished without Done==2: %+v", snap)
			}
			return snap.Summary.Done == 2
		})
		if got, _ := remote.getFile("/remote/one.txt"); string(got) != "new-1" {
			t.Fatalf("one.txt = %q, want new-1", got)
		}
		if got, _ := remote.getFile("/remote/two.txt"); string(got) != "new-2" {
			t.Fatalf("two.txt = %q, want new-2", got)
		}
	})
}

func TestOnBackgroundAndOnForeground(t *testing.T) {
	remote := newMemRemoteFS()
	localDir := t.TempDir()
	f1 := writeTempFile(t, localDir, "running.txt", []byte("run-data"))
	f2 := writeTempFile(t, localDir, "queued.txt", []byte("queue-data"))
	f3 := writeTempFile(t, localDir, "user-paused.txt", []byte("paused-data"))

	var blockWrites atomic.Bool
	blockWrites.Store(true)
	entered := make(chan struct{}, 4)

	remote.onOpenWrite = func(ctx context.Context, name string) error {
		if blockWrites.Load() {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}

	svc := New(Options{
		MaxConcurrent: 1,
		OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
			return remote.client(), nil
		},
	})
	defer svc.Close()

	spec := testSessionSpec("p-bg", "view-bg", "sftp", localDir)
	tRun, err := svc.Enqueue(EnqueueRequest{
		Owner: OwnerDesktop, Session: spec, SourcePath: f1, TargetPath: "/remote",
		Entry: fileclient.Entry{Name: "running.txt", Size: 8}, ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("enqueue tRun: %v", err)
	}
	<-entered

	tQueue, err := svc.Enqueue(EnqueueRequest{
		Owner: OwnerDesktop, Session: spec, SourcePath: f2, TargetPath: "/remote",
		Entry: fileclient.Entry{Name: "queued.txt", Size: 10}, ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("enqueue tQueue: %v", err)
	}
	tUserPaused, err := svc.Enqueue(EnqueueRequest{
		Owner: OwnerDesktop, Session: spec, SourcePath: f3, TargetPath: "/remote",
		Entry: fileclient.Entry{Name: "user-paused.txt", Size: 11}, ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("enqueue tUserPaused: %v", err)
	}
	if err := svc.Pause(tUserPaused.ID, OwnerDesktop); err != nil {
		t.Fatalf("pause tUserPaused: %v", err)
	}

	// Move to background: tRun pauses and drains; tQueue does NOT start while in background.
	svc.OnBackground(context.Background())

	snap := svc.Snapshot()
	if !snap.Background {
		t.Fatalf("expected Snapshot.Background == true")
	}
	gotRun, _ := svc.Task(tRun.ID)
	gotQueue, _ := svc.Task(tQueue.ID)
	gotUserPaused, _ := svc.Task(tUserPaused.ID)
	if gotRun.State != Paused || gotRun.Active {
		t.Fatalf("tRun after OnBackground = %+v, want Paused inactive", gotRun)
	}
	if gotQueue.State != Queued || gotQueue.Active {
		t.Fatalf("tQueue after OnBackground = %+v, want Queued inactive", gotQueue)
	}
	if gotUserPaused.State != Paused {
		t.Fatalf("tUserPaused after OnBackground = %+v, want Paused", gotUserPaused)
	}

	// Return to foreground: tRun and tQueue complete, while tUserPaused stays Paused.
	blockWrites.Store(false)
	svc.OnForeground()

	waitForCondition(t, 5*time.Second, "tRun and tQueue completed after OnForeground", func() bool {
		sRun, _ := svc.Task(tRun.ID)
		sQueue, _ := svc.Task(tQueue.ID)
		return sRun.State == Done && sQueue.State == Done
	})
	gotUserPaused, _ = svc.Task(tUserPaused.ID)
	if gotUserPaused.State != Paused {
		t.Fatalf("user-paused task must remain Paused after OnForeground, got %v", gotUserPaused.State)
	}
}

func TestRestoreAndEncodeSnapshotRoundTrip(t *testing.T) {
	localDir := t.TempDir()
	fSFTP := writeTempFile(t, localDir, "sftp.bin", []byte("sftp-bytes"))
	fFTP := writeTempFile(t, localDir, "ftp.bin", []byte("ftp-bytes"))
	fMCP := writeTempFile(t, localDir, "mcp.bin", []byte("mcp-bytes"))

	// Hold workers in background so tasks remain queued before encoding.
	svc1 := New(Options{MaxConcurrent: 2})
	defer svc1.Close()
	svc1.OnBackground(context.Background())

	sftpSpec := testSessionSpec("p-sftp", "tab-open", "sftp", localDir)
	sftpSpec.ConnectionID = "group-1"
	ftpSpec := testSessionSpec("p-ftp", "tab-closed", "ftp", localDir)
	mcpSpec := testSessionSpec("p-mcp", "", "sftp", localDir)
	mcpSpec.RestoreID = "mcp-restore-1"

	t1, err := svc1.Enqueue(EnqueueRequest{
		Owner: OwnerDesktop, Session: sftpSpec, SourcePath: fSFTP, TargetPath: "/remote",
		Entry: fileclient.Entry{Name: "sftp.bin", Size: 10}, ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("enqueue sftp: %v", err)
	}
	t2, err := svc1.Enqueue(EnqueueRequest{
		Owner: OwnerDesktop, Session: ftpSpec, SourcePath: fFTP, TargetPath: "/remote",
		Entry: fileclient.Entry{Name: "ftp.bin", Size: 9}, ConflictPolicy: "skip",
	})
	if err != nil {
		t.Fatalf("enqueue ftp: %v", err)
	}
	t3, err := svc1.Enqueue(EnqueueRequest{
		Owner: OwnerMCP, Session: mcpSpec, SourcePath: fMCP, TargetPath: "/remote",
		Entry: fileclient.Entry{Name: "mcp.bin", Size: 9}, ConflictPolicy: "rename",
		MCP: &MCPMeta{
			KeyID:        "key-rt",
			OperationID:  "op-rt",
			ConnectionID: "p-mcp",
			Identity:     "ident-rt",
			LocalRoot:    localDir,
			Conflict:     "rename",
		},
	})
	if err != nil {
		t.Fatalf("enqueue mcp: %v", err)
	}

	encoded, err := svc1.EncodeSnapshot()
	if err != nil {
		t.Fatalf("EncodeSnapshot: %v", err)
	}
	if err := encoded.Validate(); err != nil {
		t.Fatalf("encoded.Validate: %v", err)
	}

	// Simulate JSON disk round-trip.
	raw, err := json.Marshal(encoded)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var decoded SavedSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}

	var verifiedMCP atomic.Int32
	svc2 := New(Options{MaxConcurrent: 2})
	defer svc2.Close()

	err = svc2.Restore(&decoded, RestoreOptions{
		ActiveViews:   map[string]bool{"tab-open": true},
		KnownProfiles: map[string]bool{"p-sftp": true, "p-mcp": true}, // p-ftp removed from catalog
		SessionSpecs: map[string]SessionSpec{
			"tab-open": {GatewayScope: "custom-scope"},
		},
		VerifyMCP: func(task TaskSnapshot) (string, error) {
			verifiedMCP.Add(1)
			if task.MCPKeyID != "key-rt" || task.MCPOperationID != "op-rt" {
				return "", errors.New("mcp mismatch")
			}
			return "", nil
		},
	})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if verifiedMCP.Load() != 1 {
		t.Fatalf("VerifyMCP called %d times, want 1", verifiedMCP.Load())
	}

	r1, ok1 := svc2.Task(t1.ID)
	r2, ok2 := svc2.Task(t2.ID)
	r3, ok3 := svc2.Task(t3.ID)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("missing restored tasks: ok1=%v ok2=%v ok3=%v", ok1, ok2, ok3)
	}
	// Restored non-Done/non-Failed tasks must start Paused.
	if r1.State != Paused || r2.State != Paused || r3.State != Paused {
		t.Fatalf("restored states = (%v, %v, %v), want all Paused", r1.State, r2.State, r3.State)
	}
	// tab-open stays attached; tab-closed becomes detached while preserving RestoreID.
	if r1.ViewID != "tab-open" || r1.RestoreID != "tab-open" {
		t.Fatalf("r1 view/restore = (%q, %q)", r1.ViewID, r1.RestoreID)
	}
	if r2.ViewID != "" || r2.RestoreID != "tab-closed" {
		t.Fatalf("r2 view/restore = (%q, %q), want detached with RestoreID=tab-closed", r2.ViewID, r2.RestoreID)
	}
	if svc2.DetachedCount(map[string]bool{"tab-open": true}) != 1 {
		t.Fatalf("DetachedCount = %d, want 1", svc2.DetachedCount(map[string]bool{"tab-open": true}))
	}
	// Recover tab-closed via AttachView.
	svc2.AttachView([]int{r2.ID}, "tab-recovered")
	if got, _ := svc2.Task(r2.ID); got.ViewID != "tab-recovered" || got.RestoreID != "tab-recovered" {
		t.Fatalf("AttachView failed: %+v", got)
	}

	// Re-encoding from svc2 must also validate cleanly and preserve NextID/NextBatchID.
	reEncoded, err := svc2.EncodeSnapshot()
	if err != nil {
		t.Fatalf("second EncodeSnapshot: %v", err)
	}
	if reEncoded.NextID != encoded.NextID || reEncoded.NextBatchID != encoded.NextBatchID || len(reEncoded.Tasks) != 3 {
		t.Fatalf("reEncoded mismatch: got NextID=%d NextBatchID=%d Tasks=%d", reEncoded.NextID, reEncoded.NextBatchID, len(reEncoded.Tasks))
	}
	if r3.Owner != OwnerMCP || r3.MCPKeyID != "key-rt" || r3.MCPOperationID != "op-rt" || r3.MCPConnectionID != "p-mcp" {
		t.Fatalf("restored MCP metadata mismatch: %+v", r3)
	}

	// Invalid snapshot sets StoreErr.
	bad := &SavedSnapshot{Version: 999}
	svc3 := New(Options{})
	defer svc3.Close()
	if err := svc3.Restore(bad, RestoreOptions{}); err == nil {
		t.Fatalf("expected Restore error for invalid version")
	}
	if svc3.Snapshot().StoreErr == nil {
		t.Fatalf("expected StoreErr to be set after invalid Restore")
	}
}

func TestSnapshotImmutabilityAndMonotonicRevUnderRace(t *testing.T) {
	remote := newMemRemoteFS()
	localDir := t.TempDir()

	// Write enough data across 8 concurrent tasks so progress, manifest, and finish updates interleave heavily.
	payload := bytes.Repeat([]byte("burrow-transfer-race-check-"), 1024) // ~27 KB
	var paths []string
	for i := range 8 {
		name := fmt.Sprintf("race-%d.bin", i)
		paths = append(paths, writeTempFile(t, localDir, name, payload))
	}

	var manifestSaves, checkpointSaves atomic.Int64
	svc := New(Options{
		MaxConcurrent: 4,
		OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
			return remote.client(), nil
		},
		SaveManifest: func(ctx context.Context, update ManifestUpdate) error {
			manifestSaves.Add(1)
			return nil
		},
		SaveCheckpoint: func(ctx context.Context, update CheckpointUpdate) error {
			checkpointSaves.Add(1)
			return nil
		},
		OnPersist: func(ctx context.Context, payload PersistPayload) error {
			if err := payload.Snapshot.Validate(); err != nil {
				return err
			}
			return nil
		},
	})
	defer svc.Close()

	// Seed one failed task with ErrorText.Args so snapshot mutation tests verify deep cloning.
	badSvc := New(Options{
		OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
			return nil, errcode.Named("transferRecoverCount", "count", 42)
		},
	})
	defer badSvc.Close()
	badTask, err := badSvc.Enqueue(EnqueueRequest{
		Owner:          OwnerDesktop,
		Session:        testSessionSpec("p-err", "v-err", "sftp", localDir),
		SourcePath:     paths[0],
		TargetPath:     "/remote",
		Entry:          fileclient.Entry{Name: "race-0.bin", Size: int64(len(payload))},
		ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("enqueue badTask: %v", err)
	}
	waitForCondition(t, 3*time.Second, "badTask failed", func() bool {
		snap, ok := badSvc.Task(badTask.ID)
		return ok && snap.State == Failed
	})
	sA := badSvc.Snapshot()
	if sA.Tasks[0].ErrorText.Args == nil {
		t.Fatalf("expected ErrorText.Args to be populated")
	}
	sA.Tasks[0].ErrorText.Args["count"] = 999
	sA.Tasks[0].Entry.Name = "mutated"
	sA.Tasks = nil
	sB := badSvc.Snapshot()
	if len(sB.Tasks) != 1 || sB.Tasks[0].Entry.Name != "race-0.bin" || sB.Tasks[0].ErrorText.Args["count"] != 42 {
		t.Fatalf("mutating previous Snapshot corrupted service state: %+v", sB.Tasks)
	}

	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	readerErrs := make(chan error, 4)
	for range 4 {
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			var lastRev uint64
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				snap := svc.Snapshot()
				if snap.Rev < lastRev {
					readerErrs <- fmt.Errorf("non-monotonic Rev: %d < %d", snap.Rev, lastRev)
					return
				}
				lastRev = snap.Rev
				// Mutate returned snapshot aggressively to catch any aliasing under -race.
				for i := range snap.Tasks {
					snap.Tasks[i].Entry.Name = "tampered"
					snap.Tasks[i].SourcePath = "tampered"
					if snap.Tasks[i].ErrorText.Args != nil {
						snap.Tasks[i].ErrorText.Args["k"] = "v"
					}
				}
				snap.Tasks = nil
			}
		}()
	}

	spec := testSessionSpec("p-race", "view-race", "sftp", localDir)
	for i, p := range paths {
		name := fmt.Sprintf("race-%d.bin", i)
		if _, err := svc.Enqueue(EnqueueRequest{
			Owner:          OwnerDesktop,
			Session:        spec,
			SourcePath:     p,
			TargetPath:     "/remote",
			Entry:          fileclient.Entry{Name: name, Size: int64(len(payload))},
			ConflictPolicy: "overwrite",
		}); err != nil {
			t.Fatalf("enqueue %s: %v", name, err)
		}
	}

	waitForCondition(t, 10*time.Second, "all 8 race tasks done", func() bool {
		return svc.Snapshot().Summary.Done == 8
	})
	close(stopReaders)
	readerWG.Wait()
	close(readerErrs)
	for err := range readerErrs {
		t.Fatal(err)
	}

	finalSnap := svc.Snapshot()
	if finalSnap.Rev == 0 {
		t.Fatalf("expected positive Rev, got 0")
	}
	if len(finalSnap.Tasks) != 8 {
		t.Fatalf("expected 8 tasks, got %d", len(finalSnap.Tasks))
	}
	for i, task := range finalSnap.Tasks {
		wantName := fmt.Sprintf("race-%d.bin", i)
		if task.Entry.Name != wantName {
			t.Fatalf("task %d Entry.Name = %q, want %q (aliasing detected)", i, task.Entry.Name, wantName)
		}
		if got, ok := remote.getFile("/remote/" + wantName); !ok || !bytes.Equal(got, payload) {
			t.Fatalf("remote %s content mismatch (ok=%v len=%d)", wantName, ok, len(got))
		}
	}
	if manifestSaves.Load() == 0 || checkpointSaves.Load() == 0 {
		t.Fatalf("expected manifest/checkpoint saves, got manifest=%d checkpoint=%d", manifestSaves.Load(), checkpointSaves.Load())
	}
}

func TestConflictCancelAndPrepareQuitRollbackAndDownloadMCPHooks(t *testing.T) {
	t.Run("ConflictCancelCancelsBatchSiblings", func(t *testing.T) {
		remote := newMemRemoteFS()
		remote.putFile("/remote/c1.txt", []byte("old-1"))
		remote.putFile("/remote/c2.txt", []byte("old-2"))
		localDir := t.TempDir()
		f1 := writeTempFile(t, localDir, "c1.txt", []byte("new-1"))
		f2 := writeTempFile(t, localDir, "c2.txt", []byte("new-2"))

		svc := New(Options{
			MaxConcurrent: 1,
			OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
				return remote.client(), nil
			},
			ResolveConflict: func(ctx context.Context, req ConflictRequest) (ConflictDecision, error) {
				return ConflictDecision{Action: ConflictCancel}, nil
			},
		})
		defer svc.Close()

		_, err := svc.EnqueueBatch(EnqueueBatchRequest{
			Owner:      OwnerDesktop,
			Session:    testSessionSpec("p-cancel", "v-cancel", "sftp", localDir),
			TargetPath: "/remote",
			Entries: []EnqueueEntry{
				{SourcePath: f1, Entry: fileclient.Entry{Name: "c1.txt", Size: 5}},
				{SourcePath: f2, Entry: fileclient.Entry{Name: "c2.txt", Size: 5}},
			},
		})
		if err != nil {
			t.Fatalf("EnqueueBatch: %v", err)
		}

		waitForCondition(t, 3*time.Second, "cancelled batch drained", func() bool {
			return len(svc.Snapshot().Tasks) == 0 && svc.ActiveCount() == 0
		})
		if got, _ := remote.getFile("/remote/c1.txt"); string(got) != "old-1" {
			t.Fatalf("c1.txt overwritten: %q", got)
		}
		if got, _ := remote.getFile("/remote/c2.txt"); string(got) != "old-2" {
			t.Fatalf("c2.txt overwritten: %q", got)
		}
	})

	t.Run("PrepareQuitRollbackOnPersistFailureAndStoreErrGuard", func(t *testing.T) {
		localDir := t.TempDir()
		src := writeTempFile(t, localDir, "persist.txt", []byte("abc"))

		var failPersist atomic.Bool
		svc := New(Options{
			MaxConcurrent: 1,
			OnPersist: func(ctx context.Context, payload PersistPayload) error {
				if failPersist.Load() {
					return errors.New("disk full")
				}
				return nil
			},
		})
		defer svc.Close()
		svc.OnBackground(context.Background())

		if _, err := svc.Enqueue(EnqueueRequest{
			Owner: OwnerDesktop, Session: testSessionSpec("p-pf", "v-pf", "sftp", localDir),
			SourcePath: src, TargetPath: "/remote",
			Entry: fileclient.Entry{Name: "persist.txt", Size: 3}, ConflictPolicy: "overwrite",
			WaitDurable: true,
		}); err != nil {
			t.Fatalf("enqueue: %v", err)
		}

		failPersist.Store(true)
		if err := svc.PrepareQuit(context.Background()); err == nil {
			t.Fatalf("expected PrepareQuit to fail when OnPersist fails")
		}
		snap := svc.Snapshot()
		if snap.Quitting {
			t.Fatalf("expected Quitting rolled back to false on persist error")
		}
		if snap.WriteErr == nil {
			t.Fatalf("expected WriteErr to be recorded")
		}

		// StoreErr with non-empty tasks must block overwriting on PrepareQuit.
		svc.SetStoreErr(errors.New("corrupt journal"))
		if err := svc.PrepareQuit(context.Background()); !errcode.IsCode(err, "messageTransferHistoryCouldNotBeReadOverwritingBlocked") {
			t.Fatalf("PrepareQuit with StoreErr = %v, want messageTransferHistoryCouldNotBeReadOverwritingBlocked", err)
		}
	})

	t.Run("DownloadRemoteToLocalWithMCPHooksAndExecuteDirect", func(t *testing.T) {
		remote := newMemRemoteFS()
		remote.putFile("/remote/from-server.txt", []byte("downloaded-from-remote"))
		localDir := t.TempDir()

		var (
			preflightCalled  atomic.Int32
			wrapSourceCalled atomic.Int32
			mcpCheckCalled   atomic.Int32
			mcpFinishCalled  atomic.Int32
			mcpProgressCalls atomic.Int32
			mcpDoneCh        = make(chan TaskSnapshot, 1)
		)

		svc := New(Options{
			MaxConcurrent: 2,
			OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
				return remote.client(), nil
			},
			MCPPreflight: func(ctx context.Context, task TaskSnapshot) error {
				preflightCalled.Add(1)
				return nil
			},
			MCPWrapSource: func(task TaskSnapshot, client fileclient.Client) fileclient.Client {
				wrapSourceCalled.Add(1)
				return client
			},
			MCPCheck: func(ctx context.Context, task TaskSnapshot, source, target fileclient.Client, node *Node, destination string) error {
				mcpCheckCalled.Add(1)
				return nil
			},
			MCPFinish: func(ctx context.Context, task TaskSnapshot, node *Node, err error) error {
				mcpFinishCalled.Add(1)
				return nil
			},
			OnMCPProgress: func(ctx context.Context, taskID int, transferred, total int64) error {
				mcpProgressCalls.Add(1)
				return nil
			},
			OnMCPFinish: func(task TaskSnapshot, err error) {
				if err == nil && task.State == Done {
					mcpDoneCh <- task
				}
			},
		})
		defer svc.Close()

		_, err := svc.Enqueue(EnqueueRequest{
			Owner:          OwnerMCP,
			Session:        testSessionSpec("p-dl", "", "sftp", localDir),
			SourceRemote:   true,
			SourcePath:     "/remote/from-server.txt",
			TargetPath:     localDir,
			Entry:          fileclient.Entry{Name: "from-server.txt", Size: int64(len("downloaded-from-remote"))},
			ConflictPolicy: "overwrite",
			MCP: &MCPMeta{
				KeyID:        "key-dl",
				OperationID:  "op-dl",
				ConnectionID: "p-dl",
				Identity:     "ident-dl",
				LocalRoot:    localDir,
				Conflict:     "overwrite",
			},
		})
		if err != nil {
			t.Fatalf("enqueue MCP download: %v", err)
		}

		select {
		case done := <-mcpDoneCh:
			if done.Transferred != int64(len("downloaded-from-remote")) {
				t.Fatalf("downloaded bytes = %d, want %d", done.Transferred, len("downloaded-from-remote"))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for MCP download")
		}

		data, err := os.ReadFile(filepath.Join(localDir, "from-server.txt"))
		if err != nil || string(data) != "downloaded-from-remote" {
			t.Fatalf("downloaded local file = (%q, %v)", data, err)
		}
		if preflightCalled.Load() != 1 || wrapSourceCalled.Load() != 1 || mcpCheckCalled.Load() == 0 || mcpFinishCalled.Load() == 0 || mcpProgressCalls.Load() == 0 {
			t.Fatalf("MCP hooks not all invoked: preflight=%d wrap=%d check=%d finish=%d progress=%d",
				preflightCalled.Load(), wrapSourceCalled.Load(), mcpCheckCalled.Load(), mcpFinishCalled.Load(), mcpProgressCalls.Load())
		}

		// Verify ExecuteDirect uses shared queue locks cleanly.
		directSrc := writeTempFile(t, localDir, "direct.txt", []byte("direct-write"))
		localClient, err := fileclient.OpenLocalSource(context.Background(), directSrc)
		if err != nil {
			t.Fatalf("OpenLocalSource: %v", err)
		}
		defer localClient.Close()
		remoteClient := remote.client()
		defer remoteClient.Close()

		batch := &Batch{}
		batch.Policy.Store(int32(ConflictOverwrite))
		job := &Job{
			SourcePath:     directSrc,
			TargetPath:     "/remote",
			Name:           "direct.txt",
			Batch:          batch,
			DestinationKey: `"sftp"/"tester"/"p-dl.example.com"/22`,
			Temporary:      make(map[string]struct{}),
		}
		if err := svc.ExecuteDirect(context.Background(), job, localClient, remoteClient); err != nil {
			t.Fatalf("ExecuteDirect: %v", err)
		}
		if got, ok := remote.getFile("/remote/direct.txt"); !ok || string(got) != "direct-write" {
			t.Fatalf("remote direct.txt = %q (ok=%v)", got, ok)
		}
	})
}

func TestTaskSnapshotSessionIsolationAndReconcileViews(t *testing.T) {
	localDir := t.TempDir()
	src1 := writeTempFile(t, localDir, "r1.txt", []byte("one"))
	src2 := writeTempFile(t, localDir, "r2.txt", []byte("two"))

	svc := New(Options{MaxConcurrent: 1})
	defer svc.Close()
	svc.OnBackground(context.Background())

	s1 := testSessionSpec("p1", "view-a", "sftp", localDir)
	s2 := testSessionSpec("p2", "view-b", "sftp", localDir)
	t1, err := svc.Enqueue(EnqueueRequest{
		Owner: OwnerDesktop, Session: s1, SourcePath: src1, TargetPath: "/remote",
		Entry: fileclient.Entry{Name: "r1.txt", Size: 3}, ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("Enqueue(1): %v", err)
	}
	t2, err := svc.Enqueue(EnqueueRequest{
		Owner: OwnerDesktop, Session: s2, SourcePath: src2, TargetPath: "/remote",
		Entry: fileclient.Entry{Name: "r2.txt", Size: 3}, ConflictPolicy: "overwrite",
	})
	if err != nil {
		t.Fatalf("Enqueue(2): %v", err)
	}

	// Mutating TaskSnapshot.Session must not mutate live queue state.
	got1, ok := svc.Task(t1.ID)
	if !ok || got1.Session.ViewID != "view-a" || got1.Session.ProfileID != "p1" {
		t.Fatalf("Task(1) Session = %+v (ok=%v)", got1.Session, ok)
	}
	got1.Session.ViewID = "mutated"
	got1.Session.Endpoint.Name = "mutated"
	again1, _ := svc.Task(t1.ID)
	if again1.Session.ViewID != "view-a" || again1.Session.Endpoint.Name == "mutated" {
		t.Fatalf("TaskSnapshot.Session mutation leaked: %+v", again1.Session)
	}

	// ReconcileViews binds only active views and detaches inactive ones while preserving RestoreID.
	svc.ReconcileViews(map[string]bool{"view-a": true})
	if got := svc.TasksForView("view-a"); len(got) != 1 || got[0].ID != t1.ID {
		t.Fatalf("TasksForView(view-a) = %+v", got)
	}
	if got := svc.TasksForView("view-b"); len(got) != 0 {
		t.Fatalf("TasksForView(view-b) after detach = %+v", got)
	}
	detached, _ := svc.Task(t2.ID)
	if detached.ViewID != "" || detached.RestoreID != "view-b" {
		t.Fatalf("detached task = view=%q restore=%q", detached.ViewID, detached.RestoreID)
	}

	// Re-attaching view-b restores binding from preserved RestoreID.
	svc.ReconcileViews(map[string]bool{"view-a": true, "view-b": true})
	if got := svc.TasksForView("view-b"); len(got) != 1 || got[0].ID != t2.ID {
		t.Fatalf("TasksForView(view-b) after re-reconcile = %+v", got)
	}
}

func TestRejectedMCPAdmissionIsRemovedFromPendingWrites(t *testing.T) {
	dir := t.TempDir()
	firstWrite, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	saved := make(chan PersistPayload, 1)
	diskErr := errors.New("write failed")
	svc := New(Options{OnPersist: func(ctx context.Context, p PersistPayload) error {
		switch p.Revision {
		case 1:
			close(firstWrite)
			<-release
			return diskErr
		case 2:
			saved <- p
		}
		return nil
	}})
	defer svc.Close()
	defer unblock()
	svc.OnBackground(t.Context())
	req := EnqueueRequest{
		Owner: OwnerMCP, Session: testSessionSpec("profile", "", "sftp", dir),
		SourceRemote: true, SourcePath: "/remote/a", TargetPath: dir,
		Entry: fileclient.Entry{Name: "a", Size: 3}, ConflictPolicy: "overwrite",
		MCP: &MCPMeta{KeyID: "key", OperationID: "op", ConnectionID: "profile", Identity: "fixture", LocalRoot: dir},
	}
	done := make(chan error, 1)
	go func() { _, err := svc.Enqueue(req); done <- err }()
	select {
	case <-firstWrite:
	case err := <-done:
		t.Fatalf("enqueue returned before first write: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("first write did not start")
	}
	b, err := svc.Enqueue(EnqueueRequest{
		Session:      testSessionSpec("other", "view", "sftp", dir),
		SourceRemote: true, SourcePath: "/remote/b", TargetPath: dir, Entry: fileclient.Entry{Name: "b", Size: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	unblock()
	if err := <-done; !errors.Is(err, diskErr) {
		t.Fatalf("enqueue did not return write failure: %v", err)
	}
	select {
	case p := <-saved:
		q := p.Snapshot
		if err := q.Validate(); err != nil {
			t.Fatal(err)
		}
		if len(q.Tasks) != 1 || q.Tasks[0].ID != b.ID || len(q.Sessions) != 1 || len(q.Connections) != 1 ||
			len(q.Batches) != 1 || len(p.MCPTasks) != 0 || len(p.MCPFinalized) != 0 || len(p.PreserveManifest) != 1 {
			t.Fatalf("later write retained a rejected task: %+v, %+v", p, q)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second write did not complete")
	}
}

func TestAdmissionCancellationDistinguishesQueuedAndCommittingWrites(t *testing.T) {
	dir := t.TempDir()
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	svc := New(Options{OnPersist: func(_ context.Context, p PersistPayload) error {
		if p.Revision == 1 {
			close(started)
			<-release
		}
		if len(p.Snapshot.Tasks) != 1 || p.Snapshot.Tasks[0].Entry.Name != "first" {
			t.Errorf("unexpected durable tasks: %+v", p.Snapshot.Tasks)
		}
		return nil
	}})
	defer svc.Close()
	defer unblock()
	svc.OnBackground(t.Context())
	enqueue := func(ctx context.Context, name string) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := svc.Enqueue(EnqueueRequest{
				Context: ctx, WaitDurable: true, Session: testSessionSpec("p", "v", "sftp", dir),
				SourceRemote: true, SourcePath: "/remote/" + name, TargetPath: dir, Entry: fileclient.Entry{Name: name},
			})
			done <- err
		}()
		return done
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := enqueue(ctx, "first")
	select {
	case <-started:
	case err := <-first:
		t.Fatalf("first write did not start: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timeout starting first write")
	}
	second := enqueue(ctx, "second")
	waitForCondition(t, time.Second, "both requests queued", func() bool { return len(svc.Snapshot().Tasks) == 2 })
	cancel()
	select {
	case err := <-second:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("queued write was not cancelled: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queued cancellation waited for the in-flight writer")
	}
	unblock()
	if err := <-first; err != nil {
		t.Fatalf("already committed task was rejected: %v", err)
	}
	waitForCondition(t, time.Second, "only committed task persisted", func() bool {
		snap := svc.Snapshot()
		return len(snap.Tasks) == 1 && snap.Tasks[0].Persisted && snap.WriteErr == nil
	})
}

func TestDesktopEnqueueRejectsStoreErrAndRetriesTransientPersist(t *testing.T) {
	// 1. Desktop Enqueue / EnqueueBatch must fail and leave zero zombie tasks when StoreErr != nil.
	svcErr := New(Options{
		OnPersist: func(context.Context, PersistPayload) error { return nil },
	})
	defer svcErr.Close()
	svcErr.SetStoreErr(errors.New("corrupt transfer history"))

	srcDir := t.TempDir()
	dstDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "a.txt")
	if err := os.WriteFile(srcFile, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	entry := fileclient.Entry{Name: "a.txt", Size: 5}
	spec := testSessionSpec("p1", "v1", "sftp", srcDir)

	if _, err := svcErr.Enqueue(EnqueueRequest{
		Owner: OwnerDesktop, Session: spec, SourcePath: srcFile, TargetPath: dstDir, Entry: entry, WaitDurable: false,
	}); err == nil {
		t.Fatal("Enqueue succeeded with StoreErr != nil")
	}
	if _, err := svcErr.EnqueueBatch(EnqueueBatchRequest{
		Owner: OwnerDesktop, Session: spec, TargetPath: dstDir,
		Entries: []EnqueueEntry{{SourcePath: srcFile, Entry: entry}}, WaitDurable: false,
	}); err == nil {
		t.Fatal("EnqueueBatch succeeded with StoreErr != nil")
	}
	if got := len(svcErr.Snapshot().Tasks); got != 0 {
		t.Fatalf("zombie tasks left after rejected enqueue: %d", got)
	}
	if err := svcErr.PrepareQuit(t.Context()); err != nil {
		t.Fatalf("PrepareQuit blocked with empty queue: %v", err)
	}

	// 2. Transient OnPersist failure must automatically retry and clear WriteErr.
	var persistCalls atomic.Int32
	remote := newMemRemoteFS()
	svcRetry := New(Options{
		OnPersist: func(context.Context, PersistPayload) error {
			if persistCalls.Add(1) == 1 {
				return errors.New("transient sqlite busy")
			}
			return nil
		},
		OpenClient: func(context.Context, SessionSpec) (fileclient.Client, error) {
			return remote.client(), nil
		},
	})
	defer svcRetry.Close()
	svcRetry.mu.Lock()
	svcRetry.persistRetryBase = 15 * time.Millisecond
	svcRetry.mu.Unlock()

	task, err := svcRetry.Enqueue(EnqueueRequest{
		Owner: OwnerDesktop, Session: spec, SourcePath: srcFile, TargetPath: "/remote", Entry: entry, ConflictPolicy: "overwrite", WaitDurable: false,
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := svcRetry.Snapshot()
		if snap.WriteErr == nil && persistCalls.Load() >= 2 {
			if got, ok := svcRetry.Task(task.ID); ok && got.State == Done {
				return
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("transient persist failure did not recover: calls=%d writeErr=%v tasks=%+v",
		persistCalls.Load(), svcRetry.Snapshot().WriteErr, svcRetry.Snapshot().Tasks)
}
