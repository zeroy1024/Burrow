package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

func TestValidateMigrationChecksMCPTransferOwnership(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, DatabaseFilename))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ftp := profile.Endpoint{
		Name: "FTP", Host: "example.invalid", Protocol: "ftp", Port: 21,
		Config: profile.Config{ID: "site", Auth: "anonymous"},
	}
	owner := &transfer.MCPOwner{
		KeyID: "key", OperationID: "operation", ConnectionID: "site",
		Identity: "identity", LocalRoot: dir, CreatedAt: time.Now(),
	}
	saved := &transfer.SavedSnapshot{
		Version: 4, NextID: 1, NextBatchID: 1,
		Batches:  []transfer.SavedBatch{{ID: 1}},
		Sessions: []transfer.SavedSession{{ID: 1, Session: workspace.Session{Endpoint: ftp}}},
		Tasks: []transfer.SavedTask{{
			ID: 1, Session: 1, Batch: 1, Name: "example.txt", Entry: fileclient.Entry{Name: "example.txt"},
			State: transfer.Paused, SourcePath: filepath.Join(dir, "example.txt"), TargetPath: "/target", MCP: owner,
		}},
	}
	writeQueue := func() {
		t.Helper()
		encoded, err := EncodeTransfers(saved)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SaveTransfers(ctx, encoded); err != nil {
			t.Fatal(err)
		}
	}
	writeQueue()
	if err := ValidateDatabase(ctx, db, catalog.Options{}); !errcode.IsCode(err, "migrationTransferHistoryInvalid") {
		t.Fatalf("expected missing ownership to invalidate migration, got %v", err)
	}
	op := store.MCPOperation{
		ID: owner.OperationID, KeyID: owner.KeyID, ConnectionID: owner.ConnectionID,
		Action: "transfer", Status: "paused", StartedAt: owner.CreatedAt,
	}
	if err := db.MCPBegin(ctx, op, &store.MCPTask{
		ID: 1, OperationID: op.ID, KeyID: op.KeyID, ConnectionID: op.ConnectionID,
		State: "paused", CreatedAt: op.StartedAt, UpdatedAt: op.StartedAt,
	}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDatabase(ctx, db, catalog.Options{}); err != nil {
		t.Fatalf("matching ownership should allow migration: %v", err)
	}
	owner.KeyID = "different-key"
	writeQueue()
	if err := ValidateDatabase(ctx, db, catalog.Options{}); !errcode.IsCode(err, "messageMcpTransferOwnershipDoesNotMatchTheQueue") {
		t.Fatalf("expected mismatched ownership to invalidate migration, got %v", err)
	}
}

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
	saved := &transfer.SavedSnapshot{Version: 4, NextID: 1, NextBatchID: 1,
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

func TestEncodeTransfersIdempotentOnStepRefs(t *testing.T) {
	hop1 := profile.Endpoint{Name: "Bastion 1", Host: "bastion1.example.invalid", Protocol: "ssh", Port: 22, User: "ops", Config: profile.Config{ID: "hop1", Auth: "key", KeyID: "k1"}}
	hop2 := profile.Endpoint{Name: "Bastion 2", Host: "bastion2.example.invalid", Protocol: "ssh", Port: 2222, User: "ops", Config: profile.Config{ID: "hop2", Auth: "key", KeyID: "k2"}}
	hop3 := profile.Endpoint{Name: "Bastion 3", Host: "bastion3.example.invalid", Protocol: "ssh", Port: 2200, User: "ops", Config: profile.Config{ID: "hop3", Auth: "key", KeyID: "k3"}}
	target := profile.Endpoint{Name: "Target", Host: "app.example.invalid", Protocol: "sftp", Port: 22, User: "deploy", Config: profile.Config{ID: "app", Auth: "password"}}

	initial := &transfer.SavedSnapshot{
		Version:     4,
		NextID:      2,
		NextBatchID: 2,
		Connections: []transfer.SavedConnection{{
			ID:       1,
			Endpoint: target,
			Steps:    []profile.Endpoint{hop1, hop2},
		}},
	}

	enc1, err := EncodeTransfers(initial)
	if err != nil {
		t.Fatalf("first EncodeTransfers: %v", err)
	}
	if len(initial.Connections[0].Steps) != 2 || len(initial.Connections[0].StepRefs) != 0 {
		t.Fatalf("EncodeTransfers mutated caller connection: %+v", initial.Connections[0])
	}

	dec1, err := DecodeTransfers(enc1)
	if err != nil {
		t.Fatalf("first DecodeTransfers: %v", err)
	}
	if len(dec1.Connections) != 1 || len(dec1.Connections[0].Steps) != 2 || len(dec1.Connections[0].StepRefs) != 2 {
		t.Fatalf("first decoded connection = %+v, want 2 steps and 2 stepRefs", dec1.Connections)
	}

	// Re-encoding the decoded snapshot (which preserves StepRefs) must be
	// strictly idempotent rather than appending onto existing StepRefs.
	enc2, err := EncodeTransfers(dec1)
	if err != nil {
		t.Fatalf("second EncodeTransfers: %v", err)
	}
	if len(enc2.Connections) != 1 || !bytes.Equal(enc1.Connections[0].Value, enc2.Connections[0].Value) {
		t.Fatalf("second EncodeTransfers connection JSON diverged:\nfirst:  %s\nsecond: %s", enc1.Connections[0].Value, enc2.Connections[0].Value)
	}

	dec2, err := DecodeTransfers(enc2)
	if err != nil {
		t.Fatalf("second DecodeTransfers: %v", err)
	}
	if !reflect.DeepEqual(dec1, dec2) {
		t.Fatalf("round-trip snapshot mismatch:\nfirst:  %+v\nsecond: %+v", dec1, dec2)
	}

	// Replacing Steps on a decoded connection with stale StepRefs must rebuild
	// StepRefs from the new Steps without retaining dangling endpoint hashes.
	dec2.Connections[0].Steps = []profile.Endpoint{hop3}
	enc3, err := EncodeTransfers(dec2)
	if err != nil {
		t.Fatalf("third EncodeTransfers: %v", err)
	}
	dec3, err := DecodeTransfers(enc3)
	if err != nil {
		t.Fatalf("third DecodeTransfers: %v", err)
	}
	if !reflect.DeepEqual(dec3.Connections[0].Steps, []profile.Endpoint{hop3}) || len(dec3.Connections[0].StepRefs) != 1 {
		t.Fatalf("updated steps round-trip = %+v, want single hop3", dec3.Connections[0])
	}

	// Clearing Steps must also clear stale StepRefs.
	dec3.Connections[0].Steps = nil
	enc4, err := EncodeTransfers(dec3)
	if err != nil {
		t.Fatalf("fourth EncodeTransfers: %v", err)
	}
	dec4, err := DecodeTransfers(enc4)
	if err != nil {
		t.Fatalf("fourth DecodeTransfers: %v", err)
	}
	if len(dec4.Connections[0].Steps) != 0 || len(dec4.Connections[0].StepRefs) != 0 {
		t.Fatalf("cleared steps round-trip = %+v, want empty steps and stepRefs", dec4.Connections[0])
	}
}
