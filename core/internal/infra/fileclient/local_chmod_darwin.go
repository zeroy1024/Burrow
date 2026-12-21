//go:build darwin

package fileclient

import (
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

func chmodLocalAt(parent *os.Root, base string, _ fs.FileInfo, mode fs.FileMode) error {
	directory, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	if err := unix.Fchmodat(int(directory.Fd()), base, posixFileMode(mode), unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return &fs.PathError{Op: "chmod", Path: base, Err: err}
	}
	return nil
}

func posixFileMode(mode fs.FileMode) uint32 {
	bits := uint32(mode.Perm())
	if mode&fs.ModeSetuid != 0 {
		bits |= unix.S_ISUID
	}
	if mode&fs.ModeSetgid != 0 {
		bits |= unix.S_ISGID
	}
	if mode&fs.ModeSticky != 0 {
		bits |= unix.S_ISVTX
	}
	return bits
}
