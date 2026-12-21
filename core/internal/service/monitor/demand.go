package monitor

import (
	"maps"
	"time"
)

// Demand describes the most detailed consumer of a shared SSH connection.
// A standalone service defaults to full monitoring.
type Demand uint8

const (
	Panel Demand = iota
	Footer
	BackgroundTab
	OtherPage
	Hidden
)

func (s *Service) interval(d Demand) time.Duration {
	switch d {
	case BackgroundTab:
		return max(s.pollInterval, 10*time.Second)
	case OtherPage:
		return max(s.pollInterval, 15*time.Second)
	case Hidden:
		return max(s.pollInterval, 30*time.Second)
	default:
		return s.pollInterval
	}
}

func (s *Service) demandFor(key string) Demand {
	if d, ok := s.overrides[key]; ok {
		return d
	}
	return s.defaultDemand
}

// SetDemand also applies to connections that finish opening after the view changed.
func (s *Service) SetDemand(fallback Demand, overrides map[string]Demand) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.defaultDemand, s.overrides = fallback, maps.Clone(overrides)
	for key, t := range s.targets {
		next := s.demandFor(key)
		if next == t.demand {
			continue
		}
		if t.demand == Panel || next == Panel {
			t.resetDetail = true
			if t.detailCancel != nil {
				t.detailCancel()
			}
			if t.diskFlight != nil {
				t.diskFlight.cancel()
				t.diskFlight = nil
			}
			t.diskNext = time.Time{}
			if t.metrics != nil {
				clearDetails(t.metrics)
			}
			t.rev = s.nextRevLocked()
		}
		t.immediate = next <= Footer && next < t.demand
		t.demand = next
		if t.polling {
			select {
			case t.pokeCh <- struct{}{}:
			default:
			}
		}
	}
}

func (s *Service) pollDelay(t *target, wake, sampled bool) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if wake && t.immediate {
		t.immediate = false
		return 0
	}
	delay := s.interval(t.demand)
	if (wake || sampled) && !t.updatedAt.IsZero() {
		// Detail work runs inside the wait between base samples.
		delay -= max(0, s.now().Sub(t.updatedAt))
	}
	return max(0, delay)
}
