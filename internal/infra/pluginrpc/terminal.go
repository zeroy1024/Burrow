package pluginrpc

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/sdk/site"
)

const maxTerminalBlock = site.MaxTerminalBlock

type TerminalDriver = site.TerminalDriver
type terminalPacket = site.TerminalPacket
type terminalInput = site.TerminalInput

func StreamTerminal(ctx context.Context, c net.Conn, d TerminalDriver, wake Wake) {
	site.StreamTerminal(ctx, c, d, wake)
}

type Terminal struct {
	Choice     asset.Choice
	audit      func(string)
	policy     *remote.Policy
	c          net.Conn
	reader     *io.PipeReader
	done       chan struct{}
	err        error
	input      sync.Mutex
	size       sync.RWMutex
	cols, rows int
	close      func()
}

func newTerminal(parent context.Context, c net.Conn, choice asset.Choice, cols, rows int, auth remote.Authorization, changed, finish func()) *Terminal {
	r, w := io.Pipe()
	t := &Terminal{Choice: choice, policy: remote.NewMirror(changed, nil, auth), c: c, cols: cols, rows: rows, reader: r, done: make(chan struct{})}
	t.close = sync.OnceFunc(func() { _ = c.Close(); _ = r.Close(); finish() })
	stop := context.AfterFunc(parent, t.close)
	go func() {
		defer close(t.done)
		err := t.receive(w)
		if !stop() || parent.Err() != nil || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) {
			err = nil
		}
		t.err = err
		t.policy.Close()
		_ = w.CloseWithError(err)
		_ = c.Close()
		finish()
	}()
	return t
}
func (t *Terminal) receive(w io.Writer) error {
	buf := make([]byte, maxTerminalBlock)
	for {
		var msg terminalPacket
		if err := readPacket(t.c, &msg); err != nil {
			return err
		}
		if msg.End {
			return msg.Failure.Err()
		}
		if msg.Authorization != nil {
			t.policy.Apply(*msg.Authorization)
			continue
		}
		if msg.Size <= 0 || msg.Size > len(buf) {
			return plugin.ErrProtocol
		}
		b := buf[:msg.Size]
		if _, err := io.ReadFull(t.c, b); err != nil {
			return err
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
}
func (t *Terminal) Policy() *remote.Policy     { return t.policy }
func (t *Terminal) Read(b []byte) (int, error) { return t.reader.Read(b) }
func (t *Terminal) Wait() error                { <-t.done; return t.err }
func (t *Terminal) Close() error               { t.close(); return nil }
func (t *Terminal) Size() (int, int)           { t.size.RLock(); defer t.size.RUnlock(); return t.cols, t.rows }
func (t *Terminal) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 || cols > 65535 || rows > 65535 {
		return plugin.ErrProtocol
	}
	t.input.Lock()
	defer t.input.Unlock()
	if err := writePacket(t.c, terminalInput{Cols: cols, Rows: rows}, nil); err != nil {
		return err
	}
	t.size.Lock()
	t.cols, t.rows = cols, rows
	t.size.Unlock()
	return nil
}
func (t *Terminal) Write(b []byte) (int, error) {
	epoch := t.policy.State().Epoch
	t.input.Lock()
	defer t.input.Unlock()
	for n := 0; n < len(b); {
		server := t.policy.SourceEpoch(epoch)
		if server == 0 {
			return len(b), nil
		}
		size := min(len(b)-n, maxTerminalBlock)
		if err := writePacket(t.c, terminalInput{Epoch: server, Size: size}, b[n:n+size]); err != nil {
			return n, err
		}
		if n == 0 && t.audit != nil {
			t.audit("input")
		}
		n += size
	}
	return len(b), nil
}
