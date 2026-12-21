// Package rdp drives an optional native RDP codec. Network I/O, authentication
// decisions, cancellation and the ownership of the session remain in Go.
package rdp

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

type library struct {
	tls    func(uintptr, int32, *byte, int32) uintptr
	abi    func() uint32
	create func(*byte, uintptr) uintptr
	call   func(uintptr, uint32, *byte, uintptr, *reply) int32
	free   func(uintptr)
}

// Keep paths independent of the current directory and of untrusted profiles.
var installed = sync.OnceValues(func() (*library, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "darwin" && filepath.Base(dir) == "MacOS" {
		dir = filepath.Join(filepath.Dir(dir), "Resources")
	}
	ext := map[string]string{"windows": ".dll", "darwin": ".dylib", "linux": ".so"}[runtime.GOOS]
	return loadLibrary(filepath.Join(dir, "burrow_rdp"+ext))
})

func Available() error { _, err := installed(); return err }
func loadLibrary(path string) (*library, error) {
	bad := errcode.New("rdpLibrary")
	if !filepath.IsAbs(path) {
		return nil, bad
	}
	h, err := load(path)
	if err != nil {
		return nil, bad
	}
	valid := false
	defer func() {
		if !valid {
			unload(h)
		}
	}()
	api := &library{}
	for name, fn := range map[string]any{"tls": &api.tls, "abi": &api.abi, "create": &api.create, "call": &api.call, "free": &api.free} {
		p, err := lookup(h, "burrow_rdp_"+name)
		if err != nil || p == 0 {
			return nil, bad
		}
		purego.RegisterFunc(fn, p)
	}
	if api.abi() != 3 {
		return nil, bad
	}
	valid = true
	return api, nil
}

// ABI v3. Borrowed pointers are consumed synchronously under Client.mu.
// Display.Publish copies the damage before any subsequent native call.
type reply struct {
	wire                                                 *byte
	length                                               uintptr
	pixels, cursor, clipboard                            *byte
	clipLen                                              uintptr
	state, need, width, height, left, top, right, bottom uint32
	pointer, cw, ch, hx, hy, capabilities, graphics      uint32
}

const (
	step uint32 = iota
	tlsReady
	hint
	input
	resize
	clipboard
	snapshot
	redrawBlank
	redrawDesktop
)
const (
	advance uint32 = iota
	receive
	upgrade
	active
	ended
)

func (c *Client) invoke(op uint32, data []byte) (reply, error) {
	var r reply
	if c.handle == 0 {
		return r, errcode.New("remoteDisconnected")
	}
	code := c.api.call(c.handle, op, unsafe.SliceData(data), uintptr(len(data)), &r)
	runtime.KeepAlive(data)
	switch code {
	case 0:
	case -2:
		return r, errcode.New("rdpSecurity")
	case -3:
		return r, errcode.New("rdpLogin")
	case -5:
		return r, errcode.New("remoteInvalidSize")
	case -6:
		return r, errcode.New("rdpInput")
	case -7:
		return r, errcode.New("rdpRedirect")
	default:
		return r, errcode.New("rdpProtocol")
	}
	if r.length > 8<<20 || r.length != 0 && r.wire == nil || r.state > ended {
		return r, errcode.New("rdpProtocol")
	}
	if r.length > 0 {
		if err := c.write(unsafe.Slice(r.wire, r.length)); err != nil {
			return r, err
		}
	}
	return r, nil
}

func (r reply) present(d *remote.Display, policy *remote.Policy) error {
	if r.right != 0 {
		w, h := int(r.width), int(r.height)
		if !remote.ValidSize(w, h) || r.pixels == nil || r.right > r.width || r.bottom > r.height || r.left >= r.right || r.top >= r.bottom {
			return errcode.New("remoteInvalidSize")
		}
		frame := image.RGBA{Pix: unsafe.Slice(r.pixels, 4*w*h), Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
		d.Publish(&frame, image.Rect(int(r.left), int(r.top), int(r.right), int(r.bottom)))
	}
	switch r.pointer {
	case 1:
		d.SetCursor(nil)
	case 2:
		d.SetCursor(&remote.Cursor{Hidden: true})
	case 3:
		if r.cursor == nil || r.cw > 512 || r.ch > 512 || r.hx >= r.cw || r.hy >= r.ch {
			return errcode.New("rdpProtocol")
		}
		img := image.NewRGBA(image.Rect(0, 0, int(r.cw), int(r.ch)))
		src := unsafe.Slice(r.cursor, len(img.Pix))
		for i := 0; i < len(src); i += 4 {
			c := color.NRGBA{R: src[i], G: src[i+1], B: src[i+2], A: src[i+3]}
			red, green, blue, _ := c.RGBA()
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(red>>8), byte(green>>8), byte(blue>>8), c.A
		}
		d.SetCursor(&remote.Cursor{Pixels: img, Hotspot: image.Pt(int(r.hx), int(r.hy))})
	}
	if r.clipboard != nil && r.clipLen <= 1<<20 {
		text := string(unsafe.Slice(r.clipboard, r.clipLen))
		if policy.AllowsClipboard(false, text) {
			d.SetClipboard(text)
		}
	}
	return nil
}
