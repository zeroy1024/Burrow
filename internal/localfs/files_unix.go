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
	if info, statErr := parent.Lstat(base); statErr == nil && !info.Mode().IsRegular() {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	file, err := parent.OpenFile(base, (flags&^os.O_TRUNC)|syscall.O_NOFOLLOW, mode.Perm())
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if err == nil && flags&os.O_TRUNC != 0 {
		err = file.Truncate(0)
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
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
