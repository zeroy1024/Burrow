package hostinfo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

const stackedRootMounts = "21 1 8:1 / / rw - ext4 /dev/sda1 rw\n" +
	"4000 21 0:50 / / rw shared:4 - overlay overlay rw\n"

func largeMountInfo() string {
	var table strings.Builder
	for id := 22; id < 4000; id++ {
		fmt.Fprintf(&table, "%d 21 0:15 / /var/lib/containers/volume-%d rw - tmpfs tmpfs rw\n", id, id)
	}
	// An unrelated mount may span several reads even though its fifth field is short.
	table.WriteString("4001 21 0:51 /inside\u00a0volume /container\\040root rw - overlay overlay rw,lowerdir=")
	table.WriteString(strings.Repeat("/layer:", 24000))
	table.WriteByte('\n')
	table.WriteString(stackedRootMounts)
	return table.String()
}

func TestLinuxShellEmitsRootMountsFromLargeTable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	path := filepath.Join(t.TempDir(), "mountinfo")
	if err := os.WriteFile(path, []byte(largeMountInfo()), 0600); err != nil {
		t.Fatal(err)
	}
	script := linuxCollectorShell + linuxRootMountShell + `
emit_root_mounts "$1" "$2"
emit_root_mounts "$1" "$3"
printf 'load\0000.1 0.2 0.3\000'
`
	out, err := exec.CommandContext(t.Context(), "/bin/sh", "-c", script, "collector",
		path, fmt.Sprint(linuxRootMountLimit), fmt.Sprint(len(stackedRootMounts)-1)).Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "mounts\x00" + stackedRootMounts + "\x00mounts\x00\x00load\x000.1 0.2 0.3\x00"
	if string(out) != want {
		t.Fatalf("unexpected mount framing (%d bytes), want %q", len(out), want)
	}
}

type mountTableRunner struct {
	mockExecCommandRunner
	files mountTableFiles
}

func (r mountTableRunner) Files(context.Context) (Files, error) { return r.files, nil }

type mountTableFiles struct{ input io.Reader }

func (mountTableFiles) StatFilesystem(context.Context, string) (Usage, error) {
	return Usage{Total: 1000, Free: 400}, nil
}

func (f mountTableFiles) ReadFile(_ context.Context, name string, read func(io.Reader) error) error {
	if name != linuxMountInfoPath {
		return os.ErrNotExist
	}
	return read(f.input)
}

func (mountTableFiles) Close() error { return nil }

func TestLinuxDiskChecksRootMountFromLargeSFTPTable(t *testing.T) {
	const key = "4000\x000:50\x00/\x00overlay\x00overlay"
	for _, tc := range []struct {
		name, mountInfo string
		wantErr         bool
	}{
		{name: "matching stacked root", mountInfo: largeMountInfo()},
		{name: "different SFTP root", mountInfo: strings.Replace(largeMountInfo(), "4000 21 0:50", "4000 21 0:52", 1), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sampler := linuxSampler{r: mountTableRunner{files: mountTableFiles{strings.NewReader(tc.mountInfo)}}}
			usage, err := sampler.Disk(t.Context(), key)
			if tc.wantErr {
				if usage != (Usage{}) || !errcode.IsCode(err, "messageTheSftpRootMountDoesNotMatchTheCurrentSshSession") {
					t.Fatalf("mismatched root returned usage %+v, error %v", usage, err)
				}
			} else if err != nil || usage != (Usage{Total: 1000, Free: 400}) {
				t.Fatalf("large mount table returned usage %+v, error %v", usage, err)
			}
		})
	}
}

type mountReadFailure struct{ err error }

func (r mountReadFailure) Read([]byte) (int, error) { return 0, r.err }

func TestReadRootMountsPreservesBudgetAndReadErrors(t *testing.T) {
	longRoot := "4000 21 0:50 / / rw - overlay overlay rw,lowerdir=" + strings.Repeat("/layer:", 8000) + "\n"
	if roots, err := readRootMounts(strings.NewReader(longRoot)); roots != longRoot || err != nil {
		t.Fatalf("root spanning multiple reads returned %d bytes, error %v", len(roots), err)
	}
	if roots, err := readRootMounts(strings.NewReader(strings.Repeat(longRoot, 3))); roots != "" || !errors.Is(err, mountInfoLimitError{}) {
		t.Fatalf("root records over the budget returned %d bytes, error %v", len(roots), err)
	}
	source := io.MultiReader(strings.NewReader(stackedRootMounts+"4001 21 0:51 / /volume"), mountReadFailure{io.ErrUnexpectedEOF})
	if roots, err := readRootMounts(source); roots != "" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("incomplete table returned %d bytes, error %v", len(roots), err)
	}
}
