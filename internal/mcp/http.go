package mcp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/infra/store"
)

func (s *Service) Configure(ctx context.Context, cfg Config) error {
	return s.configureWith(ctx, cfg, nil)
}

func (s *Service) configureWith(ctx context.Context, cfg Config, beforeDrain func()) (result error) {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if cfg.Host == "" || cfg.Port < 1 || cfg.Port > 65535 || cfg.RetentionDays < 1 || cfg.RetentionDays > 3650 {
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
		if previousServer == nil || previousServer.Addr != address {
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
	host := canonicalLoopbackHost(cfg.Host)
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

func canonicalLoopbackHost(host string) string {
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

// mcpGracefulShutdownTimeout bounds how long Service.stop waits for active HTTP
// connections to return to idle before escalating to http.Server.Close.
// mcpInFlightDrainTimeout bounds waiting for already-entered handlers to unwind
// after srv.Close even when the caller context has no deadline (e.g. UI toggle).
var (
	mcpGracefulShutdownTimeout = 2 * time.Second
	mcpInFlightDrainTimeout    = 5 * time.Second
)

func (s *Service) serve(cfg Config, listener net.Listener) {
	serverCtx, serverCancel := context.WithCancel(s.ctx)
	srv := &http.Server{Addr: listener.Addr().String(), Handler: s.Handler(cfg), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 130 * time.Second, WriteTimeout: maxExecTimeout + 15*time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 * 1024,
		BaseContext: func(net.Listener) context.Context { return serverCtx }}
	srv.RegisterOnShutdown(serverCancel)
	s.mu.Lock()
	s.server, s.serverCancel, s.started, s.lastErr = srv, serverCancel, time.Now(), nil
	s.fault.Store(false)
	s.accepting.Store(true)
	s.mu.Unlock()
	s.serveWG.Go(func() {
		defer serverCancel()
		err := srv.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.mu.Lock()
			s.lastErr = err
			s.accepting.Store(false)
			if s.server == srv {
				s.server = nil
				s.serverCancel = nil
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

// Close is the final application shutdown path; it does not dispatch work to
// a window whose event loop may already have stopped.
func (s *Service) Close() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.accepting.Store(false)
	s.mu.Lock()
	s.closing = true
	srv := s.server
	serverCancel := s.serverCancel
	s.server = nil
	s.serverCancel = nil
	s.mu.Unlock()
	if serverCancel != nil {
		serverCancel()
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
	serverCancel := s.serverCancel
	s.server = nil
	s.serverCancel = nil
	s.mu.Unlock()
	if serverCancel != nil {
		serverCancel()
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
	grace := mcpGracefulShutdownTimeout
	if grace <= 0 {
		grace = 2 * time.Second
	}
	shutdownCtx, cancel := context.WithTimeout(ctx, grace)
	shutdownErr := srv.Shutdown(shutdownCtx)
	cancel()
	if shutdownErr != nil {
		closeErr := srv.Close()
		if ctx.Err() != nil {
			err = errors.Join(err, shutdownErr, closeErr)
		} else if closeErr != nil {
			err = errors.Join(err, closeErr)
		} else if !errors.Is(shutdownErr, context.DeadlineExceeded) {
			err = errors.Join(err, shutdownErr)
		}
	}
	s.serveWG.Wait()
	err = errors.Join(err, s.drainInFlight(ctx))
	s.Changed()
	return err
}

func (s *Service) drainInFlight(ctx context.Context) error {
	timeout := mcpInFlightDrainTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	drainCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.waitInFlight(drainCtx)
}

// Handler authenticates every HTTP request. Sessions and client-supplied names
// are never credentials; each request gets a server with its current tool view.
func (s *Service) Handler(cfg Config) http.Handler {
	type principal struct{}
	allowedHosts := []string{canonicalLoopbackHost(cfg.Host), "127.0.0.1", "::1", "localhost"}
	transport := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		key := r.Context().Value(principal{}).(store.MCPKey)
		return s.protocolServer(key, r.Context())
	}, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, DisableLocalhostProtection: true,
		// Synchronous work follows its HTTP request. Accepted transfers are
		// detached by the desktop queue before returning their task identity.
		PropagateRequestCancellation: true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.beginRequest() {
			http.Error(w, "MCP stopped", http.StatusServiceUnavailable)
			return
		}
		defer s.endRequest()
		if err := s.Backend.Available(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		host, port, err := net.SplitHostPort(r.Host)
		host = canonicalLoopbackHost(host)
		if err != nil || host == "" || port != strconv.Itoa(cfg.Port) || !slices.Contains(allowedHosts, host) || r.URL.RawQuery != "" {
			http.Error(w, "Invalid MCP request target", http.StatusForbidden)
			return
		}
		origins := r.Header.Values("Origin")
		if len(origins) > 1 {
			http.Error(w, "Invalid MCP origin", http.StatusForbidden)
			return
		}
		if len(origins) == 1 && origins[0] != "" {
			u, err := url.Parse(origins[0])
			if err != nil || u.Scheme != "http" || !strings.EqualFold(u.Host, r.Host) || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
				http.Error(w, "Invalid MCP origin", http.StatusForbidden)
				return
			}
		}
		releaseAuth, ok := s.acquireAuthSlot()
		if !ok {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Too many concurrent authentication requests", http.StatusTooManyRequests)
			return
		}
		token := r.Header.Get("Authorization")
		secret := ""
		hasBearer := strings.HasPrefix(token, "Bearer ") && len(r.Header.Values("Authorization")) == 1
		if hasBearer {
			secret = strings.TrimPrefix(token, "Bearer ")
		}
		// Keep valid authenticated keys working even while unauthenticated or
		// revoked callers are being rate-limited.
		if s.authLimiter().limited() && !(hasBearer && s.matchesCachedActiveKey(secret)) {
			releaseAuth()
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Too many failed authentication attempts", http.StatusTooManyRequests)
			return
		}
		var key store.MCPKey
		if hasBearer {
			key, err = s.Authenticate(r.Context(), secret)
		} else {
			err = failErr("authentication_failed", errcode.New("messageMissingAccessKey"))
		}
		if err != nil {
			if r.Context().Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				releaseAuth()
				return
			}
			if errorCode(err) == "audit_unavailable" {
				releaseAuth()
				http.Error(w, "MCP storage unavailable", http.StatusServiceUnavailable)
				return
			}
			s.authLimiter().penalize()
			op := store.MCPOperation{ID: rand.Text(), Action: "authentication", Status: "authentication_failed",
				KeyID: key.ID, KeyName: key.Name, StartedAt: time.Now().UTC(), FinishedAt: time.Now().UTC(), ErrorCode: "authentication_failed"}
			if op.KeyName == "" {
				op.KeyName = errcode.Key("messageUnknownClient").String()
			}
			auditCtx, auditCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
			defer auditCancel()
			payload := store.MCPAuditPayload{
				Request:  json.RawMessage(`{"body_omitted":"Authentication failed; authentication request body omitted"}`),
				Response: json.RawMessage(`{"http_status":401,"data":{"error":{"code":"authentication_failed","message":"Authentication failed"}}}`),
			}
			if auditErr := s.Store.MCPBeginWithPayload(auditCtx, op, payload); auditErr != nil {
				releaseAuth()
				http.Error(w, "MCP storage unavailable", http.StatusServiceUnavailable)
				return
			}
			releaseAuth()
			w.Header().Set("WWW-Authenticate", `Bearer realm="Burrow MCP"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			s.Changed()
			return
		}
		releaseAuth()
		releaseHTTP, ok := s.acquireHTTPSlot()
		if !ok {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "Too many concurrent MCP requests", http.StatusTooManyRequests)
			return
		}
		defer releaseHTTP()
		r.Body = http.MaxBytesReader(w, r.Body, 2*MaxText)
		s.auditHTTP(w, r.WithContext(context.WithValue(r.Context(), principal{}, key)), key, transport)
	})
}

func (s *Service) protocolServer(key store.MCPKey, requestContext context.Context) *mcp.Server {
	// Stateless requests create an ephemeral per-request server and never push
	// tool list changes; disable listChanged so SEP-2575 clients do not open
	// long-lived subscriptions/listen SSE streams.
	server := mcp.NewServer(&mcp.Implementation{Name: "Burrow", Version: s.version}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{
			Tools: &mcp.ToolCapabilities{ListChanged: false},
		},
	})
	read, write, exec := false, false, false
	for _, g := range key.Grants {
		read, write, exec = read || g.Read, write || g.Write, exec || g.Exec
	}
	allowed := func(name string) bool {
		return !(name == "ssh_exec" && !exec || slices.Contains([]string{"files_list", "files_stat", "files_read", "files_download"}, name) && !read || slices.Contains([]string{"files_write", "files_upload"}, name) && !write)
	}
	handle := func(ctx context.Context, name string, arguments json.RawMessage) (*mcp.CallToolResult, error) {
		// Legacy stateless MCP sessions do not inherit a dropped POST's
		// cancellation. A synchronous Burrow operation still belongs to that
		// HTTP call; Enqueue explicitly detaches an accepted background task.
		ctx, cancel := context.WithCancel(ctx)
		stopHTTP := context.AfterFunc(requestContext, cancel)
		defer stopHTTP()
		defer cancel()
		if requestContext.Err() != nil {
			cancel()
		}
		result, err := s.Call(ctx, key.ID, name, arguments)
		if err != nil {
			detail := map[string]any{"code": errorCode(err), "message": err.Error()}
			var failure *Failure
			if errors.As(err, &failure) && len(failure.Hits) > 0 {
				detail["hits"], detail["hint"] = agentHits(failure), errcode.Key("mcpInterceptionHint").String()
			}
			result["error"] = detail
		}
		data, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			return nil, fmt.Errorf("encode MCP result: %w", marshalErr)
		}
		return &mcp.CallToolResult{IsError: err != nil, Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}, StructuredContent: result}, nil
	}
	for _, name := range []string{"connections_list", "ssh_exec", "files_list", "files_stat", "files_read", "files_write", "files_upload", "files_download", "tasks_list", "tasks_get", "tasks_cancel"} {
		if !allowed(name) {
			continue
		}
		toolName := name
		server.AddTool(&mcp.Tool{Name: name, Description: toolDescription(name), InputSchema: toolSchema(name)}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return handle(ctx, toolName, req.Params.Arguments)
		})
	}
	// Keep all SDK discovery variants consistent by registering only visible
	// tools, while routing direct calls to hidden/unknown tools through audit.
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				params := req.(*mcp.CallToolRequest).Params
				if toolDescription(params.Name) == "" || !allowed(params.Name) {
					return handle(ctx, params.Name, params.Arguments)
				}
			}
			return next(ctx, method, req)
		}
	})
	return server
}

// Policies guard against mistakes rather than isolate the agent, so the hit
// explains what to change; the hint keeps that from reading as a puzzle to
// rewrite around.

func agentHits(failure *Failure) []map[string]any {
	hits := make([]map[string]any, 0, len(failure.Hits))
	for i, h := range failure.Hits {
		hit := map[string]any{"policy_id": h.PolicyID, "policy_name": h.Name, "policy_version": h.Version,
			"category": h.Category, "rule": h.Rule, "action": h.Action}
		if i < len(failure.Matches) {
			m := failure.Matches[i]
			hit["matched"] = m.Text
			if m.Context != "" && m.Context != m.Text {
				hit["context"] = m.Context
			}
			if m.Via != "" {
				hit["via"] = m.Via
			}
			if m.Fallback != "" {
				hit["fallback"] = m.Fallback
			}
		}
		hits = append(hits, hit)
	}
	return hits
}

func toolDescription(name string) string {
	return map[string]string{
		"connections_list": "List connections authorized to this key, with stable IDs; never returns credentials. Equivalent SSH/SFTP profiles are shown once. Use files_read, files_write and ssh_exec flags to choose operations: SSH connections can provide SFTP file tools. Explicit protocol filters retain original profile IDs. SSH connections include os (linux, darwin, windows or other), os_name and arch once known, and shell for Windows.",
		"ssh_exec":         "Run one non-PTY command in the remote user's default shell (check connections_list os and, on Windows, shell). stdout, stderr and exit_code are separate; cancellation never reruns the command.",
		"files_list":       "List one remote directory with bounded pagination; symlinks are not traversed.",
		"files_stat":       "Read remote entry metadata without following symlinks.",
		"files_read":       "Read a bounded UTF-8 text range from a remote regular file.",
		"files_write":      "Atomically create or replace one UTF-8 text file. mode must be create or replace.",
		"files_upload":     "Queue an upload from an authorized absolute local path; returns a recoverable task ID.",
		"files_download":   "Queue a download into an authorized absolute local directory; returns a recoverable task ID.",
		"tasks_list":       "List only this key's persistent background tasks.",
		"tasks_get":        "Read one task owned by this key.",
		"tasks_cancel":     "Request cancellation of one owned task; remote effects already committed are preserved.",
	}[name]
}

func toolSchema(name string) map[string]any {
	props := map[string]any{}
	required := []string{}
	add := func(key, kind string, mandatory bool) {
		props[key] = map[string]any{"type": kind}
		if mandatory {
			required = append(required, key)
		}
	}
	if name == "connections_list" || name == "files_list" || name == "tasks_list" {
		add("offset", "integer", false)
		add("limit", "integer", false)
	}
	if name == "connections_list" {
		add("protocol", "string", false)
	} else if name == "tasks_list" {
		add("state", "string", false)
	} else if strings.HasPrefix(name, "tasks_") {
		add("task_id", "integer", true)
	} else {
		add("connection_id", "string", true)
		if name == "ssh_exec" {
			add("command", "string", true)
			props["timeout_seconds"] = map[string]any{
				"type": "integer",
				"description": fmt.Sprintf("Execution timeout in seconds; default %d, maximum %d. Zero uses the default.",
					int(defaultExecTimeout/time.Second), int(maxExecTimeout/time.Second)),
			}
		} else {
			add("path", "string", true)
		}
		if name == "files_read" {
			props["offset"] = map[string]any{
				"type": "integer", "minimum": 0,
				"description": "Byte offset at a UTF-8 character boundary. Defaults to the start of the file.",
			}
			props["length"] = map[string]any{
				"type": "integer", "minimum": 0, "maximum": MaxText,
				"description": "Maximum bytes to return, rounded down to whole UTF-8 characters. Zero uses the default of 65536 bytes.",
			}
		}
		if name == "files_write" {
			add("text", "string", true)
			add("mode", "string", true)
		}
		if name == "files_upload" || name == "files_download" {
			add("local_path", "string", true)
			add("conflict", "string", true)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}
