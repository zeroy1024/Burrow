package mesh

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/contract"
)

type easyAPI struct {
	dialToken                               func(uintptr) uintptr
	cancelDial, dropDial                    func(uintptr)
	open                                    func(string, string) uintptr
	status                                  func(uintptr) int64
	connect                                 func(uintptr, uintptr, string, uint32, *uintptr) int32
	io                                      func(uintptr, int32, *byte, uintptr, uint32) int32
	cancelStream, dropStream, cancel, close func(uintptr)
}

var easyCache libraryCache[easyAPI]

func easyLibrary() (*easyAPI, error) {
	return easyCache.load(func(a *easyAPI) error {
		return bindLibrary("libeasytier_core", map[string]any{
			"burrow_et_dial_token": &a.dialToken, "burrow_et_cancel_dial": &a.cancelDial, "burrow_et_drop_dial": &a.dropDial,
			"burrow_et_open": &a.open, "burrow_et_status": &a.status, "burrow_et_connect": &a.connect,
			"burrow_et_io": &a.io, "burrow_et_cancel_stream": &a.cancelStream, "burrow_et_drop_stream": &a.dropStream,
			"burrow_et_cancel": &a.cancel, "burrow_et_close": &a.close,
		})
	})
}

func easyConfig(m profile.MeshConfig, secret string) string {
	quote := func(v string) string { b, _ := json.Marshal(v); return string(b) }
	var b strings.Builder
	if m.IPv4 == "" {
		b.WriteString("dhcp = true\n")
	} else {
		fmt.Fprintf(&b, "ipv4 = %s\n", quote(m.IPv4))
	}
	fmt.Fprintf(&b, "[network_identity]\nnetwork_name = %s\nnetwork_secret = %s\n", quote(m.NetworkName), quote(secret))
	for _, p := range strings.Fields(m.Peers) {
		fmt.Fprintf(&b, "[[peer]]\nuri = %s\n", quote(p))
	}
	return b.String()
}

func OpenEasy(ctx context.Context, cfg profile.MeshConfig, id Identity) (contract.Node, error) {
	a, err := easyLibrary()
	if err != nil {
		return nil, err
	}
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var ips []string
	for _, addr := range addresses {
		if ip, _, err := net.ParseCIDR(addr.String()); err == nil && ip.IsGlobalUnicast() {
			ips = append(ips, ip.String())
		}
	}
	h := a.open(easyConfig(cfg, id.Secret), strings.Join(ips, " "))
	if h == 0 {
		return nil, errcode.New("meshEasyStart")
	}
	n := &nativeNode{closed: make(chan struct{}), interrupt: func() { a.cancel(h) }, release: func() { a.close(h) }}
	n.inspect = func() (Status, error) {
		value := a.status(h)
		if value < 0 {
			return Status{}, errcode.New("meshEasyStart")
		}
		if value == 0 {
			return Status{}, nil
		}
		var octets [4]byte
		binary.BigEndian.PutUint32(octets[:], uint32(value))
		return Status{Ready: true, VirtualIPs: []string{netip.AddrFrom4(octets).String()}}, nil
	}
	n.connect = func(c context.Context, network, addr string) (*nativeConn, error) {
		dst, e := target(network, addr)
		if e != nil || !dst.Addr().Is4() {
			return nil, errcode.New("meshEasyIPv4Only")
		}
		ms := int64(20000)
		if d, ok := c.Deadline(); ok {
			ms = min(ms, max(1, time.Until(d).Milliseconds()))
		}
		var handle uintptr
		token := a.dialToken(h)
		cancelled := make(chan struct{})
		stop := context.AfterFunc(c, func() { a.cancelDial(token); close(cancelled) })
		code := a.connect(h, token, dst.String(), uint32(ms), &handle)
		if !stop() {
			<-cancelled
		}
		a.dropDial(token)
		if code != 0 {
			if c.Err() != nil {
				return nil, c.Err()
			}
			switch code {
			case 1, 3, 4:
				return nil, net.ErrClosed
			case 2:
				return nil, context.DeadlineExceeded
			case 5, 6:
				return nil, errcode.New("meshNoRoute")
			}
			return nil, errcode.New("meshConnectFailed")
		}
		if c.Err() != nil {
			a.dropStream(handle)
			return nil, c.Err()
		}
		stream := &nativeConn{local: &net.TCPAddr{}, remote: net.TCPAddrFromAddrPort(dst), interrupt: func() { a.cancelStream(handle) }, release: func() error { a.dropStream(handle); return nil }}
		stream.io = func(write bool, b []byte, wait int32) (int, error) {
			op := int32(0)
			if write {
				op = 1
			}
			r := a.io(handle, op, &b[0], uintptr(len(b)), uint32(wait))
			if r == -2 {
				return 0, errWait
			}
			if r < 0 {
				return 0, net.ErrClosed
			}
			return int(r), nil
		}
		return stream, nil
	}
	return n, nil
}
