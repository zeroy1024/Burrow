// Package desktop holds input and display contracts shared by remote sessions.
package desktop

import (
	"strings"
	"sync"
	"unicode/utf8"
)

type Direction struct {
	Permitted *bool `json:"perm_allowed,omitempty"`
	Enabled   *bool `json:"enabled"`
	Limit     int   `json:"text_limit"`
}
type ClipboardPolicy struct {
	Copy  Direction `json:"copy"`
	Paste Direction `json:"paste"`
}

// Grants are the server's per-session allowances. A missing grant denies access.
type Grants struct {
	Copy      bool            `json:"enable_copy"`
	Paste     bool            `json:"enable_paste"`
	Clipboard ClipboardPolicy `json:"clipboard_policy"`
}

type State struct {
	Paused, Expired, Closed, Clipboard bool
	Epoch                              uint64
	ClipboardRevision                  uint64
}

func (s State) Active() bool { return !s.Paused && !s.Expired && !s.Closed }

// Policy starts with input enabled and clipboard disabled. Each restriction
// invalidates previously queued input, even across a rapid pause/resume.
type Policy struct {
	mu               sync.RWMutex
	state            State
	grants           Grants
	changed          func()
	sourceEpoch      uint64
	inputEpoch       uint64 // wire generation before clipboard-only changes
	clipboardChanged func()
}

func NewPolicy(changed func()) *Policy { return &Policy{state: State{Epoch: 1}, changed: changed} }
func (p *Policy) State() State {
	if p == nil {
		return State{Epoch: 1}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.state
}
func (p *Policy) change(update func()) {
	p.mu.Lock()
	if p.state.Closed {
		p.mu.Unlock()
		return
	}
	update()
	p.state.Epoch++
	p.inputEpoch = 0
	p.mu.Unlock()
	if p.changed != nil {
		p.changed()
	}
}
func (p *Policy) Pause(v bool)       { p.change(func() { p.state.Paused = v }) }
func (p *Policy) Expire(v bool)      { p.change(func() { p.state.Expired = v }) }
func (p *Policy) Close()             { p.change(func() { p.state.Closed = true }) }
func (p *Policy) SetGrants(g Grants) { p.change(func() { p.grants = g }) }
func (p *Policy) EnableClipboard(v bool) {
	p.change(func() {
		p.state.Clipboard = v
		p.state.ClipboardRevision++
	})
	if p.clipboardChanged != nil {
		p.clipboardChanged()
	}
}

// ApplyStreamClipboard invalidates in-flight clipboard transfers locally.
// Keyboard and pointer events remain valid until the server changes policy.
func (d *Display) ApplyStreamClipboard(p *Policy, enabled bool, revision uint64) {
	// Serialize with SetClipboardForEpoch so a new revision cannot expose
	// a previous transfer, even if off/on were coalesced by the host.
	d.mu.Lock()
	d.clipboard = ""
	p.mu.Lock()
	if p.state.Closed {
		p.mu.Unlock()
		d.mu.Unlock()
		return
	}
	if p.inputEpoch == 0 {
		p.inputEpoch = p.state.Epoch
	}
	p.state.Clipboard = enabled
	p.state.ClipboardRevision = revision
	p.state.Epoch++
	p.mu.Unlock()
	d.mu.Unlock()
	if p.changed != nil {
		p.changed()
	}
}

// Authorization is one atomic view of the remote grants. Clipboard opt-in
// belongs to the local pane and cannot be granted by an incoming snapshot.
type Authorization struct {
	State  State
	Grants Grants
}

func (p *Policy) Authorization() Authorization {
	p.mu.RLock()
	defer p.mu.RUnlock()
	state := p.state
	if p.inputEpoch != 0 {
		state.Epoch = p.inputEpoch
	}
	return Authorization{state, p.grants}
}

// NewMirror keeps a separate local generation so a permission update cannot
// undo a local clipboard choice or re-authorize input queued before a pause.
func NewMirror(changed, clipboardChanged func(), initial Authorization) *Policy {
	return &Policy{state: State{Epoch: 1, Paused: initial.State.Paused, Expired: initial.State.Expired, Closed: initial.State.Closed},
		sourceEpoch: initial.State.Epoch, grants: initial.Grants, changed: changed, clipboardChanged: clipboardChanged}
}

func (p *Policy) Apply(a Authorization) {
	p.mu.Lock()
	if a.State.Epoch <= p.sourceEpoch || p.state.Closed {
		p.mu.Unlock()
		return
	}
	p.sourceEpoch = a.State.Epoch
	p.grants = a.Grants
	p.state.Paused, p.state.Expired, p.state.Closed = a.State.Paused, a.State.Expired, a.State.Closed
	p.state.Epoch++
	p.mu.Unlock()
	if p.changed != nil {
		p.changed()
	}
}

// SourceEpoch returns zero for stale input. An in-process policy is its own authority.
func (p *Policy) SourceEpoch(local uint64) uint64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if local != p.state.Epoch || !p.state.Active() {
		return 0
	}
	if p.sourceEpoch != 0 {
		return p.sourceEpoch
	}
	return local
}

func (p *Policy) AllowsClipboard(paste bool, text string) bool {
	if p == nil {
		return true
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if !p.state.Active() || !p.state.Clipboard {
		return false
	}
	allowed, d := p.grants.Copy, p.grants.Clipboard.Copy
	if paste {
		allowed, d = p.grants.Paste, p.grants.Clipboard.Paste
	}
	return allowed && (d.Permitted == nil || *d.Permitted) && (d.Enabled == nil || *d.Enabled) && len(text) <= 1<<20 && !strings.ContainsRune(text, 0) && utf8.ValidString(text) && (d.Limit == 0 || utf8.RuneCountInString(text) <= d.Limit)
}
