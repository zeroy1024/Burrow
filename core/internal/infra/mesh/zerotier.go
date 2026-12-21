package mesh

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/contract"
)

// The libzt C API owns one global node and socket namespace per process.
// Separate gateways may have overlapping networks and must not share a node.
var (
	zeroActive      sync.Mutex
	zeroPoisoned    atomic.Bool
	zeroStopTimeout = 8 * time.Second
)

func acquireZeroSlot() error {
	if zeroPoisoned.Load() {
		return errcode.New("meshZTRestartRequired")
	}
	if !zeroActive.TryLock() {
		if zeroPoisoned.Load() {
			return errcode.New("meshZTRestartRequired")
		}
		return errcode.New("meshZTBusy")
	}
	if zeroPoisoned.Load() {
		zeroActive.Unlock()
		return errcode.New("meshZTRestartRequired")
	}
	return nil
}

// stopZeroWithTimeout bounds how long release waits for libzt's background
// service thread to exit. If libzt fails to stop before timeout, callers must
// mark the runtime poisoned and keep zeroActive locked so no second node can
// corrupt C++ process state, while still allowing app shutdown to finish.
func stopZeroWithTimeout(stopFn, stoppedFn func() int32, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	stopping := false
	for stoppedFn() == 0 {
		if !stopping {
			stopping = stopFn() == 0
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(15 * time.Millisecond)
	}
	return true
}

func releaseZeroSlot(stopFn, stoppedFn func() int32, timeout time.Duration) bool {
	if stopZeroWithTimeout(stopFn, stoppedFn, timeout) {
		zeroActive.Unlock()
		return true
	}
	zeroPoisoned.Store(true)
	return false
}

type ztPoll struct {
	fd               int32
	events, returned int16
}

type zeroAPI struct {
	addressReady               func(uint32, *byte) int32
	generate                   func(*byte, *uint32) int32
	validate, init             func(*byte, uint32) int32
	mapping                    func(uint32) int32
	start, stop, stopped       func() int32
	id                         func() uint64
	join, leave, ready, status func(uint64) int32
	addr                       func(uint64, uint32, *byte, uint32) int32
	socket                     func(int32, int32, int32) int32
	blocking                   func(int32, int32) int32
	connect                    func(int32, *byte, uint32) int32
	poll                       func(*ztPoll, uint32, int32) int32
	read, write                func(int32, *byte, uintptr) int
	sockErr, close             func(int32) int32
}

var zeroCache libraryCache[zeroAPI]

func zeroLibrary() (*zeroAPI, error) {
	return zeroCache.load(func(a *zeroAPI) error {
		return bindLibrary("libzt", map[string]any{
			"zts_id_new": &a.generate, "zts_id_pair_is_valid": &a.validate, "zts_init_from_memory": &a.init,
			"zts_init_allow_port_mapping": &a.mapping, "zts_node_start": &a.start, "zts_node_stop": &a.stop,
			"burrow_zt_stopped": &a.stopped, "zts_node_get_id": &a.id, "zts_net_join": &a.join, "zts_net_leave": &a.leave,
			"zts_net_transport_is_ready": &a.ready, "zts_net_get_status": &a.status, "zts_addr_get_str": &a.addr,
			"zts_socket": &a.socket, "zts_set_blocking": &a.blocking, "burrow_zt_address_ready": &a.addressReady, "burrow_zt_connect": &a.connect, "zts_bsd_poll": &a.poll,
			"zts_read": &a.read, "zts_write": &a.write, "zts_close": &a.close, "zts_get_last_socket_error": &a.sockErr,
		})
	})
}

func (a *zeroAPI) loadIdentity(ctx context.Context, id Identity) error {
	var data [384]byte // ZTS_ID_STR_BUF_LEN
	defer clear(data[:])
	size := uint32(len(data))
	if len(id.State) == 0 {
		if a.generate(&data[0], &size) != 0 || size >= uint32(len(data)) {
			return errcode.New("meshZTStart")
		}
		if err := id.Save(ctx, data[:size]); err != nil {
			return err
		}
	} else {
		if len(id.State) >= len(data) {
			return errcode.New("meshInvalidIdentity")
		}
		copy(data[:], id.State)
		size = uint32(len(id.State))
		if a.validate(&data[0], uint32(len(data))) != 1 {
			return errcode.New("meshInvalidIdentity")
		}
	}
	if a.init(&data[0], size) != 0 {
		return errcode.New("meshInvalidIdentity")
	}
	return nil
}

func OpenZero(ctx context.Context, cfg profile.MeshConfig, id Identity) (contract.Node, error) {
	if err := acquireZeroSlot(); err != nil {
		return nil, err
	}
	api, err := zeroLibrary()
	if err != nil {
		zeroActive.Unlock()
		return nil, err
	}
	if err = api.loadIdentity(ctx, id); err != nil {
		zeroActive.Unlock()
		return nil, err
	}
	if api.mapping(0) != 0 || api.start() != 0 {
		zeroActive.Unlock()
		return nil, errcode.New("meshZTStart")
	}
	network, _ := strconv.ParseUint(cfg.NetworkID, 16, 64)
	n := &nativeNode{closed: make(chan struct{})}
	var nodeID string
	n.release = func() {
		if nodeID != "" {
			api.leave(network)
		}
		// start returns before the worker enters run(). Until then libzt rejects
		// stop. Once accepted, wait up to zeroStopTimeout for full release.
		releaseZeroSlot(api.stop, api.stopped, zeroStopTimeout)
	}
	for nodeID == "" {
		if api.stopped() != 0 {
			n.Stop()
			return nil, errcode.New("meshZTStart")
		}
		value := api.id()
		if value > 0 && value < 1<<40 {
			if api.join(network) != 0 {
				n.Stop()
				return nil, errcode.New("meshZTStart")
			}
			nodeID = fmt.Sprintf("%010x", value)
			break
		}
		select {
		case <-ctx.Done():
			n.Stop()
			return nil, ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}
	n.inspect = func() (Status, error) {
		s := Status{NodeID: nodeID}
		switch api.status(network) {
		case 2:
			s.NeedsAuth = true
		case 3:
			return Status{}, errcode.New("meshZTNotFound")
		case 4, 5:
			return Status{}, errcode.New("meshZTStart")
		case 1:
			if api.ready(network) == 1 {
				for _, family := range []uint32{2, 10} {
					var buf [64]byte
					if api.addr(network, family, &buf[0], uint32(len(buf))) == 0 {
						ip, err := netip.ParseAddr(string(bytes.TrimRight(buf[:], "\x00")))
						if err == nil && !ip.IsLinkLocalUnicast() && api.addressReady(family, &ip.AsSlice()[0]) == 1 {
							s.VirtualIPs = append(s.VirtualIPs, ip.String())
						}
					}
				}
				s.Ready = len(s.VirtualIPs) > 0
			}
		}
		return s, nil
	}
	n.connect = func(c context.Context, proto, address string) (*nativeConn, error) {
		dst, e := target(proto, address)
		if e != nil {
			return nil, e
		}
		return api.dial(c, n.closed, dst)
	}
	return n, nil
}

// libzt uses lwIP sockaddr layouts even on platforms with a different host ABI.
func ztAddress(dst netip.AddrPort) []byte {
	raw := make([]byte, 28)
	binary.BigEndian.PutUint16(raw[2:], dst.Port())
	if dst.Addr().Is4() {
		raw = raw[:16]
		raw[1] = 2
		copy(raw[4:], dst.Addr().AsSlice())
	} else {
		raw[1] = 10
		copy(raw[8:], dst.Addr().AsSlice())
	}
	raw[0] = byte(len(raw))
	return raw
}

func (a *zeroAPI) dial(ctx context.Context, closed <-chan struct{}, dst netip.AddrPort) (*nativeConn, error) {
	raw := ztAddress(dst)
	fd := a.socket(int32(raw[1]), 1, 0)
	if fd < 0 {
		return nil, errcode.New("meshConnectFailed")
	}
	keep := false
	defer func() {
		if !keep {
			a.close(fd)
		}
	}()
	if a.blocking(fd, 0) != 0 {
		return nil, errcode.New("meshConnectFailed")
	}
	switch a.connect(fd, &raw[0], uint32(len(raw))) {
	case -1:
		return nil, errcode.New("meshConnectFailed")
	case 1:
		for {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-closed:
				return nil, net.ErrClosed
			default:
			}
			p := ztPoll{fd: fd, events: 2}
			r := a.poll(&p, 1, 50)
			if r == 0 {
				continue
			}
			if r < 0 || p.returned&2 == 0 || p.returned&12 != 0 || a.sockErr(fd) != 0 {
				return nil, errcode.New("meshConnectFailed")
			}
			break
		}
	}
	keep = true
	stream := &nativeConn{local: &net.TCPAddr{}, remote: net.TCPAddrFromAddrPort(dst)}
	stream.io = func(write bool, b []byte, ms int32) (int, error) {
		p := ztPoll{fd: fd, events: 1}
		op := a.read
		if write {
			p.events = 2
			op = a.write
		}
		count := a.poll(&p, 1, ms)
		if count == 0 {
			return 0, errWait
		}
		if count < 0 || p.returned&12 != 0 {
			return 0, net.ErrClosed
		}
		n := op(fd, &b[0], uintptr(len(b)))
		if n < 0 {
			return 0, net.ErrClosed
		}
		return n, nil
	}
	stream.release = func() error {
		if a.close(fd) != 0 {
			return net.ErrClosed
		}
		return nil
	}
	return stream, nil
}
