package mcp

import (
	"bytes"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/app"
)

const (
	// DefaultActivityOutputInterval paces rapid streaming output bursts so
	// high-volume command output coalesces into ~30 Hz snapshots.
	DefaultActivityOutputInterval = 33 * time.Millisecond

	// DefaultMaxCoalescedChunkBytes bounds a single coalesced stdout/stderr
	// batch chunk before starting a new queued event.
	DefaultMaxCoalescedChunkBytes = 256 * 1024

	DefaultMaxAgentSessions      = 50
	DefaultMaxAgentOpsPerSession = 200
	DefaultMaxAgentOutputBytes   = 16 * 1024 * 1024
	DefaultMaxLinesPerOp         = 2000
	DefaultMaxBytesPerOp         = 512 * 1024
	DefaultMaxLineBytes          = 16 * 1024
	DefaultMaxEscapeStringBytes  = 4 * 1024
)

// ActivityLimits bounds the in-memory ring buffers and coalescing batcher of
// ActivityStore. Zero values fall back to conservative defaults.
type ActivityLimits struct {
	MaxSessions            int
	MaxOpsPerSession       int
	MaxTotalOutputBytes    int
	MaxLinesPerOp          int
	MaxBytesPerOp          int
	MaxLineBytes           int
	MaxEscapeStringBytes   int
	MinOutputInterval      time.Duration
	MaxCoalescedChunkBytes int
}

// ActivityLimitsFromProfile derives bounded ActivityStore budgets from an
// app.RuntimeProfile (Desktop, Tablet, or Phone).
func ActivityLimitsFromProfile(prof app.RuntimeProfile) ActivityLimits {
	limits := ActivityLimits{
		MaxSessions:            prof.MaxAgentSessions,
		MaxOpsPerSession:       prof.MaxAgentOpsPerSession,
		MaxTotalOutputBytes:    prof.MaxAgentOutputBytes,
		MaxLinesPerOp:          DefaultMaxLinesPerOp,
		MaxBytesPerOp:          DefaultMaxBytesPerOp,
		MaxLineBytes:           DefaultMaxLineBytes,
		MaxEscapeStringBytes:   DefaultMaxEscapeStringBytes,
		MinOutputInterval:      DefaultActivityOutputInterval,
		MaxCoalescedChunkBytes: DefaultMaxCoalescedChunkBytes,
	}
	return normalizeActivityLimits(limits)
}

func normalizeActivityLimits(l ActivityLimits) ActivityLimits {
	if l.MaxSessions <= 0 {
		l.MaxSessions = DefaultMaxAgentSessions
	}
	if l.MaxOpsPerSession <= 0 {
		l.MaxOpsPerSession = DefaultMaxAgentOpsPerSession
	}
	if l.MaxTotalOutputBytes <= 0 {
		l.MaxTotalOutputBytes = DefaultMaxAgentOutputBytes
	}
	if l.MaxLinesPerOp <= 0 {
		l.MaxLinesPerOp = DefaultMaxLinesPerOp
	}
	if l.MaxBytesPerOp <= 0 {
		l.MaxBytesPerOp = DefaultMaxBytesPerOp
	}
	if l.MaxBytesPerOp > l.MaxTotalOutputBytes {
		l.MaxBytesPerOp = l.MaxTotalOutputBytes
	}
	if l.MaxLineBytes <= 0 {
		l.MaxLineBytes = DefaultMaxLineBytes
	}
	l.MaxLineBytes = min(l.MaxLineBytes, l.MaxBytesPerOp)
	if l.MaxEscapeStringBytes <= 0 {
		l.MaxEscapeStringBytes = DefaultMaxEscapeStringBytes
	}
	if l.MaxCoalescedChunkBytes <= 0 {
		l.MaxCoalescedChunkBytes = DefaultMaxCoalescedChunkBytes
	}
	return l
}

// ActivityLine is one sanitized UTF-8 output line preserving SGR styling escape
// sequences while stripping unsafe control/OSC sequences.
type ActivityLine struct {
	Text   string `json:"text"`
	Stderr bool   `json:"stderr,omitempty"`
}

// ActivityResult records how an operation finished (or queued/progressed for
// background MCP transfers).
type ActivityResult struct {
	Status      string        `json:"status"`
	Detail      string        `json:"detail,omitempty"`
	CleanDetail string        `json:"cleanDetail,omitempty"`
	ExitCode    *int          `json:"exitCode,omitempty"`
	Elapsed     time.Duration `json:"elapsed"`
	At          time.Time     `json:"at"`
}

// ActivityOperationSnapshot is an immutable pure-value view of one MCP tool
// invocation inside a live AI session.
type ActivityOperationSnapshot struct {
	OperationID   string           `json:"operationId"`
	Tool          string           `json:"tool"`
	Command       string           `json:"command,omitempty"`
	Path          string           `json:"path,omitempty"`
	LocalPath     string           `json:"localPath,omitempty"`
	RequestText   string           `json:"requestText"`
	StartedAt     time.Time        `json:"startedAt"`
	Running       bool             `json:"running"`
	Queued        bool             `json:"queued,omitempty"`
	Lines         []ActivityLine   `json:"lines,omitempty"`
	PendingStdout string           `json:"pendingStdout,omitempty"`
	PendingStderr string           `json:"pendingStderr,omitempty"`
	OutputBytes   int              `json:"outputBytes"`
	DroppedLines  int              `json:"droppedLines,omitempty"`
	Results       []ActivityResult `json:"results,omitempty"`
}

// ActivitySessionSnapshot is an immutable pure-value view of one (key,
// display-connection) live AI session.
type ActivitySessionSnapshot struct {
	ID           string                      `json:"id"`
	Seq          uint64                      `json:"seq"`
	KeyID        string                      `json:"keyId"`
	KeyName      string                      `json:"keyName"`
	ConnectionID string                      `json:"connectionId"`
	Connection   Connection                  `json:"connection"`
	LastAt       time.Time                   `json:"lastAt"`
	Unread       bool                        `json:"unread"`
	RunningCount int                         `json:"runningCount"`
	Operations   []ActivityOperationSnapshot `json:"operations"`
}

// ActivitySnapshot is an immutable, deep-copied snapshot of the bounded live
// AI activity feed, sorted latest-active session first.
type ActivitySnapshot struct {
	Rev              uint64                    `json:"rev"`
	TotalOutputBytes int                       `json:"totalOutputBytes"`
	RunningCount     int                       `json:"runningCount"`
	UnreadCount      int                       `json:"unreadCount"`
	IdleCount        int                       `json:"idleCount"`
	Sessions         []ActivitySessionSnapshot `json:"sessions"`
}

type activityStream struct {
	filter  activityFilter
	pending []byte
}

type activityOp struct {
	request Activity
	reqText string
	lines   []ActivityLine
	bytes   int
	streams [2]activityStream
	dropped int
	results []ActivityResult
	queued  bool
}

type activitySession struct {
	id           string
	seq          uint64
	keyID        string
	keyName      string
	connectionID string
	connection   Connection
	ops          []*activityOp
	running      map[string]*activityOp
	lastAt       time.Time
	unread       bool
}

// ActivityStore is the headless, thread-safe bounded ring store for live MCP
// agent sessions. It ports Burrow's 33ms/256KiB streaming output coalescing,
// SGR-only escape filtering, UTF-8 split protection, per-profile memory caps,
// and mobile/low-memory TrimMemory hooks without any UI dependencies.
type ActivityStore struct {
	limits  ActivityLimits
	onDirty func()

	// The output batch and the feed share a lock so a drained batch reaches the
	// feed before a newer lifecycle event can overtake it.
	mu               sync.RWMutex
	closed           bool
	pending          []Activity
	lastFlush        time.Time
	timer            *time.Timer
	timerGeneration  uint64
	rev              uint64
	nextSeq          uint64
	sessions         map[string]*activitySession
	totalOutputBytes int
}

// NewActivityStore constructs a bounded ActivityStore with the given limits
// and off-lock dirty callback.
func NewActivityStore(limits ActivityLimits, onDirty func()) *ActivityStore {
	return &ActivityStore{
		limits:   normalizeActivityLimits(limits),
		onDirty:  onDirty,
		sessions: make(map[string]*activitySession),
	}
}

func (s *ActivityStore) notifyDirty() {
	if s.onDirty != nil {
		s.onDirty()
	}
}

// Close stops the coalescing timer and discards buffered activity.
func (s *ActivityStore) Close() {
	s.mu.Lock()
	s.closed = true
	s.stopTimerLocked()
	s.pending = nil
	s.mu.Unlock()
}

// Push accepts a streaming Activity event, coalescing consecutive
// output chunks (up to 256 KiB per chunk) across MinOutputInterval (33ms) while
// flushing lifecycle boundaries (ActivityStarted / ActivityFinished) immediately.
func (s *ActivityStore) Push(event Activity) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if event.Phase == ActivityOutput && len(s.pending) > 0 {
		last := &s.pending[len(s.pending)-1]
		if last.Phase == ActivityOutput &&
			last.OperationID == event.OperationID &&
			last.Stderr == event.Stderr &&
			len(last.Data)+len(event.Data) <= s.limits.MaxCoalescedChunkBytes {
			last.Data = append(last.Data, event.Data...)
			last.At = event.At
		} else {
			event.Data = bytes.Clone(event.Data)
			s.pending = append(s.pending, event)
		}
	} else {
		if event.Phase == ActivityOutput {
			event.Data = bytes.Clone(event.Data)
		}
		s.pending = append(s.pending, event)
	}

	delay := s.limits.MinOutputInterval - time.Since(s.lastFlush)
	if event.Phase != ActivityOutput || delay <= 0 {
		changed := s.flushLocked()
		s.mu.Unlock()
		if changed {
			s.notifyDirty()
		}
		return
	}
	if s.timer == nil {
		s.timerGeneration++
		generation := s.timerGeneration
		s.timer = time.AfterFunc(delay, func() { s.flushFromTimer(generation) })
	}
	s.mu.Unlock()
}

func (s *ActivityStore) flushFromTimer(generation uint64) {
	s.mu.Lock()
	if s.timer == nil || s.timerGeneration != generation {
		s.mu.Unlock()
		return
	}
	changed := s.flushLocked()
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

func (s *ActivityStore) stopTimerLocked() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
}

func (s *ActivityStore) flushLocked() bool {
	s.stopTimerLocked()
	batch := s.pending
	s.pending = nil
	s.lastFlush = time.Now()
	changed := false
	for _, event := range batch {
		if s.applyEventLocked(event) {
			changed = true
		}
	}
	if changed {
		s.rev++
	}
	return changed
}

// Flush immediately applies any coalesced output events buffered in the
// throttle queue.
func (s *ActivityStore) Flush() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	changed := s.flushLocked()
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

// Record synchronously applies buffered output followed by event.
func (s *ActivityStore) Record(event Activity) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if event.Phase == ActivityOutput {
		event.Data = bytes.Clone(event.Data)
	}
	s.pending = append(s.pending, event)
	changed := s.flushLocked()
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

func (s *ActivityStore) applyEventLocked(event Activity) bool {
	displayID := event.Connection.DisplayID()
	id := event.KeyID + "\x00" + displayID
	sess := s.sessions[id]
	at := event.At
	if at.IsZero() {
		at = time.Now()
	}

	if event.Phase == ActivityStarted {
		if sess == nil {
			s.nextSeq++
			sess = &activitySession{
				id:           id,
				seq:          s.nextSeq,
				keyID:        event.KeyID,
				connectionID: displayID,
				running:      make(map[string]*activityOp),
			}
			s.sessions[id] = sess
		}
		sess.lastAt = at
		sess.keyID = event.KeyID
		sess.keyName = event.KeyName
		sess.connectionID = displayID
		sess.connection = sanitizeConnection(event.Connection)
		sess.unread = true

		sanitized := event
		sanitized.Connection = sanitizeConnection(event.Connection)
		sanitized.At = at
		op := &activityOp{
			request: sanitized,
			reqText: sanitizeRequestText(sanitized),
		}
		sess.running[event.OperationID] = op
		sess.ops = append(sess.ops, op)
		s.trimSessionOpsLocked(sess, s.limits.MaxOpsPerSession)
		s.trimSessionsLocked()
		s.enforceGlobalOutputBudgetLocked(s.limits.MaxTotalOutputBytes)
		return true
	}

	if sess == nil {
		return false
	}
	op := sess.running[event.OperationID]
	if op == nil || (event.Phase == ActivityFinished && event.Status == "queued" && op.queued) {
		return false
	}
	sess.lastAt = at
	sess.unread = true

	if event.Phase == ActivityOutput {
		streamIdx := 0
		if event.Stderr {
			streamIdx = 1
		}
		s.writeOpOutputLocked(op, streamIdx, event.Data)
		s.enforceGlobalOutputBudgetLocked(s.limits.MaxTotalOutputBytes)
		return true
	}

	// ActivityFinished
	s.flushOpStreamsLocked(op)
	detail := sanitizeControlText(event.Error)
	res := ActivityResult{
		Status:      event.Status,
		Detail:      event.Error,
		CleanDetail: strings.Join(strings.Fields(detail), " "),
		ExitCode:    cloneIntPtr(event.ExitCode),
		Elapsed:     at.Sub(op.request.At),
		At:          at,
	}
	op.results = append(op.results, res)
	if event.Status == "queued" {
		op.queued = true
	} else {
		delete(sess.running, event.OperationID)
		s.trimSessionOpsLocked(sess, s.limits.MaxOpsPerSession)
		s.trimSessionsLocked()
	}
	s.enforceGlobalOutputBudgetLocked(s.limits.MaxTotalOutputBytes)
	return true
}

// RecordTransferState updates a queued transfer card's latest state and error
// detail even after an earlier failed attempt left running.
func (s *ActivityStore) RecordTransferState(operationID, status, detail string) {
	if operationID == "" {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	mutated := s.flushLocked()
	now := time.Now()
	for _, sess := range s.sessions {
		index := slices.IndexFunc(sess.ops, func(op *activityOp) bool {
			return op.request.OperationID == operationID &&
				(op.request.Tool == "files_upload" || op.request.Tool == "files_download")
		})
		if index < 0 {
			continue
		}
		op := sess.ops[index]
		if !op.queued {
			op.queued = true
			op.results = append(op.results, ActivityResult{Status: "queued", Elapsed: now.Sub(op.request.At), At: now})
		}
		switch status {
		case "queued", "running", "cancel_requested":
			sess.running[operationID] = op
		default:
			delete(sess.running, operationID)
		}
		sess.lastAt = now
		sess.unread = true
		if len(op.results) > 1 {
			op.results = op.results[:1]
		}
		if status != "queued" {
			clean := strings.Join(strings.Fields(sanitizeControlText(detail)), " ")
			op.results = append(op.results, ActivityResult{
				Status:      status,
				Detail:      detail,
				CleanDetail: clean,
				Elapsed:     now.Sub(op.request.At),
				At:          now,
			})
		}
		s.trimSessionOpsLocked(sess, s.limits.MaxOpsPerSession)
		s.trimSessionsLocked()
		s.rev++
		mutated = true
		break
	}
	s.mu.Unlock()
	if mutated {
		s.notifyDirty()
	}
}

// Rev returns the current monotonic activity revision counter.
func (s *ActivityStore) Rev() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rev
}

// Counts returns (runningOperations, unreadSessions, idleSessions).
func (s *ActivityStore) Counts() (runningOps, unreadSessions, idleSessions int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, sess := range s.sessions {
		runningOps += len(sess.running)
		if sess.unread {
			unreadSessions++
		}
		if len(sess.running) == 0 {
			idleSessions++
		}
	}
	return runningOps, unreadSessions, idleSessions
}

// MarkRead clears the unread flag for sessionID.
func (s *ActivityStore) MarkRead(sessionID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	changed := false
	if sess := s.sessions[sessionID]; sess != nil && sess.unread {
		sess.unread = false
		s.rev++
		changed = true
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

// MarkAllRead clears the unread flag on all sessions.
func (s *ActivityStore) MarkAllRead() {
	s.mu.Lock()
	changed := false
	for _, sess := range s.sessions {
		if sess.unread {
			sess.unread = false
			changed = true
		}
	}
	if changed {
		s.rev++
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

// ClearSession removes one idle session by ID. Running sessions are preserved
// and return false.
func (s *ActivityStore) ClearSession(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	s.mu.Lock()
	sess := s.sessions[sessionID]
	if sess == nil || len(sess.running) > 0 {
		s.mu.Unlock()
		return false
	}
	for _, op := range sess.ops {
		s.totalOutputBytes -= op.bytes
	}
	delete(s.sessions, sessionID)
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()
	return true
}

// PruneIdleSessions removes all sessions that have no currently running
// operations and returns how many sessions were removed.
func (s *ActivityStore) PruneIdleSessions() int {
	s.mu.Lock()
	removed := 0
	for id, sess := range s.sessions {
		if len(sess.running) > 0 {
			continue
		}
		for _, op := range sess.ops {
			s.totalOutputBytes -= op.bytes
		}
		delete(s.sessions, id)
		removed++
	}
	if s.totalOutputBytes < 0 {
		s.totalOutputBytes = 0
	}
	if removed > 0 {
		s.rev++
	}
	s.mu.Unlock()
	if removed > 0 {
		s.notifyDirty()
	}
	return removed
}

// TrimMemory responds to OS memory pressure (registered via
// app.RegisterTrimHook). Moderate pressure drops output buffers from idle
// sessions and halves total retained output; critical pressure evicts idle
// sessions and shrinks running output buffers to recent lines.
func (s *ActivityStore) TrimMemory(level app.MemoryPressure) {
	s.Flush()

	s.mu.Lock()
	changed := false
	switch level {
	case app.MemoryPressureCritical:
		for id, sess := range s.sessions {
			if len(sess.running) == 0 {
				for _, op := range sess.ops {
					s.totalOutputBytes -= op.bytes
				}
				delete(s.sessions, id)
				changed = true
				continue
			}
			for _, op := range sess.ops {
				if sess.running[op.request.OperationID] == op {
					maxLines := min(64, s.limits.MaxLinesPerOp)
					maxBytes := max(1, s.limits.MaxBytesPerOp/4)
					if s.trimOpLinesLocked(op, maxLines, maxBytes) {
						changed = true
					}
				} else if s.clearOpOutputLocked(op) {
					changed = true
				}
			}
			beforeOps := len(sess.ops)
			s.trimSessionOpsLocked(sess, max(1, s.limits.MaxOpsPerSession/8))
			if len(sess.ops) != beforeOps {
				changed = true
			}
		}
		if s.enforceGlobalOutputBudgetLocked(max(1, s.limits.MaxTotalOutputBytes/4)) {
			changed = true
		}
	default: // MemoryPressureModerate
		for _, sess := range s.sessions {
			if len(sess.running) == 0 {
				for _, op := range sess.ops {
					if s.clearOpOutputLocked(op) {
						changed = true
					}
				}
				continue
			}
			beforeOps := len(sess.ops)
			s.trimSessionOpsLocked(sess, max(1, s.limits.MaxOpsPerSession/4))
			if len(sess.ops) != beforeOps {
				changed = true
			}
		}
		if s.enforceGlobalOutputBudgetLocked(max(1, s.limits.MaxTotalOutputBytes/2)) {
			changed = true
		}
	}

	if s.totalOutputBytes < 0 {
		s.totalOutputBytes = 0
	}
	if changed {
		s.rev++
	}
	s.mu.Unlock()

	if changed {
		s.notifyDirty()
	}
}

// ActivitySnapshot returns an immutable, deep-copied snapshot of all sessions
// sorted latest-active first.
func (s *ActivityStore) ActivitySnapshot() ActivitySnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	ordered := make([]*activitySession, 0, len(s.sessions))
	for _, sess := range s.sessions {
		ordered = append(ordered, sess)
	}
	slices.SortFunc(ordered, func(left, right *activitySession) int {
		if order := right.lastAt.Compare(left.lastAt); order != 0 {
			return order
		}
		if left.seq < right.seq {
			return -1
		}
		if left.seq > right.seq {
			return 1
		}
		return 0
	})

	snap := ActivitySnapshot{
		Rev:              s.rev,
		TotalOutputBytes: s.totalOutputBytes,
		Sessions:         make([]ActivitySessionSnapshot, len(ordered)),
	}
	for i, sess := range ordered {
		runningCount := len(sess.running)
		snap.RunningCount += runningCount
		if sess.unread {
			snap.UnreadCount++
		}
		if runningCount == 0 {
			snap.IdleCount++
		}
		ops := make([]ActivityOperationSnapshot, len(sess.ops))
		for j, op := range sess.ops {
			lines := slices.Clone(op.lines)
			results := make([]ActivityResult, len(op.results))
			for k, r := range op.results {
				r.ExitCode = cloneIntPtr(r.ExitCode)
				results[k] = r
			}
			ops[j] = ActivityOperationSnapshot{
				OperationID:   op.request.OperationID,
				Tool:          op.request.Tool,
				Command:       op.request.Command,
				Path:          op.request.Path,
				LocalPath:     op.request.LocalPath,
				RequestText:   op.reqText,
				StartedAt:     op.request.At,
				Running:       sess.running[op.request.OperationID] == op,
				Queued:        op.queued,
				Lines:         lines,
				PendingStdout: pendingStreamPreview(op.streams[0].pending),
				PendingStderr: pendingStreamPreview(op.streams[1].pending),
				OutputBytes:   op.bytes,
				DroppedLines:  op.dropped,
				Results:       results,
			}
		}
		snap.Sessions[i] = ActivitySessionSnapshot{
			ID:           sess.id,
			Seq:          sess.seq,
			KeyID:        sess.keyID,
			KeyName:      sess.keyName,
			ConnectionID: sess.connectionID,
			Connection:   sanitizeConnection(sess.connection),
			LastAt:       sess.lastAt,
			Unread:       sess.unread,
			RunningCount: runningCount,
			Operations:   ops,
		}
	}
	return snap
}

func (s *ActivityStore) trimSessionsLocked() {
	for len(s.sessions) > s.limits.MaxSessions {
		var oldest *activitySession
		for _, sess := range s.sessions {
			if len(sess.running) > 0 {
				continue
			}
			if oldest == nil || sess.lastAt.Before(oldest.lastAt) || (sess.lastAt.Equal(oldest.lastAt) && sess.seq < oldest.seq) {
				oldest = sess
			}
		}
		if oldest == nil {
			return
		}
		for _, op := range oldest.ops {
			s.totalOutputBytes -= op.bytes
		}
		delete(s.sessions, oldest.id)
	}
}

func (s *ActivityStore) trimSessionOpsLocked(sess *activitySession, limit int) {
	excess := len(sess.ops) - limit
	if excess <= 0 {
		return
	}
	sess.ops = slices.DeleteFunc(sess.ops, func(op *activityOp) bool {
		if excess == 0 || sess.running[op.request.OperationID] == op {
			return false
		}
		s.totalOutputBytes -= op.bytes
		excess--
		return true
	})
}

func (s *ActivityStore) clearOpOutputLocked(op *activityOp) bool {
	if len(op.lines) == 0 && len(op.streams[0].pending) == 0 && len(op.streams[1].pending) == 0 {
		return false
	}
	op.dropped += len(op.lines)
	s.totalOutputBytes -= op.bytes
	op.lines = nil
	op.bytes = 0
	op.streams[0].pending = nil
	op.streams[1].pending = nil
	return true
}

func (s *ActivityStore) trimOpLinesLocked(op *activityOp, maxLines, maxBytes int) bool {
	drop := 0
	for drop < len(op.lines) && (len(op.lines)-drop > maxLines || op.bytes > maxBytes) {
		n := len(op.lines[drop].Text)
		op.bytes -= n
		s.totalOutputBytes -= n
		drop++
	}
	if drop > 0 {
		op.lines = slices.Clone(op.lines[drop:])
		op.dropped += drop
	}
	for i := range op.streams {
		st := &op.streams[i]
		if op.bytes > maxBytes && len(st.pending) > 0 {
			op.bytes -= len(st.pending)
			s.totalOutputBytes -= len(st.pending)
			st.pending = nil
			op.dropped++
			drop++
		}
	}
	return drop != 0
}

func (s *ActivityStore) enforceGlobalOutputBudgetLocked(budget int) bool {
	if s.totalOutputBytes <= budget {
		return false
	}
	changed := false
	// Pass 1: drop output buffers from oldest idle sessions first.
	ordered := make([]*activitySession, 0, len(s.sessions))
	for _, sess := range s.sessions {
		ordered = append(ordered, sess)
	}
	slices.SortFunc(ordered, func(left, right *activitySession) int {
		if order := left.lastAt.Compare(right.lastAt); order != 0 {
			return order
		}
		if left.seq < right.seq {
			return -1
		}
		if left.seq > right.seq {
			return 1
		}
		return 0
	})

	for _, sess := range ordered {
		if s.totalOutputBytes <= budget {
			return changed
		}
		if len(sess.running) > 0 {
			continue
		}
		for _, op := range sess.ops {
			if s.clearOpOutputLocked(op) {
				changed = true
			}
			if s.totalOutputBytes <= budget {
				return changed
			}
		}
	}

	// Pass 2: drop output buffers from finished operations in active sessions.
	for _, sess := range ordered {
		if s.totalOutputBytes <= budget {
			return changed
		}
		for _, op := range sess.ops {
			if sess.running[op.request.OperationID] == op {
				continue
			}
			if s.clearOpOutputLocked(op) {
				changed = true
			}
			if s.totalOutputBytes <= budget {
				return changed
			}
		}
	}

	// Pass 3: trim running operations, including unfinished lines.
	for _, sess := range ordered {
		if s.totalOutputBytes <= budget {
			return changed
		}
		for _, op := range sess.ops {
			keep := max(0, op.bytes-(s.totalOutputBytes-budget))
			if s.trimOpLinesLocked(op, s.limits.MaxLinesPerOp, keep) {
				changed = true
			}
			if s.totalOutputBytes <= budget {
				return changed
			}
		}
	}
	return changed
}

func (s *ActivityStore) writeOpOutputLocked(op *activityOp, streamIdx int, data []byte) {
	st := &op.streams[streamIdx]
	previous := len(st.pending)
	st.pending = append(st.pending, st.filter.filter(data, s.limits.MaxEscapeStringBytes)...)
	end := bytes.LastIndexByte(st.pending, '\n') + 1
	if len(st.pending)-end > s.limits.MaxLineBytes {
		end = len(st.pending)
		// Avoid splitting a multi-byte UTF-8 rune across chunk boundaries.
		for at := end - 1; at > end-utf8.UTFMax && at >= 0; at-- {
			if utf8.RuneStart(st.pending[at]) {
				if !utf8.FullRune(st.pending[at:]) {
					end = at
				}
				break
			}
		}
	}
	// Charge only the new tail here. Complete lines are counted after decoding.
	delta := len(st.pending) - end - previous
	op.bytes += delta
	s.totalOutputBytes += delta
	if end > 0 {
		s.addOpTextLocked(op, streamIdx == 1, st.pending[:end])
		st.pending = append(st.pending[:0], st.pending[end:]...)
		if cap(st.pending) > 4*s.limits.MaxLineBytes {
			st.pending = slices.Clone(st.pending)
		}
	}
	s.trimOpLinesLocked(op, s.limits.MaxLinesPerOp, s.limits.MaxBytesPerOp)
}

func (s *ActivityStore) flushOpStreamsLocked(op *activityOp) {
	for streamIdx := range op.streams {
		st := &op.streams[streamIdx]
		if len(st.pending) > 0 {
			op.bytes -= len(st.pending)
			s.totalOutputBytes -= len(st.pending)
			s.addOpTextLocked(op, streamIdx == 1, st.pending)
			st.pending = nil
		}
	}
	s.trimOpLinesLocked(op, s.limits.MaxLinesPerOp, s.limits.MaxBytesPerOp)
}

func (s *ActivityStore) addOpTextLocked(op *activityOp, stderr bool, raw []byte) {
	text := strings.ToValidUTF8(string(raw), "\uFFFD")
	ended := strings.HasSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\n")
	parts := strings.Split(text, "\n")
	for i, part := range parts {
		if i == len(parts)-1 && part == "" && !ended && len(parts) == 1 {
			continue
		}
		clean := strings.ReplaceAll(part, "\r", "")
		for _, chunk := range splitUTF8Bytes(clean, s.limits.MaxLineBytes) {
			op.lines = append(op.lines, ActivityLine{Text: chunk, Stderr: stderr})
			n := len(chunk)
			op.bytes += n
			s.totalOutputBytes += n
		}
	}
}

func splitUTF8Bytes(s string, limit int) []string {
	if limit <= 0 || len(s) <= limit {
		return []string{s}
	}
	var out []string
	for len(s) > 0 {
		if len(s) <= limit {
			out = append(out, s)
			break
		}
		cut := limit
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		if cut == 0 {
			_, cut = utf8.DecodeRuneInString(s)
		}
		out = append(out, s[:cut])
		s = s[cut:]
	}
	return out
}

func pendingStreamPreview(pending []byte) string {
	if len(pending) == 0 {
		return ""
	}
	return strings.ReplaceAll(strings.ToValidUTF8(string(pending), "\uFFFD"), "\r", "")
}

func sanitizeControlText(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return -1
		}
		return r
	}, value)
}

func sanitizeRequestText(event Activity) string {
	if event.Tool == "ssh_exec" {
		return sanitizeControlText(event.Command)
	}
	target := sanitizeControlText(event.Path)
	if event.LocalPath != "" {
		target += "  \u21c4  " + sanitizeControlText(event.LocalPath)
	}
	return target
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// activityFilter forwards command output with SGR color codes while stripping
// non-SGR escape sequences and unsafe control characters. Unterminated
// OSC/DCS/APC/PM/SOS strings reset cleanly at stringLimit bytes.
type activityFilter struct {
	state       int
	pending     []byte
	stringBytes int
}

const (
	filterGround = iota
	filterEscape
	filterCSI
	filterString
	filterStringEscape
)

func (f *activityFilter) filter(data []byte, stringLimit int) []byte {
	out := make([]byte, 0, len(data))
	for _, b := range data {
		switch f.state {
		case filterGround:
			switch {
			case b == 0x1b:
				f.state, f.pending = filterEscape, append(f.pending[:0], b)
			case b == '\n' || b == '\r' || b == '\t' || (b >= 0x20 && b != 0x7f):
				out = append(out, b)
			}
		case filterEscape:
			switch b {
			case '[':
				f.state, f.pending = filterCSI, append(f.pending, b)
			case ']', 'P', '_', '^', 'X':
				f.state, f.stringBytes = filterString, 0
			default:
				f.state = filterGround
			}
		case filterCSI:
			switch {
			case b >= 0x40 && b <= 0x7e:
				if b == 'm' {
					out = append(append(out, f.pending...), b)
				}
				f.state = filterGround
			case b == 0x1b:
				f.state, f.pending = filterEscape, append(f.pending[:0], b)
			case len(f.pending) < 64:
				f.pending = append(f.pending, b)
			default:
				f.state = filterGround
			}
		case filterString:
			switch b {
			case 0x07:
				f.state, f.stringBytes = filterGround, 0
			case 0x1b:
				f.stringBytes++
				if f.stringBytes >= stringLimit {
					f.state, f.stringBytes = filterGround, 0
				} else {
					f.state = filterStringEscape
				}
			default:
				f.stringBytes++
				if f.stringBytes >= stringLimit {
					f.state, f.stringBytes = filterGround, 0
				}
			}
		case filterStringEscape:
			if b == '\\' {
				f.state, f.stringBytes = filterGround, 0
			} else {
				f.stringBytes++
				if f.stringBytes >= stringLimit {
					f.state, f.stringBytes = filterGround, 0
				} else if b != 0x1b {
					f.state = filterString
				}
			}
		}
	}
	return out
}
