package transfer

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
)

func TestValidateTransferNodePrivateDirectory(t *testing.T) {
	// Retain the old prefix to cover journals saved before the rename.
	stage := "/target/.sshdesk-" + strings.Repeat("a", 32) + ".part"
	source := filepath.Join(t.TempDir(), "data.txt")
	for _, tt := range []struct {
		name               string
		directory, content string
		valid              bool
	}{
		{"owned private directory and content", stage, stage + "/content", true},
		{"directory outside destination", "/other/.sshdesk-" + strings.Repeat("a", 32) + ".part", stage + "/content", false},
		{"content outside private directory", stage, "/target/other", false},
		{"content traverses private directory", stage, stage + "/../other", false},
		{"unowned directory name", "/target/saved-files", "/target/saved-files/content", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			node := &SavedNode{Source: source, Destination: "/target/data.txt",
				StageDirectory: tt.directory, Temporary: tt.content, Entry: fileclient.Entry{Name: "data.txt", Size: 4}, Total: 4}
			owned := make(map[string]bool)
			_, _, err := validateTransferNode(node, false, node.Source, "/target", owned, 0, false)
			if (err == nil) != tt.valid {
				t.Fatalf("valid=%v: %v", tt.valid, err)
			}
			if tt.valid && (len(owned) != 2 || !owned[tt.directory] || !owned[tt.content]) {
				t.Fatal("private directory and content must both belong to the recoverable task")
			}
		})
	}
}

func TestActiveSnapshotKeepsEntryNameFromItsManifest(t *testing.T) {
	entry := fileclient.Entry{Name: "data.txt"}
	task := &Task[int]{Entry: entry, Job: &Job{Name: entry.Name, Batch: &Batch{},
		Root: &Node{Source: "/source/data.txt", Entry: entry}}}
	run := task.Begin(t.Context(), false)
	t.Cleanup(run.Cancel)
	task.Entry.Name = "data (2).txt"
	if saved := task.Snapshot(1); saved.Entry.Name != entry.Name {
		t.Fatalf("uncheckpointed destination leaked into the saved entry: %q", saved.Entry.Name)
	}
}

func TestRepairLegacyTasksNormalizesOnlyKnownInconsistentFields(t *testing.T) {
	stage := "/target/.burrow-" + strings.Repeat("b", 32) + ".part"
	staged := &fileclient.Entry{Size: 4}
	digest := strings.Repeat("0", 64)
	saved := SavedSnapshot{
		Sessions: []SavedSession{{ID: 1, Session: workspace.Session{Endpoint: profile.Endpoint{Protocol: "ftp"}}}},
		Tasks: []SavedTask{
			{Session: 1, SourceRemote: true, SourcePath: "/source/data.txt", Name: "data.txt",
				Root: &SavedNode{Entry: fileclient.Entry{Name: "DATA.txt"}}},
			{Temporary: []string{stage}, Root: &SavedNode{StageDirectory: stage, Temporary: stage + "/content", Entry: *staged,
				Staged: staged, Partial: staged, Digest: digest, Checkpoint: &Checkpoint{Offset: 4, Digest: digest}}},
			{Temporary: []string{stage}, Root: &SavedNode{StageDirectory: stage, Temporary: stage + "/unknown", Entry: *staged,
				Staged: staged, Partial: staged, Digest: digest, Checkpoint: &Checkpoint{Offset: 4, Digest: digest}}},
		},
	}
	saved.RepairLegacyTasks()
	if saved.Tasks[0].Root.Entry.Name != "data.txt" || saved.Tasks[1].Root.Temporary != "" || saved.Tasks[1].Root.Checkpoint != nil ||
		saved.Tasks[2].Root.Temporary != stage+"/unknown" || len(saved.Tasks[1].Temporary) != 1 {
		t.Fatal("legacy records were not repaired within their ownership bounds")
	}
}

func TestTaskErrorTextRoundTripAndSentinel(t *testing.T) {
	wrapped := fmt.Errorf("conflict: %w", ErrConflictCanceled)
	if !errors.Is(wrapped, ErrConflictCanceled) {
		t.Fatal("ErrConflictCanceled did not match wrapped error via errors.Is")
	}
	if !errcode.IsCode(wrapped, errcode.Code("messageTransferCancelled")) {
		t.Fatal("ErrConflictCanceled missing expected errcode.Code")
	}

	batch := &Batch{ID: 1}
	task := &Task[int]{
		ID:        1,
		State:     Failed,
		ErrorText: errcode.Key("messageTemporaryFilesAwaitingCleanupAfterCancellation"),
		Job:       &Job{Name: "a.txt", Batch: batch},
	}
	saved := task.Snapshot(1)
	if saved.Error == "" || saved.Error != task.ErrorText.String() {
		t.Fatalf("Snapshot Error = %q, want %q", saved.Error, task.ErrorText.String())
	}
	restored := RestoreTask[int](saved, batch, nil, nil)
	if restored.ErrorText.String() != saved.Error {
		t.Fatalf("RestoreTask ErrorText = %q, want %q", restored.ErrorText.String(), saved.Error)
	}
}

func TestCompletedDirectoryPrunesManifestChildrenAndValidates(t *testing.T) {
	makeSession := func() SavedSession {
		return SavedSession{
			ID: 1,
			Session: workspace.Session{
				Endpoint: profile.Endpoint{
					Name: "ftp", Host: "example.invalid", Protocol: "ftp", Port: 21,
					Config: profile.Config{ID: "site", Auth: "anonymous"},
				},
			},
		}
	}

	// Build a large completed directory tree with both copied and skipped files.
	dst := t.TempDir()
	dstBigDir := filepath.Join(dst, "bigdir")
	const fileCount = 5000
	children := make([]*Node, 0, fileCount)
	var copiedTotal, originalTotal int64
	for i := range fileCount {
		name := fmt.Sprintf("file-%04d.bin", i)
		size := int64(1024 + i)
		skipped := i%10 == 0
		child := &Node{
			Source: "/src/bigdir/" + name,
			Entry:  fileclient.Entry{Name: name, Size: size},
			Total:  size,
		}
		if skipped {
			child.Skipped = true
		} else {
			child.Destination = filepath.Join(dstBigDir, name)
			child.Done = true
			copiedTotal += size
		}
		originalTotal += size
		children = append(children, child)
	}
	batch := &Batch{ID: 1}
	job := &Job{
		SourceRemote: true,
		SourcePath:   "/src/bigdir",
		TargetPath:   dst,
		Name:         "bigdir",
		Batch:        batch,
		Total:        copiedTotal,
		DoneBytes:    copiedTotal,
		Temporary:    map[string]struct{}{},
		Root: &Node{
			Source:      "/src/bigdir",
			Destination: dstBigDir,
			Entry:       fileclient.Entry{Name: "bigdir", Directory: true},
			Children:    children,
			Total:       originalTotal,
			Done:        true,
		},
	}
	task := &Task[int]{
		ID:           1,
		Entry:        fileclient.Entry{Name: "bigdir", Directory: true},
		SourceRemote: true,
		SourcePath:   "/src/bigdir",
		TargetPath:   dst,
		Total:        copiedTotal,
		Transferred:  copiedTotal,
		Job:          job,
	}
	run := task.Begin(t.Context(), false)
	var q Queue[int]
	q.Tasks = []*Task[int]{task}

	if !q.Finish(task, run, false, nil) {
		t.Fatal("Queue.Finish did not report completion")
	}
	if task.State != Done {
		t.Fatalf("task.State = %v, want Done", task.State)
	}
	if len(task.Job.Root.Children) != 0 {
		t.Fatalf("expected completed directory root children pruned, got %d", len(task.Job.Root.Children))
	}
	if task.Job.Root.Total != copiedTotal {
		t.Fatalf("root.Total = %d, want %d", task.Job.Root.Total, copiedTotal)
	}

	snap := SavedSnapshot{
		Version:     4,
		NextBatchID: 1,
		NextID:      1,
		Batches:     []SavedBatch{{ID: 1}},
		Sessions:    []SavedSession{makeSession()},
		Tasks:       []SavedTask{task.Snapshot(1)},
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("Validate failed on compacted Done directory: %v", err)
	}

	// Ensure incomplete tasks still cannot omit child manifests.
	tampered := snap
	tampered.Tasks = []SavedTask{snap.Tasks[0]}
	tampered.Tasks[0].State = Paused
	if err := tampered.Validate(); err == nil {
		t.Fatal("Validate accepted a Paused directory task with pruned children and non-zero Total")
	}

	// Entire root directory skipped also compacts and validates.
	skippedJob := &Job{
		SourceRemote: true,
		SourcePath:   "/src/skipdir",
		TargetPath:   dst,
		Name:         "skipdir",
		Batch:        batch,
		Total:        0,
		DoneBytes:    0,
		Temporary:    map[string]struct{}{},
		Root: &Node{
			Source:   "/src/skipdir",
			Entry:    fileclient.Entry{Name: "skipdir", Directory: true},
			Children: []*Node{{Source: "/src/skipdir/a.txt", Entry: fileclient.Entry{Name: "a.txt", Size: 10}, Total: 10}},
			Total:    10,
			Skipped:  true,
		},
	}
	skippedTask := &Task[int]{
		ID: 2, Entry: fileclient.Entry{Name: "skipdir", Directory: true},
		SourceRemote: true, SourcePath: "/src/skipdir", TargetPath: dst,
		Job: skippedJob,
	}
	skipRun := skippedTask.Begin(t.Context(), false)
	if !q.Finish(skippedTask, skipRun, false, nil) {
		t.Fatal("Queue.Finish did not complete skipped root directory")
	}
	if len(skippedTask.Job.Root.Children) != 0 || skippedTask.Job.Root.Total != 0 {
		t.Fatalf("skipped root not compacted: children=%d total=%d", len(skippedTask.Job.Root.Children), skippedTask.Job.Root.Total)
	}
	snap.NextID = 2
	snap.Tasks = append(snap.Tasks, skippedTask.Snapshot(1))
	if err := snap.Validate(); err != nil {
		t.Fatalf("Validate failed on compacted skipped directory: %v", err)
	}
}
