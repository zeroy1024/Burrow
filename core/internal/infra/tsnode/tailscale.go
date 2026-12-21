package tsnode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/contract"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
	"tailscale.com/types/logger"
)

// tsnet writes a number of interdependent machine and login records. Commit
// each update as one encrypted image, never exposing it to the catalog.
type tailStore struct {
	mu   sync.Mutex
	data map[ipn.StateKey][]byte
	save func(context.Context, []byte) error
}

func (s *tailStore) ReadState(k ipn.StateKey) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.data[k]
	if !ok {
		return nil, ipn.ErrStateNotExist
	}
	return bytes.Clone(b), nil
}

func (s *tailStore) WriteState(k ipn.StateKey, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.data[k]
	if (b == nil && !ok) || (b != nil && ok && bytes.Equal(b, old)) {
		return nil
	}
	next := maps.Clone(s.data)
	if b == nil {
		delete(next, k)
	} else {
		next[k] = bytes.Clone(b)
	}
	payload, err := json.Marshal(next)
	if err != nil {
		return err
	}
	defer clear(payload)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = s.save(ctx, payload); err != nil {
		return err
	}
	s.data = next
	clear(old)
	return nil
}

type tailNode struct {
	server *tsnet.Server
	dir    string
}

// envVars lists process-wide Tailscale variables that tsnet would otherwise
// read implicitly, bypassing Burrow's per-gateway configuration.
var envVars = []string{
	"TS_AUTHKEY",
	"TS_AUTH_KEY",
	"TS_CLIENT_SECRET",
	"TS_CLIENT_ID",
	"TS_ID_TOKEN",
	"TS_CONTROL_URL",
	"TS_AUDIENCE",
}

// SanitizeProcessEnv removes Tailscale login variables from the current process
// environment. Call once at startup before any goroutines are spawned so shell
// environment leakage matches the former isolated helper allowlist.
func SanitizeProcessEnv() {
	for _, k := range envVars {
		_ = os.Unsetenv(k)
	}
}

func Open(ctx context.Context, cfg profile.MeshConfig, id contract.Identity) (contract.Node, error) {
	store := &tailStore{data: make(map[ipn.StateKey][]byte), save: id.Save}
	if len(id.State) > 0 {
		if err := json.Unmarshal(id.State, &store.data); err != nil || store.data == nil {
			return nil, errcode.New("meshInvalidIdentity")
		}
	}
	// tsnet otherwise consults process-wide login variables, including for a custom server.
	for _, k := range envVars {
		if os.Getenv(k) != "" {
			return nil, errcode.New("meshTailEnvironment")
		}
	}
	dir, err := os.MkdirTemp("", "burrow-tsnet-")
	if err != nil {
		return nil, err
	}
	host := cfg.Hostname
	if host == "" {
		host = "burrow"
	}
	server := &tsnet.Server{Dir: dir, Hostname: host, AuthKey: id.Secret, ControlURL: cfg.ControlURL, Store: store, Logf: logger.Discard, UserLogf: logger.Discard}
	n := &tailNode{server, dir}
	if err := server.Start(); err != nil {
		n.Stop()
		return nil, errcode.New("meshTailStart")
	}
	// Accept advertised subnet routes in userspace netstack so tailTarget's
	// PrimaryRoutes matches enter WireGuard AllowedIPs. OS routing is untouched
	// (tsnet uses fakeRouter), and tailTarget still rejects /0 exit routes.
	client, err := server.LocalClient()
	if err != nil {
		n.Stop()
		return nil, errcode.New("meshTailStart")
	}
	if _, err := client.EditPrefs(ctx, &ipn.MaskedPrefs{
		RouteAllSet: true,
		Prefs:       ipn.Prefs{RouteAll: true},
	}); err != nil {
		n.Stop()
		return nil, errcode.New("meshTailStart")
	}
	return n, nil
}

func (n *tailNode) Stop() {
	_ = n.server.Close()
	_ = os.RemoveAll(n.dir)
}

func (n *tailNode) Status(ctx context.Context) (contract.Status, error) {
	client, e := n.server.LocalClient()
	if e != nil {
		return contract.Status{}, e
	}
	st, e := client.StatusWithoutPeers(ctx)
	if e != nil {
		return contract.Status{}, e
	}
	var s contract.Status
	switch st.BackendState {
	case "Running":
		for _, ip := range st.TailscaleIPs {
			s.VirtualIPs = append(s.VirtualIPs, ip.String())
		}
		s.Ready = len(s.VirtualIPs) > 0
	case "NeedsLogin", "NeedsMachineAuth":
		s.NeedsAuth = true
		if u, e := url.Parse(st.AuthURL); e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
			s.AuthURL = u.String()
		}
	case "Stopped":
		return contract.Status{}, errcode.New("meshTailStart")
	}
	return s, nil
}

// Only addresses actually advertised to this node may reach tsnet.Dial.
// Unknown names must never be passed on to the workstation resolver.
func tailTarget(st *ipnstate.Status, network, addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	ip, _ := netip.ParseAddr(host)
	if ip.IsValid() && (network == "tcp4" && !ip.Is4() || network == "tcp6" && !ip.Is6()) {
		return "", errcode.New("meshNoRoute")
	}
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	for _, p := range st.Peer {
		if ip.IsValid() {
			if slices.Contains(p.TailscaleIPs, ip) {
				return addr, nil
			}
			if p.PrimaryRoutes != nil {
				for _, prefix := range p.PrimaryRoutes.All() {
					if prefix.Bits() > 0 && prefix.Contains(ip) {
						return addr, nil
					}
				}
			}
			continue
		}
		dns := strings.TrimSuffix(strings.ToLower(p.DNSName), ".")
		short, _, _ := strings.Cut(dns, ".")
		if name == "" || name != dns && name != short {
			continue
		}
		for _, a := range p.TailscaleIPs {
			if network == "tcp4" && !a.Is4() || network == "tcp6" && !a.Is6() {
				continue
			}
			return net.JoinHostPort(a.String(), port), nil
		}
	}
	return "", errcode.New("meshNoRoute")
}

func (n *tailNode) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	client, err := n.server.LocalClient()
	if err != nil {
		return nil, err
	}
	st, err := client.Status(ctx)
	if err != nil {
		return nil, err
	}
	target, err := tailTarget(st, network, addr)
	if err != nil {
		return nil, err
	}
	c, err := n.server.Dial(ctx, network, target)
	if err != nil {
		return nil, err
	}
	if _, hostSocket := c.(*net.TCPConn); hostSocket {
		return nil, errors.Join(errcode.New("meshNoRoute"), c.Close())
	}
	return c, nil
}
