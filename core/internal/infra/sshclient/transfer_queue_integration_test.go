//go:build integration

package sshclient_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

func TestSSHIntegrationResumeQueuedUpload(t *testing.T) {
	for _, test := range []struct {
		name   string
		mode   fs.FileMode
		legacy bool
	}{{"new", 0, false}, {"private", 0600, false}, {"group-readable", 0640, false}, {"legacy-private", 0600, true}} {
		t.Run(test.name, func(t *testing.T) { resumeQueuedUpload(t, test.mode, test.legacy) })
	}
}

func resumeQueuedUpload(t *testing.T, mode fs.FileMode, legacy bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	conn := dialIntegrationConnection(t, sshFixture(t).config)
	release, err := conn.Retain()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	open := func() fileclient.Client {
		t.Helper()
		client, err := fileclient.NewSFTP(ctx, conn)
		if err != nil {
			t.Fatal(err)
		}
		return client
	}

	name := "queue-" + rand.Text() + ".bin"
	source, target := filepath.Join(t.TempDir(), name), "/home/burrow"
	payload := bytes.Repeat([]byte("Burrow"), 1<<20)
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	queue := &transfer.Queue[int]{}
	batch := queue.NewBatch(transfer.ParsePolicy("overwrite"))
	observer := open()
	defer observer.Close()
	destination := path.Join(target, name)
	if mode != 0 {
		old, err := observer.OpenWrite(ctx, destination, 0, true)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.WriteString(old, "original")
		if err := errors.Join(err, old.Close()); err != nil {
			t.Fatal(err)
		}
		if err := observer.(fileclient.PermissionSetter).Chmod(ctx, destination, mode); err != nil {
			t.Fatal(err)
		}
	}
	task := &transfer.Task[int]{Entry: fileclient.Entry{Name: name, Size: int64(len(payload))},
		SourcePath: source, TargetPath: target, Persisted: true}
	queue.Enqueue(task, batch)
	run := task.Begin(ctx, false)
	run.Ready <- transfer.ClientResult{Client: open()}
	checkpoint := make(chan int64)
	run.Journal = func() error {
		if cp := task.Job.Root.Checkpoint; cp != nil && cp.Offset < int64(len(payload)) {
			select {
			case checkpoint <- cp.Offset:
			case <-ctx.Done():
				return ctx.Err()
			}
			<-run.Context.Done()
			return run.Context.Err()
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- run.Work(task.Job, &queue.Locks, false, nil) }()
	var offset int64
	select {
	case offset = <-checkpoint:
	case err := <-done:
		t.Fatalf("worker ended before a partial checkpoint: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if !task.Pause() || !task.Resume() {
		t.Fatal("pause/resume rejected")
	}
	queue.Schedule(2, true, func(*int) bool { return false }, func(*transfer.Task[int], bool) {
		t.Fatal("resumed job acquired the manifest while its canceled worker still owned it")
	})
	err = <-done
	if !errors.Is(err, context.Canceled) || queue.Finish(task, run, false, err) || task.State != transfer.Queued {
		t.Fatalf("canceled worker changed resumed state to %v: %v", task.State, err)
	}

	saved := task.Snapshot(1)
	if mode != 0 {
		if saved.Root.StageDirectory == "" || saved.Root.Temporary != path.Join(saved.Root.StageDirectory, "content") {
			t.Fatal("private upload did not checkpoint its directory and content")
		}
		old, err := observer.OpenRead(ctx, destination, 0)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(old)
		if err := errors.Join(err, old.Close()); err != nil || string(body) != "original" {
			t.Fatalf("original changed while paused: %v", err)
		}
		if legacy {
			name := path.Join(target, ".burrow-00000000000000000000000000000001.part")
			if err := observer.Rename(ctx, saved.Root.Temporary, name, fileclient.RenameOptions{NoReplace: true}); err != nil {
				t.Fatal(err)
			}
			if err := observer.Remove(ctx, saved.Root.StageDirectory, true); err != nil {
				t.Fatal(err)
			}
			saved.Root.StageDirectory, saved.Root.Temporary = "", name
			saved.Temporary = []string{name}
		}
	}
	recovered := transfer.RestoreTask[int](saved, batch, nil, nil)
	if recovered.State != transfer.Paused || !recovered.Resume() {
		t.Fatal("restored job could not resume")
	}
	queue.Tasks = []*transfer.Task[int]{recovered}
	queue.Schedule(1, true, func(*int) bool { return false }, func(task *transfer.Task[int], cleanup bool) {
		run := task.Begin(ctx, cleanup)
		run.Ready <- transfer.ClientResult{Client: open()}
		err := run.Work(task.Job, &queue.Locks, cleanup, nil)
		if !queue.Finish(task, run, cleanup, err) || run.Written.Load() != int64(len(payload))-offset {
			t.Fatalf("resume wrote %d bytes from checkpoint %d: %v", run.Written.Load(), offset, err)
		}
	})
	if recovered.State != transfer.Done || len(recovered.Job.Temporary) != 0 {
		t.Fatal("restored job did not commit its staged file")
	}
	client := open()
	defer client.Close()
	if mode != 0 {
		entry, err := client.Stat(ctx, destination)
		if err != nil || entry.Mode.Perm() != mode {
			t.Fatalf("final permissions %v: %v", entry.Mode, err)
		}
	}
	stream, err := client.OpenRead(ctx, path.Join(target, name), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	data, err := io.ReadAll(stream)
	if err != nil || !bytes.Equal(data, payload) {
		t.Fatalf("committed contents differ: %v", err)
	}
}

func TestSSHIntegrationPrivateOverwriteRecovery(t *testing.T) {
	ctx := t.Context()
	conn := dialIntegrationConnection(t, sshFixture(t).config)
	target, err := fileclient.NewSFTP(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()

	for _, scenario := range []string{"before-rename", "after-rename", "legacy-ready", "legacy-write-only", "cancel-write-only", "dir-only-retry", "dir-only-cancel", "dir-only-foreign", "cancel", "unexpected-entry", "changed-content", "group-cannot-be-preserved"} {
		t.Run(scenario, func(t *testing.T) {
			name := "commit-" + rand.Text()
			localPath := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(localPath, []byte("updated data"), 0600); err != nil {
				t.Fatal(err)
			}
			src, err := fileclient.OpenLocalSource(ctx, localPath)
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			remotePath := path.Join("/srv/burrow-staging", name)
			if scenario == "group-cannot-be-preserved" {
				remotePath = path.Join("/srv/burrow-inherited", name)
			}
			write := func(file, data string) {
				t.Helper()
				f, err := target.OpenWrite(ctx, file, 0, true)
				if err != nil {
					t.Fatal(err)
				}
				_, err = io.WriteString(f, data)
				if err := errors.Join(err, f.Close()); err != nil {
					t.Fatal(err)
				}
			}
			assertText := func(file, want string) {
				t.Helper()
				f, err := target.OpenRead(ctx, file, 0)
				if err != nil {
					t.Fatal(err)
				}
				b, err := io.ReadAll(f)
				if err := errors.Join(err, f.Close()); err != nil || string(b) != want {
					t.Fatalf("unexpected contents of %s: %v", file, err)
				}
			}
			write(remotePath, "original")
			defer target.Remove(ctx, remotePath, false)
			mode := fs.FileMode(0640)
			if scenario == "legacy-write-only" || scenario == "cancel-write-only" {
				mode = 0200
				write(remotePath, "old contents")
			}
			if err := target.(fileclient.PermissionSetter).Chmod(ctx, remotePath, mode); err != nil {
				t.Fatal(err)
			}
			var locks transfer.Locks
			batch := &transfer.Batch{}
			batch.Policy.Store(1)
			job := &transfer.Job{Batch: batch, Name: name, SourcePath: localPath, TargetPath: path.Dir(remotePath), Temporary: map[string]struct{}{}}
			stop := errors.New("stop at the persisted commit intent")
			run := &transfer.Run{Context: ctx, Journal: func() error {
				if job.Root.Committing {
					return stop
				}
				return nil
			}}
			if strings.HasPrefix(scenario, "dir-only-") {
				var persisted *transfer.Manifest
				run.Journal = func() error {
					if job.Root.StageDirectory != "" && job.Root.Temporary == "" {
						persisted = transfer.SnapshotManifest(job)
					}
					if job.Root.Temporary != "" {
						return stop
					}
					return nil
				}
				if err := job.Execute(ctx, run, src, target, &locks); !errors.Is(err, stop) || persisted == nil {
					t.Fatalf("missing directory-only journal: %v", err)
				}
				part, dir := job.Root.Temporary, job.Root.StageDirectory
				job.Root = transfer.RestoreNode(persisted.Root)
				job.Temporary = map[string]struct{}{dir: {}}
				switch scenario {
				case "dir-only-retry":
					if err := job.Execute(ctx, &transfer.Run{Context: ctx}, src, target, &locks); err != nil {
						t.Fatal(err)
					}
					assertText(remotePath, "updated data")
				case "dir-only-cancel":
					if err := transfer.Cleanup(ctx, target, job); err != nil {
						t.Fatal(err)
					}
					assertText(remotePath, "original")
				case "dir-only-foreign":
					defer target.Remove(ctx, dir, true)
					defer target.Remove(ctx, part, false)
					write(part, "unrecognized data")
					if err := job.Execute(ctx, &transfer.Run{Context: ctx}, src, target, &locks); err == nil {
						t.Fatal("unrecognized data accepted")
					}
					if err := transfer.Cleanup(ctx, target, job); err == nil {
						t.Fatal("unrecognized data removed")
					}
					assertText(part, "unrecognized data")
					return
				}
				if _, err := target.Stat(ctx, dir); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("stage remains after recovery: %v", err)
				}
				return
			}
			atCommit := job.Execute(ctx, run, src, target, &locks)
			if scenario == "group-cannot-be-preserved" {
				if atCommit == nil || errors.Is(atCommit, stop) || job.Root.Committing {
					t.Fatal("unpreservable group reached commit")
				}
				assertText(remotePath, "original")
				if err := transfer.Cleanup(ctx, target, job); err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(atCommit, stop) {
				t.Fatalf("did not reach commit intent: %v", atCommit)
			}
			part, dir := job.Root.Temporary, job.Root.StageDirectory
			if dir == "" || part != path.Join(dir, "content") {
				t.Fatal("missing private stage at commit")
			}
			if mode&0400 != 0 {
				assertText(remotePath, "original")
			}
			switch scenario {
			case "legacy-ready", "legacy-write-only":
				legacy := path.Join(path.Dir(dir), ".burrow-"+rand.Text()+".part")
				if err := target.Rename(ctx, part, legacy, fileclient.RenameOptions{NoReplace: true}); err != nil {
					t.Fatal(err)
				}
				if err := target.Remove(ctx, dir, true); err != nil {
					t.Fatal(err)
				}
				job.Root.Temporary, job.Root.StageDirectory = legacy, ""
				job.Temporary = map[string]struct{}{legacy: {}}
			case "after-rename":
				// The server applied the request but the client did not receive its reply.
				if err := target.Rename(ctx, part, remotePath); err != nil {
					t.Fatal(err)
				}
			case "unexpected-entry", "changed-content":
				defer target.Remove(ctx, dir, true)
				defer target.Remove(ctx, part, false)
				if scenario == "unexpected-entry" {
					extra := path.Join(dir, "unrecognized")
					write(extra, "unrelated")
					defer target.Remove(ctx, extra, false)
				} else {
					write(part, "changed data")
				}
				if err := transfer.Cleanup(ctx, target, job); err == nil {
					t.Fatal("cleanup accepted unexpected data")
				}
				assertText(remotePath, "original")
				if _, err := target.Stat(ctx, part); err != nil {
					t.Fatal("cleanup removed the part before validation")
				}
				return
			case "cancel", "cancel-write-only":
				if err := transfer.Cleanup(ctx, target, job); err != nil {
					t.Fatal(err)
				}
				if mode&0400 == 0 {
					entry, err := target.Stat(ctx, remotePath)
					if err != nil || entry.Mode.Perm() != mode {
						t.Fatalf("original permissions changed: %v %v", entry.Mode, err)
					}
					if err := target.(fileclient.PermissionSetter).Chmod(ctx, remotePath, 0600); err != nil {
						t.Fatal(err)
					}
					assertText(remotePath, "old contents")
				} else {
					assertText(remotePath, "original")
				}
			}
			if scenario != "cancel" && scenario != "cancel-write-only" {
				if err := job.Execute(ctx, &transfer.Run{Context: ctx}, src, target, &locks); err != nil {
					t.Fatal(err)
				}
				entry, err := target.Stat(ctx, remotePath)
				if err != nil || entry.Mode.Perm() != mode {
					t.Fatalf("destination mode %v: %v", entry.Mode, err)
				}
				if mode.Perm()&0400 == 0 {
					if err := target.(fileclient.PermissionSetter).Chmod(ctx, remotePath, 0600); err != nil {
						t.Fatal(err)
					}
				}
				assertText(remotePath, "updated data")
			}
			if _, err := target.Stat(ctx, dir); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("staging directory remains: %v", err)
			}
		})
	}
}
