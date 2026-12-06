//go:build linux

package fileclient

import (
	"errors"
	"io/fs"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func chmodLocalAt(parent *os.Root, base string, info fs.FileInfo, mode fs.FileMode) error {
	directory, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	dirfd := int(directory.Fd())
	bits := posixFileMode(mode)
	err = unix.Fchmodat(dirfd, base, bits, unix.AT_SYMLINK_NOFOLLOW)
	if !errors.Is(err, unix.EOPNOTSUPP) && !errors.Is(err, unix.ENOSYS) {
		if err != nil {
			return &fs.PathError{Op: "chmod", Path: base, Err: err}
		}
		return nil
	}
	fd, openErr := unix.Openat(dirfd, base, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if openErr != nil {
		return &fs.PathError{Op: "chmod", Path: base, Err: openErr}
	}
	file := os.NewFile(uintptr(fd), base)
	defer file.Close()
	opened, statErr := file.Stat()
	if statErr != nil {
		return statErr
	}
	if opened.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, opened) {
		return &fs.PathError{Op: "chmod", Path: base, Err: fs.ErrInvalid}
	}
	if err := unix.Chmod("/proc/self/fd/"+strconv.Itoa(fd), bits); err != nil {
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
