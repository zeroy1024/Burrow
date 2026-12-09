//go:build windows

package localfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsPrivateFileAndDirACLs(t *testing.T) {
	base := t.TempDir()
	nested := filepath.Join(base, "private", "sub")
	if err := MkdirAll(nested, 0o700); err != nil {
		t.Fatalf("MkdirAll(0700): %v", err)
	}

	target := filepath.Join(nested, "secret.db")
	f, err := OpenFile(target, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatalf("OpenFile(0600): %v", err)
	}
	if _, err := f.WriteString("payload"); err != nil {
		f.Close()
		t.Fatalf("WriteString: %v", err)
	}
	if err := Protect(f); err != nil {
		f.Close()
		t.Fatalf("Protect(regular file): %v", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		t.Fatalf("Stat: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := CheckPrivate(target, info); err != nil {
		t.Fatalf("CheckPrivate rejected private Windows file: %v", err)
	}

	// CopyPermissions preserves protected private DACL onto a second regular file.
	src, err := OpenFile(target, os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("reopen source: %v", err)
	}
	defer src.Close()
	copied := filepath.Join(nested, "copy.db")
	dst, err := OpenFile(copied, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0o644)
	if err != nil {
		t.Fatalf("create copy: %v", err)
	}
	if err := CopyPermissions(src, dst); err != nil {
		dst.Close()
		t.Fatalf("CopyPermissions: %v", err)
	}
	dstInfo, err := dst.Stat()
	if err != nil {
		dst.Close()
		t.Fatalf("dst Stat: %v", err)
	}
	if err := dst.Close(); err != nil {
		t.Fatalf("dst Close: %v", err)
	}
	if err := CheckPrivate(copied, dstInfo); err != nil {
		t.Fatalf("CheckPrivate rejected CopyPermissions target: %v", err)
	}
}
