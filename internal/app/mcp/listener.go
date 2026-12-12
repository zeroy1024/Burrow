package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

// Server is provided by the protocol adapter. The application reserves the
// address before committing settings so a failed edit keeps the old endpoint.
type Server interface {
	Serve(net.Listener) error
	Shutdown(context.Context) error
	Close() error
}

type ServerFactory func(context.Context, Config, Protocol) Server

type runningServer struct {
	Server
	address string
	cancel  context.CancelFunc
}

func (s *Service) Configure(ctx context.Context, cfg Config) error {
	return s.configureWith(ctx, cfg, nil)
}

func (s *Service) configureWith(ctx context.Context, cfg Config, beforeDrain func()) (result error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if !cfg.ValidSettings() {
		return failErr("invalid_argument", errcode.New("messageInvalidMcpListenerOrRetentionConfiguration"))
	}
	s.mu.Lock()
	previous, previousServer := s.config, s.server
	s.mu.Unlock()
	running := previousServer != nil && !s.fault.Load()
	restart := running != cfg.Enabled || previous.Host != cfg.Host || previous.Port != cfg.Port || s.fault.Load()
	var listener net.Listener
	defer func() {
		if listener != nil {
			result = errors.Join(result, listener.Close())
		}
	}()
	var address string
	if restart && cfg.Enabled {
		var err error
		address, err = s.listenAddress(ctx, cfg)
		if err != nil {
			return err
		}
		// An independent address can be reserved while the old service stays up.
		if previousServer == nil || previousServer.address != address {
			listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", address)
			if err != nil {
				return err
			}
		}
	}
	restore := func() error {
		if !restart || !running {
			return nil
		}
		return s.start(context.WithoutCancel(ctx))
	}
	if restart {
		if err := s.stop(ctx, beforeDrain); err != nil {
			return errors.Join(err, restore())
		}
	}
	if restart && cfg.Enabled && listener == nil {
		var err error
		listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", address)
		if err != nil {
			return errors.Join(err, restore())
		}
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return errors.Join(err, restore())
	}
	if err := s.Store.MCPConfigure(ctx, data); err != nil {
		restoreErr := restore()
		if ctx.Err() != nil {
			return errors.Join(ctx.Err(), restoreErr)
		}
		return errors.Join(s.storageFault(err), restoreErr)
	}
	s.mu.Lock()
	s.config, s.lastErr = cfg, nil
	s.mu.Unlock()
	if listener != nil {
		s.serve(cfg, listener)
		listener = nil
	} else {
		s.Changed()
	}
	return nil
}

func (s *Service) Start(ctx context.Context) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	return s.start(ctx)
}

func (s *Service) start(ctx context.Context) error {
	s.mu.Lock()
	if s.server != nil {
		if s.fault.Load() {
			s.mu.Unlock()
			return errcode.New("messageMcpStorageIsUnavailableNewOperationsAreBlocked")
		}
		s.mu.Unlock()
		return nil
	}
	cfg := s.config
	s.mu.Unlock()
	s.serveWG.Wait()
	address, err := s.listenAddress(ctx, cfg)
	var listener net.Listener
	if err == nil {
		listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", address)
	}
	if err != nil {
		s.mu.Lock()
		s.lastErr = err
		s.mu.Unlock()
		s.Changed()
		return err
	}
	s.serve(cfg, listener)
	return nil
}

func (s *Service) listenAddress(ctx context.Context, cfg Config) (string, error) {
	if err := s.ctx.Err(); err != nil {
		return "", err
	}
	host := CanonicalLoopbackHost(cfg.Host)
	if host == "" {
		return "", errcode.New("messageMcpCurrentlyOnlySupportsListeningOnALocalLoopbackAddress")
	}
	if host != "localhost" {
		return net.JoinHostPort(host, strconv.Itoa(cfg.Port)), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err == nil && len(ips) == 0 {
		err = errors.New("MCP host has no address")
	}
	for _, ip := range ips {
		if !ip.Unmap().IsLoopback() {
			err = errcode.New("messageMcpCurrentlyOnlySupportsListeningOnALocalLoopbackAddress")
			break
		}
	}
	if err != nil {
		return "", err
	}
	return net.JoinHostPort(ips[0].Unmap().String(), strconv.Itoa(cfg.Port)), nil
}

func CanonicalLoopbackHost(host string) string {
	if unbracketed, ok := strings.CutPrefix(host, "["); ok {
		var closed bool
		host, closed = strings.CutSuffix(unbracketed, "]")
		if !closed {
			return ""
		}
	}
	if strings.EqualFold(host, "localhost") {
		return "localhost"
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Unmap().IsLoopback() {
		return ip.Unmap().String()
	}
	return ""
}

// Bound waits for workers even if the host didn't supply a deadline.
const inFlightDrainTimeout = 5 * time.Second

func (s *Service) serve(cfg Config, listener net.Listener) {
	serverCtx, serverCancel := context.WithCancel(s.ctx)
	srv := &runningServer{
		Server:  s.newServer(serverCtx, cfg, s.Protocol()),
		address: listener.Addr().String(),
		cancel:  serverCancel,
	}
	s.mu.Lock()
	s.server, s.started, s.lastErr = srv, time.Now(), nil
	s.fault.Store(false)
	s.accepting.Store(true)
	s.mu.Unlock()
	s.serveWG.Go(func() {
		defer serverCancel()
		err := srv.Serve(listener)
		if err != nil {
			s.mu.Lock()
			s.lastErr = err
			s.accepting.Store(false)
			if s.server == srv {
				s.server = nil
			}
			s.mu.Unlock()
			s.cancelKey("")
			s.Changed()
		}
	})
	s.Changed()
}

func (s *Service) Stop(ctx context.Context) error {
	return s.stopWith(ctx, nil)
}

func (s *Service) stopWith(ctx context.Context, beforeDrain func()) error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	return s.stop(ctx, beforeDrain)
}

// Close waits for all workers before the application closes storage.
func (s *Service) Close() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.accepting.Store(false)
	s.mu.Lock()
	s.closing = true
	srv := s.server
	s.server = nil
	s.mu.Unlock()
	if srv != nil {
		srv.cancel()
	}
	s.cancelKey("")
	var err error
	if srv != nil {
		err = srv.Close()
	}
	s.serveWG.Wait()
	s.requests.Wait()
	s.operations.Wait()
	return err
}

func (s *Service) stop(ctx context.Context, beforeDrain func()) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.accepting.Store(false)
	s.mu.Lock()
	srv := s.server
	s.server = nil
	s.mu.Unlock()
	if srv != nil {
		srv.cancel()
	}
	s.cancelKey("")
	if srv == nil {
		if beforeDrain != nil {
			beforeDrain()
		}
		s.serveWG.Wait()
		return s.drainInFlight(ctx)
	}
	err := s.Backend.Quiesce(ctx, "", true)
	if beforeDrain != nil {
		beforeDrain()
	}
	err = errors.Join(err, srv.Shutdown(ctx))
	s.serveWG.Wait()
	err = errors.Join(err, s.drainInFlight(ctx))
	s.Changed()
	return err
}

func (s *Service) drainInFlight(ctx context.Context) error {
	drainCtx, cancel := context.WithTimeout(ctx, inFlightDrainTimeout)
	defer cancel()
	return s.waitInFlight(drainCtx)
}
