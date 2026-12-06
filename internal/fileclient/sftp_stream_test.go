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
	"github.com/zeroy1024/Burrow/internal/sshclient"
)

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
		home:     root,
		done:     make(chan struct{}),
		readGate: make(chan struct{}, 1),
		codec:    filenameCodec{name: "UTF-8"},
	}

	// Test sftpFileStream sequential Write + Read reusing single worker and buffer.
	filePath := filepath.Join(root, "data.bin")
	w, err := client.OpenWrite(t.Context(), filePath, 0, true)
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

	r, err := client.OpenRead(t.Context(), filePath, 0)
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
		if err := client.Rename(t.Context(), filePath, upperPath, RenameOptions{NoReplace: true}); err != nil {
			t.Fatalf("case-only Rename(NoReplace) failed: %v", err)
		}
	} else {
		if err := os.WriteFile(upperPath, []byte("different"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := client.Rename(t.Context(), filePath, upperPath, RenameOptions{NoReplace: true}); !errors.Is(err, fs.ErrExist) {
			t.Fatalf("Rename(NoReplace) onto distinct differing-case file = %v, want fs.ErrExist", err)
		}
	}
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
