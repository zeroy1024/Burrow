package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/sdk/contract"
)

type Use struct {
	Last   int64
	Denied int64
}
type Review struct {
	pending                     *pendingInstall
	ID, Name, Version, Revision string
	Declared, Detected          []string
	Uses                        map[string]Use `json:",omitempty"`
	AuditError                  bool           `json:"-"`
	Legacy                      bool
}

func (r *Review) Error() string { return "pluginConsentRequired" }

type approvalKey struct{}
type Approver func(Review) bool

func WithApproval(ctx context.Context, approve Approver) context.Context {
	return context.WithValue(ctx, approvalKey{}, approve)
}
func (r Review) Receipt() string {
	r.Uses = nil
	b, _ := json.Marshal(r)
	return string(b)
}
func receipt(raw string) (r Review) { _ = json.Unmarshal([]byte(raw), &r); return }
func (r Review) authorize(ctx context.Context, previous string) error {
	// Explicit consent applies only to the reviewed package, even if another
	// version would independently qualify for automatic approval.
	if ask, ok := ctx.Value(approvalKey{}).(Approver); ok {
		if ask != nil && ask(r) {
			return nil
		}
		return plugin.ErrInvalid
	}
	// A matching permission list alone cannot identify an unsigned update.
	old := receipt(previous)
	if old.ID == r.ID && old.Revision != "" && old.Revision == r.Revision {
		extra := false
		for _, k := range r.Declared {
			if !slices.Contains(old.Declared, k) {
				extra = true
			}
		}
		for _, k := range r.Detected {
			if !slices.Contains(old.Detected, k) {
				extra = true
			}
		}
		if !extra {
			return nil
		}
	}
	return &r
}
func hash(v any) string { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }

func (m *Manager) officialReview(ctx context.Context, meta plugin.Manifest, dir string) Review {
	r := Review{ID: meta.ID, Name: plugin.Name(meta.ID), Version: meta.Version, Revision: hash(meta), Declared: strings.Fields(contract.OfficialAccess(meta.ID)), Legacy: meta.SDK == nil || meta.SDK.Permissions.Native == ""}
	for _, f := range meta.Files {
		if f.Name == meta.Executable() || slices.Contains([]string{".dll", ".so", ".dylib"}, filepath.Ext(f.Name)) {
			r.Detected = append(r.Detected, scanNative(ctx, filepath.Join(dir, f.Name))...)
		}
	}
	slices.Sort(r.Detected)
	r.Detected = slices.Compact(r.Detected)
	return r
}
func (r Review) matches(meta plugin.Manifest) bool {
	return r.ID == meta.ID && r.Revision == hash(meta) && slices.Equal(r.Declared, strings.Fields(contract.OfficialAccess(meta.ID)))
}
func (m *Manager) Details(id string) (Review, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	raw := m.state.Entries[id].Current.Grant
	if !plugin.Known(id) {
		return Review{}, plugin.ErrInvalid
	}
	r := receipt(raw)
	if raw == "" || r.ID != id {
		return Review{}, errcode.New("pluginConsentRequired")
	}
	r.AuditError = m.auditErr != nil
	r.Uses = map[string]Use{}
	for k, v := range m.state.Activity[id] {
		r.Uses[k] = v
	}
	return r, nil
}

// Limit frame and input accounting to one timestamp per second per worker.
// The recorder is shared by callback goroutines for this lease only.
func (m *Manager) recorder(id string, ref *instance) func(string, bool) {
	var mu sync.Mutex
	seen := map[string]Use{}
	return func(key string, ok bool) {
		now := time.Now().Unix()
		mu.Lock()
		u := seen[key]
		if ok && u.Last == now || !ok && u.Denied == now {
			mu.Unlock()
			return
		}
		if ok {
			u.Last = now
		} else {
			u.Denied = now
		}
		seen[key] = u
		mu.Unlock()
		m.mark(id, ref, key, ok)
	}
}
func (m *Manager) mark(id string, ref *instance, key string, allowed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ref != nil && !m.running[id][ref] {
		return
	}
	if m.state.Activity == nil {
		m.state.Activity = make(map[string]map[string]Use)
	}
	if m.state.Activity[id] == nil {
		m.state.Activity[id] = make(map[string]Use)
	}
	u := m.state.Activity[id][key]
	if allowed {
		u.Last = time.Now().Unix()
	} else {
		u.Denied = time.Now().Unix()
	}
	m.state.Activity[id][key] = u
}
func (m *Manager) flushActivityLocked() {
	m.auditErr = m.saveLocked(m.state)
}
