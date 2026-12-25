// Package agenttools provides protocol-agnostic remote operation primitives
// shared by desktop MCP adapters and future built-in mobile/desktop agents.
// It strictly consumes Burrow's core services under conn.ScopeAgent without
// injecting any reverse hooks into core services.
package agenttools

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
)

const (
	MaxText            = 1024 * 1024
	DefaultReadLength  = 65536
	DefaultListLimit   = 100
	MaxListLimit       = 1000
	MaxPathBytes       = 4096
	MaxCommandBytes    = 65536
	DefaultExecTimeout = 5 * time.Minute
	MaxExecTimeout     = 30 * time.Minute
)

// Capability identifies one coarse permission class on a connection.
type Capability string

const (
	CapabilityRead  Capability = "read"
	CapabilityWrite Capability = "write"
	CapabilityExec  Capability = "exec"
)

// Error is a structured failure returned by agent tool primitives.
type Error struct {
	Code    string
	Message string
	Text    errcode.Text
	Err     error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if msg := e.Text.String(); msg != "" {
		return msg
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return e.Code
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Err != nil {
		return e.Err
	}
	return e.Text.Err
}

func fail(code string, err error) error {
	text := errcode.FromError(err)
	return &Error{Code: code, Message: text.String(), Text: text, Err: err}
}

// ErrorCode maps an error returned by Runtime methods to a stable machine code.
func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var toolErr *Error
	if errors.As(err, &toolErr) && toolErr.Code != "" {
		return toolErr.Code
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed_out"
	case errors.Is(err, fs.ErrExist):
		return "conflict"
	case errors.Is(err, fs.ErrNotExist):
		return "not_found"
	case errors.Is(err, fs.ErrPermission):
		return "permission_denied"
	default:
		return "operation_failed"
	}
}

// Connection is the credential-free snapshot of an authorized catalog endpoint.
type Connection struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	OS       string `json:"os,omitempty"`
	OSName   string `json:"os_name,omitempty"`
	Arch     string `json:"arch,omitempty"`
	Shell    string `json:"shell,omitempty"`

	// Identity is a stable digest covering the endpoint, gateway route, and
	// key fingerprint so external grants invalidate when the target changes.
	Identity string `json:"-"`
	// CanonicalID points an equivalent SFTP profile to its primary SSH profile.
	CanonicalID string `json:"-"`

	runtime *connectionRuntime
}

// DisplayID returns the canonical connection ID shown to agents.
func (c Connection) DisplayID() string {
	if c.CanonicalID != "" {
		return c.CanonicalID
	}
	return c.ID
}

// Supports reports whether the connection protocol supports cap.
func (c Connection) Supports(cap Capability) bool {
	switch cap {
	case CapabilityExec:
		return c.Protocol == "ssh"
	case CapabilityRead, CapabilityWrite:
		return c.Protocol == "ssh" || c.Protocol == "sftp" || c.Protocol == "ftp" || c.Protocol == "ftps"
	default:
		return false
	}
}

// Grant describes one connection authorization entry inside a Scope.
type Grant struct {
	ConnectionID string
	// EndpointDigest, when non-empty, must match Connection.Identity.
	EndpointDigest string
	Read           bool
	Write          bool
	Exec           bool
}

// Scope supplies the allowed connection grants for a caller (such as an MCP
// access key or an interactive mobile agent session).
type Scope interface {
	Grants() []Grant
}

// StaticScope is an in-memory Scope backed by a fixed grant slice.
type StaticScope []Grant

func (s StaticScope) Grants() []Grant { return s }

// ActionRequest describes an operation submitted to a Gate prior to execution.
type ActionRequest struct {
	Tool       string
	Capability Capability
	Connection Connection
	Command    string
	RemotePath string
	LocalPath  string
	Mode       string
}

// Gate approves, denies, or interactively confirms an operation before any
// remote transport work is executed.
type Gate interface {
	Approve(ctx context.Context, req ActionRequest) error
}

// GateFunc adapts a function to Gate.
type GateFunc func(ctx context.Context, req ActionRequest) error

func (f GateFunc) Approve(ctx context.Context, req ActionRequest) error {
	return f(ctx, req)
}

// Observer receives optional streaming output chunks during ssh_exec.
type Observer interface {
	OnOutput(stderr bool, data []byte)
}

// OutputFunc adapts a callback function to Observer.
type OutputFunc func(stderr bool, data []byte)

func (f OutputFunc) OnOutput(stderr bool, data []byte) {
	if f != nil {
		f(stderr, data)
	}
}

// Runtime executes shared agent tool primitives directly over *app.App.
type Runtime struct {
	app *app.App
}

// New creates a Runtime backed by an already-constructed *app.App.
func New(a *app.App) *Runtime {
	return &Runtime{app: a}
}

// Available reports whether the application is ready to serve agent tool calls.
func (r *Runtime) Available(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if r == nil || r.app == nil {
		return fail("unavailable", app.ErrNotBooted)
	}
	if err := r.app.Context().Err(); err != nil {
		return err
	}
	if !r.app.BusinessReady() {
		return fail("unavailable", errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain"))
	}
	return nil
}

// CloseConnections closes every live transport opened under conn.ScopeAgent
// without affecting interactive user terminals in conn.ScopeTerminal.
func (r *Runtime) CloseConnections() {
	if r != nil && r.app != nil && r.app.Conn() != nil {
		r.app.Conn().CloseScope(conn.ScopeAgent)
	}
}

// OpenFiles opens an SFTP/FTP client for an already-resolved connection under
// conn.ScopeAgent. Desktop adapters can reuse this for local/remote transfers.
func (r *Runtime) OpenFiles(ctx context.Context, c Connection) (fileclient.Client, error) {
	if err := r.Available(ctx); err != nil {
		return nil, err
	}
	rt, err := r.resolveRuntime(c)
	if err != nil {
		return nil, err
	}
	return r.app.Conn().OpenFiles(ctx, conn.ScopeAgent, rt.fileEndpointSpec())
}

type connectionRuntime struct {
	profileID    string
	groupID      string
	gatewayScope string
	endpoint     profile.Endpoint
	fileEndpoint profile.Endpoint
	route        []profile.GatewayHop
	digest       string
}

func (rt *connectionRuntime) sshEndpointSpec() conn.EndpointSpec {
	return conn.EndpointSpec{
		ProfileID:    rt.profileID,
		GroupID:      rt.groupID,
		Endpoint:     catalog.CloneEndpoint(rt.endpoint),
		Route:        cloneGatewayHops(rt.route),
		GatewayScope: rt.gatewayScope,
	}
}

func (rt *connectionRuntime) fileEndpointSpec() conn.EndpointSpec {
	return conn.EndpointSpec{
		ProfileID:    rt.profileID,
		GroupID:      rt.groupID,
		Endpoint:     catalog.CloneEndpoint(rt.fileEndpoint),
		Route:        cloneGatewayHops(rt.route),
		GatewayScope: rt.gatewayScope,
	}
}
