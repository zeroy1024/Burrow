package sdk

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/desktop"
)

// DesktopSession lives for one pane. Credential callbacks are available
// sequentially during Open only. The owner supplies an already routed stream.
type DesktopSession struct {
	PeerReset   func(context.Context) bool
	Policy      *desktop.Policy
	Notify      func()
	Password    func(context.Context) (string, error)
	VerifyChain func(context.Context, []byte) error
}

type DesktopProvider[T any] struct {
	Available  func() error
	Descriptor contract.DesktopProvider
	Clipboard  func(T) string
	Open       func(context.Context, net.Conn, T, DesktopSession) (desktop.DesktopDriver, error)
	// Windows providers supply a local named-pipe adapter.
	DialPipe func(context.Context, string) (net.Conn, error)
}

func attach(ctx context.Context, o *contract.StreamOffer, pipe func(context.Context, string) (net.Conn, error)) (net.Conn, error) {
	if o == nil {
		return nil, contract.ErrInvalid
	}
	setup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var c net.Conn
	var err error
	if pipe != nil {
		tail, ok := strings.CutPrefix(o.Address, `\\.\pipe\burrow-plugin-`)
		if !ok || tail == "" || strings.ContainsAny(tail, `/\:`) {
			return nil, contract.ErrInvalid
		}
		c, err = pipe(setup, o.Address)
	} else {
		if !filepath.IsAbs(o.Address) || filepath.Base(o.Address) != "s" || !strings.HasPrefix(filepath.Base(filepath.Dir(o.Address)), "brw-") {
			return nil, contract.ErrInvalid
		}
		c, err = new(net.Dialer).DialContext(setup, "unix", o.Address)
	}
	if err != nil {
		return nil, err
	}
	if unix, ok := c.(*net.UnixConn); ok {
		_ = unix.SetReadBuffer(256 << 10)
		_ = unix.SetWriteBuffer(256 << 10)
	}
	deadline, _ := setup.Deadline()
	_ = c.SetWriteDeadline(deadline)
	if _, err = c.Write(o.Key[:]); err != nil {
		c.Close()
		return nil, err
	}
	_ = c.SetWriteDeadline(time.Time{})
	return c, nil
}

// ServeDesktop handles the desktop handshake and framed control channel.
// Setup cancellation and owner EOF terminate both bulk streams. There is no
// invocation deadline or per-frame RPC on an established session.
func ServeDesktop[T any](provider DesktopProvider[T]) error {
	d := provider.Descriptor
	if d.ManifestVersion != 2 || d.API != contract.API || d.Type != "desktop" || !contract.Label(d.ID, 48) || !contract.Label(d.Title, 100) || provider.Open == nil || provider.Clipboard == nil {
		return contract.ErrInvalid
	}
	if err := greet(d.ID, &d); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inbox := make(chan message, 1)
	go func() {
		defer cancel()
		for {
			m, err := read()
			if err != nil || m.ID == 0 || m.Cancel {
				return
			}
			select {
			case inbox <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	next := func(call context.Context) (message, error) {
		select {
		case m := <-inbox:
			return m, nil
		case <-ctx.Done():
			return message{}, ctx.Err()
		case <-call.Done():
			return message{}, call.Err()
		}
	}
	accept := func(method string) (message, net.Conn, error) {
		m, err := next(ctx)
		if err != nil || m.Method != method || m.Reply || m.Failure != nil {
			return m, nil, contract.ErrInvalid
		}
		c, err := attach(ctx, m.Stream, provider.DialPipe)
		return m, c, err
	}
	first, raw, err := accept("desktop.transport")
	if err != nil {
		return err
	}
	defer raw.Close()
	if provider.Available != nil {
		if err = provider.Available(); err != nil {
			failure, _ := json.Marshal(desktop.EncodeError(err))
			if e := write(message{ID: first.ID, Reply: true, Failure: failure}, nil); e != nil {
				return e
			}
			<-ctx.Done()
			return err
		}
	}
	if err = write(message{ID: first.ID, Reply: true}, nil); err != nil {
		return err
	}
	req, display, err := accept("desktop.open")
	if err != nil {
		return err
	}
	defer display.Close()
	var cfg T
	if req.ID == first.ID || contract.Decode(req.Body, &cfg) != nil {
		return contract.ErrInvalid
	}
	setupCtx, finishSetup := context.WithCancel(ctx)
	defer finishSetup()
	var seq uint64
	call := func(setup context.Context, method string, in, out any) error {
		if setupCtx.Err() != nil {
			return setupCtx.Err()
		}
		seq++
		if err := write(message{ID: seq, Method: d.ID + "." + method}, in); err != nil {
			return err
		}
		m, err := next(setup)
		if err != nil {
			return err
		}
		if !m.Reply || m.ID != seq || m.Stream != nil {
			return contract.ErrInvalid
		}
		if m.Failure != nil {
			var failure desktop.Failure
			if contract.Decode(m.Failure, &failure) != nil || failure.Code == "" {
				return contract.ErrInvalid
			}
			return desktop.Error(failure.Code)
		}
		if out != nil {
			return contract.Decode(m.Body, out)
		}
		return nil
	}
	wake := make(desktop.Wake, 1)
	policy := desktop.NewPolicy(wake.Notify)
	mode := provider.Clipboard(cfg)
	policy.SetGrants(desktop.Grants{Copy: mode == "copy" || mode == "both", Paste: mode == "paste" || mode == "both"})
	policy.EnableClipboard(mode != "" && mode != "off")
	driver, err := provider.Open(setupCtx, raw, cfg, DesktopSession{
		Policy: policy, Notify: wake.Notify,
		PeerReset: func(ctx context.Context) bool {
			var reset bool
			return d.ID == contract.RDP && call(ctx, "reset", nil, &reset) == nil && reset
		},
		VerifyChain: func(ctx context.Context, der []byte) error { return call(ctx, "verify", der, nil) },
		Password: func(ctx context.Context) (string, error) {
			var value string
			err := call(ctx, "password", nil, &value)
			return value, err
		},
	})
	finishSetup()
	if driver == nil && err == nil {
		err = contract.ErrInvalid
	}
	if err != nil {
		failure, _ := json.Marshal(desktop.EncodeError(err))
		if e := write(message{ID: req.ID, Reply: true, Failure: failure}, nil); e != nil {
			return e
		}
		<-ctx.Done()
		return err
	}
	info, done := desktop.StreamDirect(ctx, display, driver, policy, wake)
	defer func() { cancel(); <-done }()
	if err = write(message{ID: req.ID, Reply: true}, info); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return nil
	case <-inbox:
		return io.ErrUnexpectedEOF
	}
}
