package conn

import (
	"context"
	"slices"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	sshsession "github.com/zeroy1024/Burrow/core/internal/infra/session"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
)

type forwardEntry struct {
	rule        profile.ForwardRule
	saved       bool
	run         *sshsession.Forward
	services    *sshsession.ShellServices
	startError  errcode.Text
	targetError errcode.Text
	tested      bool
	testing     bool
	traffic     *sshclient.ForwardTraffic
}

func (e *forwardEntry) stopLocked() {
	if run := e.run; run != nil {
		e.run = nil
		e.services = nil
		run.Close()
	}
	e.testing = false
	e.tested = false
	e.startError = errcode.Text{}
	e.targetError = errcode.Text{}
}

func (e *forwardEntry) snapshotLocked(scope Scope, groupID string) ForwardSnapshot {
	status := ForwardStopped
	if !e.startError.Empty() {
		status = ForwardFailed
	} else if e.run != nil {
		status = ForwardListening
	}
	targetAddr, _ := e.rule.Target()
	var bytesIn, bytesOut int64
	if e.traffic != nil {
		bytesIn, bytesOut = e.traffic.Bytes()
	}
	return ForwardSnapshot{
		ID:          e.rule.ID,
		GroupID:     groupID,
		Scope:       scope,
		Rule:        e.rule,
		Saved:       e.saved,
		Status:      status,
		ListenAddr:  e.rule.LocalAddress(),
		TargetAddr:  targetAddr,
		Tested:      e.tested,
		Testing:     e.testing,
		StartError:  e.startError,
		TargetError: e.targetError,
		BytesIn:     bytesIn,
		BytesOut:    bytesOut,
	}
}

func (s *Service) cleanupGroupServicesLocked(g *connGroup) {
	if g == nil {
		return
	}
	live := g.liveServicesLocked()
	for _, entry := range g.forwards {
		if entry.run != nil && (live == nil || entry.services != live || entry.run.Context().Err() != nil) {
			entry.stopLocked()
		}
	}
}

// StartForward starts (or returns if already running) a local TCP or dynamic
// SOCKS5 port forward bound to the live ShellServices of (scope, groupID).
func (s *Service) StartForward(scope Scope, groupID string, rule profile.ForwardRule, saved bool) (ForwardSnapshot, error) {
	if err := s.checkOpen(); err != nil {
		return ForwardSnapshot{}, err
	}
	scope = normalizeScope(scope)
	if rule.ID == "" {
		return ForwardSnapshot{}, errcode.New("forwardInvalidTarget")
	}
	bind, err := rule.BindAddress()
	if err != nil {
		return ForwardSnapshot{}, err
	}
	target, err := rule.Target()
	if err != nil {
		return ForwardSnapshot{}, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ForwardSnapshot{}, ErrServiceClosed
	}
	g := s.findGroupLocked(scope, groupID)
	if g == nil || g.closed {
		s.mu.Unlock()
		return ForwardSnapshot{}, errcode.New("forwardNeedsSSH")
	}
	services := g.liveServicesLocked()
	if services == nil {
		s.mu.Unlock()
		return ForwardSnapshot{}, errcode.New("forwardNeedsSSH")
	}

	idx := slices.IndexFunc(g.forwards, func(item *forwardEntry) bool { return item.rule.ID == rule.ID })
	var entry *forwardEntry
	if idx >= 0 {
		entry = g.forwards[idx]
		if entry.run != nil && entry.rule == rule && entry.services == services && entry.run.Context().Err() == nil {
			entry.saved = saved
			snap := entry.snapshotLocked(scope, groupID)
			s.mu.Unlock()
			return snap, nil
		}
		entry.stopLocked()
		entry.rule = rule
		entry.saved = saved
	} else {
		entry = &forwardEntry{rule: rule, saved: saved}
		g.forwards = append(g.forwards, entry)
	}
	entry.traffic = nil

	var run *sshsession.Forward
	run, err = services.Listen(bind, target, func(destErr error) {
		s.runSerialized(func() {
			if entry.run != nil && entry.run == run && run.Context().Err() == nil {
				entry.tested = false
				entry.targetError = errcode.FromError(errcode.Errorf("forwardTargetFailed", destErr))
			}
		})
	})
	if err != nil {
		wrapped := errcode.Errorf("forwardListenFailed", err)
		entry.startError = errcode.FromError(wrapped)
		s.rev++
		snap := entry.snapshotLocked(scope, groupID)
		s.mu.Unlock()
		s.notifyDirty()
		return snap, wrapped
	}

	entry.run = run
	entry.services = services
	entry.traffic = run.Traffic()
	entry.startError = errcode.Text{}
	entry.targetError = errcode.Text{}
	s.rev++
	snap := entry.snapshotLocked(scope, groupID)

	if !s.goWorkerLocked(func() {
		waitErr := run.Wait()
		s.runSerialized(func() {
			if entry.run == run {
				entry.stopLocked()
				if waitErr != nil {
					entry.startError = errcode.FromError(errcode.Errorf("forwardListenFailed", waitErr))
				}
			}
		})
	}) {
		entry.stopLocked()
		s.mu.Unlock()
		return ForwardSnapshot{}, ErrServiceClosed
	}
	s.mu.Unlock()
	s.notifyDirty()
	return snap, nil
}

// StopForward stops the listener for ruleID on (scope, groupID) while keeping
// the rule entry present in snapshots.
func (s *Service) StopForward(scope Scope, groupID, ruleID string) error {
	scope = normalizeScope(scope)
	s.mu.Lock()
	g := s.findGroupLocked(scope, groupID)
	if g == nil || g.closed {
		s.mu.Unlock()
		return ErrGroupNotFound
	}
	idx := slices.IndexFunc(g.forwards, func(item *forwardEntry) bool { return item.rule.ID == ruleID })
	if idx < 0 {
		s.mu.Unlock()
		return ErrForwardNotFound
	}
	g.forwards[idx].stopLocked()
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()
	return nil
}

// RemoveForward stops and deletes ruleID from (scope, groupID).
func (s *Service) RemoveForward(scope Scope, groupID, ruleID string) error {
	scope = normalizeScope(scope)
	s.mu.Lock()
	g := s.findGroupLocked(scope, groupID)
	if g == nil || g.closed {
		s.mu.Unlock()
		return ErrGroupNotFound
	}
	idx := slices.IndexFunc(g.forwards, func(item *forwardEntry) bool { return item.rule.ID == ruleID })
	if idx < 0 {
		s.mu.Unlock()
		return ErrForwardNotFound
	}
	g.forwards[idx].stopLocked()
	g.forwards = slices.Delete(g.forwards, idx, idx+1)
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()
	return nil
}

// SetForwardRule stops any existing listener for rule.ID on (scope, groupID)
// and updates its rule definition and saved flag in place, or appends it in
// stopped state if absent.
func (s *Service) SetForwardRule(scope Scope, groupID string, rule profile.ForwardRule, saved bool) error {
	scope = normalizeScope(scope)
	if rule.ID == "" {
		return errcode.New("forwardInvalidTarget")
	}
	if _, err := rule.BindAddress(); err != nil {
		return err
	}
	if _, err := rule.Target(); err != nil {
		return err
	}
	s.mu.Lock()
	g := s.findGroupLocked(scope, groupID)
	if g == nil || g.closed {
		s.mu.Unlock()
		return ErrGroupNotFound
	}
	idx := slices.IndexFunc(g.forwards, func(item *forwardEntry) bool { return item.rule.ID == rule.ID })
	if idx >= 0 {
		entry := g.forwards[idx]
		entry.stopLocked()
		if entry.rule != rule {
			entry.traffic = nil
		}
		entry.rule = rule
		entry.saved = saved
	} else {
		g.forwards = append(g.forwards, &forwardEntry{rule: rule, saved: saved})
	}
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()
	return nil
}

// SyncForwards reconciles forward entries matching saved on (scope, groupID)
// against rules: unchanged running forwards remain active, modified rules stop
// and update in place, removed rules stop and are deleted, and new rules are
// added in stopped state.
func (s *Service) SyncForwards(scope Scope, groupID string, rules []profile.ForwardRule, saved bool) error {
	scope = normalizeScope(scope)
	s.mu.Lock()
	g := s.findGroupLocked(scope, groupID)
	if g == nil || g.closed {
		s.mu.Unlock()
		return ErrGroupNotFound
	}
	existing := make(map[string]*forwardEntry, len(g.forwards))
	var preserved []*forwardEntry
	for _, entry := range g.forwards {
		if entry.saved != saved {
			preserved = append(preserved, entry)
			continue
		}
		existing[entry.rule.ID] = entry
	}
	next := make([]*forwardEntry, 0, len(rules)+len(preserved))
	seen := make(map[string]bool, len(rules))
	for _, rule := range rules {
		if rule.ID == "" || seen[rule.ID] {
			continue
		}
		seen[rule.ID] = true
		if prev, ok := existing[rule.ID]; ok {
			delete(existing, rule.ID)
			if prev.rule != rule {
				prev.stopLocked()
				prev.rule = rule
				prev.traffic = nil
			}
			next = append(next, prev)
			continue
		}
		next = append(next, &forwardEntry{rule: rule, saved: saved})
	}
	for _, removed := range existing {
		removed.stopLocked()
	}
	next = append(next, preserved...)
	g.forwards = next
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()
	return nil
}

// TestForward verifies remote target reachability over the group's live SSH
// connection for an active forward rule. For SOCKS5 forwards, pass targetHostPort
// in overrideTarget.
func (s *Service) TestForward(ctx context.Context, scope Scope, groupID, ruleID, overrideTarget string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	scope = normalizeScope(scope)
	s.mu.Lock()
	g := s.findGroupLocked(scope, groupID)
	if g == nil || g.closed {
		s.mu.Unlock()
		return ErrGroupNotFound
	}
	idx := slices.IndexFunc(g.forwards, func(item *forwardEntry) bool { return item.rule.ID == ruleID })
	if idx < 0 {
		s.mu.Unlock()
		return ErrForwardNotFound
	}
	entry := g.forwards[idx]
	run := entry.run
	services := entry.services
	if run == nil || services == nil || run.Context().Err() != nil {
		s.mu.Unlock()
		return errcode.New("forwardNeedsSSH")
	}
	target := overrideTarget
	if target == "" {
		var err error
		target, err = entry.rule.Target()
		if err != nil || target == "" {
			s.mu.Unlock()
			return errcode.New("forwardInvalidTarget")
		}
	}
	entry.testing = true
	entry.tested = false
	entry.targetError = errcode.Text{}
	conn := services.Connection()
	runCtx := run.Context()
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()

	dialCtx, cancel := context.WithTimeout(ctx, defaultForwardTestWait)
	defer cancel()
	stopRunCancel := context.AfterFunc(runCtx, cancel)
	defer stopRunCancel()

	remote, err := conn.DialContext(dialCtx, "tcp", target)
	if err == nil {
		remote.Close()
	}

	s.runSerialized(func() {
		if entry.run == run {
			entry.testing = false
			entry.tested = err == nil
			entry.targetError = errcode.Text{}
			if err != nil {
				entry.targetError = errcode.FromError(errcode.Errorf("forwardTargetFailed", err))
			}
		}
	})
	return err
}

// ForwardSnapshots returns deep-copied forward snapshots. If groupID is empty,
// all forwards in scope are returned; if scope is also empty, all scopes are
// included.
func (s *Service) ForwardSnapshots(scope Scope, groupID string) []ForwardSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []ForwardSnapshot
	for sc, groups := range s.groups {
		if scope != "" && sc != scope {
			continue
		}
		if groupID != "" {
			if g := groups[groupID]; g != nil && !g.closed {
				for _, f := range g.forwards {
					out = append(out, f.snapshotLocked(sc, g.id))
				}
			}
			continue
		}
		for _, g := range groups {
			if g.closed {
				continue
			}
			for _, f := range g.forwards {
				out = append(out, f.snapshotLocked(sc, g.id))
			}
		}
	}
	return out
}
