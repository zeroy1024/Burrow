//go:build darwin || linux

package pluginrpc

import (
	"os"
	"os/exec"

	"github.com/zeroy1024/Burrow/sdk/desktop"
	"golang.org/x/sys/unix"
)

const frameBytes = desktop.FrameBytes

func prepareFrames(cmd *exec.Cmd) (*frameReader, *os.File) {
	if len(cmd.ExtraFiles) != 0 {
		return nil, nil
	}
	f, err := frameFile()
	if err != nil {
		return nil, nil
	}
	b, err := unix.Mmap(int(f.Fd()), 0, frameBytes, unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		f.Close()
		return nil, nil
	}
	cmd.ExtraFiles = []*os.File{f}
	cmd.Env = append(cmd.Env, "BURROW_FRAME_FD=3")
	return &frameReader{pixels: b, unmap: unix.Munmap}, f
}
