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
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/fileclient"
)

type copyTestClient struct {
	fileclient.Client
	files     map[string][]byte
	fixed     *fileclient.Entry
	readErr   error
	removeErr error
}

func (c *copyTestClient) Stat(_ context.Context, name string) (fileclient.Entry, error) {
	data, ok := c.files[name]
	if !ok {
		return fileclient.Entry{}, fs.ErrNotExist
	}
	if c.fixed != nil {
		return *c.fixed, nil
	}
	return fileclient.Entry{Name: Base(true, name), Size: int64(len(data)), Mode: 0600, ModeKnown: true}, nil
}

func (c *copyTestClient) OpenRead(_ context.Context, name string, offset int64) (io.ReadCloser, error) {
	if c.readErr != nil {
		return nil, c.readErr
	}
	data, ok := c.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(data[offset:])), nil
}

func (c *copyTestClient) OpenWrite(_ context.Context, name string, offset int64, truncate bool) (io.WriteCloser, error) {
	if truncate {
		c.files[name] = nil
	} else if int64(len(c.files[name])) != offset {
		return nil, errors.New("unexpected write offset")
	}
	return copyTestWriter{files: c.files, name: name}, nil
}

func (c *copyTestClient) Rename(_ context.Context, from, to string, _ ...fileclient.RenameOptions) error {
	c.files[to] = c.files[from]
	delete(c.files, from)
	return nil
}

func (c *copyTestClient) Remove(_ context.Context, name string, directory bool) error {
	if directory && c.removeErr != nil {
		return c.removeErr
	}
	delete(c.files, name)
	return nil
}

type copyTestWriter struct {
	files map[string][]byte
	name  string
}

func (w copyTestWriter) Write(data []byte) (int, error) {
	w.files[w.name] = append(w.files[w.name], data...)
	return len(data), nil
}

func (copyTestWriter) Close() error { return nil }

type directoryCollisionClient struct {
	fileclient.Client
	destination    string
	appeared       bool
	mkdirConflict  error
	staleOnRetry   bool
	statsAfterRace int
}

func (c *directoryCollisionClient) Stat(ctx context.Context, name string) (fileclient.Entry, error) {
	entry, err := c.Client.Stat(ctx, name)
	if name == c.destination && c.appeared {
		c.statsAfterRace++
		if c.staleOnRetry && c.statsAfterRace == 2 {
			return fileclient.Entry{}, fs.ErrNotExist
		}
	}
	if name == c.destination && !c.appeared && errors.Is(err, fs.ErrNotExist) {
		if mkdirErr := c.Client.Mkdir(ctx, name); mkdirErr != nil {
			return entry, mkdirErr
		}
		c.appeared = true
	}
	return entry, err
}

func (c *directoryCollisionClient) Mkdir(ctx context.Context, name string) error {
	err := c.Client.Mkdir(ctx, name)
	if name == c.destination && errors.Is(err, fs.ErrExist) && c.mkdirConflict != nil {
		return c.mkdirConflict
	}
	return err
}

func TestCopyDirectoryHonorsPolicyWhenDestinationAppears(t *testing.T) {
	createErr := errors.New("directory create failed")
	for _, tt := range []struct {
		name          string
		policy        string
		skipped       bool
		mkdirConflict error
		staleOnRetry  bool
	}{
		{name: "skip", policy: "skip", skipped: true},
		{name: "keep both after a generic mkdir error", policy: "rename", mkdirConflict: createErr},
		{name: "contradictory metadata", policy: "rename", mkdirConflict: createErr, staleOnRetry: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			sourceDir, targetDir := t.TempDir(), t.TempDir()
			sourceName := filepath.Join(sourceDir, "folder")
			if err := os.Mkdir(sourceName, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sourceName, "entry.txt"), []byte("source"), 0600); err != nil {
				t.Fatal(err)
			}
			source := fileclient.NewLocal()
			t.Cleanup(func() { source.Close() })
			root, err := buildTransferManifest(ctx, source, false, sourceName)
			if err != nil {
				t.Fatal(err)
			}
			target := &directoryCollisionClient{
				Client: fileclient.NewLocal(), destination: filepath.Join(targetDir, "folder"), mkdirConflict: tt.mkdirConflict,
				staleOnRetry: tt.staleOnRetry,
			}
			t.Cleanup(func() { target.Close() })
			batch := &Batch{}
			batch.Policy.Store(int32(ParsePolicy(tt.policy)))
			// Both ends use ordinary local clients so the collision is reproducible
			// without network timing or a real remote connection.
			job := &Job{
				SourceRemote: true, SourcePath: sourceName, TargetPath: targetDir, Root: root, Total: root.Total,
				Name: "folder", DestinationKey: "local", Batch: batch, Temporary: make(map[string]struct{}),
			}
			err = job.Execute(ctx, &Run{}, source, target, &Locks{})
			if tt.staleOnRetry {
				if !errors.Is(err, createErr) || job.Root.Destination != "" {
					t.Fatalf("unconfirmed destination = %q, error = %v", job.Root.Destination, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(target.destination, "entry.txt")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("directory that appeared during the transfer was modified: %v", err)
			}
			if job.Root.Skipped != tt.skipped {
				t.Fatalf("skipped = %t, want %t", job.Root.Skipped, tt.skipped)
			}
			if !tt.skipped && !tt.staleOnRetry {
				name := filepath.Join(targetDir, "folder (2)", "entry.txt")
				data, err := os.ReadFile(name)
				if err != nil || string(data) != "source" {
					t.Fatalf("renamed copy = %q, error = %v", data, err)
				}
			}
		})
	}
}

func TestCopyChecksSourceBeforeReusingPrefix(t *testing.T) {
	for _, test := range []struct {
		name, source, staged string
		wantDone             bool
	}{
		{name: "unchanged prefix", source: "abcdef", staged: "abc", wantDone: true},
		{name: "changed prefix same metadata", source: "ABCdef", staged: "abc"},
		{name: "changed fully staged file", source: "ABCDEF", staged: "abcdef"},
		{name: "source grows during read", source: "abcdefg", staged: "abc"},
	} {
		t.Run(test.name, func(t *testing.T) {
			const sourceName, destination = "/source/file.txt", "/target/file.txt"
			part := "/target/.burrow-" + strings.Repeat("a", 32) + ".part"
			entry := fileclient.Entry{Name: "file.txt", Size: 6, Mode: 0600, ModeKnown: true}
			source := &copyTestClient{files: map[string][]byte{sourceName: []byte(test.source)}, fixed: &entry}
			target := &copyTestClient{files: map[string][]byte{part: []byte(test.staged)}}
			prefix := sha256.Sum256([]byte(test.staged))
			root := &Node{Source: sourceName, Destination: destination, Temporary: part, Entry: entry, Total: 6,
				Checkpoint: &Checkpoint{Offset: int64(len(test.staged)), Digest: hex.EncodeToString(prefix[:])}}
			job := &Job{Root: root, SourceRemote: true, Name: entry.Name, SourcePath: sourceName, TargetPath: "/target",
				Total: 6, DestinationKey: "local", Batch: &Batch{}, Temporary: map[string]struct{}{part: {}}}
			err := job.Execute(t.Context(), &Run{}, source, target, &Locks{})
			if test.wantDone {
				if err != nil || !root.Done || string(target.files[destination]) != test.source {
					t.Fatalf("destination = %q, done = %v, error = %v", target.files[destination], root.Done, err)
				}
				return
			}
			if err == nil || root.Done || target.files[destination] != nil {
				t.Fatalf("changed source committed, done = %v, error = %v", root.Done, err)
			}
			if len(target.files[part]) > int(entry.Size) || root.Checkpoint == nil || int(root.Checkpoint.Offset) != len(target.files[part]) {
				t.Fatalf("temporary file cannot be verified safely: %q, checkpoint %+v", target.files[part], root.Checkpoint)
			}
		})
	}
}

func TestDiscardStagePreservesRecoverableStateAfterPartialCleanup(t *testing.T) {
	stage := "/target/.burrow-" + strings.Repeat("b", 32) + ".part"
	part := stage + "/content"
	removeErr := errors.New("remove directory failed")
	target := &copyTestClient{files: map[string][]byte{part: []byte("data")}, removeErr: removeErr}
	node := &Node{Source: "/source/data.txt", Destination: "/target/data.txt", StageDirectory: stage, Temporary: part,
		Entry: fileclient.Entry{Name: "data.txt", Size: 4}, Total: 4}
	job := &Job{Root: node, Temporary: map[string]struct{}{stage: {}, part: {}}}
	if err := discardTransferStage(t.Context(), target, job, node); !errors.Is(err, removeErr) {
		t.Fatalf("discard = %v", err)
	}
	saved := SnapshotManifest(job)
	if saved.Root.Temporary != "" || saved.Root.StageDirectory != stage || len(saved.Temporary) != 1 || saved.Temporary[0] != stage {
		t.Fatalf("invalid temporary ownership after partial cleanup: %+v, %v", saved.Root, saved.Temporary)
	}
}

func TestVerifyCompletedTransferRejectsDifferentContents(t *testing.T) {
	const name = "/target/data.txt"
	target := &copyTestClient{files: map[string][]byte{name: []byte("different")}}
	baseline := sha256.Sum256([]byte("same size"))
	node := &Node{Destination: name, Done: true, Entry: fileclient.Entry{Size: 9}, Digest: hex.EncodeToString(baseline[:])}
	if err := verifyCompletedTransfers(t.Context(), target, node, &Run{}); err == nil {
		t.Fatal("target with different bytes was accepted")
	}
}

func TestVerifyCompletedWriteOnlyOverwriteUsesCommittedMetadata(t *testing.T) {
	const name = "/target/data.txt"
	committed := fileclient.Entry{Name: "data.txt", Size: 9, Mode: 0200, ModeKnown: true, Owner: "1000:1000"}
	target := &copyTestClient{files: map[string][]byte{name: []byte("same size")}, readErr: fs.ErrPermission, fixed: &committed}
	baseline := sha256.Sum256([]byte("same size"))
	node := &Node{Destination: name, Done: true, Entry: fileclient.Entry{Size: 9}, Staged: &committed,
		Approved: &fileclient.Entry{Mode: 0200, ModeKnown: true}, Digest: hex.EncodeToString(baseline[:])}
	if err := verifyCompletedTransfers(t.Context(), target, node, &Run{}); err != nil {
		t.Fatal(err)
	}
	changed := committed
	changed.Owner = "2000:2000"
	target.fixed = &changed
	if err := verifyCompletedTransfers(t.Context(), target, node, &Run{}); err == nil {
		t.Fatal("changed write-only target owner was accepted")
	}
}

func TestLocalDestinationRejectsAliasOfEarlierEntry(t *testing.T) {
	directory := t.TempDir()
	original, alias := filepath.Join(directory, "Data.txt"), filepath.Join(directory, "data.txt")
	if err := os.WriteFile(original, []byte("first entry"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(alias); errors.Is(err, fs.ErrNotExist) {
		// Use another spelling of the same inode even on a case-sensitive volume.
		if err := os.Link(original, alias); err != nil {
			t.Fatal(err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	target := fileclient.NewLocal()
	t.Cleanup(func() { target.Close() })
	run := &Run{localCompleted: map[string][]string{}}
	run.rememberLocalDestination(original)
	if err := run.checkLocalDestination(t.Context(), target, alias); err == nil {
		t.Fatal("a second source entry could replace the first entry through an alias")
	}
	if err := run.checkLocalDestination(t.Context(), target, filepath.Join(directory, "data (2).txt")); err != nil {
		t.Fatal(err)
	}
}
