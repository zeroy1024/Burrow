package desktop

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	"io"
	"net"
	"sync"
	"time"
)

const maxMessage = 8 << 20

type Failure struct {
	Code string
	Args map[string]any `json:",omitempty"`
}
type Stats func() (received, sent uint64)

// Stream metadata is bounded independently of the packed damage rectangle
// or terminal bytes following it. There is one writer per stream direction.
func WritePacket(w io.Writer, v any, data []byte) error {
	b, err := json.Marshal(v)
	if err != nil || len(b) > maxMessage {
		return Error("pluginProtocol")
	}
	header := make([]byte, 4, len(b)+4)
	binary.BigEndian.PutUint32(header, uint32(len(b)))
	if _, err = w.Write(append(header, b...)); err != nil {
		return err
	}
	if len(data) > 0 {
		_, err = w.Write(data)
	}
	return err
}
func ReadPacket(r io.Reader, v any) error {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(b[:])
	if n == 0 || n > maxMessage {
		return Error("pluginProtocol")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	if json.Unmarshal(data, v) != nil {
		return Error("pluginProtocol")
	}
	return nil
}

// Wake coalesces presentation signals, never protocol deltas.
type Wake chan struct{}

func (w Wake) Notify() {
	select {
	case w <- struct{}{}:
	default:
	}
}

type DesktopDriver interface {
	Receive(context.Context, *Display) error
	Send(context.Context, Input) error
	Close() error
}
type DesktopInfo struct {
	Shared            bool `json:",omitempty"`
	Policy            Authorization
	ScanOnly, Refresh bool
	Latin1Only        bool `json:",omitempty"`
}

func Info(d DesktopDriver, p *Policy) DesktopInfo {
	info := DesktopInfo{Policy: p.Authorization()}
	if v, ok := d.(interface{ RequiresScanCodes() bool }); ok {
		info.ScanOnly = v.RequiresScanCodes()
	}
	if v, ok := d.(interface{ CanRefresh() bool }); ok {
		info.Refresh = v.CanRefresh()
	}
	if v, ok := d.(interface{ SupportsUnicodeClipboard() bool }); ok {
		info.Latin1Only = !v.SupportsUnicodeClipboard()
	}
	return info
}

type Update struct {
	Frame uint64 `json:",omitempty"`
	DesktopInfo
	Size                  image.Point
	Damage                image.Rectangle
	Waiting, ChangeCursor bool
	Cursor                *Cursor `json:",omitempty"`
	Clipboard             *string `json:",omitempty"`
	Received, Sent        uint64
	End                   bool     `json:",omitempty"`
	Failure               *Failure `json:",omitempty"`
}
type Command struct {
	Ack       uint64 `json:",omitempty"`
	Epoch     uint64 // clipboard revision on toggle, input generation otherwise
	Event     Input
	Clipboard *bool `json:",omitempty"`
}

func Commands(ctx context.Context, c net.Conn, d DesktopDriver, p *Policy, display *Display) error {
	for {
		var msg Command
		if err := ReadPacket(c, &msg); err != nil {
			return err
		}
		if msg.Ack != 0 {
			if !display.ackFrame(msg.Ack) {
				return Error("pluginProtocol")
			}
			continue
		}
		if msg.Clipboard != nil {
			display.ApplyStreamClipboard(p, *msg.Clipboard, msg.Epoch)
			continue
		}
		state := p.Authorization().State
		if !state.Active() || msg.Epoch != state.Epoch {
			continue
		}
		if msg.Event.Kind == Clipboard && !p.AllowsClipboard(true, msg.Event.Text) {
			continue
		}
		if err := d.Send(ctx, msg.Event); err != nil {
			return err
		}
	}
}

// StreamDesktop starts the decoder in the provider process. A slow presenter
// can only delay its own frame stream. The latest back buffer remains valid.
func StreamDesktop(parent context.Context, c net.Conn, d DesktopDriver, p *Policy, meter Stats, wake Wake, encode func(error) *Failure) (DesktopInfo, <-chan struct{}) {
	return streamDesktop(parent, c, d, p, meter, wake, encode, nil, nil)
}

// StreamDirect is only used by a direct desktop worker, never a site worker.
func StreamDirect(parent context.Context, c net.Conn, d DesktopDriver, p *Policy, wake Wake) (DesktopInfo, <-chan struct{}) {
	pixels, release := inheritedFrames()
	return streamDesktop(parent, c, d, p, nil, wake, EncodeError, pixels, release)
}

func streamDesktop(parent context.Context, c net.Conn, d DesktopDriver, p *Policy, meter Stats, wake Wake, encode func(error) *Failure, shared []byte, release func()) (DesktopInfo, <-chan struct{}) {
	done := make(chan struct{})
	initial := Info(d, p)
	initial.Shared = shared != nil
	go func() {
		defer close(done)
		if release != nil {
			defer release()
		}
		ctx, cancel := context.WithCancel(parent)
		display := NewStreamDisplay(wake.Notify)
		if shared != nil {
			display.shared = &frameWriter{pixels: shared}
		}
		shutdown := sync.OnceFunc(func() { _ = c.Close(); _ = d.Close() })
		stop := context.AfterFunc(ctx, shutdown)
		var wg sync.WaitGroup
		defer func() {
			cancel()
			stop()
			shutdown()
			wg.Wait()
		}()
		errs := make(chan error, 2)
		wg.Go(func() { errs <- d.Receive(ctx, display) })
		wg.Go(func() { errs <- Commands(ctx, c, d, p, display) })
		var tick <-chan time.Time
		if meter != nil {
			t := time.NewTicker(time.Second)
			defer t.Stop()
			tick = t.C
		}
		var pixels []byte
		var cursor *Cursor
		var clipboard string
		var revision uint64
		var rx, tx uint64
		for {
			select {
			case <-ctx.Done():
				return
			case err := <-errs:
				if ctx.Err() == nil {
					if errors.Is(err, io.EOF) {
						err = nil
					}
					_ = c.SetWriteDeadline(time.Now().Add(time.Second))
					_ = WritePacket(c, Update{End: true, Failure: encode(err)}, nil)
				}
				return
			case <-tick:
				if a, b := meter(); rx == a && tx == b {
					continue
				}
			case <-wake:
			}
			msg := Update{DesktopInfo: Info(d, p), Waiting: display.AwaitingDesktop()}
			if meter != nil {
				rx, tx = meter()
				msg.Received, msg.Sent = rx, tx
			}
			pixels = pixels[:0]
			var current *Cursor
			if shared != nil {
				current = display.takeFrame(&msg)
			} else {
				current, _ = display.PresentDamage(true, func(img *image.RGBA, r image.Rectangle) {
					msg.Size, msg.Damage = img.Rect.Size(), r
					n := 4 * r.Dx() * r.Dy()
					if cap(pixels) < n {
						pixels = make([]byte, n)
					}
					pixels = pixels[:n]
					dst := image.RGBA{Pix: pixels, Stride: r.Dx() * 4, Rect: r}
					draw.Draw(&dst, r, img, r.Min, draw.Src)
				})
			}
			if current != cursor {
				cursor = current
				msg.ChangeCursor = true
				msg.Cursor = current
			}
			text := display.Clipboard()
			if !p.AllowsClipboard(false, text) {
				text = ""
			}
			if clipboard != text || revision != msg.Policy.State.ClipboardRevision {
				revision = msg.Policy.State.ClipboardRevision
				msg.Clipboard = &text
				clipboard = text
			}
			if WritePacket(c, msg, pixels) != nil {
				return
			}
		}
	}()
	return initial, done
}
