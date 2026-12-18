package conn

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

var (
	// ErrCanceled reports user-cancelled authentication or host-key trust.
	ErrCanceled = errcode.New("messageSshConnectionCancelled")
	// ErrSecretNotFound signals that an optional credential is absent in
	// SecretProvider so authentication may fall back to Prompter.
	ErrSecretNotFound = errors.New("secret not found")
	// ErrServiceClosed reports operations attempted after Service.CloseAll.
	ErrServiceClosed = errors.New("connection service is closed")
	// ErrGroupNotFound reports operations referencing an unknown group ID.
	ErrGroupNotFound = errors.New("connection group not found")
	// ErrForwardNotFound reports operations referencing an unknown forward rule ID.
	ErrForwardNotFound = errors.New("port forward rule not found")
	// ErrHostKeyStoreRequired reports dialing SSH without a HostKeyStore.
	ErrHostKeyStoreRequired = errors.New("SSH host key store is required")
)

// HostKeyChangedError reports a mismatched host key against known_hosts.
type HostKeyChangedError struct {
	Old     string
	Current string
}

func (e *HostKeyChangedError) Error() string {
	return errcode.Concat(
		"",
		errcode.Key("messageHostKeyChangedPreviousFingerprint"),
		errcode.RawText(e.Old),
		errcode.Key("messageNewFingerprint"),
		errcode.RawText(e.Current),
	).String()
}

// AuthPromptKind classifies an interactive authentication prompt.
type AuthPromptKind string

const (
	AuthPromptDesktopPassword     AuthPromptKind = "desktop_password"
	AuthPromptSSHPassword         AuthPromptKind = "ssh_password"
	AuthPromptSSHPassphrase       AuthPromptKind = "ssh_passphrase"
	AuthPromptKeyboardInteractive AuthPromptKind = "keyboard_interactive"
	AuthPromptFTPPassword         AuthPromptKind = "ftp_password"
	AuthPromptSOCKS5Password      AuthPromptKind = "socks5_password"
)

// AuthPromptRequest is a pure-value Ch3 prompt payload for credentials or
// keyboard-interactive challenges.
type AuthPromptRequest struct {
	Kind        AuthPromptKind
	Scope       Scope
	ProfileID   string
	Address     string
	Title       errcode.Text
	Detail      errcode.Text
	Instruction string
	Question    string
	Echo        bool
}

// AuthPromptReply carries the user's answer to an AuthPromptRequest.
type AuthPromptReply struct {
	Accepted bool
	Secret   string
}

// HostKeyPromptRequest is a pure-value Ch3 prompt payload for verifying a
// first-seen SSH server host key fingerprint.
type HostKeyPromptRequest struct {
	Certificate        bool
	CanSaveCertificate bool
	CertificateDraft   bool
	Scope              Scope
	ProfileID          string
	Hostname           string
	Fingerprint        string
	KeyType            string
	Title              errcode.Text
}

// HostKeyDecision carries the user's trust decision for a host key prompt.
type HostKeyDecision struct {
	Trusted         bool
	SaveCertificate bool
}

// Prompter is the Ch3 bidirectional interactive contract used by Service when
// authentication or unknown host-key trust requires user input.
//
// Implementations must honor ctx.Done() promptly and release any pending UI or
// FFI prompt state without leaking goroutines or dangling modals.
type Prompter interface {
	PromptAuth(ctx context.Context, req AuthPromptRequest) (AuthPromptReply, error)
	PromptHostKey(ctx context.Context, req HostKeyPromptRequest) (HostKeyDecision, error)
}

// PendingPrompt represents one active Ch3 prompt managed by PromptQueue.
type PendingPrompt struct {
	ID      string
	Auth    *AuthPromptRequest
	HostKey *HostKeyPromptRequest

	respondAuth    func(AuthPromptReply) bool
	respondHostKey func(HostKeyDecision) bool
	cancel         func() bool
}

// RespondAuth completes an authentication prompt exactly once. It returns false
// if the prompt was already answered or canceled.
func (p *PendingPrompt) RespondAuth(reply AuthPromptReply) bool {
	if p == nil || p.respondAuth == nil {
		return false
	}
	return p.respondAuth(reply)
}

// RespondHostKey completes a host-key prompt exactly once. It returns false if
// the prompt was already answered or canceled.
func (p *PendingPrompt) RespondHostKey(decision HostKeyDecision) bool {
	if p == nil || p.respondHostKey == nil {
		return false
	}
	return p.respondHostKey(decision)
}

// Cancel dismisses the prompt as declined exactly once.
func (p *PendingPrompt) Cancel() bool {
	if p == nil || p.cancel == nil {
		return false
	}
	return p.cancel()
}

type queuedPrompt struct {
	pub    *PendingPrompt
	cancel func()
}

// PromptQueue is a thread-safe Ch3 Prompter implementing strict bidirectional
// ctx + sync.Once cancellation. UI or FFI layers read Pending() snapshots and
// resolve prompts via RespondAuth/RespondHostKey/Cancel; caller context
// cancellation or CancelAll removes the prompt immediately without leaking
// goroutines or stale modals.
type PromptQueue struct {
	onChange func()

	mu      sync.Mutex
	closed  bool
	nextID  atomic.Uint64
	entries []*queuedPrompt
}

// NewPromptQueue creates a PromptQueue. onChange, if non-nil, is invoked
// outside the queue mutex whenever the pending prompt list changes.
func NewPromptQueue(onChange func()) *PromptQueue {
	return &PromptQueue{onChange: onChange}
}

func (q *PromptQueue) notify() {
	if q.onChange != nil {
		q.onChange()
	}
}

// Pending returns a snapshot of currently active prompts in FIFO order.
func (q *PromptQueue) Pending() []*PendingPrompt {
	q.mu.Lock()
	out := make([]*PendingPrompt, len(q.entries))
	for i, e := range q.entries {
		out[i] = e.pub
	}
	q.mu.Unlock()
	return out
}

// Len returns the number of currently pending prompts.
func (q *PromptQueue) Len() int {
	q.mu.Lock()
	n := len(q.entries)
	q.mu.Unlock()
	return n
}

// CancelAll permanently closes the queue. Use CancelPending for a reversible quit.
func (q *PromptQueue) CancelAll() {
	q.mu.Lock()
	q.closed = true
	entries := slices.Clone(q.entries)
	q.entries = nil
	q.mu.Unlock()
	for _, e := range entries {
		e.cancel()
	}
	if len(entries) > 0 {
		q.notify()
	}
}

// CancelPending dismisses all currently queued prompts without permanently
// closing the queue.
func (q *PromptQueue) CancelPending() {
	q.mu.Lock()
	entries := slices.Clone(q.entries)
	q.entries = nil
	q.mu.Unlock()
	for _, e := range entries {
		e.cancel()
	}
	if len(entries) > 0 {
		q.notify()
	}
}

func (q *PromptQueue) remove(target *queuedPrompt) bool {
	q.mu.Lock()
	idx := slices.Index(q.entries, target)
	if idx < 0 {
		q.mu.Unlock()
		return false
	}
	q.entries = slices.Delete(q.entries, idx, idx+1)
	q.mu.Unlock()
	return true
}

func (q *PromptQueue) PromptAuth(ctx context.Context, req AuthPromptRequest) (AuthPromptReply, error) {
	if err := ctx.Err(); err != nil {
		return AuthPromptReply{}, err
	}
	type outcome struct {
		reply AuthPromptReply
		err   error
	}
	ch := make(chan outcome, 1)
	var once sync.Once
	var entry *queuedPrompt

	finish := func(out outcome) bool {
		won := false
		removed := false
		once.Do(func() {
			won = true
			if !out.reply.Accepted {
				out.reply.Secret = ""
			}
			if entry != nil {
				removed = q.remove(entry)
			}
			ch <- out
		})
		if removed {
			q.notify()
		}
		return won
	}

	reqCopy := req
	id := "prompt-" + strconv.FormatUint(q.nextID.Add(1), 10)
	pub := &PendingPrompt{
		ID:   id,
		Auth: &reqCopy,
		respondAuth: func(reply AuthPromptReply) bool {
			return finish(outcome{reply: reply})
		},
		cancel: func() bool {
			return finish(outcome{reply: AuthPromptReply{Accepted: false}})
		},
	}
	entry = &queuedPrompt{
		pub: pub,
		cancel: func() {
			finish(outcome{err: ErrCanceled})
		},
	}

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return AuthPromptReply{}, ErrCanceled
	}
	if err := ctx.Err(); err != nil {
		q.mu.Unlock()
		return AuthPromptReply{}, err
	}
	q.entries = append(q.entries, entry)
	q.mu.Unlock()
	q.notify()

	stopCancel := context.AfterFunc(ctx, func() {
		finish(outcome{err: ctx.Err()})
	})
	defer stopCancel()

	select {
	case out := <-ch:
		return out.reply, out.err
	case <-ctx.Done():
		finish(outcome{err: ctx.Err()})
		out := <-ch
		return out.reply, out.err
	}
}

func (q *PromptQueue) PromptHostKey(ctx context.Context, req HostKeyPromptRequest) (HostKeyDecision, error) {
	if err := ctx.Err(); err != nil {
		return HostKeyDecision{}, err
	}
	type outcome struct {
		decision HostKeyDecision
		err      error
	}
	ch := make(chan outcome, 1)
	var once sync.Once
	var entry *queuedPrompt

	finish := func(out outcome) bool {
		won := false
		removed := false
		once.Do(func() {
			won = true
			if entry != nil {
				removed = q.remove(entry)
			}
			ch <- out
		})
		if removed {
			q.notify()
		}
		return won
	}

	reqCopy := req
	id := "prompt-" + strconv.FormatUint(q.nextID.Add(1), 10)
	pub := &PendingPrompt{
		ID:      id,
		HostKey: &reqCopy,
		respondHostKey: func(decision HostKeyDecision) bool {
			return finish(outcome{decision: decision})
		},
		cancel: func() bool {
			return finish(outcome{decision: HostKeyDecision{Trusted: false}})
		},
	}
	entry = &queuedPrompt{
		pub: pub,
		cancel: func() {
			finish(outcome{err: ErrCanceled})
		},
	}

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return HostKeyDecision{}, ErrCanceled
	}
	if err := ctx.Err(); err != nil {
		q.mu.Unlock()
		return HostKeyDecision{}, err
	}
	q.entries = append(q.entries, entry)
	q.mu.Unlock()
	q.notify()

	stopCancel := context.AfterFunc(ctx, func() {
		finish(outcome{err: ctx.Err()})
	})
	defer stopCancel()

	select {
	case out := <-ch:
		return out.decision, out.err
	case <-ctx.Done():
		finish(outcome{err: ctx.Err()})
		out := <-ch
		return out.decision, out.err
	}
}

// DesktopPassword uses the existing cancellable prompt queue without starting
// an SSH transport or adding a desktop credential to a connection pool.
func (s *Service) DesktopPassword(ctx context.Context, id, address string) (string, error) {
	reply, err := s.promptAuth(ctx, AuthPromptRequest{
		Kind: AuthPromptDesktopPassword, Scope: ScopeTerminal, ProfileID: id, Address: address,
		Title: errcode.Key("remoteEnterPassword"),
	})
	if err != nil {
		return "", err
	}
	if !reply.Accepted {
		return "", ErrCanceled
	}
	return reply.Secret, nil
}

// VerifyDesktopCertificate requires an explicit choice before calling save.
func (s *Service) VerifyDesktopCertificate(ctx context.Context, id, address, fingerprint string, draft bool, save func() error) error {
	decision, err := s.promptHostKey(ctx, HostKeyPromptRequest{Scope: ScopeTerminal, ProfileID: id, Hostname: address,
		KeyType: "X.509 · SHA-256", Fingerprint: fingerprint, Certificate: true, Title: errcode.Key("desktopCertificate"),
		CanSaveCertificate: save != nil, CertificateDraft: draft})
	if err != nil {
		return err
	}
	if !decision.Trusted || ctx.Err() != nil {
		return ErrCanceled
	}
	if decision.SaveCertificate {
		if save == nil {
			return ErrCanceled
		}
		return save()
	}
	return nil
}
