package rdp

import (
	"context"
	"time"
	"unicode/utf16"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

func keyPacket(b []byte, kind byte, down bool, code uint16) []byte {
	var pressed byte
	if down {
		pressed = 1
	}
	return le.AppendUint32(le.AppendUint16(append(b, kind, pressed), code), 0)
}
func appendKey(b []byte, e remote.Input) []byte {
	if e.Scan != 0 {
		return keyPacket(b, 1, e.Down, e.Scan)
	}
	r := rune(e.Keysym & 0x00ffffff)
	if r < 32 || r > 0x10ffff || r >= 0xd800 && r <= 0xdfff {
		return b
	}
	if r > 0xffff {
		hi, lo := utf16.EncodeRune(r)
		b = keyPacket(b, 2, e.Down, uint16(hi))
		return keyPacket(b, 2, e.Down, uint16(lo))
	}
	return keyPacket(b, 2, e.Down, uint16(r))
}
func (c *Client) mouse(b []byte, buttons byte) []byte {
	event := func(flags uint16, wheel int8) {
		b = append(b, 3, byte(wheel))
		b = le.AppendUint16(b, c.x)
		b = le.AppendUint16(b, c.y)
		b = le.AppendUint16(b, flags)
	}
	changed := buttons ^ c.buttons
	if changed == 0 {
		event(0x0800, 0)
	}
	for i, flag := range [...]uint16{0x1000, 0x4000, 0x2000} {
		mask := byte(1 << i)
		if changed&mask != 0 {
			if buttons&mask != 0 {
				flag |= 0x8000
			}
			event(flag, 0)
		}
	}
	for _, w := range [...]struct {
		mask  byte
		flags uint16
		step  int8
	}{{8, 0x200, 120}, {16, 0x200, -120}, {32, 0x400, -120}, {64, 0x400, 120}} {
		if changed&buttons&w.mask != 0 {
			event(w.flags, w.step)
		}
	}
	c.buttons = buttons
	return b
}
func (c *Client) CanRefresh() bool { return c.canRefresh.Load() }

func (c *Client) RequiresScanCodes() bool { return c.scanOnly.Load() }

// Called under mu on reactivation or close.
func (c *Client) resumeInput() {
	if c.activating != nil {
		close(c.activating)
		c.activating = nil
	}
}

func (c *Client) Send(ctx context.Context, e remote.Input) error {
	c.mu.Lock()
	// A server can deactivate the desktop during a resize. Let the receive
	// loop negotiate the new size before writing any held-key transitions.
	for c.activating != nil {
		resumed := c.activating
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Second):
			return errcode.New("rdpProtocol")
		case <-resumed:
		}
		c.mu.Lock()
	}
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.handle == 0 {
		return errcode.New("remoteDisconnected")
	}
	if !c.policy.State().Active() {
		return nil
	}
	var b []byte
	op := input
	switch e.Kind {
	case remote.Refresh:
		if !c.CanRefresh() {
			return nil
		}
		_, err := c.invoke(redrawDesktop, nil)
		if err == nil {
			c.cancelDisplayCheck()
		}
		return err
	case remote.Resize:
		if !remote.ValidSize(e.X, e.Y) {
			return errcode.New("remoteInvalidSize")
		}
		b = le.AppendUint16(le.AppendUint16(b, uint16(e.X)), uint16(e.Y))
		op = resize
	case remote.Clipboard:
		if !c.policy.AllowsClipboard(true, e.Text) {
			return nil
		}
		b = []byte(e.Text)
		defer clear(b)
		op = clipboard
	case remote.Key:
		key := e.Keysym
		if e.Scan != 0 {
			key = 0x80000000 | uint32(e.Scan)
		}
		if e.Down {
			if _, ok := c.held[key]; len(c.held) >= 256 && !ok {
				return errcode.New("remoteInputOverflow")
			}
			c.held[key] = e
		} else {
			delete(c.held, key)
		}
		b = appendKey(b, e)
	case remote.Pointer:
		if e.X < 0 || e.Y < 0 || e.X > 65535 || e.Y > 65535 {
			return errcode.New("remoteInvalidSize")
		}
		c.x, c.y = uint16(e.X), uint16(e.Y)
		b = c.mouse(b, e.Buttons)
	case remote.Release:
		for _, key := range c.held {
			key.Down = false
			b = appendKey(b, key)
		}
		clear(c.held)
		if c.buttons != 0 {
			b = c.mouse(b, 0)
		}
	}
	if len(b) == 0 {
		return nil
	}
	_, err := c.invoke(op, b)
	return err
}
