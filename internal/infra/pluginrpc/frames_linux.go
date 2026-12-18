package pluginrpc

import (
	"os"

	"golang.org/x/sys/unix"
)

func frameFile() (*os.File, error) {
	fd, err := unix.MemfdCreate("desktop-frames", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "desktop-frames")
	if err = f.Truncate(frameBytes); err == nil {
		_, err = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_GROW|unix.F_SEAL_SHRINK|unix.F_SEAL_SEAL)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
