package agenttools

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
)

// ExecSSHInput holds arguments for one non-PTY SSH command execution.
type ExecSSHInput struct {
	ConnectionID   string
	Command        string
	TimeoutSeconds int
}

// ExecSSHOutput captures separated stdout/stderr, exit code, and completion flags.
type ExecSSHOutput struct {
	Stdout          string `json:"stdout"`
	Stderr          string `json:"stderr"`
	ExitCode        *int   `json:"exit_code"`
	Truncated       bool   `json:"truncated"`
	StdoutLossyUTF8 bool   `json:"stdout_lossy_utf8"`
	StderrLossyUTF8 bool   `json:"stderr_lossy_utf8"`
	TimedOut        bool   `json:"timed_out"`
	Cancelled       bool   `json:"cancelled"`
	OutputComplete  bool   `json:"output_complete"`
}

// ExecSSH runs one non-PTY command on an authorized SSH host under conn.ScopeAgent.
// If gate is non-nil, authorization and endpoint identity are re-verified after approval.
func (r *Runtime) ExecSSH(ctx context.Context, scope Scope, gate Gate, obs Observer, in ExecSSHInput) (ExecSSHOutput, error) {
	if strings.TrimSpace(in.Command) == "" {
		return ExecSSHOutput{}, fail("invalid_argument", errcode.New("messageCommandCannotBeEmpty"))
	}
	if len(in.Command) > MaxCommandBytes || strings.ContainsRune(in.Command, 0) {
		return ExecSSHOutput{}, fail("invalid_argument", errcode.New("messageTheCommandPathOrTextExceedsLimitsOrContainsInvalidCharacters"))
	}
	if in.TimeoutSeconds < 0 || in.TimeoutSeconds > int(MaxExecTimeout/time.Second) {
		return ExecSSHOutput{}, fail("invalid_argument", errcode.New("messageArgumentsExceedServerLimits"))
	}
	timeout := DefaultExecTimeout
	if in.TimeoutSeconds > 0 {
		timeout = time.Duration(in.TimeoutSeconds) * time.Second
	}

	c, err := r.Resolve(ctx, scope, in.ConnectionID, CapabilityExec)
	if err != nil {
		return ExecSSHOutput{}, err
	}
	if c.Protocol != "ssh" {
		return ExecSSHOutput{}, fail("invalid_argument", errcode.New("messageThisConnectionDoesNotSupportSshCommands"))
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if gate != nil {
		err = gate.Approve(execCtx, ActionRequest{
			Tool:       "ssh_exec",
			Capability: CapabilityExec,
			Connection: c,
			Command:    in.Command,
		})
		if err != nil {
			out := ExecSSHOutput{
				TimedOut:  errors.Is(err, context.DeadlineExceeded) || errors.Is(execCtx.Err(), context.DeadlineExceeded),
				Cancelled: errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled),
			}
			return out, err
		}
		// Re-verify authorization and endpoint identity after waiting for approval.
		current, err := r.Resolve(execCtx, scope, c.ID, CapabilityExec)
		if err != nil {
			return ExecSSHOutput{}, err
		}
		if current.ID != c.ID || current.Identity != c.Identity || current.Protocol != "ssh" {
			return ExecSSHOutput{}, fail("permission_denied", errcode.New("messageTheConnectionIsUnauthorizedPermissionsAreInsufficientOrTheEndpointIdentityHasChanged"))
		}
		c = current
	}

	rt, err := r.resolveRuntime(c)
	if err != nil {
		return ExecSSHOutput{}, err
	}

	var observe func(bool, []byte)
	if obs != nil {
		observe = obs.OnOutput
	}
	res, err := r.app.Conn().Exec(execCtx, conn.ScopeAgent, rt.sshEndpointSpec(), in.Command, observe)
	out := ExecSSHOutput{
		Stdout:          string(res.Stdout),
		Stderr:          string(res.Stderr),
		ExitCode:        res.ExitCode,
		Truncated:       res.Truncated,
		StdoutLossyUTF8: !utf8.Valid(res.Stdout),
		StderrLossyUTF8: !utf8.Valid(res.Stderr),
		TimedOut:        errors.Is(execCtx.Err(), context.DeadlineExceeded),
		Cancelled:       errors.Is(ctx.Err(), context.Canceled),
		OutputComplete:  res.ExitCode != nil && !res.Truncated && execCtx.Err() == nil,
	}
	if res.Truncated {
		return out, fail("output_limit", errcode.New("messageCommandOutputExceededTheServerLimitAndWasTruncated"))
	}
	return out, err
}
