package fileclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
)

// The loopback server encodes Windows volumes as slash-prefixed SFTP paths.
func loopbackSFTPPath(name string) string {
	if filepath.VolumeName(name) != "" {
		return "/" + filepath.ToSlash(name)
	}
	return filepath.ToSlash(name)
}

func TestSFTPReadDirMarksOnlyCompleteRegularFileStats(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{"full": "data", "empty": "", "epoch": "old"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	epoch := time.Unix(0, 0)
	if err := os.Chtimes(filepath.Join(root, "epoch"), epoch, epoch); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0700); err != nil {
		t.Fatal(err)
	}

	local, remote := net.Pipe()
	server, err := sftp.NewServer(remote, sftp.WithServerWorkingDirectory(root))
	if err != nil {
		local.Close()
		remote.Close()
		t.Fatal(err)
	}
	defer server.Close()
	defer local.Close()
	go server.Serve()
	wire, err := sftp.NewClientPipe(local, local)
	if err != nil {
		t.Fatal(err)
	}
	client := &sftpClient{
		client:   wire,
		stream:   local,
		cancel:   func() {},
		done:     make(chan struct{}),
		readGate: make(chan struct{}, 1),
	}
	defer client.Close()

	entries, err := client.ReadDir(t.Context(), loopbackSFTPPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("ReadDir returned %d entries, want 4", len(entries))
	}
	for _, entry := range entries {
		if entry.ListStatKnown != (entry.Name == "full") {
			t.Errorf("%q ListStatKnown = %v", entry.Name, entry.ListStatKnown)
		}
	}
}

func TestSFTPFileStreamReusesWorkerAndBufferAndRenameMetadata(t *testing.T) {
	root := t.TempDir()
	c1, c2 := net.Pipe()
	server, err := sftp.NewServer(c2, sftp.WithServerWorkingDirectory(root))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = server.Serve()
		c2.Close()
	}()
	t.Cleanup(func() {
		server.Close()
		c1.Close()
	})

	sc, err := sftp.NewClientPipe(c1, c1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sc.Close() })

	client := &sftpClient{
		client:   sc,
		stream:   c1,
		cancel:   func() {},
		home:     loopbackSFTPPath(root),
		done:     make(chan struct{}),
		readGate: make(chan struct{}, 1),
		codec:    filenameCodec{name: "UTF-8"},
	}

	// Test sftpFileStream sequential Write + Read reusing single worker and buffer.
	filePath := filepath.Join(root, "data.bin")
	w, err := client.OpenWrite(t.Context(), loopbackSFTPPath(filePath), 0, true)
	if err != nil {
		t.Fatal(err)
	}
	payload1 := bytes.Repeat([]byte("A"), 4096)
	payload2 := bytes.Repeat([]byte("B"), 8192)
	if n, err := w.Write(payload1); err != nil || n != len(payload1) {
		t.Fatalf("Write 1 = (%d, %v)", n, err)
	}
	if n, err := w.Write(payload2); err != nil || n != len(payload2) {
		t.Fatalf("Write 2 = (%d, %v)", n, err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	r, err := client.OpenRead(t.Context(), loopbackSFTPPath(filePath), 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	want := append(payload1, payload2...)
	if !bytes.Equal(got, want) {
		t.Fatalf("read back %d bytes, want %d", len(got), len(want))
	}

	// Test Rename(NoReplace) compares Lstat metadata before temp-move on case-sensitive filesystems,
	// or completes a case-only rename on case-insensitive filesystems.
	upperPath := filepath.Join(root, "DATA.BIN")
	info1, err1 := os.Lstat(filePath)
	info2, err2 := os.Lstat(upperPath)
	if err1 == nil && err2 == nil && os.SameFile(info1, info2) {
		if err := client.Rename(t.Context(), loopbackSFTPPath(filePath), loopbackSFTPPath(upperPath), RenameOptions{NoReplace: true}); err != nil {
			t.Fatalf("case-only Rename(NoReplace) failed: %v", err)
		}
	} else {
		if err := os.WriteFile(upperPath, []byte("different"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := client.Rename(t.Context(), loopbackSFTPPath(filePath), loopbackSFTPPath(upperPath), RenameOptions{NoReplace: true}); !errors.Is(err, fs.ErrExist) {
			t.Fatalf("Rename(NoReplace) onto distinct differing-case file = %v, want fs.ErrExist", err)
		}
	}
}

func TestSFTPOpenWriteHardeningAndExclusiveCreate(t *testing.T) {
	var _ ExclusiveWriter = (*sftpClient)(nil)

	root := t.TempDir()
	c1, c2 := net.Pipe()
	server, err := sftp.NewServer(c2, sftp.WithServerWorkingDirectory(root))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = server.Serve()
		c2.Close()
	}()
	t.Cleanup(func() {
		server.Close()
		c1.Close()
	})

	sc, err := sftp.NewClientPipe(c1, c1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sc.Close() })

	client := &sftpClient{
		client:   sc,
		stream:   c1,
		cancel:   func() {},
		home:     loopbackSFTPPath(root),
		done:     make(chan struct{}),
		readGate: make(chan struct{}, 1),
		codec:    filenameCodec{name: "UTF-8"},
	}

	// 1. Overwrite-truncate on an existing regular file must truncate stale tail bytes.
	regular := filepath.Join(root, "regular.txt")
	if err := os.WriteFile(regular, []byte("old-longer-payload"), 0600); err != nil {
		t.Fatal(err)
	}
	w, err := client.OpenWrite(t.Context(), loopbackSFTPPath(regular), 0, true)
	if err != nil {
		t.Fatalf("OpenWrite truncate existing regular = %v", err)
	}
	if _, err := io.WriteString(w, "short"); err != nil {
		_ = w.Close()
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(regular)
	if err != nil || string(got) != "short" {
		t.Fatalf("overwrite-truncate content = %q, err = %v", got, err)
	}

	// 2. Resume write at non-zero offset preserves existing prefix.
	w, err = client.OpenWrite(t.Context(), loopbackSFTPPath(regular), 5, false)
	if err != nil {
		t.Fatalf("OpenWrite resume existing regular = %v", err)
	}
	if _, err := io.WriteString(w, "-tail"); err != nil {
		_ = w.Close()
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(regular)
	if err != nil || string(got) != "short-tail" {
		t.Fatalf("resume content = %q, err = %v", got, err)
	}

	// 3. Symlink to a regular victim file must be rejected without truncating or modifying the victim.
	victim := filepath.Join(root, "victim.txt")
	if err := os.WriteFile(victim, []byte("precious-data"), 0600); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(root, ".burrow-sym.part")
	if err := os.Symlink(victim, sym); err != nil {
		t.Fatal(err)
	}
	if w, err := client.OpenWrite(t.Context(), loopbackSFTPPath(sym), 0, true); !errors.Is(err, fs.ErrInvalid) {
		if w != nil {
			_ = w.Close()
		}
		t.Fatalf("OpenWrite on symlink = %v, want fs.ErrInvalid", err)
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "precious-data" {
		t.Fatalf("symlink victim was modified: %q, err = %v", data, err)
	}

	// 4. Dangling symlink must be rejected without creating its target.
	danglingTarget := filepath.Join(root, "should-not-exist.txt")
	dangling := filepath.Join(root, ".burrow-dangling.part")
	if err := os.Symlink(danglingTarget, dangling); err != nil {
		t.Fatal(err)
	}
	if w, err := client.OpenWrite(t.Context(), loopbackSFTPPath(dangling), 0, true); !errors.Is(err, fs.ErrInvalid) {
		if w != nil {
			_ = w.Close()
		}
		t.Fatalf("OpenWrite on dangling symlink = %v, want fs.ErrInvalid", err)
	}
	if _, err := os.Lstat(danglingTarget); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("dangling symlink target was created: %v", err)
	}

	// 5. Directory must be rejected.
	subdir := filepath.Join(root, "subdir")
	if err := os.Mkdir(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	if w, err := client.OpenWrite(t.Context(), loopbackSFTPPath(subdir), 0, true); !errors.Is(err, fs.ErrInvalid) {
		if w != nil {
			_ = w.Close()
		}
		t.Fatalf("OpenWrite on directory = %v, want fs.ErrInvalid", err)
	}

	// 6. OpenCreateExclusive creates new files atomically and rejects existing files and symlinks.
	excl := filepath.Join(root, ".burrow-excl.part")
	w, err = client.OpenCreateExclusive(t.Context(), loopbackSFTPPath(excl))
	if err != nil {
		t.Fatalf("OpenCreateExclusive new file = %v", err)
	}
	if _, err := io.WriteString(w, "fresh"); err != nil {
		_ = w.Close()
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if w, err := client.OpenCreateExclusive(t.Context(), loopbackSFTPPath(excl)); !errors.Is(err, fs.ErrExist) {
		if w != nil {
			_ = w.Close()
		}
		t.Fatalf("OpenCreateExclusive existing file = %v, want fs.ErrExist", err)
	}
	if data, err := os.ReadFile(excl); err != nil || string(data) != "fresh" {
		t.Fatalf("existing file modified by failed OpenCreateExclusive: %q, err = %v", data, err)
	}
	if w, err := client.OpenCreateExclusive(t.Context(), loopbackSFTPPath(sym)); !errors.Is(err, fs.ErrExist) {
		if w != nil {
			_ = w.Close()
		}
		t.Fatalf("OpenCreateExclusive symlink = %v, want fs.ErrExist", err)
	}
	if w, err := client.OpenCreateExclusive(t.Context(), loopbackSFTPPath(dangling)); !errors.Is(err, fs.ErrExist) {
		if w != nil {
			_ = w.Close()
		}
		t.Fatalf("OpenCreateExclusive dangling symlink = %v, want fs.ErrExist", err)
	}
	if _, err := os.Lstat(danglingTarget); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("dangling symlink target created by OpenCreateExclusive: %v", err)
	}
}

func TestSFTPOpenWriteCleansUpOnFstatErrorAndTruncatesWithoutAttrSize(t *testing.T) {
	newProxyClient := func(t *testing.T, root string, failFstat, stripAttrSize bool) *sftpClient {
		t.Helper()
		cliConn, proxyCli := net.Pipe()
		proxySrv, srvConn := net.Pipe()
		server, err := sftp.NewServer(srvConn, sftp.WithServerWorkingDirectory(root))
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			_ = server.Serve()
			srvConn.Close()
		}()
		t.Cleanup(func() {
			server.Close()
			cliConn.Close()
			proxyCli.Close()
			proxySrv.Close()
		})

		readPacket := func(r io.Reader) ([]byte, error) {
			var hdr [4]byte
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				return nil, err
			}
			buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
			if _, err := io.ReadFull(r, buf); err != nil {
				return nil, err
			}
			return buf, nil
		}
		writePacket := func(w io.Writer, payload []byte) error {
			var hdr [4]byte
			binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
			if _, err := w.Write(hdr[:]); err != nil {
				return err
			}
			_, err := w.Write(payload)
			return err
		}

		go func() {
			for {
				pkt, err := readPacket(proxyCli)
				if err != nil {
					return
				}
				if failFstat && len(pkt) >= 5 && pkt[0] == 8 { // SSH_FXP_FSTAT
					resp := make([]byte, 17)
					resp[0] = 101 // SSH_FXP_STATUS
					copy(resp[1:5], pkt[1:5])
					binary.BigEndian.PutUint32(resp[5:9], 8) // SSH_FX_OP_UNSUPPORTED
					_ = writePacket(proxyCli, resp)
					continue
				}
				if err := writePacket(proxySrv, pkt); err != nil {
					return
				}
			}
		}()
		go func() {
			for {
				pkt, err := readPacket(proxySrv)
				if err != nil {
					return
				}
				if stripAttrSize && len(pkt) >= 17 && pkt[0] == 105 { // SSH_FXP_ATTRS
					flags := binary.BigEndian.Uint32(pkt[5:9])
					if flags&0x01 != 0 {
						stripped := make([]byte, 0, len(pkt)-8)
						stripped = append(stripped, pkt[:5]...)
						var newFlags [4]byte
						binary.BigEndian.PutUint32(newFlags[:], flags&^uint32(0x01))
						stripped = append(stripped, newFlags[:]...)
						stripped = append(stripped, pkt[17:]...)
						pkt = stripped
					}
				}
				if err := writePacket(proxyCli, pkt); err != nil {
					return
				}
			}
		}()

		sc, err := sftp.NewClientPipe(cliConn, cliConn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { sc.Close() })
		return &sftpClient{
			client:   sc,
			stream:   cliConn,
			cancel:   func() {},
			home:     loopbackSFTPPath(root),
			done:     make(chan struct{}),
			readGate: make(chan struct{}, 1),
			codec:    filenameCodec{name: "UTF-8"},
		}
	}

	t.Run("removes newly created exclusive file if FSTAT fails", func(t *testing.T) {
		root := t.TempDir()
		client := newProxyClient(t, root, true, false)
		target := filepath.Join(root, "orphan.part")
		if w, err := client.OpenCreateExclusive(t.Context(), loopbackSFTPPath(target)); err == nil {
			_ = w.Close()
			t.Fatal("expected error when FSTAT fails")
		}
		if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("orphan file remained after FSTAT error: %v", err)
		}
	})

	t.Run("truncates existing file even when server omits ATTR_SIZE", func(t *testing.T) {
		root := t.TempDir()
		client := newProxyClient(t, root, false, true)
		target := filepath.Join(root, "shrink.txt")
		if err := os.WriteFile(target, []byte("long-old-content"), 0600); err != nil {
			t.Fatal(err)
		}
		w, err := client.OpenWrite(t.Context(), loopbackSFTPPath(target), 0, true)
		if err != nil {
			t.Fatalf("OpenWrite = %v", err)
		}
		if _, err := io.WriteString(w, "hi"); err != nil {
			_ = w.Close()
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(target)
		if err != nil || string(got) != "hi" {
			t.Fatalf("content after overwrite without ATTR_SIZE = %q, err = %v", got, err)
		}
	})
}

func TestSFTPOwnershipResetsAfterDesyncedIOError(t *testing.T) {
	opened := 0
	client := &sftpClient{
		done:     make(chan struct{}),
		readGate: make(chan struct{}, 1),
		codec:    filenameCodec{name: "UTF-8"},
	}
	client.openOwnership = func() (*sftpOwnership, error) {
		opened++
		c1, c2 := net.Pipe()
		idx := opened
		go func() {
			defer c2.Close()
			var hdr [4]byte
			if _, err := io.ReadFull(c2, hdr[:]); err != nil {
				return
			}
			size := binary.BigEndian.Uint32(hdr[:])
			payload := make([]byte, size)
			if _, err := io.ReadFull(c2, payload); err != nil {
				return
			}
			if idx == 1 {
				// First session dies immediately on the next query.
				return
			}
			// Second session responds with SSH_FXP_STATUS NO_SUCH_FILE (2).
			reqID := binary.BigEndian.Uint32(payload[1:5])
			resp := make([]byte, 13)
			binary.BigEndian.PutUint32(resp[0:4], 9)
			resp[4] = 101 // SSH_FXP_STATUS
			binary.BigEndian.PutUint32(resp[5:9], reqID)
			binary.BigEndian.PutUint32(resp[9:13], 2)
			_, _ = c2.Write(resp)
		}()
		return &sftpOwnership{stream: c1, login: "user", uid: 1000, identified: true}, nil
	}

	if _, err := client.stageObject("/tmp/stage"); err == nil || errors.Is(err, ErrStageAbsent) {
		t.Fatalf("expected I/O error on broken ownership stream, got %v", err)
	}
	if client.ownership != nil {
		t.Fatal("desynced ownership session was not reset")
	}
	// Next call must reopen a fresh ownership stream and succeed cleanly.
	_, err := client.stageObject("/tmp/stage")
	if !errors.Is(err, ErrStageAbsent) {
		t.Fatalf("second stageObject after reset = %v, want ErrStageAbsent", err)
	}
	if opened != 2 {
		t.Fatalf("ownership opened %d times, want 2", opened)
	}
	_ = context.Background()
	_ = time.Second
}

func TestNewSFTPBackToBackDoesNotReturnInitPending(t *testing.T) {
	owner := &sshclient.Connection{}
	sentinel := errors.New("boom")
	for i := range 50 {
		_, err := newSFTP(t.Context(), owner, func(context.Context) (io.ReadWriteCloser, error) {
			return nil, sentinel
		})
		if errors.Is(err, ErrSFTPInitPending) {
			t.Fatalf("iteration %d returned ErrSFTPInitPending", i)
		}
		if !errors.Is(err, sentinel) {
			t.Fatalf("iteration %d = %v, want %v", i, err, sentinel)
		}
	}
}
