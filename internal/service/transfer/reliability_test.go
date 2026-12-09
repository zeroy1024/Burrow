package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/internal/infra/localfs"
)

func TestLocksAncestorSymlinksAndImmediateReleaseOnSkipAndKeepBoth(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realDir := filepath.Join(base, "real")
	linkDir := filepath.Join(base, "link")
	if err := os.MkdirAll(realDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}

	// Ancestor symlinks must normalize to the same local lock key even before the file exists.
	var locks Locks
	job1 := &Job{DestinationKey: "local"}
	job2 := &Job{DestinationKey: "local"}
	rel1, err := locks.acquire(t.Context(), "local", filepath.Join(linkDir, "sub", "file.txt"), false, job1)
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel2()
	if _, err := locks.acquire(ctx2, "local", filepath.Join(realDir, "sub", "file.txt"), false, job2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected symlinked ancestor lock collision, got %v", err)
	}
	rel1()

	// chooseDestination must release abandoned locks immediately on Skip and Keep-Both iterations.
	duplicate := filepath.Join(base, "dup.txt")
	second := filepath.Join(base, "dup (2).txt")
	target := &copyTestClient{files: map[string][]byte{
		duplicate: []byte("existing"),
		second:    []byte("existing-2"),
	}}
	for _, tc := range []struct {
		name         string
		policy       int32
		wantReleased []string
		wantKept     string
	}{
		{name: "skip", policy: 2, wantReleased: []string{duplicate}},
		{name: "keep-both", policy: 3, wantReleased: []string{duplicate, second}, wantKept: filepath.Join(base, "dup (3).txt")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var qLocks Locks
			batch := &Batch{}
			batch.Policy.Store(tc.policy)
			owner := &Job{SourceRemote: true, DestinationKey: "remote", Batch: batch}
			other := &Job{SourceRemote: true, DestinationKey: "remote"}
			var heldReleases []func()
			reserve := func(name string, dir bool) (func(), error) {
				rel, err := qLocks.acquire(t.Context(), "remote", name, dir, owner)
				if err == nil {
					heldReleases = append(heldReleases, rel)
				}
				return rel, err
			}
			dest, _, chosenRel, skip, err := owner.chooseDestination(t.Context(), &Run{}, target, duplicate, fileclient.Entry{Name: "dup.txt"}, reserve)
			if err != nil {
				t.Fatal(err)
			}
			if tc.policy == 2 && !skip {
				t.Fatal("expected skip=true")
			}
			if tc.policy == 3 && (skip || dest != tc.wantKept || chosenRel == nil) {
				t.Fatalf("keep-both got dest=%q skip=%v rel=%v", dest, skip, chosenRel != nil)
			}
			for _, abandoned := range tc.wantReleased {
				rel, err := qLocks.acquire(t.Context(), "remote", abandoned, false, other)
				if err != nil {
					t.Fatalf("abandoned lock %q was still held: %v", abandoned, err)
				}
				rel()
			}
			if chosenRel != nil {
				ctxBusy, cancelBusy := context.WithTimeout(t.Context(), 20*time.Millisecond)
				defer cancelBusy()
				if _, err := qLocks.acquire(ctxBusy, "remote", tc.wantKept, false, other); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected chosen destination %q to remain locked, got %v", tc.wantKept, err)
				}
				chosenRel()
			}
			for _, r := range heldReleases {
				r()
			}
		})
	}
}

func TestQueueFinishCommitRaceAndPauseGuard(t *testing.T) {
	var q Queue[struct{}]
	batch := q.NewBatch(0)

	for _, pausedState := range []State{Paused, Queued} {
		task := &Task[struct{}]{Entry: fileclient.Entry{Name: "file.txt"}, TargetPath: "/dest"}
		q.Enqueue(task, batch)
		run := task.Begin(t.Context(), false)
		task.Job.Root = &Node{Destination: "/dest/renamed.txt"}
		task.State = pausedState

		if committed := q.Finish(task, run, false, nil); !committed {
			t.Fatalf("Finish with err==nil in state %v returned committed=false", pausedState)
		}
		if task.State != Done || task.Entry.Name != "renamed.txt" {
			t.Fatalf("task reverted to %v / %q, want Done / renamed.txt", task.State, task.Entry.Name)
		}
		if task.Pause() {
			t.Fatal("Pause succeeded on Done task")
		}
	}

	// Failed and already-Paused tasks must reject Pause().
	failedTask := &Task[struct{}]{Entry: fileclient.Entry{Name: "bad.txt"}}
	q.Enqueue(failedTask, batch)
	failedTask.State = Failed
	if failedTask.Pause() {
		t.Fatal("Pause succeeded on Failed task")
	}
	pausedTask := &Task[struct{}]{Entry: fileclient.Entry{Name: "p.txt"}}
	q.Enqueue(pausedTask, batch)
	if !pausedTask.Pause() {
		t.Fatal("Pause failed on Queued task")
	}
	if pausedTask.Pause() {
		t.Fatal("Pause succeeded on already-Paused task")
	}
}

type mockPrivateCleanupClient struct {
	copyTestClient
}

func (c *mockPrivateCleanupClient) CheckPrivateDirectory(context.Context, string, fileclient.StageDirectoryUse) error {
	return nil
}
func (c *mockPrivateCleanupClient) CheckLegacyStage(context.Context, string, fs.FileMode) error {
	return nil
}
func (c *mockPrivateCleanupClient) PreserveStageGroup(context.Context, string, string) error {
	return nil
}
func (c *mockPrivateCleanupClient) MkdirPrivate(context.Context, string) (bool, error) {
	return true, nil
}
func (c *mockPrivateCleanupClient) OpenPrivateWrite(ctx context.Context, name string, offset int64, truncate, _ bool) (io.WriteCloser, bool, error) {
	if truncate {
		c.files[name] = nil
	} else if _, ok := c.files[name]; !ok && offset == 0 {
		c.files[name] = nil
	} else if int64(len(c.files[name])) < offset {
		return nil, false, errors.New("unexpected write offset")
	}
	return copyTestWriter{files: c.files, name: name}, true, nil
}

func TestCrashBeforeFirstCheckpointRecoveryAndCleanup(t *testing.T) {
	const sourceName, destName = "/src/file.bin", "/dst/file.bin"
	stageDir := "/dst/.burrow-" + strings.Repeat("c", 32) + ".part"
	tempFile := stageDir + "/content"
	payload := []byte("0123456789")
	entry := fileclient.Entry{Name: "file.bin", Size: int64(len(payload)), Mode: 0600, ModeKnown: true}

	// Simulate crash right after node.Temporary + Checkpoint{Offset:0, Digest:emptySHA256}
	// are journaled, after partial bytes landed on the stage before any offset>0 checkpoint.
	source := &copyTestClient{files: map[string][]byte{sourceName: payload}, fixed: &entry}
	target := &mockPrivateCleanupClient{copyTestClient{files: map[string][]byte{tempFile: []byte("0123")}}}

	empty := sha256.Sum256(nil)
	zeroCP := &Checkpoint{Offset: 0, Digest: hex.EncodeToString(empty[:])}

	// 1. Cleanup must succeed on verified stage with Checkpoint.Offset==0 and entry.Size<=node.Entry.Size.
	cleanNode := &Node{
		Source: sourceName, Destination: destName, StageDirectory: stageDir, Temporary: tempFile,
		Entry: entry, Total: entry.Size, Checkpoint: &Checkpoint{Offset: zeroCP.Offset, Digest: zeroCP.Digest},
	}
	cleanJob := &Job{Root: cleanNode, Temporary: map[string]struct{}{stageDir: {}, tempFile: {}}}
	if err := Cleanup(t.Context(), target, cleanJob); err != nil {
		t.Fatalf("Cleanup failed on crash-before-checkpoint stage: %v", err)
	}
	if len(cleanJob.Temporary) != 0 {
		t.Fatalf("Cleanup left temporary entries: %v", cleanJob.Temporary)
	}

	// 2. Resume must rewrite cleanly from offset 0 when partial bytes exist with Checkpoint.Offset==0.
	target.files[tempFile] = []byte("stale")
	resumeNode := &Node{
		Source: sourceName, Destination: destName, StageDirectory: stageDir, Temporary: tempFile,
		Entry: entry, Total: entry.Size, Checkpoint: zeroCP,
	}
	resumeJob := &Job{
		Root: resumeNode, SourceRemote: true, Name: entry.Name, SourcePath: sourceName, TargetPath: "/dst",
		Total: entry.Size, DestinationKey: "local", Batch: &Batch{},
		Temporary: map[string]struct{}{stageDir: {}, tempFile: {}},
	}
	if err := resumeJob.Execute(t.Context(), &Run{}, source, target, &Locks{}); err != nil {
		t.Fatalf("resume after crash-before-checkpoint failed: %v", err)
	}
	if !resumeNode.Done || string(target.files[destName]) != string(payload) {
		t.Fatalf("resumed destination = %q, done=%v", target.files[destName], resumeNode.Done)
	}

	// 3. Normal copyNode must persist Checkpoint{Offset:0, Digest:emptySHA256} when journaling Temporary.
	freshSrc := &copyTestClient{files: map[string][]byte{sourceName: payload}, fixed: &entry}
	freshTarget := &mockPrivateCleanupClient{copyTestClient{files: map[string][]byte{}}}
	freshNode := &Node{Source: sourceName, Destination: destName, Entry: entry, Total: entry.Size}
	freshJob := &Job{
		Root: freshNode, SourceRemote: false, Name: entry.Name, SourcePath: sourceName, TargetPath: "/dst",
		Total: entry.Size, DestinationKey: "remote", Batch: &Batch{}, Temporary: map[string]struct{}{},
	}
	var sawInitialCheckpoint bool
	run := &Run{
		JournalNode: func(n *Node) error {
			if n.Temporary != "" && n.Checkpoint != nil && n.Checkpoint.Offset == 0 && n.Checkpoint.Digest == zeroCP.Digest {
				sawInitialCheckpoint = true
			}
			return nil
		},
	}
	if err := freshJob.Execute(t.Context(), run, freshSrc, freshTarget, &Locks{}); err != nil {
		t.Fatal(err)
	}
	if !sawInitialCheckpoint {
		t.Fatal("copyNode did not persist initial zero checkpoint alongside node.Temporary")
	}
}

func TestLocalWriteOnlyCommitRecovery(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(base, "dst")
	if err := os.MkdirAll(dstDir, 0700); err != nil {
		t.Fatal(err)
	}
	const srcFile = "/secret.txt"
	dstFile := filepath.Join(dstDir, "secret.txt")
	writeRestrictedLocalTestFile(t, dstFile, []byte("old"))

	fsys := newVFS(false)
	fsys.writeFile(srcFile, []byte("new-secret"), 0600)
	source := newMockSFTPClient(fsys, nil)
	t.Cleanup(func() { source.Close() })
	target, err := fileclient.OpenLocalRoot(t.Context(), dstDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { target.Close() })

	batch := &Batch{}
	batch.Policy.Store(1) // Overwrite
	job := &Job{
		SourceRemote: true, SourcePath: srcFile, TargetPath: dstDir, Name: "secret.txt",
		DestinationKey: "local", Batch: batch, Temporary: map[string]struct{}{},
	}
	stop := errors.New("stop at commit")
	err = job.Execute(t.Context(), &Run{
		JournalNode: func(n *Node) error {
			if n.Committing {
				return stop
			}
			return nil
		},
	}, source, target, &Locks{})
	if !errors.Is(err, stop) {
		t.Fatalf("did not stop at commit: %v", err)
	}

	// Retry must recover commit cleanly without failing on 0200 destination or 0200 stage.
	if err := job.Execute(t.Context(), &Run{}, source, target, &Locks{}); err != nil {
		t.Fatalf("write-only local commit recovery failed: %v", err)
	}
	checkRestrictedLocalTestFile(t, dstFile, []byte("new-secret"))
}

func writeRestrictedLocalTestFile(t *testing.T, name string, data []byte) {
	t.Helper()
	file, err := localfs.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0200)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		t.Fatal(err)
	}
}

func checkRestrictedLocalTestFile(t *testing.T, name string, want []byte) {
	t.Helper()
	info, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if err := localfs.CheckPrivate(name, info); err != nil {
			t.Fatalf("private ACL was not preserved for %s: %v", name, err)
		}
	} else {
		if mode := info.Mode().Perm(); mode != 0200 {
			t.Fatalf("mode for %s = %o, want 0200", name, mode)
		}
		if err := os.Chmod(name, 0600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(data, want) {
		t.Fatalf("recovered restricted file = %q, err=%v", data, err)
	}
}

type countingReadClient struct {
	copyTestClient
	entry fileclient.Entry
	reads int
}

func (c *countingReadClient) Stat(context.Context, string) (fileclient.Entry, error) {
	return c.entry, nil
}

func (c *countingReadClient) OpenRead(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	c.reads++
	return c.copyTestClient.OpenRead(ctx, name, offset)
}

func TestVerifyCompletedTransfersSkipsRedundantHashWhenStatMatches(t *testing.T) {
	const name = "/target/done.txt"
	now := time.Now().UTC().Truncate(time.Second)
	staged := fileclient.Entry{Name: "done.txt", Size: 4, Mode: 0600, ModeKnown: true, Owner: "1000:1000", Modified: now}
	target := &countingReadClient{
		copyTestClient: copyTestClient{files: map[string][]byte{name: []byte("data")}},
		entry:          staged,
	}
	sum := sha256.Sum256([]byte("data"))
	node := &Node{
		Destination: name, Done: true, Entry: staged, Staged: &staged, Digest: hex.EncodeToString(sum[:]),
	}
	if err := verifyCompletedTransfers(t.Context(), target, node, &Run{}); err != nil {
		t.Fatal(err)
	}
	if target.reads != 0 {
		t.Fatalf("expected 0 network reads when Stat matched committed Staged baseline, got %d", target.reads)
	}
}
