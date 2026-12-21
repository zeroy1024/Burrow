//go:build integration

package fileclient

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSFTPPrivateStageDirectory(t *testing.T) {
	owner := sftpFixtureConnection(t)
	client, err := NewSFTP(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var fixture struct{ Container, Address string }
	raw, err := os.ReadFile(filepath.Join(os.Getenv("BURROW_TEST_DIR"), "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fixture); err != nil || fixture.Address != os.Getenv("BURROW_TEST_ADDRESS") || !strings.HasPrefix(fixture.Container, "burrow-integration-") {
		t.Fatal("expected the dedicated loopback Docker fixture")
	}
	asOtherUser := func(flag, name string, want bool) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "docker", "exec", "--user", "nobody", fixture.Container, "test", flag, name)
		err := cmd.Run()
		var exit *exec.ExitError
		if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
			t.Fatal(err)
		}
		if (err == nil) != want {
			t.Fatalf("nobody: test %s %s: %v; want %t", flag, name, err, want)
		}
	}

	root := "/srv/burrow-staging"
	asOtherUser("-x", root, true)
	name := path.Join(root, ".burrow-"+rand.Text()+".part")
	dir := client.(PrivateStageDirectory)
	created, err := dir.MkdirPrivate(t.Context(), name)
	if err != nil || !created {
		t.Fatalf("create directory: created=%v, err=%v", created, err)
	}
	defer client.Remove(t.Context(), name, true)
	if err := dir.CheckPrivateDirectory(t.Context(), name, StageEmpty); err != nil {
		t.Fatal(err)
	}
	asOtherUser("-x", name, false)
	if again, err := dir.MkdirPrivate(t.Context(), name); again || !errors.Is(err, fs.ErrExist) {
		t.Fatalf("directory collision: %t %v", again, err)
	}
	part := path.Join(name, "content")
	private := client.(PrivateStageWriter)
	output, created, err := private.OpenPrivateWrite(t.Context(), part, 0, false, true)
	if err != nil || !created {
		t.Fatalf("create content: %t %v", created, err)
	}
	defer removeSFTPTestFile(t, client, part)
	if _, err := io.WriteString(output, "confirmed-"); err != nil {
		output.Close()
		t.Fatal(err)
	}
	asOtherUser("-r", part, false)
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	if err := dir.CheckPrivateDirectory(t.Context(), name, StageWithContent); err != nil {
		t.Fatal(err)
	}
	if err := dir.CheckPrivateDirectory(t.Context(), name, StageEmpty); err == nil {
		t.Fatal("unclaimed content was accepted")
	}
	if conflict, created, err := private.OpenPrivateWrite(t.Context(), part, 0, true, true); conflict != nil || created || err == nil {
		t.Fatal("existing content was opened on exclusive create")
	}
	output, _, err = private.OpenPrivateWrite(t.Context(), part, 10, false, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.WriteString(output, "remainder")
	if err := errors.Join(err, output.Close()); err != nil {
		t.Fatal(err)
	}
	sftpTestContent(t, client, part, "confirmed-remainder")
	if created, err := dir.MkdirPrivate(t.Context(), path.Join("/tmp", path.Base(name))); created || err == nil {
		t.Fatal("shared writable parent accepted")
	}
}

// Some SFTP-only accounts may upload files but cannot create staging directories.
func TestSFTPFileOnlyServer(t *testing.T) {
	owner := sftpFixtureConnection(t)
	client, err := newSFTP(t.Context(), owner, func(ctx context.Context) (io.ReadWriteCloser, error) {
		return owner.OpenSubsystem(ctx, "sftp-files-only")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	name := path.Join("/srv/burrow-staging", rand.Text())
	output, err := client.OpenWrite(t.Context(), name, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	defer removeSFTPTestFile(t, client, name)
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	if created, err := client.(PrivateDirectoryMaker).MkdirPrivate(t.Context(), name+".part"); created || err == nil {
		t.Fatalf("mkdir should be denied by the fixture: %v %v", created, err)
	}
}

func TestSFTPPrivateStageIdentityAndFailedSetup(t *testing.T) {
	for _, subsystem := range []string{"sftp-root-cwd", "sftp-no-setstat"} {
		t.Run(subsystem, func(t *testing.T) {
			owner := sftpFixtureConnection(t)
			client, err := newSFTP(t.Context(), owner, func(ctx context.Context) (io.ReadWriteCloser, error) { return owner.OpenSubsystem(ctx, subsystem) })
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			name := path.Join("/srv/burrow-staging", rand.Text())
			dir := client.(PrivateStageDirectory)
			if subsystem == "sftp-root-cwd" {
				if home, err := client.InitialPath(t.Context()); err != nil || home != "/" {
					t.Fatalf("login directory %q: %v", home, err)
				}
			}
			created, err := dir.MkdirPrivate(t.Context(), name)
			if !created || (err != nil) != (subsystem == "sftp-no-setstat") {
				t.Fatalf("create: %t %v", created, err)
			}
			if err := dir.CheckPrivateDirectory(t.Context(), name, StageCancelPending); err != nil {
				t.Fatal(err)
			}
			if err := client.Remove(t.Context(), name, true); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A setgid destination can assign a different group to directly created files.
func TestSFTPStagingGroupInheritance(t *testing.T) {
	client, err := NewSFTP(t.Context(), sftpFixtureConnection(t))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	name := path.Join("/srv/burrow-inherited", rand.Text())
	dir := name + ".part"
	f, err := client.OpenWrite(t.Context(), name, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	defer removeSFTPTestFile(t, client, name)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	created, err := client.(PrivateDirectoryMaker).MkdirPrivate(t.Context(), dir)
	if created {
		defer client.Remove(t.Context(), dir, true)
	}
	if err != nil {
		t.Fatal(err)
	}
	part := path.Join(dir, "content")
	f, _, err = client.(PrivateStageWriter).OpenPrivateWrite(t.Context(), part, 0, false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer removeSFTPTestFile(t, client, part)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	direct, err := client.Stat(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	staged, err := client.Stat(t.Context(), part)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("new file UID:GID directly in destination %s, inside 0700 directory %s", direct.Owner, staged.Owner)
	if direct.Owner == staged.Owner {
		t.Fatal("fixture did not demonstrate different group inheritance")
	}
}

func TestSFTPPrivateStageResume(t *testing.T) {
	for _, test := range []struct {
		name string
		mode fs.FileMode
	}{
		{"public_part", 0644},
		{"read_only_part", 0400},
		{"no_access_part", 0000},
	} {
		t.Run(test.name, func(t *testing.T) {
			owner := sftpFixtureConnection(t)
			client, err := NewSFTP(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := client.Close(); err != nil {
					t.Error(err)
				}
			})
			name := path.Join("/home/burrow", ".burrow-resume-"+rand.Text()+".part")
			defer removeSFTPTestFile(t, client, name)
			output, err := client.OpenWrite(t.Context(), name, 0, true)
			if err != nil {
				t.Fatal(err)
			}
			const prefix = "confirmed-prefix:"
			_, writeErr := io.WriteString(output, prefix)
			if err := errors.Join(writeErr, output.Close()); err != nil {
				t.Fatal(err)
			}
			if err := client.(PermissionSetter).Chmod(t.Context(), name, test.mode); err != nil {
				t.Fatal(err)
			}
			output, created, err := client.(PrivateStageWriter).OpenPrivateWrite(t.Context(), name, int64(len(prefix)), false, false)
			if test.mode == 0644 {
				if err == nil || created || output != nil {
					t.Fatal("legacy part with public permissions was reused")
				}
				sftpTestContent(t, client, name, prefix)
				return
			}
			if err != nil || created {
				t.Fatalf("resume private stage: created=%v, error=%v", created, err)
			}
			entry, err := client.Stat(t.Context(), name)
			if err != nil || !entry.ModeKnown || entry.Mode.Perm() != 0600 || entry.Size != int64(len(prefix)) {
				output.Close()
				t.Fatalf("resume did not restrict the existing prefix before writing: %+v, error=%v", entry, err)
			}
			sftpTestContent(t, client, name, prefix)
			_, writeErr = io.WriteString(output, "remaining bytes")
			if err := errors.Join(writeErr, output.Close()); err != nil {
				t.Fatal(err)
			}
			sftpTestContent(t, client, name, prefix+"remaining bytes")
		})
	}
}

func sftpTestContent(t *testing.T, client Client, name, want string) {
	t.Helper()
	input, err := client.OpenRead(t.Context(), name, 0)
	if err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(input)
	if err := errors.Join(readErr, input.Close()); err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("unexpected remote staging contents at %s", name)
	}
}

func removeSFTPTestFile(t *testing.T, client Client, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := client.Remove(ctx, name, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("clean up remote staging file: %v", err)
	}
}
