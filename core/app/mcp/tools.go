package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

const (
	DefaultExecTimeout = 5 * time.Minute
	MaxExecTimeout     = 30 * time.Minute
)

type Input struct {
	ConnectionID string `json:"connection_id"`
	Path         string `json:"path"`
	LocalPath    string `json:"local_path"`
	Command      string `json:"command"`
	Timeout      int    `json:"timeout_seconds"`
	Text         string `json:"text"`
	Mode         string `json:"mode"`
	Conflict     string `json:"conflict"`
	Protocol     string `json:"protocol"`
	State        string `json:"state"`
	Offset       int64  `json:"offset"`
	Limit        int    `json:"limit"`
	Length       int    `json:"length"`
	TaskID       int    `json:"task_id"`
}

// Argument describes the input shared by strict validation and protocol discovery.
type Argument struct {
	Name, Type string
	Required   bool
}

type operationSpec struct {
	name, permission string
	arguments        []Argument
}

var operations = []operationSpec{
	{"connections_list", "", []Argument{{"offset", "integer", false}, {"limit", "integer", false}, {"protocol", "string", false}}},
	{"ssh_exec", "exec", []Argument{{"connection_id", "string", true}, {"command", "string", true}, {"timeout_seconds", "integer", false}}},
	{"files_list", "read", []Argument{{"offset", "integer", false}, {"limit", "integer", false}, {"connection_id", "string", true}, {"path", "string", true}}},
	{"files_stat", "read", []Argument{{"connection_id", "string", true}, {"path", "string", true}}},
	{"files_read", "read", []Argument{{"connection_id", "string", true}, {"path", "string", true}, {"offset", "integer", false}, {"length", "integer", false}}},
	{"files_write", "write", []Argument{{"connection_id", "string", true}, {"path", "string", true}, {"text", "string", true}, {"mode", "string", true}}},
	{"files_upload", "write", []Argument{{"connection_id", "string", true}, {"path", "string", true}, {"local_path", "string", true}, {"conflict", "string", true}}},
	{"files_download", "read", []Argument{{"connection_id", "string", true}, {"path", "string", true}, {"local_path", "string", true}, {"conflict", "string", true}}},
	{"tasks_list", "", []Argument{{"offset", "integer", false}, {"limit", "integer", false}, {"state", "string", false}}},
	{"tasks_get", "", []Argument{{"task_id", "integer", true}}},
	{"tasks_cancel", "", []Argument{{"task_id", "integer", true}}},
}

func operation(name string) *operationSpec {
	for i := range operations {
		if operations[i].name == name {
			return &operations[i]
		}
	}
	return nil
}

func Arguments(name string) []Argument {
	if spec := operation(name); spec != nil {
		return slices.Clone(spec.arguments)
	}
	return nil
}

func (r *Request) Tools() []string {
	allowed := map[string]bool{"": true}
	for _, grant := range r.caller.key.Grants {
		allowed["read"] = allowed["read"] || grant.Read
		allowed["write"] = allowed["write"] || grant.Write
		allowed["exec"] = allowed["exec"] || grant.Exec
	}
	names := make([]string, 0, len(operations))
	for _, spec := range operations {
		if allowed[spec.permission] {
			names = append(names, spec.name)
		}
	}
	return names
}

func decodeInput(name string, raw json.RawMessage) (Input, error) {
	var in Input
	spec := operation(name)
	if spec == nil {
		return in, failErr("unknown_tool", errcode.New("messageUnsupportedTool"))
	}
	if len(raw) == 0 && !slices.ContainsFunc(spec.arguments, func(arg Argument) bool { return arg.Required }) {
		raw = json.RawMessage("{}")
	}
	var object map[string]json.RawMessage
	if !utf8.Valid(raw) {
		return in, failErr("invalid_argument", errcode.New("messageToolArgumentsMustBeAJsonObject"))
	}
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return in, failErr("invalid_argument", errcode.New("messageToolArgumentsMustBeAJsonObject"))
	}
	for key := range object {
		if !slices.ContainsFunc(spec.arguments, func(arg Argument) bool { return arg.Name == key }) {
			return in, failErr("invalid_argument", errcode.New("messageUnsupportedToolArgument"))
		}
	}
	for _, arg := range spec.arguments {
		if value, ok := object[arg.Name]; arg.Required && (!ok || string(value) == "null") {
			return in, failErr("invalid_argument", errcode.New("messageMissingRequiredToolArgument"))
		}
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, failErr("invalid_argument", errcode.New("messageIncorrectToolArgumentType"))
	}
	if in.Timeout < 0 || in.Timeout > int(MaxExecTimeout/time.Second) || in.Offset < 0 ||
		name != "files_read" && in.Offset > 1000000 || in.Limit < 0 || in.Limit > 1000 ||
		in.Length < 0 || in.Length > MaxText {
		return in, failErr("invalid_argument", errcode.New("messageArgumentsExceedServerLimits"))
	}
	if in.Limit == 0 {
		in.Limit = 100
	}
	if in.Timeout == 0 {
		in.Timeout = int(DefaultExecTimeout / time.Second)
	}
	if in.Length == 0 {
		in.Length = 65536
	}
	if len(in.Path) > 4096 || len(in.LocalPath) > 4096 || len(in.Command) > 65536 || len(in.Text) > MaxText || strings.ContainsRune(in.Command, 0) || strings.ContainsRune(in.Path, 0) {
		return in, failErr("invalid_argument", errcode.New("messageTheCommandPathOrTextExceedsLimitsOrContainsInvalidCharacters"))
	}
	if name == "ssh_exec" && strings.TrimSpace(in.Command) == "" {
		return in, failErr("invalid_argument", errcode.New("messageCommandCannotBeEmpty"))
	}
	if strings.HasPrefix(name, "files_") {
		if !path.IsAbs(in.Path) || in.Path == "" {
			return in, failErr("invalid_argument", errcode.New("messageRemotePathMustBeAbsolute"))
		}
		if strings.ContainsRune(in.Path, '\\') || hasDotPathSegment(in.Path) {
			return in, failErr("invalid_argument", errcode.New("messageTheCommandPathOrTextExceedsLimitsOrContainsInvalidCharacters"))
		}
		in.Path = path.Clean(in.Path)
	}
	if name == "files_write" && in.Mode != "create" && in.Mode != "replace" {
		return in, failErr("invalid_argument", errcode.New("messageWriteModeMustBeCreateOrReplace"))
	}
	if name == "files_upload" || name == "files_download" {
		if !slices.Contains([]string{"error", "overwrite", "skip", "rename"}, in.Conflict) {
			return in, failErr("invalid_argument", errcode.New("messageSpecifyAnErrorOverwriteSkipOrRenameConflictPolicy"))
		}
	}
	return in, nil
}

func hasDotPathSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func isTaskTool(name string) bool {
	return name == "tasks_list" || name == "tasks_get" || name == "tasks_cancel"
}

func capability(name string) string {
	if spec := operation(name); spec != nil && spec.permission != "" {
		return spec.permission
	}
	return "read"
}

// Call uses the identity and audit record established for this request.
// The stored key is reloaded before dispatch to enforce any intervening changes.
func (r *Request) Call(parent context.Context, name string, raw json.RawMessage) (out map[string]any, callErr error) {
	s, keyID, inbound := r.caller.service, r.caller.key.ID, r.audit
	out = make(map[string]any)
	if !s.beginOperation() {
		return out, failErr("service_stopped", errcode.New("messageMcpServiceStopped"))
	}
	defer s.endOperation()
	slotHeld := false
	select {
	case s.slots <- struct{}{}:
		slotHeld = true
		defer func() {
			if slotHeld {
				<-s.slots
			}
		}()
	default:
		busy := store.MCPOperation{ID: rand.Text(), KeyID: keyID, Action: name, Status: "failed", ErrorCode: "busy", StartedAt: time.Now().UTC(), FinishedAt: time.Now().UTC()}
		if inbound != nil {
			inbound.managed.Store(true)
			busy.ID, busy.KeyName = inbound.op.ID, inbound.op.KeyName
		}
		auditCtx, auditCancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer auditCancel()
		var err error
		if inbound != nil {
			err = s.Store.MCPFinish(auditCtx, busy)
		} else {
			err = s.Store.MCPBegin(auditCtx, busy, nil)
		}
		if err != nil {
			return out, s.storageFault(err)
		}
		s.Changed()
		out["operation_id"] = busy.ID
		return out, failErr("busy", errcode.New("messageTheMaximumNumberOfConcurrentMcpCallsHasBeenReached"))
	}
	op := store.MCPOperation{ID: rand.Text(), KeyID: keyID, Action: name, Status: "running", StartedAt: time.Now().UTC(), Timeline: []store.MCPEvent{{Stage: "accepted", At: time.Now().UTC()}}}
	if inbound != nil {
		op = inbound.op
	}
	out["operation_id"] = op.ID
	callTimeout := 2 * time.Minute
	if name == "ssh_exec" {
		callTimeout = MaxExecTimeout
	}
	ctx, cancel := context.WithTimeout(parent, callTimeout)
	ctx = WithOperation(ctx, op.ID, 0)
	defer cancel()
	s.mu.Lock()
	s.active[op.ID] = activeOperation{keyID: keyID, cancel: cancel}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.active, op.ID)
		s.mu.Unlock()
	}()
	key, err := s.Store.MCPKey(ctx, keyID)
	if err != nil {
		return out, err
	}
	op.KeyName = key.Name
	if key.State == "active" && s.fault.Load() {
		if operation(name) == nil {
			return out, failErr("unknown_tool", errcode.New("messageUnsupportedTool"))
		}
		if isTaskTool(name) {
			return s.recoveryTool(ctx, key, name, raw, op, out)
		}
	}
	auditCtx, auditCancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer auditCancel()
	if inbound == nil {
		err = s.Store.MCPBegin(auditCtx, op, nil)
	}
	if err != nil {
		if key.State == "active" && isTaskTool(name) {
			s.storageFault(err)
			return s.recoveryTool(ctx, key, name, raw, op, out)
		}
		return out, s.storageFault(err)
	}
	if inbound != nil {
		inbound.managed.Store(true)
	} else {
		s.Changed()
	}
	background := false
	// observed is set once the call's connection is authorized and announced.
	var observed *Activity
	var exitCode *int
	// The view shows no more of the caller's own key than the audit keeps.
	redact := func(text string) string {
		if inbound == nil {
			return text
		}
		return string(redactAuditKey([]byte(text), inbound.secret))
	}
	finished := func(status, detail string) {
		if observed == nil {
			return
		}
		done := *observed
		done.Phase, done.At, done.Status, done.ExitCode, done.Error = ActivityFinished, time.Now(), status, exitCode, redact(detail)
		s.Observe(done)
	}
	defer func() {
		if r := recover(); r != nil {
			// Record panics as failed before propagating so audit history never
			// marks an aborted call as completed.
			callErr = fmt.Errorf("internal error: %v", r)
			background = false
			defer panic(r)
		}
		if background {
			finished("queued", "")
			s.Changed()
			return
		}
		op.Status, op.FinishedAt = "completed", time.Now().UTC()
		if callErr != nil {
			op.Status, op.ErrorCode, op.Error = "failed", ErrorCode(callErr), callErr.Error()
			var failure *Failure
			if errors.As(callErr, &failure) {
				op.ErrorCode = failure.Code
				op.Hits = mergePolicyHits(op.Hits, failure.Hits)
				if failure.Code == "intercepted" || failure.Code == "permission_denied" {
					op.Status = failure.Code
				}
			}
			if errors.Is(callErr, context.Canceled) {
				op.Status, op.ErrorCode = "cancelled", "cancelled"
			} else if errors.Is(callErr, context.DeadlineExceeded) {
				op.Status, op.ErrorCode = "timed_out", "timed_out"
			}
		}
		out["status"] = op.Status
		finished(op.Status, op.Error)
		finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer finishCancel()
		saved, readErr := s.Store.MCPOperation(finishCtx, op.ID)
		if readErr != nil {
			callErr = errors.Join(callErr, s.storageFault(readErr))
			return
		}
		op.Hits = mergePolicyHits(saved.Hits, op.Hits)
		op.Timeline = append(saved.Timeline, store.MCPEvent{Stage: op.Status, At: op.FinishedAt, Detail: op.Error})
		if inbound != nil {
			op.Error = string(redactAuditKey([]byte(op.Error), inbound.secret))
			for i := range op.Timeline {
				op.Timeline[i].Detail = string(redactAuditKey([]byte(op.Timeline[i].Detail), inbound.secret))
			}
		}
		if err := s.Store.MCPFinish(finishCtx, op); err != nil {
			callErr = errors.Join(callErr, s.storageFault(err))
		}
		s.Changed()
	}()
	if key.State != "active" || s.fault.Load() {
		return out, failErr("permission_denied", errcode.New("messageTheAccessKeyIsInvalidOrMcpStorageIsUnavailable"))
	}
	if !s.Accepting() && !isTaskTool(name) {
		return out, failErr("service_stopped", errcode.New("messageMcpServiceStopped"))
	}
	in, err := decodeInput(name, raw)
	if err != nil {
		return out, err
	}
	op.ConnectionID = in.ConnectionID
	// Body text and command output never enter the audit database.
	requestSummary := map[string]any{"command": in.Command, "path": in.Path,
		"local_path": in.LocalPath, "mode": in.Mode, "conflict": in.Conflict,
		"offset": in.Offset, "length": in.Length, "text_bytes": len(in.Text), "task_id": in.TaskID, "state": in.State}
	op.Request, err = json.Marshal(requestSummary)
	if err != nil {
		return out, err
	}
	if inbound != nil {
		op.Request = redactAuditKey(op.Request, inbound.secret)
	}
	s.mu.Lock()
	active := s.active[op.ID]
	active.connectionID, active.capability, active.command = in.ConnectionID, capability(name), in.Command
	s.active[op.ID] = active
	s.mu.Unlock()
	if name == "connections_list" {
		connections, err := s.Backend.Connections(ctx)
		if err != nil {
			return out, err
		}
		visible := visibleConnections(key, connections, in.Protocol)
		from := int(min(in.Offset, int64(len(visible))))
		out["connections"], out["total"] = visible[from:min(from+in.Limit, len(visible))], len(visible)
		return out, nil
	}
	if isTaskTool(name) {
		return s.taskTool(ctx, key.ID, name, in, out)
	}
	key, connection, err := s.Authorize(ctx, key.ID, in.ConnectionID, capability(name))
	if err != nil {
		return out, err
	}
	op.ConnectionID = connection.ID
	if s.Observe != nil {
		observed = &Activity{OperationID: op.ID, KeyID: key.ID, KeyName: key.Name, Connection: connection.ConnectionInfo, Tool: name}
		started := *observed
		started.Phase, started.At = ActivityStarted, op.StartedAt
		started.Command, started.Path, started.LocalPath = redact(in.Command), redact(in.Path), redact(in.LocalPath)
		s.Observe(started)
	}
	policies, err := s.loadPolicies(ctx)
	if err != nil {
		return out, err
	}
	versions := make(map[string]int)
	category := "files"
	if name == "ssh_exec" {
		category = "ssh"
	}
	for _, p := range policies {
		if applies(p, key.ID, connection.ID, category, connection.DisplayID()) {
			versions[p.ID] = p.Version
		}
	}
	requestSummary["accepted_policy_versions"] = versions
	op.Request, err = json.Marshal(requestSummary)
	if err != nil {
		return out, err
	}
	if inbound != nil {
		op.Request = redactAuditKey(op.Request, inbound.secret)
	}
	s.mu.Lock()
	active = s.active[op.ID]
	active.connectionID = connection.ID
	active.identity = connection.Identity
	s.active[op.ID] = active
	s.mu.Unlock()
	op.Target, err = json.Marshal(connection)
	if err != nil {
		return out, err
	}
	op.Timeline = append(op.Timeline, store.MCPEvent{Stage: "validated", At: time.Now().UTC()})
	// Persist the validated target and request before opening any channel.
	if err := s.Store.MCPFinish(ctx, op); err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, s.storageFault(err)
	}
	if name == "ssh_exec" {
		if connection.Protocol != "ssh" {
			return out, failErr("invalid_argument", errcode.New("messageThisConnectionDoesNotSupportSshCommands"))
		}
		approver := s.CommandApprover
		var decision policyDecision
		analysis, err := s.checkCommand(ctx, key.ID, connection.ID, in.Command, approver != nil, &decision)
		op.Hits = decision.allHits
		if err != nil && (!requiresApproval(err) || approver == nil) {
			return out, err
		}
		if decision.effect == "ask" {
			if err := s.writePolicyAudit(ctx, func(ctx context.Context) error {
				return s.Store.MCPAddPolicyHits(ctx, op.ID, decision.allHits)
			}); err != nil {
				return out, err
			}
		}
		execCtx, execCancel := context.WithTimeout(ctx, time.Duration(in.Timeout)*time.Second)
		defer execCancel()
		if approver != nil {
			if decision.effect == "ask" {
				s.mu.Lock()
				active.approvals = decision.hits
				s.active[op.ID] = active
				s.mu.Unlock()
			}
			req := CommandApprovalRequest{
				ApprovalDetails: ApprovalDetails{Tool: name},
				OperationID:     op.ID,
				KeyID:           key.ID,
				KeyName:         key.Name,
				Connection:      connection.ConnectionInfo,
				Command:         in.Command,
				Uncertain:       analysis.Uncertain,
			}
			if err := s.awaitApproval(execCtx, req, decision, approver, &slotHeld); err != nil {
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(execCtx.Err(), context.DeadlineExceeded) {
					out["timed_out"] = true
				}
				return out, err
			}
			// Re-verify authorization, endpoint identity, and command policy after
			// potentially long approval waits.
			_, current, err := s.Authorize(execCtx, key.ID, connection.ID, "exec")
			if err != nil {
				return out, err
			}
			if current.ID != connection.ID || current.Identity != connection.Identity || current.Protocol != "ssh" {
				return out, failErr("permission_denied", errcode.New("messageTheConnectionIsUnauthorizedPermissionsAreInsufficientOrTheEndpointIdentityHasChanged"))
			}
			connection = current
			var currentDecision policyDecision
			_, err = s.checkCommand(execCtx, key.ID, connection.ID, in.Command, false, &currentDecision)
			op.Hits = mergePolicyHits(op.Hits, currentDecision.allHits)
			if err := decision.revalidate(currentDecision, err); err != nil {
				return out, err
			}
		}
		var observe func(bool, []byte)
		if observed != nil {
			chunk := *observed
			chunk.Phase = ActivityOutput
			observe = func(stderr bool, data []byte) {
				event := chunk
				event.Stderr, event.Data, event.At = stderr, bytes.Clone(data), time.Now()
				s.Observe(event)
			}
		}
		result, err := s.Backend.Exec(execCtx, connection, in.Command, observe)
		exitCode = result.ExitCode
		out["stdout"], out["stderr"], out["exit_code"], out["truncated"] = string(result.Stdout), string(result.Stderr), result.ExitCode, result.Truncated
		out["stdout_lossy_utf8"], out["stderr_lossy_utf8"] = !utf8.Valid(result.Stdout), !utf8.Valid(result.Stderr)
		out["timed_out"], out["cancelled"] = errors.Is(execCtx.Err(), context.DeadlineExceeded), errors.Is(ctx.Err(), context.Canceled)
		var stdoutBytes, stderrBytes *int
		if result.ExitCode != nil || result.Stdout != nil || result.Stderr != nil {
			stdout, stderr := len(result.Stdout), len(result.Stderr)
			stdoutBytes, stderrBytes = &stdout, &stderr
		}
		out["output_complete"] = result.ExitCode != nil && !result.Truncated && execCtx.Err() == nil
		var encodeErr error
		op.Result, encodeErr = json.Marshal(map[string]any{"stdout_bytes": stdoutBytes, "stderr_bytes": stderrBytes, "exit_code": result.ExitCode, "truncated": result.Truncated, "output_complete": out["output_complete"]})
		if encodeErr != nil {
			return out, errors.Join(err, encodeErr)
		}
		if result.Truncated {
			return out, failErr("output_limit", errcode.New("messageCommandOutputExceededTheServerLimitAndWasTruncated"))
		}
		return out, err
	}
	cleanPath := path.Clean(in.Path)
	scope := &fileApprovalScope{
		details:  ApprovalDetails{Tool: name, RemotePath: cleanPath, Text: in.Text},
		identity: connection.Identity, slotHeld: &slotHeld,
	}
	ctx = context.WithValue(ctx, fileApprovalKey{}, scope)
	if name == "files_upload" || name == "files_download" {
		download := name == "files_download"
		localPath, err := AuthorizeLocal(key, in.LocalPath, download)
		if err != nil {
			return out, err
		}
		scope.details.LocalPath = localPath
		scope.details.Conflict = in.Conflict
		task, err := s.Backend.Enqueue(ctx, TransferRequest{Operation: op, Connection: connection, Key: key,
			RemotePath: cleanPath, LocalPath: localPath, Download: download, Conflict: in.Conflict})
		if err != nil {
			return out, err
		}
		out["task_id"], out["status"] = task.ID, task.State
		background = true
		return out, nil
	}
	if name == "files_write" {
		action := "create"
		if in.Mode == "replace" {
			action = "write"
		}
		err := s.Backend.WriteText(ctx, connection, cleanPath, in.Text, in.Mode,
			func(checkCtx context.Context, client fileclient.Client, target string) error {
				_, current, err := s.Authorize(checkCtx, key.ID, connection.ID, "write")
				if err != nil {
					return err
				}
				if current.ID != connection.ID || current.Identity != connection.Identity {
					return failErr("permission_denied", errcode.New("messageTheConnectionIsUnauthorizedPermissionsAreInsufficientOrTheEndpointIdentityHasChanged"))
				}
				return s.CheckFileForConnection(checkCtx, key.ID, current, "remote", target, action, client, connection.DisplayID())
			})
		out["requested_bytes"] = len(in.Text)
		out["commit_status"] = "unknown"
		committedBytes := int64(0)
		if err == nil {
			out["commit_status"], out["bytes"] = "committed", len(in.Text)
			committedBytes = int64(len(in.Text))
		}
		op.Result, callErr = json.Marshal(map[string]any{"requested_bytes": len(in.Text), "commit_status": out["commit_status"]})
		if callErr != nil {
			return out, errors.Join(err, callErr)
		}
		if fileErr := s.FileEvent(context.WithoutCancel(ctx), op.ID, cleanPath, "remote", "write", err, committedBytes); fileErr != nil {
			return out, errors.Join(err, fileErr)
		}
		return out, err
	}
	client, err := s.Backend.OpenFiles(ctx, connection)
	if err != nil {
		return out, err
	}
	defer func() { callErr = errors.Join(callErr, client.Close()) }()
	action := "browse"
	if name == "files_read" {
		action = "read"
	}
	// files_stat inspects link metadata without following the leaf symlink.
	if err := s.checkFileWithClient(ctx, key.ID, connection, "remote", cleanPath, action, client, name == "files_stat", connection.DisplayID()); err != nil {
		return out, err
	}
	entry, err := client.Stat(ctx, cleanPath)
	if err != nil {
		return out, err
	}
	if entry.Symlink && name != "files_stat" {
		return out, failErr("path_unverifiable", errcode.New("messageFileToolsDoNotFollowSymbolicLinks"))
	}
	observedBytes := int64(0)
	switch name {
	case "files_stat":
		out["entry"] = entry
	case "files_list":
		entries, err := client.ReadDir(ctx, cleanPath)
		if err != nil {
			return out, err
		}
		slices.SortFunc(entries, func(a, b fileclient.Entry) int { return strings.Compare(a.Name, b.Name) })
		from := int(min(in.Offset, int64(len(entries))))
		out["entries"], out["total"], out["has_more"] = entries[from:min(from+in.Limit, len(entries))], len(entries), from+in.Limit < len(entries)
	case "files_read":
		if entry.Directory || entry.ModeKnown && !entry.Mode.IsRegular() {
			return out, failErr("invalid_argument", errcode.New("messageOnlyRegularTextFilesCanBeRead"))
		}
		reader, err := client.OpenRead(ctx, cleanPath, in.Offset)
		if err != nil {
			return out, err
		}
		readLimit := int64(in.Length) + utf8.UTFMax - 1
		data, readErr := io.ReadAll(io.LimitReader(reader, readLimit))
		if err := errors.Join(readErr, reader.Close()); err != nil {
			return out, err
		}
		capped := int64(len(data)) == readLimit
		data, truncated, err := textWindow(data, in.Length)
		if err != nil {
			return out, err
		}
		// Permissions and rules may have tightened during a slow read. Do not
		// deliver already-buffered content after that access has been removed.
		_, current, err := s.Authorize(ctx, key.ID, connection.ID, "read")
		if err != nil {
			return out, err
		}
		if current.ID != connection.ID || current.Identity != connection.Identity {
			return out, failErr("permission_denied", errcode.New("messageTheConnectionIsUnauthorizedPermissionsAreInsufficientOrTheEndpointIdentityHasChanged"))
		}
		var reopened fileclient.Client
		defer func() {
			if reopened != nil {
				callErr = errors.Join(callErr, reopened.Close())
			}
		}()
		canonical := func(name string) (string, error) {
			// FTP closes its control connection when a bounded read stops before EOF.
			if (connection.Protocol == "ftp" || connection.Protocol == "ftps") && capped && reopened == nil {
				select {
				case <-client.Done():
					var err error
					reopened, err = s.Backend.OpenFiles(ctx, current)
					if err != nil {
						return "", err
					}
				default:
				}
			}
			if reopened != nil {
				return canonicalRemote(ctx, reopened, name)
			}
			return canonicalRemote(ctx, client, name)
		}
		if err := s.checkFile(ctx, key.ID, current, "remote", cleanPath, "read", canonical, canonical, connection.DisplayID()); err != nil {
			return out, err
		}
		more := in.Offset < entry.Size && int64(len(data)) < entry.Size-in.Offset
		out["text"], out["offset"], out["bytes"], out["truncated"] = string(data), in.Offset, len(data), truncated || more
		observedBytes = int64(len(data))
	default:
		return out, failErr("unknown_tool", errcode.New("messageUnsupportedTool"))
	}
	op.Result, err = json.Marshal(map[string]any{"bytes": observedBytes, "offset": in.Offset, "truncated": out["truncated"], "total": out["total"]})
	if err != nil {
		return out, err
	}
	return out, s.FileEvent(context.WithoutCancel(ctx), op.ID, cleanPath, "remote", action, nil, observedBytes)
}

func textWindow(data []byte, length int) ([]byte, bool, error) {
	truncated := len(data) > length
	if truncated {
		end := length
		for end > 0 && !utf8.RuneStart(data[end]) {
			end--
		}
		if end < length {
			r, size := utf8.DecodeRune(data[end:])
			if r == utf8.RuneError && size == 1 || end+size <= length {
				return nil, false, failErr("invalid_argument", errcode.New("messageTheRequestedRangeIsNotValidUtfText"))
			}
			if end == 0 {
				return nil, false, failErr("invalid_argument", errcode.New("messageReadLengthTooSmallForUtf8"))
			}
		}
		data = data[:end]
	}
	if !utf8.Valid(data) {
		return nil, false, failErr("invalid_argument", errcode.New("messageTheRequestedRangeIsNotValidUtfText"))
	}
	return data, truncated, nil
}

func (s *Service) FileEvent(ctx context.Context, operationID, name, side, action string, result error, size int64) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	event := store.MCPFileEvent{OperationID: operationID, Path: name, Side: side, Action: action, Bytes: size, At: time.Now().UTC(), Status: "completed"}
	if result != nil {
		event.Status, event.Error = "failed", result.Error()
		var failure *Failure
		if errors.As(result, &failure) && failure.Code == "intercepted" {
			event.Status = "intercepted"
		}
	}
	if err := s.Store.MCPAddFile(ctx, event); err != nil {
		return s.storageFault(err)
	}
	return nil
}

func (s *Service) taskTool(ctx context.Context, keyID, name string, in Input, out map[string]any) (map[string]any, error) {
	if name == "tasks_list" {
		tasks, total, err := s.Store.MCPTasksPage(ctx, keyID, in.State, in.Limit, int(in.Offset))
		if err != nil {
			return out, err
		}
		out["tasks"], out["total"] = tasks, total
		return out, nil
	}
	task, err := s.Store.MCPTask(ctx, in.TaskID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return out, failErr("permission_denied", errcode.New("messageTheTaskDoesNotExistOrDoesNotBelongToThisKey"))
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, s.storageFault(err)
	}
	if task.KeyID != keyID {
		return out, failErr("permission_denied", errcode.New("messageTheTaskDoesNotExistOrDoesNotBelongToThisKey"))
	}
	if name == "tasks_cancel" {
		if err := s.Backend.ControlTask(ctx, task.ID, "cancel"); err != nil {
			return out, err
		}
		out["cancel_requested"] = true
		task, err = s.Store.MCPTask(ctx, in.TaskID)
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			return out, s.storageFault(err)
		}
	}
	out["task"] = task
	return out, nil
}

func (s *Service) recoveryTool(ctx context.Context, key store.MCPKey, name string, raw json.RawMessage, op store.MCPOperation, out map[string]any) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	in, err := decodeInput(name, raw)
	if err != nil {
		return out, err
	}
	out["audit_persisted"] = false
	out["audit_warning"] = errcode.Key("messageAuditStorageFailedThisQueryOrCancellationCouldNotBePersisted").String()
	return s.taskTool(ctx, key.ID, name, in, out)
}
