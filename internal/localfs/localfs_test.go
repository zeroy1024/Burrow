//go:build !windows

package localfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestOpenFileHardeningAndCheckPrivate(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "secret.db")
	f, err := OpenFile(target, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("hello"); err != nil {
		t.Fatal(err)
	}
	if err := Protect(f); err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	f.Close()

	if err := CheckPrivate(target, info); err != nil {
		t.Fatalf("CheckPrivate rejected 0600 owned file: %v", err)
	}

	// OpenFile with O_TRUNC truncates regular files.
	trunc, err := OpenFile(target, os.O_RDWR|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	st, err := trunc.Stat()
	trunc.Close()
	if err != nil || st.Size() != 0 {
		t.Fatalf("O_TRUNC size = %d, err=%v", st.Size(), err)
	}

	// Symlinks (including relative in-root links with O_RDWR|O_TRUNC) must be rejected by OpenFile.
	link := filepath.Join(dir, "link.db")
	if err := os.Symlink("sample.db", link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("keep-me"), 0600); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenFile(link, os.O_RDWR|os.O_TRUNC, 0600); err == nil {
		f.Close()
		t.Fatal("OpenFile followed relative in-root symlink")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "keep-me" {
		t.Fatalf("target was modified through symlink: data=%q err=%v", data, err)
	}

	// Directories must be rejected by OpenFile.
	sub := filepath.Join(dir, "subdir")
	if err := MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenFile(sub, os.O_RDONLY, 0); err == nil {
		f.Close()
		t.Fatal("OpenFile opened directory")
	}

	// FIFOs must be rejected without blocking.
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	if f, err := OpenFile(fifo, os.O_RDONLY, 0); err == nil {
		f.Close()
		t.Fatal("OpenFile opened FIFO")
	}

	// Loose permissions must fail CheckPrivate.
	if err := os.Chmod(target, 0640); err != nil {
		t.Fatal(err)
	}
	looseInfo, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckPrivate(target, looseInfo); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("CheckPrivate on 0640 = %v, want fs.ErrPermission", err)
	}
}

func TestValidName(t *testing.T) {
	for _, valid := range []string{"file.txt", ".hidden", "a b"} {
		if !ValidName(valid) {
			t.Errorf("ValidName(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"", ".", "..", "a/b", "a\x00b"} {
		if ValidName(invalid) {
			t.Errorf("ValidName(%q) = true, want false", invalid)
		}
	}
}
