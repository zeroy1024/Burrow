//go:build darwin || linux

package pluginrpc

import (
	"context"
	"image"
	"image/color"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/sdk/desktop"
)

type pixelDriver struct{}

func (pixelDriver) Receive(ctx context.Context, d *desktop.Display) error {
	img := image.NewRGBA(image.Rect(0, 0, 3, 2))
	img.SetRGBA(2, 1, color.RGBA{R: 42, A: 255})
	d.Publish(img, img.Rect)
	<-ctx.Done()
	return ctx.Err()
}
func (pixelDriver) Close() error                              { return nil }
func (pixelDriver) Send(context.Context, desktop.Input) error { return nil }

func TestInheritedFrameMapping(t *testing.T) {
	if os.Getenv("BURROW_TEST_FRAME_CHILD") == "1" {
		c, b := net.Pipe()
		defer b.Close()
		_ = b.SetDeadline(time.Now().Add(3 * time.Second))
		info, done := desktop.StreamDirect(t.Context(), c, pixelDriver{}, desktop.NewPolicy(nil), make(desktop.Wake, 1))
		if !info.Shared {
			t.Fatal("worker fell back to inline pixels")
		}
		var msg desktop.Update
		if err := desktop.ReadPacket(b, &msg); err != nil || msg.Frame != 1 || msg.Damage != image.Rect(0, 0, 3, 2) {
			t.Fatal("bad update", msg, err)
		}
		if err := desktop.WritePacket(b, desktop.Command{Ack: 1}, nil); err != nil {
			t.Fatal(err)
		}
		b.Close()
		<-done
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestInheritedFrameMapping$")
	cmd.Env = []string{"BURROW_TEST_FRAME_CHILD=1"}
	frames, file := prepareFrames(cmd)
	if frames == nil {
		t.Fatal("failed to create shared memory")
	}
	defer frames.close()
	defer file.Close()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("worker: %v %s", err, out)
	}
	if frames.pixels[20] != 42 || frames.pixels[23] != 255 {
		t.Fatal("pixels not visible to host")
	}
}
