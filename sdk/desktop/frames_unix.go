//go:build darwin || linux

package desktop

import (
	"os"
	"syscall"
)

// Only the host launcher can supply this descriptor. No path from a
// connection profile or from the wire is ever opened.
func inheritedFrames() ([]byte, func()) {
	if os.Getenv("BURROW_FRAME_FD") != "3" {
		return nil, nil
	}
	const fd = 3
	defer syscall.Close(fd)
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil || st.Size != FrameBytes {
		return nil, nil
	}
	b, err := syscall.Mmap(fd, 0, FrameBytes, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return nil, nil
	}
	return b, func() { _ = syscall.Munmap(b) }
}
