package mesh

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

func bindLibrary(name string, symbols map[string]any) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	base := filepath.Dir(bin)
	if runtime.GOOS == "darwin" && filepath.Base(base) == "MacOS" {
		base = filepath.Join(filepath.Dir(base), "Resources")
	}
	ext := map[string]string{"windows": ".dll", "darwin": ".dylib", "linux": ".so"}[runtime.GOOS]
	lib, err := openLibrary(filepath.Join(base, name+ext))
	if err != nil {
		return errcode.New("meshLibraryUnavailable")
	}
	for key, dst := range symbols {
		ptr, e := symbol(lib, key)
		if e != nil {
			return errcode.New("meshLibraryUnavailable")
		}
		purego.RegisterFunc(dst, ptr)
	}
	return nil
}

// The lifetime lock keeps node memory valid across native probes and dials.
// Shutdown interrupts pending work and drains every stream before releasing the node.
type nativeNode struct {
	lifetime  sync.RWMutex
	closed    chan struct{}
	streams   sync.Map
	inspect   func() (Status, error)
	connect   func(context.Context, string, string) (*nativeConn, error)
	interrupt func()
	release   func()
}

func (n *nativeNode) status(ctx context.Context) (Status, error) {
	n.lifetime.RLock()
	defer n.lifetime.RUnlock()
	select {
	case <-n.closed:
		return Status{}, net.ErrClosed
	case <-ctx.Done():
		return Status{}, ctx.Err()
	default:
	}
	return n.inspect()
}

func (n *nativeNode) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	n.lifetime.RLock()
	defer n.lifetime.RUnlock()
	select {
	case <-n.closed:
		return nil, net.ErrClosed
	default:
	}
	c, err := n.connect(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	c.owner = n
	n.streams.Store(c, struct{}{})
	return c, nil
}

func (n *nativeNode) stop() {
	close(n.closed)
	if n.interrupt != nil {
		n.interrupt()
	}
	n.lifetime.Lock()
	defer n.lifetime.Unlock()
	n.streams.Range(func(key, value any) bool { _ = key.(*nativeConn).Close(); return true })
	n.release()
}

type nativeConn struct {
	owner         *nativeNode
	local, remote net.Addr
	io            func(write bool, buf []byte, ms int32) (int, error)
	interrupt     func()
	release       func() error
	read, write   sync.Mutex
	rd, wd        atomic.Pointer[time.Time]
	closed        atomic.Bool
	once          sync.Once
}

func (c *nativeConn) LocalAddr() net.Addr                { return c.local }
func (c *nativeConn) RemoteAddr() net.Addr               { return c.remote }
func (c *nativeConn) SetDeadline(d time.Time) error      { c.rd.Store(&d); c.wd.Store(&d); return nil }
func (c *nativeConn) SetReadDeadline(d time.Time) error  { c.rd.Store(&d); return nil }
func (c *nativeConn) SetWriteDeadline(d time.Time) error { c.wd.Store(&d); return nil }
func (c *nativeConn) Read(b []byte) (int, error) {
	c.read.Lock()
	defer c.read.Unlock()
	return c.transfer(b, false, &c.rd)
}

func (c *nativeConn) Write(b []byte) (int, error) {
	c.write.Lock()
	defer c.write.Unlock()
	return c.transfer(b, true, &c.wd)
}

var errWait = errors.New("native socket pending")

func (c *nativeConn) transfer(b []byte, write bool, deadline *atomic.Pointer[time.Time]) (int, error) {
	total := 0
	for total < len(b) {
		if c.closed.Load() {
			return total, net.ErrClosed
		}
		// Bound a native wait so an updated deadline or Close also wakes blocked calls.
		ms := int32(100)
		if d := deadline.Load(); d != nil && !d.IsZero() {
			left := time.Until(*d)
			if left <= 0 {
				return total, os.ErrDeadlineExceeded
			}
			ms = int32(max(1, min(100, left.Milliseconds())))
		}
		buf := b[total:][:min(len(b)-total, 64*1024)]
		n, err := c.io(write, buf, ms)
		if err == errWait {
			continue
		}
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, io.EOF
		}
		total += n
		if !write {
			break
		}
	}
	return total, nil
}

func (c *nativeConn) Close() error {
	var e error
	c.once.Do(func() {
		c.closed.Store(true)
		if c.interrupt != nil {
			c.interrupt()
		}
		c.read.Lock()
		c.write.Lock()
		e = c.release()
		c.write.Unlock()
		c.read.Unlock()
		c.owner.streams.Delete(c)
	})
	return e
}
