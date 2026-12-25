package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/app/agenttools"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

type toolArg struct {
	name     string
	typ      string
	required bool
}

type toolSpec struct {
	name       string
	permission string // "", "read", "write", "exec"
	desc       string
	args       []toolArg
}

var toolSpecs = []toolSpec{
	{
		name: "connections_list",
		desc: "List connections authorized to this key, with stable IDs; never returns credentials. Equivalent SSH/SFTP profiles are shown once. Use files_read, files_write and ssh_exec flags to choose operations. Supports keyword query and protocol filters.",
		args: []toolArg{
			{name: "query", typ: "string"},
			{name: "protocol", typ: "string"},
			{name: "offset", typ: "integer"},
			{name: "limit", typ: "integer"},
		},
	},
	{
		name:       "ssh_exec",
		permission: "exec",
		desc:       "Run one non-PTY command in the remote user's default shell (check connections_list os and, on Windows, shell). stdout, stderr and exit_code are separate; cancellation never reruns the command.",
		args: []toolArg{
			{name: "connection_id", typ: "string", required: true},
			{name: "command", typ: "string", required: true},
			{name: "timeout_seconds", typ: "integer"},
		},
	},
	{
		name:       "files_list",
		permission: "read",
		desc:       "List one remote directory with bounded pagination; symlinks are not traversed.",
		args: []toolArg{
			{name: "connection_id", typ: "string", required: true},
			{name: "path", typ: "string", required: true},
			{name: "offset", typ: "integer"},
			{name: "limit", typ: "integer"},
		},
	},
	{
		name:       "files_stat",
		permission: "read",
		desc:       "Read remote entry metadata without following symlinks.",
		args: []toolArg{
			{name: "connection_id", typ: "string", required: true},
			{name: "path", typ: "string", required: true},
		},
	},
	{
		name:       "files_read",
		permission: "read",
		desc:       "Read a bounded UTF-8 text range from a remote regular file.",
		args: []toolArg{
			{name: "connection_id", typ: "string", required: true},
			{name: "path", typ: "string", required: true},
			{name: "offset", typ: "integer"},
			{name: "length", typ: "integer"},
		},
	},
	{
		name:       "files_write",
		permission: "write",
		desc:       "Atomically create or replace one UTF-8 text file. mode must be create or replace.",
		args: []toolArg{
			{name: "connection_id", typ: "string", required: true},
			{name: "path", typ: "string", required: true},
			{name: "text", typ: "string", required: true},
			{name: "mode", typ: "string", required: true},
		},
	},
	{
		name:       "files_upload",
		permission: "write",
		desc:       "Synchronously upload one regular local file from an authorized absolute local directory to a remote target. conflict must be error, overwrite, skip, or rename.",
		args: []toolArg{
			{name: "connection_id", typ: "string", required: true},
			{name: "path", typ: "string", required: true},
			{name: "local_path", typ: "string", required: true},
			{name: "conflict", typ: "string", required: true},
		},
	},
	{
		name:       "files_download",
		permission: "read",
		desc:       "Synchronously download one regular remote file into an authorized absolute local directory. conflict must be error, overwrite, skip, or rename.",
		args: []toolArg{
			{name: "connection_id", typ: "string", required: true},
			{name: "path", typ: "string", required: true},
			{name: "local_path", typ: "string", required: true},
			{name: "conflict", typ: "string", required: true},
		},
	},
}

func findToolSpec(name string) *toolSpec {
	for i := range toolSpecs {
		if toolSpecs[i].name == name {
			return &toolSpecs[i]
		}
	}
	return nil
}

func visibleToolSpecs(key app.MCPKey) []toolSpec {
	allowed := map[string]bool{"": true}
	for _, g := range key.Grants {
		allowed["read"] = allowed["read"] || g.Read
		allowed["write"] = allowed["write"] || g.Write
		allowed["exec"] = allowed["exec"] || g.Exec
	}
	out := make([]toolSpec, 0, len(toolSpecs))
	for _, spec := range toolSpecs {
		if allowed[spec.permission] {
			out = append(out, spec)
		}
	}
	return out
}

func buildToolSchema(spec toolSpec) map[string]any {
	props := make(map[string]any, len(spec.args))
	required := []string{}
	for _, arg := range spec.args {
		field := map[string]any{"type": arg.typ}
		switch {
		case arg.name == "timeout_seconds":
			field["description"] = fmt.Sprintf("Execution timeout in seconds; default %d, maximum %d. Zero uses the default.",
				int(agenttools.DefaultExecTimeout/time.Second), int(agenttools.MaxExecTimeout/time.Second))
		case spec.name == "files_read" && arg.name == "offset":
			field["minimum"] = 0
			field["description"] = "Byte offset at a UTF-8 character boundary. Defaults to the start of the file."
		case spec.name == "files_read" && arg.name == "length":
			field["minimum"], field["maximum"] = 0, agenttools.MaxText
			field["description"] = "Maximum bytes to return, rounded down to whole UTF-8 characters. Zero uses the default of 65536 bytes."
		}
		props[arg.name] = field
		if arg.required {
			required = append(required, arg.name)
		}
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
	}
}

type rawToolArgs struct {
	ConnectionID string `json:"connection_id"`
	Path         string `json:"path"`
	LocalPath    string `json:"local_path"`
	Command      string `json:"command"`
	Timeout      int    `json:"timeout_seconds"`
	Text         string `json:"text"`
	Mode         string `json:"mode"`
	Conflict     string `json:"conflict"`
	Protocol     string `json:"protocol"`
	Query        string `json:"query"`
	Offset       int64  `json:"offset"`
	Limit        int    `json:"limit"`
	Length       int    `json:"length"`
}

func decodeToolArgs(name string, raw json.RawMessage) (rawToolArgs, error) {
	var in rawToolArgs
	spec := findToolSpec(name)
	if spec == nil {
		return in, &agenttools.Error{Code: "unknown_tool", Text: errcode.Key("messageUnsupportedTool")}
	}
	if len(raw) == 0 && !slices.ContainsFunc(spec.args, func(a toolArg) bool { return a.required }) {
		raw = json.RawMessage("{}")
	}
	if !utf8.Valid(raw) {
		return in, &agenttools.Error{Code: "invalid_argument", Text: errcode.Key("messageToolArgumentsMustBeAJsonObject")}
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return in, &agenttools.Error{Code: "invalid_argument", Text: errcode.Key("messageToolArgumentsMustBeAJsonObject")}
	}
	for k := range object {
		if !slices.ContainsFunc(spec.args, func(a toolArg) bool { return a.name == k }) {
			return in, &agenttools.Error{Code: "invalid_argument", Text: errcode.Key("messageUnsupportedToolArgument")}
		}
	}
	for _, a := range spec.args {
		if val, ok := object[a.name]; a.required && (!ok || string(val) == "null") {
			return in, &agenttools.Error{Code: "invalid_argument", Text: errcode.Key("messageMissingRequiredToolArgument")}
		}
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, &agenttools.Error{Code: "invalid_argument", Text: errcode.Key("messageIncorrectToolArgumentType")}
	}
	if in.Offset < 0 || (name != "files_read" && in.Offset > 1000000) {
		return in, &agenttools.Error{Code: "invalid_argument", Text: errcode.Key("messageArgumentsExceedServerLimits")}
	}
	return in, nil
}

type authPrincipal struct {
	key    app.MCPKey
	secret string
}

func (s *Service) newHTTPServer(cfg Config, actualPort int) *http.Server {
	return &http.Server{
		Handler:           s.httpHandler(cfg, actualPort),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       130 * time.Second,
		WriteTimeout:      agenttools.MaxExecTimeout + 15*time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 * 1024,
		BaseContext:       func(net.Listener) context.Context { return s.app.Context() },
	}
}

func (s *Service) httpHandler(cfg Config, actualPort int) http.Handler {
	type principalKey struct{}
	allowedHosts := []string{CanonicalLoopbackHost(cfg.Host), "127.0.0.1", "::1", "localhost"}
	portStr := strconv.Itoa(actualPort)

	transport := sdkmcp.NewStreamableHTTPHandler(func(r *http.Request) *sdkmcp.Server {
		principal := r.Context().Value(principalKey{}).(authPrincipal)
		return s.protocolServer(principal, r.Context())
	}, &sdkmcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		DisableLocalhostProtection:   true,
		PropagateRequestCancellation: true,
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.beginRequest() {
			http.Error(w, "MCP stopped", http.StatusServiceUnavailable)
			return
		}
		defer s.endRequest()

		if err := s.runtime.Available(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		host, port, err := net.SplitHostPort(r.Host)
		host = CanonicalLoopbackHost(host)
		if err != nil || host == "" || port != portStr || !slices.Contains(allowedHosts, host) || r.URL.RawQuery != "" {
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
			if err != nil || u.Scheme != "http" || !strings.EqualFold(u.Host, r.Host) || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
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
		key, err := s.authenticateCaller(r.Context(), secret)
		if err != nil {
			switch err {
			case context.Canceled, context.DeadlineExceeded:
				return
			case ErrAuthBusy, ErrAuthLimited, ErrRequestsBusy:
				w.Header().Set("Retry-After", "1")
				http.Error(w, err.Error(), http.StatusTooManyRequests)
			case ErrUnauthorized:
				w.Header().Set("WWW-Authenticate", `Bearer realm="Burrow MCP"`)
				http.Error(w, err.Error(), http.StatusUnauthorized)
			default:
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
			}
			return
		}
		releaseHTTP, ok := s.acquireHTTPSlot()
		if !ok {
			w.Header().Set("Retry-After", "1")
			http.Error(w, ErrRequestsBusy.Error(), http.StatusTooManyRequests)
			return
		}
		defer releaseHTTP()

		r.Body = http.MaxBytesReader(w, r.Body, 2*agenttools.MaxText)
		raw, readErr := io.ReadAll(r.Body)
		readErr = errors.Join(readErr, r.Body.Close())
		var maxBytesErr *http.MaxBytesError
		if r.Context().Err() != nil && !errors.As(readErr, &maxBytesErr) {
			return
		}
		if readErr != nil {
			http.Error(w, "MCP request body exceeds limit or could not be read", http.StatusRequestEntityTooLarge)
			return
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && trimmed[0] == '[' {
			http.Error(w, "JSON-RPC batch requests are not supported", http.StatusBadRequest)
			return
		}

		r.Body = io.NopCloser(bytes.NewReader(raw))
		ctx := context.WithValue(r.Context(), principalKey{}, authPrincipal{key: key, secret: secret})
		transport.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Service) protocolServer(principal authPrincipal, reqCtx context.Context) *sdkmcp.Server {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "Burrow", Version: s.version}, &sdkmcp.ServerOptions{
		Capabilities: &sdkmcp.ServerCapabilities{
			Tools: &sdkmcp.ToolCapabilities{ListChanged: false},
		},
	})

	visible := visibleToolSpecs(principal.key)
	visibleNames := make([]string, len(visible))
	for i, spec := range visible {
		visibleNames[i] = spec.name
	}

	dispatch := func(ctx context.Context, name string, rawArgs json.RawMessage) (*sdkmcp.CallToolResult, error) {
		ctx, cancel := context.WithCancel(ctx)
		stopHTTP := context.AfterFunc(reqCtx, cancel)
		defer stopHTTP()
		defer cancel()
		if reqCtx.Err() != nil {
			cancel()
		}
		result, err := s.callTool(ctx, principal, name, rawArgs)
		if err != nil {
			result["error"] = map[string]any{
				"code":    agenttools.ErrorCode(err),
				"message": redactSecret(err.Error(), principal.secret),
			}
		}
		data, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			return nil, fmt.Errorf("encode MCP result: %w", marshalErr)
		}
		return &sdkmcp.CallToolResult{
			IsError:           err != nil,
			Content:           []sdkmcp.Content{&sdkmcp.TextContent{Text: string(data)}},
			StructuredContent: result,
		}, nil
	}

	for _, spec := range visible {
		toolName := spec.name
		server.AddTool(&sdkmcp.Tool{
			Name:        spec.name,
			Description: spec.desc,
			InputSchema: buildToolSchema(spec),
		}, func(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
			return dispatch(ctx, toolName, req.Params.Arguments)
		})
	}

	// Route calls to hidden or unknown tools through callTool so they are logged and rejected consistently.
	server.AddReceivingMiddleware(func(next sdkmcp.MethodHandler) sdkmcp.MethodHandler {
		return func(ctx context.Context, method string, req sdkmcp.Request) (sdkmcp.Result, error) {
			if method == "tools/call" {
				params := req.(*sdkmcp.CallToolRequest).Params
				if !slices.Contains(visibleNames, params.Name) {
					return dispatch(ctx, params.Name, params.Arguments)
				}
			}
			return next(ctx, method, req)
		}
	})
	return server
}

func (s *Service) callTool(parent context.Context, principal authPrincipal, name string, raw json.RawMessage) (out map[string]any, callErr error) {
	out = make(map[string]any)
	if !s.beginOperation() {
		return out, &agenttools.Error{Code: "service_stopped", Text: errcode.Key("messageMcpServiceStopped")}
	}
	defer s.endOperation()

	select {
	case s.callSlots <- struct{}{}:
		defer func() { <-s.callSlots }()
	default:
		return out, &agenttools.Error{Code: "busy", Text: errcode.Key("messageTheMaximumNumberOfConcurrentMcpCallsHasBeenReached")}
	}

	opID := "op_" + rand.Text()
	out["operation_id"] = opID
	startedAt := time.Now().UTC()

	timeout := 2 * time.Minute
	switch name {
	case "ssh_exec":
		timeout = agenttools.MaxExecTimeout
	case "files_upload", "files_download":
		timeout = agenttools.DefaultTransferTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	// Reload key right before dispatch so revocations or permission edits take effect immediately.
	key, err := s.app.MCPKey(ctx, principal.key.ID)
	if err != nil {
		return out, err
	}
	if key.State != "active" {
		return out, &agenttools.Error{Code: "permission_denied", Text: errcode.Key("messageTheAccessKeyIsInvalidOrMcpStorageIsUnavailable")}
	}
	if !s.Accepting() {
		return out, &agenttools.Error{Code: "service_stopped", Text: errcode.Key("messageMcpServiceStopped")}
	}

	in, err := decodeToolArgs(name, raw)
	summary := redactSecret(summarizeToolArgs(name, in), principal.secret)

	op := Operation{
		ID:           opID,
		KeyID:        key.ID,
		KeyName:      key.Name,
		ConnectionID: in.ConnectionID,
		Action:       name,
		Summary:      summary,
		Status:       "running",
		StartedAt:    startedAt,
	}
	s.live.Start(opID, key.ID, key.Name, in.ConnectionID, "", name, summary, startedAt)
	beginCtx, beginCancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	_ = s.app.MCPBeginOperation(beginCtx, op)
	beginCancel()
	s.markDataDirty()

	defer func() {
		if r := recover(); r != nil {
			callErr = fmt.Errorf("internal error: %v", r)
			defer panic(r)
		}
		op.Status = "completed"
		op.FinishedAt = time.Now().UTC()
		if callErr != nil {
			op.ErrorCode = agenttools.ErrorCode(callErr)
			op.Error = redactSecret(callErr.Error(), principal.secret)
			switch op.ErrorCode {
			case "permission_denied", "approval_denied", "cancelled", "timed_out":
				op.Status = op.ErrorCode
			default:
				op.Status = "failed"
			}
		}
		out["status"] = op.Status
		s.live.Finish(opID, op.Status, op.Error, op.FinishedAt)
		finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		_ = s.app.MCPFinishOperation(finishCtx, op)
		finishCancel()
		s.markDataDirty()
	}()

	if err != nil {
		return out, err
	}

	scope := keyScope(key)
	if name == "connections_list" {
		res, err := s.runtime.ListConnections(ctx, scope, agenttools.ListConnectionsInput{
			Query:    in.Query,
			Protocol: in.Protocol,
			Offset:   int(in.Offset),
			Limit:    in.Limit,
		})
		if err != nil {
			return out, err
		}
		out["connections"] = res.Connections
		out["total"] = res.Total
		return out, nil
	}

	gate := agenttools.GateFunc(func(gctx context.Context, req agenttools.ActionRequest) error {
		op.ConnectionID = req.Connection.ID
		op.ConnectionName = req.Connection.Name
		s.live.Start(opID, key.ID, key.Name, req.Connection.ID, req.Connection.Name, name, summary, startedAt)

		// Reload key before evaluating approval mode to respect live edits.
		latestKey, err := s.app.MCPKey(gctx, key.ID)
		if err != nil {
			return err
		}
		if latestKey.State != "active" {
			return &agenttools.Error{Code: "permission_denied", Text: errcode.Key("messageTheAccessKeyIsInvalidOrMcpStorageIsUnavailable")}
		}
		mode := EffectiveApprovalMode(latestKey, req.Connection)
		if !NeedsApproval(mode, req.Capability) {
			return nil
		}
		s.live.SetStatus(opID, "waiting_user")
		err = s.approvals.Request(gctx, PendingApproval{
			OperationID: opID,
			KeyID:       latestKey.ID,
			KeyName:     latestKey.Name,
			Tool:        req.Tool,
			Capability:  req.Capability,
			Connection:  req.Connection,
			Command:     req.Command,
			RemotePath:  req.RemotePath,
			LocalPath:   req.LocalPath,
			Mode:        req.Mode,
		})
		if err == nil {
			s.live.SetStatus(opID, "running")
		}
		return err
	})

	switch name {
	case "ssh_exec":
		obs := agenttools.OutputFunc(func(_ bool, data []byte) {
			s.live.Append(opID, redactSecretBytes(data, principal.secret))
		})
		res, err := s.runtime.ExecSSH(ctx, scope, gate, obs, agenttools.ExecSSHInput{
			ConnectionID:   in.ConnectionID,
			Command:        in.Command,
			TimeoutSeconds: in.Timeout,
		})
		out["stdout"] = res.Stdout
		out["stderr"] = res.Stderr
		out["exit_code"] = res.ExitCode
		out["truncated"] = res.Truncated
		out["stdout_lossy_utf8"] = res.StdoutLossyUTF8
		out["stderr_lossy_utf8"] = res.StderrLossyUTF8
		out["timed_out"] = res.TimedOut
		out["cancelled"] = res.Cancelled
		out["output_complete"] = res.OutputComplete
		return out, err

	case "files_list":
		res, err := s.runtime.ListFiles(ctx, scope, gate, agenttools.ListFilesInput{
			ConnectionID: in.ConnectionID,
			Path:         in.Path,
			Offset:       int(in.Offset),
			Limit:        in.Limit,
		})
		if err != nil {
			return out, err
		}
		out["entries"] = res.Entries
		out["total"] = res.Total
		out["has_more"] = res.HasMore
		return out, nil

	case "files_stat":
		res, err := s.runtime.StatFile(ctx, scope, gate, agenttools.StatFileInput{
			ConnectionID: in.ConnectionID,
			Path:         in.Path,
		})
		if err != nil {
			return out, err
		}
		out["entry"] = res.Entry
		return out, nil

	case "files_read":
		res, err := s.runtime.ReadFile(ctx, scope, gate, agenttools.ReadFileInput{
			ConnectionID: in.ConnectionID,
			Path:         in.Path,
			Offset:       in.Offset,
			Length:       in.Length,
		})
		if err != nil {
			return out, err
		}
		out["text"] = res.Text
		out["offset"] = res.Offset
		out["bytes"] = res.Bytes
		out["truncated"] = res.Truncated
		return out, nil

	case "files_write":
		res, err := s.runtime.WriteFile(ctx, scope, gate, agenttools.WriteFileInput{
			ConnectionID: in.ConnectionID,
			Path:         in.Path,
			Text:         in.Text,
			Mode:         in.Mode,
		})
		out["requested_bytes"] = res.RequestedBytes
		out["commit_status"] = res.CommitStatus
		if err == nil {
			out["bytes"] = res.Bytes
		}
		return out, err

	case "files_upload":
		localPath, err := AuthorizeLocal(key.UploadDirs, in.LocalPath)
		if err != nil {
			return out, err
		}
		res, err := s.runtime.UploadFile(ctx, scope, gate, agenttools.TransferFileInput{
			ConnectionID: in.ConnectionID,
			RemotePath:   in.Path,
			LocalPath:    localPath,
			Conflict:     in.Conflict,
		})
		if err != nil {
			return out, err
		}
		out["local_path"] = res.LocalPath
		out["remote_path"] = res.RemotePath
		out["bytes"] = res.Bytes
		out["skipped"] = res.Skipped
		return out, nil

	case "files_download":
		localPath, err := AuthorizeLocal(key.DownloadDirs, in.LocalPath)
		if err != nil {
			return out, err
		}
		res, err := s.runtime.DownloadFile(ctx, scope, gate, agenttools.TransferFileInput{
			ConnectionID: in.ConnectionID,
			RemotePath:   in.Path,
			LocalPath:    localPath,
			Conflict:     in.Conflict,
		})
		if err != nil {
			return out, err
		}
		out["local_path"] = res.LocalPath
		out["remote_path"] = res.RemotePath
		out["bytes"] = res.Bytes
		out["skipped"] = res.Skipped
		return out, nil

	default:
		return out, &agenttools.Error{Code: "unknown_tool", Text: errcode.Key("messageUnsupportedTool")}
	}
}

func keyScope(key app.MCPKey) agenttools.StaticScope {
	grants := make(agenttools.StaticScope, len(key.Grants))
	for i, g := range key.Grants {
		grants[i] = agenttools.Grant{
			ConnectionID:   g.ConnectionID,
			EndpointDigest: g.EndpointDigest,
			Read:           g.Read,
			Write:          g.Write,
			Exec:           g.Exec,
		}
	}
	return grants
}

func summarizeToolArgs(name string, in rawToolArgs) string {
	switch name {
	case "ssh_exec":
		return clipSummary(in.Command)
	case "files_upload":
		return clipSummary(in.LocalPath + " -> " + in.Path)
	case "files_download":
		return clipSummary(in.Path + " -> " + in.LocalPath)
	case "files_list", "files_stat", "files_read", "files_write":
		return clipSummary(in.Path)
	case "connections_list":
		return clipSummary(in.Query)
	default:
		return ""
	}
}

func clipSummary(text string) string {
	const limit = 240
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

func redactSecret(text, secret string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, errcode.Key("messageAccessKeyHidden").String())
}

func redactSecretBytes(data []byte, secret string) []byte {
	if secret == "" {
		return data
	}
	return bytes.ReplaceAll(data, []byte(secret), []byte(errcode.Key("messageAccessKeyHidden").String()))
}
