// Package lion adapts the JumpServer Lion tunnel to a desktop driver. It
// never dials the underlying asset and never receives its credentials.
package lion

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/zeroy1024/Burrow/internal/infra/guacamole"
	remote "github.com/zeroy1024/Burrow/sdk/desktop"
	"github.com/zeroy1024/Burrow/sdk/errcode"
)

// A managed stream only sees the gateway hop, so end-to-end RTT is unknown.
type Meter struct{ Received, Sent atomic.Uint64 }

func (*Meter) LatencyMS() int { return -1 }

type Client struct {
	meter        Meter
	ws           *websocket.Conn
	policy       *remote.Policy
	parser       guacamole.Decoder
	initial      [][]string
	id, protocol string
	touch        func()
	input        sync.Mutex
	held         map[uint32]bool
	x, y         int
	buttons      byte
	clipIndex    int
	once         sync.Once
}

func Open(ctx context.Context, ws *websocket.Conn, protocol string, policy *remote.Policy, touch func()) (*Client, error) {
	if ws == nil {
		return nil, errcode.New("jmsWebSocket")
	}
	if (protocol != "rdp" && protocol != "vnc") || ws.Subprotocol() != "guacamole" || policy == nil {
		ws.CloseNow()
		return nil, errcode.New("jmsWebSocket")
	}
	c := &Client{ws: ws, protocol: protocol, policy: policy, touch: touch, held: map[uint32]bool{}}
	ws.SetReadLimit(8 << 20)
	setup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for c.id == "" {
		err := c.read(setup, func(f []string) error {
			if c.id == "" {
				switch f[0] {
				case "", "nop":
					return nil
				case "error", "disconnect":
					return errcode.New("jmsDenied")
				}
				if len(f) != 3 || f[0] != "jms_event" || f[1] != "session" {
					return guacamole.ErrProtocol
				}
				return c.control(f, nil)
			}
			if len(c.initial) >= 4096 {
				return guacamole.ErrLimit
			}
			c.initial = append(c.initial, f)
			return nil
		})
		if err != nil {
			ws.CloseNow()
			return nil, err
		}
	}
	return c, nil
}

// Meter reports this tunnel's Guacamole payload, never the bastion socket RTT.
func (c *Client) Meter() *Meter { return &c.meter }

func (c *Client) read(ctx context.Context, dispatch func([]string) error) error {
	kind, b, err := c.ws.Read(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			return io.EOF
		}
		return errcode.New("remoteDisconnected")
	}
	if kind != websocket.MessageText {
		return guacamole.ErrProtocol
	}
	c.meter.Received.Add(uint64(len(b)))
	return c.parser.Feed(b, dispatch)
}

func (c *Client) control(f []string, d *remote.Display) error {
	if len(f) != 3 || len(f[2]) > 1<<20 {
		return guacamole.ErrProtocol
	}
	switch f[1] {
	case "session":
		var session struct {
			ID         string
			Protocol   string
			Permission *struct {
				remote.Grants
				Connect *bool `json:"enable_connect"`
			} `json:"action_permission"`
		}
		if json.Unmarshal([]byte(f[2]), &session) != nil || session.ID == "" || len(session.ID) > 256 || c.id != "" && c.id != session.ID || session.Protocol != "" && session.Protocol != c.protocol || session.Permission == nil {
			return guacamole.ErrProtocol
		}
		if session.Permission.Connect != nil && !*session.Permission.Connect {
			return errcode.New("jmsDenied")
		}
		c.id = session.ID
		c.policy.SetGrants(session.Permission.Grants)
	case "session_pause":
		c.policy.Pause(true)
	case "session_resume":
		c.policy.Pause(false)
	case "perm_expired":
		c.policy.Expire(true)
	case "perm_valid":
		c.policy.Expire(false)
	case "session_terminate", "session_kill", "session_stop":
		return errcode.New("jmsDenied")
	default:
		return nil
	}
	if d != nil {
		d.SetClipboard("")
	}
	return nil
}

// Koko parses exactly one instruction per client WebSocket message.
func (c *Client) send(ctx context.Context, f ...string) error {
	write, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	b := []byte(guacamole.Encode(f...))
	if err := c.ws.Write(write, websocket.MessageText, b); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errcode.New("remoteDisconnected")
	}
	c.meter.Sent.Add(uint64(len(b)))
	return nil
}

func (c *Client) Receive(ctx context.Context, d *remote.Display) error {
	engine := guacamole.New(d, c.policy, func(f ...string) error { return c.send(ctx, f...) })
	dispatch := func(f []string) error {
		if f[0] == "jms_event" {
			return c.control(f, d)
		}
		return engine.Handle(f)
	}
	for _, f := range c.initial {
		if err := dispatch(f); err != nil {
			return err
		}
	}
	c.initial = nil
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ping := time.NewTicker(15 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ping.C:
				if c.send(ctx, "", "ping", strconv.FormatInt(now.UnixMilli(), 10)) != nil {
					c.Close()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-done }()
	for {
		read, stop := context.WithTimeout(ctx, 65*time.Second)
		err := c.read(read, dispatch)
		stop()
		if err != nil {
			if err == io.EOF && c.parser.Finish() != nil {
				return guacamole.ErrProtocol
			}
			return err
		}
	}
}

func (c *Client) Close() error {
	c.once.Do(func() { _ = c.ws.CloseNow() })
	return nil
}

func (c *Client) Send(ctx context.Context, e remote.Input) error {
	c.input.Lock()
	defer c.input.Unlock()
	state := c.policy.State()
	if !state.Active() {
		return nil
	}
	if c.touch != nil && e.Kind != remote.Resize && e.Kind != remote.Release {
		c.touch()
	}
	switch e.Kind {
	case remote.Pointer:
		if e.X < 0 || e.Y < 0 || e.X > 8192 || e.Y > 8192 {
			return guacamole.ErrProtocol
		}
		c.x, c.y, c.buttons = e.X, e.Y, e.Buttons
		return c.send(ctx, "mouse", strconv.Itoa(e.X), strconv.Itoa(e.Y), strconv.Itoa(int(e.Buttons)))
	case remote.Key:
		if e.Keysym == 0 {
			return nil
		}
		down := "0"
		if e.Down {
			if len(c.held) >= 256 && !c.held[e.Keysym] {
				return errcode.New("remoteInputOverflow")
			}
			c.held[e.Keysym] = true
			down = "1"
		} else {
			delete(c.held, e.Keysym)
		}
		return c.send(ctx, "key", strconv.FormatUint(uint64(e.Keysym), 10), down)
	case remote.Release:
		for key := range c.held {
			if c.policy.State().Epoch != state.Epoch {
				return nil
			}
			if err := c.send(ctx, "key", strconv.FormatUint(uint64(key), 10), "0"); err != nil {
				return err
			}
			delete(c.held, key)
		}
		if c.buttons != 0 && c.policy.State().Epoch == state.Epoch {
			c.buttons = 0
			return c.send(ctx, "mouse", strconv.Itoa(c.x), strconv.Itoa(c.y), "0")
		}
	case remote.Resize:
		if !remote.ValidSize(e.X, e.Y) {
			return guacamole.ErrLimit
		}
		return c.send(ctx, "size", strconv.Itoa(e.X), strconv.Itoa(e.Y))
	case remote.Clipboard:
		if !c.policy.AllowsClipboard(true, e.Text) {
			return nil
		}
		index := strconv.Itoa(c.clipIndex)
		c.clipIndex = (c.clipIndex + 1) % 65536
		if err := c.send(ctx, "clipboard", index, "text/plain"); err != nil {
			return err
		}
		const chunk = 6048
		for b := []byte(e.Text); len(b) > 0; {
			if c.policy.State().Epoch != state.Epoch {
				return nil
			}
			n := min(chunk, len(b))
			if err := c.send(ctx, "blob", index, base64.StdEncoding.EncodeToString(b[:n])); err != nil {
				return err
			}
			b = b[n:]
		}
		if c.policy.State().Epoch == state.Epoch {
			return c.send(ctx, "end", index)
		}
	}
	return nil
}
