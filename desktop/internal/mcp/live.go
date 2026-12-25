package mcp

import (
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	MaxLiveEntries   = 20
	MaxLiveBytes     = 64 * 1024
	MaxLiveLines     = 500
	liveNotifyWindow = 50 * time.Millisecond
)

// LiveEntry holds bounded plain-text streaming output for a recent or active
// MCP tool call so the unified Activity Log detail drawer can preview live runs.
type LiveEntry struct {
	OperationID    string
	KeyID          string
	KeyName        string
	ConnectionID   string
	ConnectionName string
	Action         string
	Summary        string
	Running        bool
	Status         string
	Error          string
	StartedAt      time.Time
	FinishedAt     time.Time
	Output         string
	Truncated      bool
}

type liveRecord struct {
	entry  LiveEntry
	buf    []byte
	excess bool
}

// LiveStore maintains a bounded ring of recent/running MCP operations and
// their trailing plain-text command output in memory.
type LiveStore struct {
	onDirty func()

	mu         sync.Mutex
	closed     bool
	rev        uint64
	order      []string // oldest -> newest
	records    map[string]*liveRecord
	lastNotify time.Time
	timer      *time.Timer
}

func NewLiveStore(onDirty func()) *LiveStore {
	return &LiveStore{
		onDirty: onDirty,
		records: make(map[string]*liveRecord),
	}
}

func (s *LiveStore) Close() {
	s.mu.Lock()
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.records = nil
	s.order = nil
	s.mu.Unlock()
}

func (s *LiveStore) Rev() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rev
}

func (s *LiveStore) RunningCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, rec := range s.records {
		if rec.entry.Running {
			count++
		}
	}
	return count
}

func (s *LiveStore) Start(opID, keyID, keyName, connID, connName, action, summary string, startedAt time.Time) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if existing, ok := s.records[opID]; ok {
		existing.entry.ConnectionID = connID
		existing.entry.ConnectionName = connName
		existing.entry.Summary = summary
		s.rev++
		s.mu.Unlock()
		s.notifyNow()
		return
	}
	rec := &liveRecord{
		entry: LiveEntry{
			OperationID:    opID,
			KeyID:          keyID,
			KeyName:        keyName,
			ConnectionID:   connID,
			ConnectionName: connName,
			Action:         action,
			Summary:        summary,
			Running:        true,
			Status:         "running",
			StartedAt:      startedAt,
		},
	}
	s.records[opID] = rec
	s.order = append(s.order, opID)
	s.trimLocked()
	s.rev++
	s.mu.Unlock()
	s.notifyNow()
}

func (s *LiveStore) SetStatus(opID, status string) {
	s.mu.Lock()
	if rec := s.records[opID]; rec != nil && rec.entry.Running {
		rec.entry.Status = status
		s.rev++
		s.mu.Unlock()
		s.notifyNow()
		return
	}
	s.mu.Unlock()
}

func (s *LiveStore) Append(opID string, data []byte) {
	if len(data) == 0 {
		return
	}
	clean := sanitizeLiveBytes(data)
	if len(clean) == 0 {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	rec := s.records[opID]
	if rec == nil {
		s.mu.Unlock()
		return
	}
	rec.buf = append(rec.buf, clean...)
	if len(rec.buf) > MaxLiveBytes {
		cut := len(rec.buf) - MaxLiveBytes
		for cut < len(rec.buf) && !utf8.RuneStart(rec.buf[cut]) {
			cut++
		}
		rec.buf = append(rec.buf[:0], rec.buf[cut:]...)
		rec.excess = true
	}
	rec.entry.Output, rec.entry.Truncated = tailLines(string(rec.buf), MaxLiveLines, rec.excess)
	s.rev++
	notify := s.scheduleNotifyLocked()
	s.mu.Unlock()
	if notify {
		s.notifyNow()
	}
}

func (s *LiveStore) Finish(opID, status, errText string, finishedAt time.Time) {
	s.mu.Lock()
	if rec := s.records[opID]; rec != nil {
		rec.entry.Running = false
		rec.entry.Status = status
		rec.entry.Error = errText
		rec.entry.FinishedAt = finishedAt
		s.trimLocked()
		s.rev++
		s.mu.Unlock()
		s.notifyNow()
		return
	}
	s.mu.Unlock()
}

// Snapshot returns live entries sorted newest-first with running operations first.
func (s *LiveStore) Snapshot() (uint64, []LiveEntry) {
	s.mu.Lock()
	rev := s.rev
	out := make([]LiveEntry, 0, len(s.order))
	for i := len(s.order) - 1; i >= 0; i-- {
		if rec := s.records[s.order[i]]; rec != nil {
			out = append(out, rec.entry)
		}
	}
	s.mu.Unlock()
	slices.SortStableFunc(out, func(a, b LiveEntry) int {
		if a.Running != b.Running {
			if a.Running {
				return -1
			}
			return 1
		}
		return 0
	})
	return rev, out
}

func (s *LiveStore) Entry(opID string) (LiveEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.records[opID]
	if rec == nil {
		return LiveEntry{}, false
	}
	return rec.entry, true
}

func (s *LiveStore) trimLocked() {
	for len(s.order) > MaxLiveEntries {
		idx := -1
		for i, id := range s.order {
			if rec := s.records[id]; rec == nil || !rec.entry.Running {
				idx = i
				break
			}
		}
		if idx < 0 {
			break // Never evict running operations.
		}
		id := s.order[idx]
		s.order = slices.Delete(s.order, idx, idx+1)
		delete(s.records, id)
	}
}

func (s *LiveStore) scheduleNotifyLocked() bool {
	if s.onDirty == nil {
		return false
	}
	delay := liveNotifyWindow - time.Since(s.lastNotify)
	if delay <= 0 {
		if s.timer != nil {
			s.timer.Stop()
			s.timer = nil
		}
		s.lastNotify = time.Now()
		return true
	}
	if s.timer == nil {
		s.timer = time.AfterFunc(delay, func() {
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				return
			}
			s.timer = nil
			s.lastNotify = time.Now()
			s.mu.Unlock()
			s.onDirty()
		})
	}
	return false
}

func (s *LiveStore) notifyNow() {
	if s.onDirty == nil {
		return
	}
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.lastNotify = time.Now()
	s.mu.Unlock()
	s.onDirty()
}

// sanitizeLiveBytes strips ANSI CSI/OSC escape sequences and unsafe C0 control
// bytes while preserving newlines, tabs, and valid UTF-8 text.
func sanitizeLiveBytes(in []byte) []byte {
	out := make([]byte, 0, len(in))
	for i := 0; i < len(in); {
		b := in[i]
		if b == 0x1b {
			i++
			if i >= len(in) {
				break
			}
			switch in[i] {
			case '[': // CSI sequence: ESC [ ... final byte 0x40..0x7E
				i++
				for i < len(in) && (in[i] < 0x40 || in[i] > 0x7e) {
					i++
				}
				if i < len(in) {
					i++
				}
			case ']': // OSC sequence: ESC ] ... BEL or ST
				i++
				for i < len(in) {
					if in[i] == 0x07 {
						i++
						break
					}
					if in[i] == 0x1b && i+1 < len(in) && in[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
			default:
				i++
			}
			continue
		}
		if b == '\r' {
			if i+1 < len(in) && in[i+1] == '\n' {
				i++
				continue
			}
			out = append(out, '\n')
			i++
			continue
		}
		if b < 0x20 && b != '\n' && b != '\t' {
			i++
			continue
		}
		if b == 0x7f {
			i++
			continue
		}
		out = append(out, b)
		i++
	}
	return []byte(strings.ToValidUTF8(string(out), "\uFFFD"))
}

func tailLines(text string, maxLines int, alreadyTruncated bool) (string, bool) {
	if maxLines <= 0 {
		return text, alreadyTruncated
	}
	lines := 0
	for i := len(text) - 1; i >= 0; i-- {
		if text[i] == '\n' {
			lines++
			if lines > maxLines {
				return text[i+1:], true
			}
		}
	}
	return text, alreadyTruncated
}
