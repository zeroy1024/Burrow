//go:build !windows

// Package localfs supplies the native file access rules shared by application
// storage and the local transfer client.
package localfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func OpenFile(name string, flags int, mode fs.FileMode) (*os.File, error) {
	base := filepath.Base(name)
	if !ValidName(base) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	parent, err := os.OpenRoot(filepath.Dir(name))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	dir, err := parent.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	// os.Root.OpenFile follows in-root symlinks when O_EXCL is unset; use
	// openat directly with O_NOFOLLOW|O_NONBLOCK so symlinks and FIFOs fail atomically.
	openFlags := (flags &^ os.O_TRUNC) | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	fd, err := unix.Openat(int(dir.Fd()), base, openFlags, uint32(mode.Perm()))
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		_ = unix.Close(fd)
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		_ = unix.Close(fd)
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	file := os.NewFile(uintptr(fd), name)
	if flags&os.O_TRUNC != 0 {
		if err := file.Truncate(0); err != nil {
			return nil, errors.Join(err, file.Close())
		}
	}
	return file, nil
}

func MkdirAll(name string, mode fs.FileMode) error { return os.MkdirAll(name, mode) }

func Protect(file *os.File) error { return file.Chmod(0600) }

func CheckPrivate(_ string, info fs.FileInfo) error {
	if info.Mode().Perm()&0077 != 0 {
		return fs.ErrPermission
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Getuid()) {
		return fs.ErrPermission
	}
	return nil
}

func ValidName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsRune(name, 0) &&
		filepath.IsLocal(name) && filepath.Base(name) == name
}
