package pluginrpc

import (
	"crypto/rand"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Darwin POSIX shared memory can be sized only once. Unlink it before
// launching the worker so the inherited descriptor is the only way in.
func frameFile() (*os.File, error) {
	name, err := unix.BytePtrFromString("/brw-" + rand.Text()[:24])
	if err != nil {
		return nil, err
	}
	fd, _, errno := syscall.Syscall(unix.SYS_SHM_OPEN, uintptr(unsafe.Pointer(name)), unix.O_CREAT|unix.O_EXCL|unix.O_RDWR, 0600)
	if errno != 0 {
		return nil, errno
	}
	f := os.NewFile(fd, "desktop-frames")
	_, _, errno = syscall.Syscall(unix.SYS_SHM_UNLINK, uintptr(unsafe.Pointer(name)), 0, 0)
	if errno != 0 {
		f.Close()
		return nil, errno
	}
	if err = f.Truncate(frameBytes); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
