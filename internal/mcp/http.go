// Package mcp adapts the MCP SDK and loopback HTTP transport to the application.
package mcp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	mcpapp "github.com/zeroy1024/Burrow/internal/app/mcp"
)

// NewServer gives the transport a request-scoped API, without controller or storage access.
func NewServer(ctx context.Context, cfg mcpapp.Config, api mcpapp.Protocol) mcpapp.Server {
	return &server{&http.Server{
		Handler:           handler(cfg, api),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 130 * time.Second,
		WriteTimeout: mcpapp.MaxExecTimeout + 15*time.Second,
		IdleTimeout:  30 * time.Second, MaxHeaderBytes: 16 * 1024,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}}
}

type server struct{ *http.Server }

func (s *server) Serve(listener net.Listener) error {
	err := s.Server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

var mcpGracefulShutdownTimeout = 2 * time.Second

// Shutdown bounds the wait for stalled clients before forcibly closing sockets.
func (s *server) Shutdown(ctx context.Context) error {
	grace := mcpGracefulShutdownTimeout
	if grace <= 0 {
		grace = 2 * time.Second
	}
	shutdownCtx, cancel := context.WithTimeout(ctx, grace)
	shutdownErr := s.Server.Shutdown(shutdownCtx)
	cancel()
	if shutdownErr != nil {
		closeErr := s.Close()
		if ctx.Err() != nil {
			return errors.Join(shutdownErr, closeErr)
		} else if closeErr != nil {
			return closeErr
		} else if !errors.Is(shutdownErr, context.DeadlineExceeded) {
			return shutdownErr
		}
	}
	return nil
}

type auditResponseWriter struct {
	http.ResponseWriter
	body        bytes.Buffer
	status      int
	bytes       int64
	truncated   bool
	writeFailed bool
}

func (w *auditResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *auditResponseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *auditResponseWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	w.bytes += int64(len(data))
	remaining := mcpapp.MaxAuditResponse - w.body.Len()
	if len(data) > remaining {
		w.truncated = true
	}
	w.body.Write(data[:min(len(data), remaining)])
	n, err := w.ResponseWriter.Write(data)
	w.writeFailed = w.writeFailed || err != nil
	return n, err
}

func (w *auditResponseWriter) Flush() {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if err := http.NewResponseController(w.ResponseWriter).Flush(); err != nil {
		w.writeFailed = true
	}
}

// The handler authenticates every HTTP request. Sessions and client-supplied names
// are never credentials; each request gets a server with its current tool view.
func handler(cfg mcpapp.Config, api mcpapp.Protocol) http.Handler {
	type principal struct{}
	allowedHosts := []string{mcpapp.CanonicalLoopbackHost(cfg.Host), "127.0.0.1", "::1", "localhost"}
	transport := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		request := r.Context().Value(principal{}).(*mcpapp.Request)
		return protocolServer(api.Version(), request, r.Context())
	}, &mcp.StreamableHTTPOptions{
		Stateless: true, JSONResponse: true, DisableLocalhostProtection: true,
		// Synchronous work follows its HTTP request. Accepted transfers are
		// detached by the desktop queue before returning their task identity.
		PropagateRequestCancellation: true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		end, err := api.Begin(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		defer end()
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		host, port, err := net.SplitHostPort(r.Host)
		host = mcpapp.CanonicalLoopbackHost(host)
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
		secret := ""
		if values := r.Header.Values("Authorization"); len(values) == 1 {
			if value, ok := strings.CutPrefix(values[0], "Bearer "); ok {
				secret = value
			}
		}
		caller, err := api.Authenticate(r.Context(), secret)
		if err != nil {
			switch err {
			case context.Canceled, context.DeadlineExceeded:
				return
			case mcpapp.ErrAuthBusy, mcpapp.ErrAuthLimited, mcpapp.ErrRequestsBusy:
				w.Header().Set("Retry-After", "1")
				http.Error(w, err.Error(), http.StatusTooManyRequests)
			case mcpapp.ErrUnauthorized:
				w.Header().Set("WWW-Authenticate", `Bearer realm="Burrow MCP"`)
				http.Error(w, err.Error(), http.StatusUnauthorized)
			default:
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
			}
			return
		}
		defer caller.Release()
		r.Body = http.MaxBytesReader(w, r.Body, 2*mcpapp.MaxText)
		raw, readErr := io.ReadAll(r.Body)
		readErr = errors.Join(readErr, r.Body.Close())
		var maxBytesErr *http.MaxBytesError
		if r.Context().Err() != nil && !errors.As(readErr, &maxBytesErr) {
			return
		}
		request, err := caller.BeginAudit(r.Context(), r.Method, raw, readErr != nil)
		if err != nil {
			status := http.StatusServiceUnavailable
			if errors.Is(err, mcpapp.ErrAuditEncoding) {
				status = http.StatusInternalServerError
			}
			http.Error(w, err.Error(), status)
			return
		}
		capture := &auditResponseWriter{ResponseWriter: w}
		switch {
		case readErr != nil:
			http.Error(capture, "MCP request body exceeds limit or could not be read", http.StatusRequestEntityTooLarge)
		case request.Batch():
			http.Error(capture, "JSON-RPC batch requests are not supported", http.StatusBadRequest)
		default:
			r.Body = io.NopCloser(bytes.NewReader(raw))
			transport.ServeHTTP(capture, r.WithContext(context.WithValue(r.Context(), principal{}, request)))
		}
		if capture.status == 0 {
			capture.status = http.StatusOK
		}
		request.FinishAudit(r.Context(), mcpapp.Response{
			Status: capture.status, StatusText: http.StatusText(capture.status),
			Body: capture.body.Bytes(), Bytes: capture.bytes,
			Truncated: capture.truncated, WriteFailed: capture.writeFailed,
			EventStream: strings.HasPrefix(capture.Header().Get("Content-Type"), "text/event-stream"),
		})
	})
}
