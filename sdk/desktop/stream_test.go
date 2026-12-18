package desktop

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

type testDriver struct {
	stopped chan struct{}
	closes  atomic.Int32
}

func (d *testDriver) Receive(ctx context.Context, _ *Display) error {
	<-ctx.Done()
	close(d.stopped)
	return ctx.Err()
}
func (d *testDriver) Send(context.Context, Input) error { return nil }
func (d *testDriver) Close() error                      { d.closes.Add(1); return nil }

func TestSessionShutdown(t *testing.T) {
	for _, end := range []string{"ownerEOF", "canceled"} {
		t.Run(end, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			left, right := net.Pipe()
			defer right.Close()
			driver := &testDriver{stopped: make(chan struct{})}
			_, done := StreamDesktop(ctx, left, driver, NewPolicy(nil), nil, make(Wake, 1), EncodeError)
			if end == "ownerEOF" {
				right.Close()
			} else {
				cancel()
			}
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("stream did not stop")
			}
			if driver.closes.Load() != 1 {
				t.Fatal("driver close count", driver.closes.Load())
			}
			select {
			case <-driver.stopped:
			default:
				t.Fatal("decoder survived stream")
			}
		})
	}
}
func TestDesktopFailureCodes(t *testing.T) {
	if EncodeError(nil) != nil || EncodeError(Error("desktopCertificateChanged")).Code != "desktopCertificateChanged" || EncodeError(errors.New("private")).Code != "pluginOperationFailed" {
		t.Fatal("invalid failure encoding")
	}
	if EncodeError(context.Canceled).Code != "cancel" || EncodeError(context.DeadlineExceeded).Code != "deadline" {
		t.Fatal("lost cancellation")
	}
}
