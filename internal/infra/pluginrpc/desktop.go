package pluginrpc

import (
	"context"
	"errors"
	"image"
	"io"
	"net"
	"sync"
	"sync/atomic"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/internal/infra/netstats"
	"github.com/zeroy1024/Burrow/sdk/desktop"
)

type Wake = desktop.Wake
type DesktopDriver = desktop.DesktopDriver
type DesktopInfo = desktop.DesktopInfo
type desktopCommand = desktop.Command
type desktopUpdate = desktop.Update

func writePacket(w io.Writer, v any, data []byte) error         { return desktop.WritePacket(w, v, data) }
func readPacket(r io.Reader, v any) error                       { return desktop.ReadPacket(r, v) }
func desktopInfo(d DesktopDriver, p *remote.Policy) DesktopInfo { return desktop.Info(d, p) }
func desktopCommands(ctx context.Context, c net.Conn, d DesktopDriver, p *remote.Policy, display *remote.Display) error {
	return desktop.Commands(ctx, c, d, p, display)
}
func StreamDesktop(parent context.Context, c net.Conn, d DesktopDriver, p *remote.Policy, meter *netstats.Meter, wake Wake) DesktopInfo {
	var stats desktop.Stats
	if meter != nil {
		stats = func() (uint64, uint64) { return meter.Received.Load(), meter.Sent.Load() }
	}
	info, _ := desktop.StreamDesktop(parent, c, d, p, stats, wake, func(err error) *desktop.Failure {
		f := plugin.EncodeError(err)
		if f == nil {
			return nil
		}
		return &desktop.Failure{Code: string(f.Code), Args: f.Args}
	})
	return info
}

// Desktop adapts a single worker stream to the existing pane driver.
type Desktop struct {
	frames                        *frameReader
	audit                         func(string)
	c                             net.Conn
	Policy                        *remote.Policy
	meter                         netstats.Meter
	scanOnly, refresh, latin1Only atomic.Bool
	writeMu                       sync.Mutex
	clipboard                     Wake
	sentRevision                  uint64 // guarded by writeMu
	close                         func()
}

func newDesktop(c net.Conn, info DesktopInfo, p *remote.Policy, notify func(), finish func()) *Desktop {
	d := &Desktop{c: c}
	d.close = sync.OnceFunc(func() { _ = c.Close(); finish() })
	if p == nil {
		d.clipboard = make(Wake, 1)
		p = remote.NewMirror(notify, d.clipboard.Notify, info.Policy)
	}
	d.Policy = p
	d.scanOnly.Store(info.ScanOnly)
	d.refresh.Store(info.Refresh)
	d.latin1Only.Store(info.Latin1Only)
	return d
}
func (d *Desktop) RequiresScanCodes() bool        { return d.scanOnly.Load() }
func (d *Desktop) SupportsUnicodeClipboard() bool { return !d.latin1Only.Load() }
func (d *Desktop) CanRefresh() bool               { return d.refresh.Load() }
func (d *Desktop) Meter() *netstats.Meter         { return &d.meter }
func (d *Desktop) Close() error                   { d.close(); return nil }
func (d *Desktop) Send(ctx context.Context, e remote.Input) error {
	return d.SendEpoch(ctx, e, d.Policy.State().Epoch)
}
func (d *Desktop) SendEpoch(ctx context.Context, e remote.Input, epoch uint64) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.flushClipboard(); err != nil {
		return err
	}
	server := d.Policy.SourceEpoch(epoch)
	if server == 0 {
		return nil
	}
	err := writePacket(d.c, desktopCommand{Event: e, Epoch: server}, nil)
	if err == nil && d.audit != nil {
		switch e.Kind {
		case remote.Clipboard:
			d.audit("clipboard")
		case remote.Pointer, remote.Key, remote.Text:
			d.audit("input")
		}
	}
	return err
}

// Both input and clipboard updates take writeMu. A paste immediately after
// opt-in must follow the toggle even when the wake goroutine has not run.
func (d *Desktop) flushClipboard() error {
	if d.clipboard == nil {
		return nil
	}
	state := d.Policy.State()
	if d.sentRevision == state.ClipboardRevision {
		return nil
	}
	if err := writePacket(d.c, desktopCommand{Clipboard: &state.Clipboard, Epoch: state.ClipboardRevision}, nil); err != nil {
		return err
	}
	d.sentRevision = state.ClipboardRevision
	return nil
}

func (d *Desktop) syncClipboard(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.clipboard:
			d.writeMu.Lock()
			err := d.flushClipboard()
			d.writeMu.Unlock()
			if err != nil {
				_ = d.c.Close()
				return
			}
		}
	}
}
func validCursor(cur *remote.Cursor) bool {
	if cur == nil || cur.Pixels == nil {
		return true
	}
	img := cur.Pixels
	size := img.Rect.Max
	return img.Rect.Min == (image.Point{}) && size.X > 0 && size.Y > 0 && size.X <= 512 && size.Y <= 512 &&
		img.Stride == size.X*4 && len(img.Pix) == size.X*size.Y*4 && cur.Hotspot.In(img.Rect)
}

func (d *Desktop) Receive(parent context.Context, display *remote.Display) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = d.c.Close() })
	defer stop()
	if d.clipboard != nil {
		go d.syncClipboard(ctx)
	}
	var pixels []byte
	var sequence uint64
	var shared []byte
	if d.frames != nil {
		shared = d.frames.take()
		if shared == nil {
			return plugin.ErrStopped
		}
		defer d.frames.unmap(shared)
	}
	for {
		var msg desktopUpdate
		if err := readPacket(d.c, &msg); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, io.EOF) {
				return plugin.ErrStopped
			}
			return err
		}
		if msg.End || msg.Failure != nil {
			if msg.Failure == nil {
				return nil
			}
			return (&plugin.Failure{Code: errcode.Code(msg.Failure.Code), Args: msg.Failure.Args}).Err()
		}
		if !validCursor(msg.Cursor) || msg.Policy.State.Epoch == 0 {
			return plugin.ErrProtocol
		}
		d.scanOnly.Store(msg.ScanOnly)
		d.refresh.Store(msg.Refresh)
		d.latin1Only.Store(msg.Latin1Only)
		d.meter.Received.Store(msg.Received)
		d.meter.Sent.Store(msg.Sent)
		// A native desktop uses the host profile as its sole authority.
		if d.clipboard != nil {
			before := d.Policy.State()
			d.Policy.Apply(msg.Policy)
			if d.Policy.State().Epoch != before.Epoch {
				display.SetClipboard("")
			}
		}
		if state := d.Policy.State(); msg.Clipboard != nil && (d.clipboard == nil || state.ClipboardRevision == msg.Policy.State.ClipboardRevision) {
			if *msg.Clipboard == "" {
				display.SetClipboard("")
			} else if d.Policy.SourceEpoch(state.Epoch) == msg.Policy.State.Epoch {
				display.SetClipboardForEpoch(d.Policy, state.Epoch, *msg.Clipboard)
				if d.audit != nil && d.Policy.AllowsClipboard(false, *msg.Clipboard) {
					d.audit("clipboard")
				}
			}
		}
		if msg.ChangeCursor {
			display.SetCursor(msg.Cursor)
		}
		display.SetAwaitingDesktop(msg.Waiting)
		if msg.Damage == (image.Rectangle{}) {
			if msg.Frame != 0 {
				return plugin.ErrProtocol
			}
			continue
		}
		r := msg.Damage
		if !remote.ValidSize(msg.Size.X, msg.Size.Y) || r.Empty() || !r.In(image.Rectangle{Max: msg.Size}) {
			return plugin.ErrProtocol
		}
		if shared != nil {
			sequence++
			if msg.Frame != sequence || !display.PublishFrame(msg.Size, r, shared) {
				return plugin.ErrProtocol
			}
			d.writeMu.Lock()
			err := writePacket(d.c, desktopCommand{Ack: sequence}, nil)
			d.writeMu.Unlock()
			if err != nil {
				return err
			}
		} else {
			if msg.Frame != 0 {
				return plugin.ErrProtocol
			}
			n := 4 * r.Dx() * r.Dy()
			if cap(pixels) < n {
				pixels = make([]byte, n)
			}
			pixels = pixels[:n]
			if _, err := io.ReadFull(d.c, pixels); err != nil {
				return err
			}
			if !display.PublishRegion(msg.Size, r, pixels) {
				return plugin.ErrProtocol
			}
		}
		if d.audit != nil {
			d.audit("display")
		}
	}
}
