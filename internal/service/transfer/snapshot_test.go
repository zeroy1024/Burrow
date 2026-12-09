package transfer

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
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
			_, _, err := validateTransferNode(node, false, node.Source, "/target", owned, 0)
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
