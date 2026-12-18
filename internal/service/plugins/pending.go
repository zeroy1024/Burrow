package plugins

import (
	"context"
	"os"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
)

// Only one review can own a staged directory. Transfer ownership under mu,
// then perform filesystem work without holding the state lock.
type pendingInstall struct {
	owner                *Manager
	stage, path, receipt string
	expected             *plugin.Artifact
	preview              bool
	previous             record
	expires              time.Time
	timer                *time.Timer
}

func (p *pendingInstall) cleanup() {
	p.timer.Stop()
	_ = os.RemoveAll(p.stage)
}

func (p *pendingInstall) discard() {
	m := p.owner
	m.mu.Lock()
	if m.pending != p {
		m.mu.Unlock()
		return
	}
	m.pending = nil
	m.mu.Unlock()
	p.cleanup()
}

// Discard is safe after confirmation, supersession, timeout or vault lock.
func (r Review) Discard() {
	if r.pending != nil {
		r.pending.discard()
	}
}

// ConfirmInstall consumes the exact staged package once. Neither the network
// nor the user-selected import path is reopened after consent.
func (m *Manager) ConfirmInstall(ctx context.Context, id, action, path string, accepted Review, preview bool) error {
	p := accepted.pending
	if p == nil || p.owner != m {
		return plugin.ErrInvalid
	}
	m.edit.Lock()
	defer m.edit.Unlock()
	m.mu.Lock()
	if m.pending != p {
		m.mu.Unlock()
		return plugin.ErrInvalid
	}
	m.pending = nil
	current := m.state.Entries[accepted.ID]
	m.mu.Unlock()
	defer p.cleanup()
	if !time.Now().Before(p.expires) || p.receipt != accepted.Receipt() || current != p.previous {
		return plugin.ErrInvalid
	}
	if p.expected != nil {
		if action != "install" || id != accepted.ID || p.preview != (preview && m.localSource == nil) {
			return plugin.ErrInvalid
		}
	} else if action != "import" || p.path != path {
		return plugin.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	meta, err := m.inspectDir(ctx, accepted.ID, p.stage, true)
	if err != nil {
		return err
	}
	if !accepted.matches(meta) {
		return plugin.ErrInvalid
	}
	return m.publish(ctx, p.stage, meta, accepted, p.expected, p.preview)
}
