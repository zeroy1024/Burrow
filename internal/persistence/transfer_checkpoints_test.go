package persistence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/fileclient"
	"github.com/zeroy1024/Burrow/internal/profile"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/transfer"
	"github.com/zeroy1024/Burrow/internal/workspace"
)

func TestTransferCheckpointRecoveryPreservesManifestAndQueueState(t *testing.T) {
	ctx := t.Context()
	name := filepath.Join(t.TempDir(), "burrow.db")
	db, err := store.Open(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	local := filepath.Join(filepath.Dir(name), "uploads", "dir")
	rootEntry := fileclient.Entry{Name: "dir", Directory: true}
	first, second := &transfer.Node{Source: filepath.Join(local, "first"), Entry: fileclient.Entry{Name: "first", Size: 4}, Total: 4},
		&transfer.Node{Source: filepath.Join(local, "second"), Entry: fileclient.Entry{Name: "second", Size: 4}, Total: 4}
	root := &transfer.Node{Source: local, Entry: rootEntry, Total: 8, Children: []*transfer.Node{first, second}}
	job := &transfer.Job{Name: "dir", SourcePath: local, TargetPath: "/target", Root: root, Total: 8}
	ftp := profile.Endpoint{Name: "FTP", Host: "example.invalid", Protocol: "ftp", Port: 21, Config: profile.Config{ID: "site", Auth: "anonymous"}}
	saved := &transfer.Snapshot{Version: 4, NextID: 1, NextBatchID: 1,
		Batches: []transfer.SavedBatch{{ID: 1}}, Sessions: []transfer.SavedSession{{ID: 1, Session: workspace.Session{Endpoint: ftp}}},
		Tasks: []transfer.SavedTask{{ID: 1, Batch: 1, Session: 1, Entry: rootEntry, State: transfer.Running,
			Name: job.Name, SourcePath: local, TargetPath: job.TargetPath, Total: job.Total, Root: transfer.SnapshotManifest(job).Root}}}
	base, err := EncodeTransfers(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTransfers(ctx, base); err != nil {
		t.Fatal(err)
	}
	write := func(node *transfer.Node) {
		t.Helper()
		state, header, err := EncodeTransferCheckpoint(job, node)
		if err == nil {
			err = db.SaveTransferCheckpoint(ctx, 1, node.Source, state, header)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	root.Destination = "/target/dir (2)"
	write(root)
	first.Destination, first.Done, job.DoneBytes = root.Destination+"/first", true, 4
	write(first)
	second.Destination = root.Destination + "/second"
	second.StageDirectory = root.Destination + "/.burrow-" + strings.Repeat("a", 32) + ".part"
	second.Temporary = second.StageDirectory + "/content"
	checksum := sha256.Sum256([]byte("ab"))
	second.Checkpoint = &transfer.Checkpoint{Offset: 2, Digest: hex.EncodeToString(checksum[:])}
	write(second)

	saved.Tasks[0].State = transfer.Paused
	paused, err := EncodeTransfers(saved)
	if err != nil {
		t.Fatal(err)
	}
	paused.Tasks[0].PreserveManifest = true
	if err := db.SaveTransfers(ctx, paused); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	records, err := db.ReadTransfers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := DecodeTransfers(records)
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.Validate(); err != nil {
		t.Fatal(err)
	}
	task := restored.Tasks[0]
	if task.State != transfer.Paused || task.Entry.Name != "dir (2)" || task.DoneBytes != 4 || !task.Root.Children[0].Done ||
		task.Root.Children[1].Checkpoint == nil || task.Root.Children[1].Checkpoint.Offset != 2 || len(task.Temporary) != 2 {
		t.Fatalf("recovered wrong queue or checkpoint state: %+v", task)
	}
	rootJSON, err := json.Marshal(task.Root)
	if err != nil {
		t.Fatal(err)
	}
	pathsJSON, err := json.Marshal(task.Temporary)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveManifest(ctx, 1, store.Manifest{Root: rootJSON, Temporary: pathsJSON, Total: task.Total,
		Done: task.DoneBytes, SourcePath: task.SourcePath, TargetPath: task.TargetPath, EntryName: task.Entry.Name}); err != nil {
		t.Fatal(err)
	}
	records, err = db.ReadTransfers(ctx)
	if err != nil || len(records.Checkpoints) != 0 {
		t.Fatalf("compacted manifest left stale checkpoints: %v, %v", records.Checkpoints, err)
	}
}
