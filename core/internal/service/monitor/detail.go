package monitor

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
)

func detailMetric(id string) bool {
	return id == hostinfo.MetricTopProcesses || id == hostinfo.MetricProcesses || id == hostinfo.MetricMount
}

func clearDetails(m *hostinfo.Metrics) {
	m.Top, m.Processes = nil, nil
	m.DiskKey, m.DiskDevice, m.Filesystem = "", "", ""
	m.Unavailable = slices.DeleteFunc(m.Unavailable, detailMetric)
}

func markDetailsUnavailable(m *hostinfo.Metrics) {
	clearDetails(m)
	m.Unavailable = append(m.Unavailable, hostinfo.MetricTopProcesses, hostinfo.MetricProcesses, hostinfo.MetricMount)
}

// The base reading is already visible. Only update detail fields and never
// append another history point. Wait to start SFTP until the exec channel is free.
func (s *Service) collectDetail(parent context.Context, t *target, base hostinfo.BaseSampler, gen uint64, fromPoll bool) error {
	s.mu.Lock()
	if s.closed || s.targets[t.key] != t || t.samplerGen != gen || t.ctx.Err() != nil {
		s.mu.Unlock()
		return ErrTargetDetached
	}
	if t.resetDetail || fromPoll && t.demand != Panel {
		s.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, min(s.sampleTimeout, 2*time.Second))
	t.detailCancel = cancel
	s.mu.Unlock()
	defer cancel()
	stop := context.AfterFunc(t.ctx, cancel)
	defer stop()
	m, err := base.SampleDetail(ctx)
	if err == nil {
		err = ctx.Err()
		if err != nil {
			base.ResetDetailRates()
		}
	}

	s.mu.Lock()
	t.detailCancel = nil
	if s.closed || s.targets[t.key] != t || t.samplerGen != gen || t.ctx.Err() != nil {
		s.mu.Unlock()
		return ErrTargetDetached
	}
	if t.resetDetail || parent.Err() != nil || errors.Is(err, hostinfo.ErrSamplingDeferred) {
		s.mu.Unlock()
		return err
	}
	now := s.now()
	if err != nil {
		t.detail.backoff = min(time.Minute, max(DefaultDetailInterval, 2*t.detail.backoff))
		t.detail.next = now.Add(t.detail.backoff)
		t.detail.last = time.Time{}
		markDetailsUnavailable(t.metrics)
	} else {
		if !t.detail.last.IsZero() {
			t.detail.next = t.updatedAt.Add(DefaultDetailInterval)
		}
		t.detail.last, t.detail.backoff = now, 0
		clearDetails(t.metrics)
		t.metrics.Processes, t.metrics.Top = cloneInt(m.Processes), slices.Clone(m.Top)
		t.metrics.DiskKey, t.metrics.DiskDevice, t.metrics.Filesystem = m.DiskKey, m.DiskDevice, m.Filesystem
		for _, id := range m.Unavailable {
			if detailMetric(id) {
				t.metrics.Unavailable = append(t.metrics.Unavailable, id)
			}
		}
		if t.demand == Panel {
			s.maybeStartAutoDiskLocked(t, m.DiskKey, now)
		}
	}
	t.rev = s.nextRevLocked()
	s.mu.Unlock()
	s.notifyDirty(t.key)
	return err
}
