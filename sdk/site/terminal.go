package site

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"

	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/desktop"
)

const MaxTerminalBlock = 64 << 10

type TerminalDriver interface {
	io.ReadWriteCloser
	Resize(int, int) error
	Policy() *desktop.Policy
}
type TerminalPacket struct {
	Size          int
	Authorization *desktop.Authorization `json:",omitempty"`
	End           bool                   `json:",omitempty"`
	Failure       *contract.Failure      `json:",omitempty"`
}
type TerminalInput struct {
	Epoch            uint64
	Size, Cols, Rows int
}

func terminalCommands(c net.Conn, d TerminalDriver) error {
	buf := make([]byte, MaxTerminalBlock)
	defer clear(buf)
	for {
		var cmd TerminalInput
		if err := desktop.ReadPacket(c, &cmd); err != nil {
			return err
		}
		if cmd.Size == 0 && cmd.Cols > 0 && cmd.Cols <= 65535 && cmd.Rows > 0 && cmd.Rows <= 65535 {
			if err := d.Resize(cmd.Cols, cmd.Rows); err != nil {
				return err
			}
			continue
		}
		if cmd.Size <= 0 || cmd.Size > len(buf) {
			return contract.ErrProtocol
		}
		b := buf[:cmd.Size]
		if _, err := io.ReadFull(c, b); err != nil {
			return err
		}
		state := d.Policy().State()
		if state.Active() && state.Epoch == cmd.Epoch {
			if _, err := d.Write(b); err != nil {
				return err
			}
		}
	}
}

// StreamTerminal keeps KoKo framing and credentials inside the site process.
// A single blocked terminal cannot stall the control pipe or a second pane.
func StreamTerminal(ctx context.Context, c net.Conn, d TerminalDriver, wake desktop.Wake) {
	go func() {
		closeAll := sync.OnceFunc(func() { _ = c.Close(); _ = d.Close() })
		stop := context.AfterFunc(ctx, closeAll)
		var wg sync.WaitGroup
		defer func() { stop(); closeAll(); wg.Wait() }()
		var mu sync.Mutex
		send := func(msg TerminalPacket, b []byte) error {
			mu.Lock()
			defer mu.Unlock()
			return desktop.WritePacket(c, msg, b)
		}
		wg.Go(func() { _ = terminalCommands(c, d); closeAll() })
		done := make(chan struct{})
		defer close(done)
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				case <-wake:
					snapshot := d.Policy().Authorization()
					if send(TerminalPacket{Authorization: &snapshot}, nil) != nil {
						closeAll()
						return
					}
				}
			}
		})
		buf := make([]byte, MaxTerminalBlock)
		for {
			n, err := d.Read(buf)
			if n > 0 && send(TerminalPacket{Size: n}, buf[:n]) != nil {
				return
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					err = nil
				}
				_ = send(TerminalPacket{End: true, Failure: contract.EncodeError(err)}, nil)
				return
			}
		}
	}()
}
