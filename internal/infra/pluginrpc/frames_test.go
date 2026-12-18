package pluginrpc

import (
	"errors"
	"image"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
)

func TestSharedFrameAcknowledgement(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	_ = b.SetDeadline(time.Now().Add(3 * time.Second))
	p := remote.NewPolicy(nil)
	info := DesktopInfo{Policy: p.Authorization(), Shared: true}
	d := newDesktop(a, info, p, nil, func() {})
	defer d.Close()
	var closed atomic.Int32
	buf := []byte{77, 0, 0, 255}
	d.frames = &frameReader{pixels: buf, unmap: func([]byte) error { closed.Add(1); return nil }}
	display := remote.NewDisplay(nil)
	done := make(chan error, 1)
	go func() { done <- d.Receive(t.Context(), display) }()
	msg := desktopUpdate{DesktopInfo: info, Size: image.Pt(1, 1), Damage: image.Rect(0, 0, 1, 1), Frame: 1}
	if err := writePacket(b, msg, nil); err != nil {
		t.Fatal(err)
	}
	var ack desktopCommand
	if err := readPacket(b, &ack); err != nil || ack.Ack != 1 {
		t.Fatal(ack, err)
	}
	d.frames.close()
	if closed.Load() != 0 {
		t.Fatal("unmapped during receive")
	}
	clear(buf)
	display.Present(func(img *image.RGBA) {
		if img.Pix[0] != 77 {
			t.Fatal("retained shared pixels")
		}
	})
	if err := writePacket(b, msg, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, plugin.ErrProtocol) {
			t.Fatal("replayed frame", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stalled on replay")
	}
	d.frames.close()
	if closed.Load() != 1 {
		t.Fatal("unmap count", closed.Load())
	}
}
