package transfer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
)

type conflictResult struct {
	action     ConflictAction
	applyAll   bool
	userCancel bool
	err        error
}

type conflictWaiter struct {
	taskID  int
	batchID int
	cancel  context.CancelFunc
	once    sync.Once
	done    chan conflictResult
}

func (w *conflictWaiter) deliver(res conflictResult) {
	w.once.Do(func() {
		w.done <- res
		close(w.done)
		w.cancel()
	})
}

// Service is the single serial owner of the transfer queue. All queue
// mutations are serialized under its internal mutex and all external callbacks
// (OpenClient, ResolveConflict, OnPersist, OnDirty, etc.) are invoked outside
// the mutex.
type Service struct {
	opts Options

	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu                   sync.Mutex
	queue                Queue[SessionSpec]
	rev                  uint64
	maxConcurrent        int
	maxQueueSize         int
	background           bool
	backgroundPaused     map[int]bool
	closed               bool
	activeWorkers        int
	persistRev           uint64
	persistInFlight      int
	persistRetryTimer    *time.Timer
	persistRetryAttempts int
	persistRetryBase     time.Duration
	drainingProfiles     map[string]bool
	activeConflicts      map[int]*conflictWaiter
	notifyCh             chan struct{}

	workers sync.WaitGroup

	persistMu      sync.Mutex
	persistCond    *sync.Cond
	persistQueue   []persistRequest
	persistClosed  bool
	persistStopped chan struct{}
}

// New creates a headless transfer scheduling Service with the supplied Options.
func New(opts Options) *Service {
	maxConcurrent := opts.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = DefaultMaxConcurrent
	}
	maxQueueSize := opts.MaxQueueSize
	if maxQueueSize <= 0 {
		maxQueueSize = DefaultMaxQueueSize
	}
	rootCtx, rootCancel := context.WithCancel(context.Background())
	s := &Service{
		opts:             opts,
		rootCtx:          rootCtx,
		rootCancel:       rootCancel,
		maxConcurrent:    maxConcurrent,
		maxQueueSize:     maxQueueSize,
		backgroundPaused: make(map[int]bool),
		drainingProfiles: make(map[string]bool),
		activeConflicts:  make(map[int]*conflictWaiter),
		notifyCh:         make(chan struct{}),
	}
	if opts.OnPersist != nil {
		s.persistStopped = make(chan struct{})
		s.persistCond = sync.NewCond(&s.persistMu)
		go s.persistLoop()
	}
	return s
}

// Close cancels all active workers, drains background persistence, and releases
// all service goroutines. Call PrepareQuit first if durable shutdown flushing
// is required.
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.queue.Quitting = true
	if s.persistRetryTimer != nil {
		s.persistRetryTimer.Stop()
		s.persistRetryTimer = nil
	}
	for _, task := range s.queue.Tasks {
		if task.Run != nil {
			task.Run.Cancel()
			task.Run.Request.Cancel()
		}
	}
	for _, waiter := range s.activeConflicts {
		waiter.deliver(conflictResult{err: ErrConflictCanceled})
	}
	s.bumpLocked()
	s.mu.Unlock()

	s.rootCancel()
	s.workers.Wait()

	if s.persistStopped != nil {
		s.persistMu.Lock()
		if !s.persistClosed {
			s.persistClosed = true
			s.persistCond.Broadcast()
		}
		s.persistMu.Unlock()
		<-s.persistStopped
	}
}

// SetMaxConcurrent updates the runtime concurrency limit (e.g. from
// RuntimeProfile or user preferences) and immediately schedules queued tasks if
// additional slots became available.
func (s *Service) SetMaxConcurrent(limit int) {
	if limit <= 0 {
		limit = DefaultMaxConcurrent
	}
	s.mu.Lock()
	if s.maxConcurrent == limit {
		s.mu.Unlock()
		return
	}
	s.maxConcurrent = limit
	s.scheduleLocked()
	s.bumpLocked()
	s.mu.Unlock()

	s.notifyDirty()
}

// SetStoreErr records an initial storage load error so subsequent persistence
// or shutdown flushes cannot overwrite an unreadable journal.
func (s *Service) SetStoreErr(err error) {
	s.mu.Lock()
	s.queue.StoreErr = err
	s.bumpLocked()
	s.mu.Unlock()
	s.notifyDirty()
}

// IsQuitting reports whether queue shutdown is in progress.
func (s *Service) IsQuitting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queue.Quitting
}

// Snapshot returns a deep-copied, immutable snapshot of the queue state with a
// monotonically increasing Rev.
func (s *Service) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	tasks := make([]TaskSnapshot, len(s.queue.Tasks))
	for i, task := range s.queue.Tasks {
		tasks[i] = snapshotTask(task)
	}
	return Snapshot{
		Rev:        s.rev,
		Tasks:      tasks,
		Summary:    Summarize(s.queue.Tasks),
		Quitting:   s.queue.Quitting,
		Background: s.background,
		StoreErr:   s.queue.StoreErr,
		WriteErr:   s.queue.WriteErr,
	}
}

// Task returns an immutable snapshot for a single task by ID.
func (s *Service) Task(id int) (TaskSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	task := s.findTaskLocked(id)
	if task == nil {
		return TaskSnapshot{}, false
	}
	return snapshotTask(task), true
}

// TasksForView returns immutable snapshots for desktop tasks attached to
// viewID.
func (s *Service) TasksForView(viewID string) []TaskSnapshot {
	if viewID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []TaskSnapshot
	for _, task := range s.queue.Tasks {
		if task.Session != nil && task.Session.ViewID == viewID {
			out = append(out, snapshotTask(task))
		}
	}
	return out
}

// DetachedCount returns the number of desktop tasks whose owning view is not
// present in activeViews.
func (s *Service) DetachedCount(activeViews map[string]bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, task := range s.queue.Tasks {
		viewID := ""
		if task.Session != nil {
			viewID = task.Session.ViewID
		}
		if viewID == "" || !activeViews[viewID] {
			count++
		}
	}
	return count
}

// AttachView binds the specified desktop tasks to viewID (and persists viewID
// as their RestoreID for tab recovery).
func (s *Service) AttachView(taskIDs []int, viewID string) {
	if viewID == "" || len(taskIDs) == 0 {
		return
	}
	wanted := make(map[int]bool, len(taskIDs))
	for _, id := range taskIDs {
		wanted[id] = true
	}
	s.mu.Lock()
	changed := false
	for _, task := range s.queue.Tasks {
		if !wanted[task.ID] || task.Session == nil {
			continue
		}
		if task.Session.ViewID != viewID || task.Session.RestoreID != viewID || task.View != task.Session {
			task.Session.ViewID = viewID
			task.Session.RestoreID = viewID
			task.View = task.Session
			changed = true
		}
	}
	if changed {
		_, _ = s.enqueuePersistLocked(nil, false, false)
		s.bumpLocked()
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

// ReconcileViews binds restored desktop tasks whose RestoreID is present in
// activeViews and detaches all other desktop tasks while preserving RestoreID
// for tab recovery.
func (s *Service) ReconcileViews(activeViews map[string]bool) {
	s.mu.Lock()
	changed := false
	for _, task := range s.queue.Tasks {
		if task.Session == nil {
			continue
		}
		targetView := ""
		if task.Session.RestoreID != "" && activeViews[task.Session.RestoreID] {
			targetView = task.Session.RestoreID
		}
		if targetView != "" {
			if task.Session.ViewID != targetView || task.View != task.Session {
				task.Session.ViewID = targetView
				task.View = task.Session
				changed = true
			}
		} else {
			if task.Session.ViewID != "" || task.View != nil {
				task.Session.ViewID = ""
				task.View = nil
				changed = true
			}
		}
	}
	if changed {
		s.bumpLocked()
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

// DetachView clears the live ViewID binding for desktop tasks belonging to
// viewID while preserving RestoreID for later recovery.
func (s *Service) DetachView(viewID string) {
	if viewID == "" {
		return
	}
	s.mu.Lock()
	changed := false
	for _, task := range s.queue.Tasks {
		if task.Session == nil || task.Session.ViewID != viewID {
			continue
		}
		task.Session.ViewID = ""
		task.View = nil
		changed = true
	}
	if changed {
		s.bumpLocked()
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

// AckFailureNotice clears the FailureNotice flag on a task after the UI has
// surfaced its notification.
func (s *Service) AckFailureNotice(id int) {
	s.mu.Lock()
	task := s.findTaskLocked(id)
	changed := false
	if task != nil && task.FailureNotice {
		task.FailureNotice = false
		s.bumpLocked()
		changed = true
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

// HasActiveForProfile reports whether any queued, running, paused, or cleanup
// task currently references profileID.
func (s *Service) HasActiveForProfile(profileID string) bool {
	if profileID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, task := range s.queue.Tasks {
		if !matchesProfile(task.Session, profileID) {
			continue
		}
		if task.State != Done || task.Run != nil || task.CleanupPending || task.RemoveRequested {
			return true
		}
	}
	return false
}

// ActiveCount returns the number of currently executing transfer/cleanup
// workers.
func (s *Service) ActiveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeWorkers
}

// Enqueue validates and adds a single desktop transfer task to the queue.
func (s *Service) Enqueue(req EnqueueRequest) (TaskSnapshot, error) {
	if check := s.opts.CheckAdmission; check != nil {
		if err := check(); err != nil {
			return TaskSnapshot{}, err
		}
	}
	owner := req.Owner
	if owner == "" {
		owner = OwnerDesktop
	}
	if owner != OwnerDesktop {
		return TaskSnapshot{}, fmt.Errorf("unknown transfer owner %q", owner)
	}

	sourcePath, entry, err := normalizeEnqueueItem(req.Session, req.SourceRemote, req.SourcePath, req.TargetPath, req.Entry)
	if err != nil {
		return TaskSnapshot{}, err
	}

	waitDurable := req.WaitDurable && s.opts.OnPersist != nil

	s.mu.Lock()
	if err := s.checkEnqueueLocked(req.Session); err != nil {
		s.mu.Unlock()
		return TaskSnapshot{}, err
	}

	spec := prepareSessionSpec(req.Session)
	var batch *Batch
	if req.BatchID > 0 {
		batch = s.findBatchLocked(req.BatchID)
	}
	if batch == nil {
		batch = s.queue.NewBatch(ParsePolicy(req.ConflictPolicy))
	}

	task := s.buildTaskLocked(spec, req.SourceRemote, sourcePath, req.TargetPath, entry)
	s.queue.Enqueue(task, batch)
	snap := snapshotTask(task)
	s.bumpLocked()

	persistDone, persistErr := s.enqueuePersistLocked(req.Context, false, waitDurable, task)
	if persistErr != nil {
		s.removeTaskPointerLocked(task)
		s.bumpLocked()
		s.mu.Unlock()
		s.notifyDirty()
		return TaskSnapshot{}, persistErr
	}
	if s.opts.OnPersist == nil {
		s.scheduleLocked()
	}
	s.mu.Unlock()

	if waitDurable && persistDone != nil {
		err := s.waitAdmission(req.Context, persistDone)
		if err != nil {
			s.notifyDirty()
			return TaskSnapshot{}, err
		}
		s.mu.Lock()
		if current := s.findTaskLocked(task.ID); current != nil {
			snap = snapshotTask(current)
		}
		s.mu.Unlock()
	}

	s.notifyDirty()
	return snap, nil
}

// EnqueueBatch validates and enqueues multiple entries sharing one SessionSpec
// snapshot and one conflict-policy Batch.
func (s *Service) EnqueueBatch(req EnqueueBatchRequest) ([]TaskSnapshot, error) {
	if check := s.opts.CheckAdmission; check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	if len(req.Entries) == 0 {
		return nil, nil
	}
	owner := req.Owner
	if owner == "" {
		owner = OwnerDesktop
	}
	if owner != OwnerDesktop {
		return nil, fmt.Errorf("EnqueueBatch only supports %q owner", OwnerDesktop)
	}

	type preparedItem struct {
		sourcePath string
		entry      fileclient.Entry
	}
	items := make([]preparedItem, 0, len(req.Entries))
	for _, item := range req.Entries {
		src, entry, err := normalizeEnqueueItem(req.Session, req.SourceRemote, item.SourcePath, req.TargetPath, item.Entry)
		if err != nil {
			return nil, err
		}
		items = append(items, preparedItem{sourcePath: src, entry: entry})
	}

	waitDurable := req.WaitDurable && s.opts.OnPersist != nil

	s.mu.Lock()
	if err := s.checkEnqueueLocked(req.Session); err != nil {
		s.mu.Unlock()
		return nil, err
	}

	spec := prepareSessionSpec(req.Session)
	batch := s.queue.NewBatch(ParsePolicy(req.ConflictPolicy))
	tasks := make([]*Task[SessionSpec], 0, len(items))
	snaps := make([]TaskSnapshot, 0, len(items))
	for _, item := range items {
		task := s.buildTaskLocked(spec, req.SourceRemote, item.sourcePath, req.TargetPath, item.entry)
		s.queue.Enqueue(task, batch)
		tasks = append(tasks, task)
		snaps = append(snaps, snapshotTask(task))
	}
	s.bumpLocked()

	persistDone, persistErr := s.enqueuePersistLocked(req.Context, false, waitDurable, tasks...)
	if persistErr != nil {
		for _, task := range tasks {
			s.removeTaskPointerLocked(task)
		}
		s.bumpLocked()
		s.mu.Unlock()
		s.notifyDirty()
		return nil, persistErr
	}
	if s.opts.OnPersist == nil {
		s.scheduleLocked()
	}
	s.mu.Unlock()

	if waitDurable && persistDone != nil {
		if err := s.waitAdmission(req.Context, persistDone); err != nil {
			s.notifyDirty()
			return nil, err
		}
		s.mu.Lock()
		for i, task := range tasks {
			if current := s.findTaskLocked(task.ID); current != nil {
				snaps[i] = snapshotTask(current)
			}
		}
		s.mu.Unlock()
	}

	s.notifyDirty()
	return snaps, nil
}

// Pause pauses an owned queued or running task. Pausing an already paused, done,
// failed, or removal-pending task is a benign no-op.
func (s *Service) Pause(id int, owner Owner) error {
	s.mu.Lock()
	task := s.findTaskLocked(id)
	if task == nil || ownerOf(task) != owner {
		s.mu.Unlock()
		return ErrTaskNotFound
	}
	changed := task.Pause()
	if changed {
		delete(s.backgroundPaused, id)
		s.cancelConflictLocked(id)
		_, _ = s.enqueuePersistLocked(nil, false, false)
		s.bumpLocked()
	}
	s.mu.Unlock()

	if changed {
		s.notifyDirty()
	}
	return nil
}

// Resume returns a paused, failed, or cleanup-pending task back to the
// scheduling queue.
func (s *Service) Resume(id int, owner Owner) error {
	return s.resumeByID(id, owner, false)
}

// Retry retries a failed or cleanup-pending task by ID.
func (s *Service) Retry(id int, owner Owner) error {
	return s.resumeByID(id, owner, true)
}

func (s *Service) resumeByID(id int, owner Owner, retryOnly bool) error {
	if check := s.opts.CheckAdmission; check != nil {
		if err := check(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	task := s.findTaskLocked(id)
	if task == nil || ownerOf(task) != owner {
		s.mu.Unlock()
		return ErrTaskNotFound
	}
	if s.closed || s.queue.Quitting {
		s.mu.Unlock()
		return errcode.New("messageTheTransferQueueIsUnavailableOrAtCapacity")
	}
	if s.isDrainingProfileLocked(task.Session) {
		s.mu.Unlock()
		return errcode.New("sessionUnavailableForTransfer")
	}
	if retryOnly && task.State != Failed && !task.CleanupPending {
		s.mu.Unlock()
		return nil
	}

	changed := false
	if task.CleanupPending {
		changed = s.cancelTaskLocked(task)
	} else {
		changed = task.Resume()
	}
	if changed {
		delete(s.backgroundPaused, id)
		_, _ = s.enqueuePersistLocked(nil, false, false)
		if s.opts.OnPersist == nil {
			s.scheduleLocked()
		}
		s.bumpLocked()
	}
	s.mu.Unlock()

	if changed {
		s.notifyDirty()
	}
	return nil
}

// Remove cancels and removes a task by ID. If temporary staging files remain on
// the destination, the task enters cleanup and is deleted once cleanup succeeds.
func (s *Service) Remove(id int, owner Owner) error {
	s.mu.Lock()
	task := s.findTaskLocked(id)
	if task == nil || ownerOf(task) != owner {
		s.mu.Unlock()
		return ErrTaskNotFound
	}
	if s.closed || s.queue.Quitting {
		s.mu.Unlock()
		return errcode.New("messageTheTransferQueueIsUnavailableOrAtCapacity")
	}
	changed := false
	if task.State == Done && task.Run == nil && !task.CleanupPending {
		s.removeTaskPointerLocked(task)
		changed = true
	} else if s.cancelTaskLocked(task) {
		changed = true
		s.cancelConflictLocked(id)
	}
	if changed {
		delete(s.backgroundPaused, id)
		_, _ = s.enqueuePersistLocked(nil, false, false)
		if s.opts.OnPersist == nil {
			s.scheduleLocked()
		}
		s.bumpLocked()
	}
	s.mu.Unlock()

	if changed {
		s.notifyDirty()
	}
	return nil
}

// PauseAll pauses all queued and running tasks for viewID (or all desktop tasks
// when viewID is empty).
func (s *Service) PauseAll(viewID string) {
	s.mu.Lock()
	changed := false
	for _, task := range s.queue.Tasks {
		if viewID != "" && (task.Session == nil || task.Session.ViewID != viewID) {
			continue
		}
		if task.Pause() {
			delete(s.backgroundPaused, task.ID)
			s.cancelConflictLocked(task.ID)
			changed = true
		}
	}
	if changed {
		_, _ = s.enqueuePersistLocked(nil, false, false)
		s.bumpLocked()
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

// ResumeAll resumes all paused tasks for viewID (or all desktop tasks when
// viewID is empty).
func (s *Service) ResumeAll(viewID string) {
	s.mu.Lock()
	if s.closed || s.queue.Quitting {
		s.mu.Unlock()
		return
	}
	changed := false
	for _, task := range s.queue.Tasks {
		if viewID != "" && (task.Session == nil || task.Session.ViewID != viewID) {
			continue
		}
		if task.State != Paused || s.isDrainingProfileLocked(task.Session) {
			continue
		}
		if task.Resume() {
			delete(s.backgroundPaused, task.ID)
			changed = true
		}
	}
	if changed {
		_, _ = s.enqueuePersistLocked(nil, false, false)
		if s.opts.OnPersist == nil {
			s.scheduleLocked()
		}
		s.bumpLocked()
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

// ClearFinished removes completed desktop tasks for viewID, or for all views when empty.
func (s *Service) ClearFinished(viewID string) {
	s.mu.Lock()
	before := len(s.queue.Tasks)
	s.queue.Tasks = slices.DeleteFunc(s.queue.Tasks, func(task *Task[SessionSpec]) bool {
		if task.State != Done || task.Run != nil {
			return false
		}
		if viewID == "" {
			return true
		}
		return task.Session != nil && task.Session.ViewID == viewID
	})
	changed := len(s.queue.Tasks) != before
	if changed {
		_, _ = s.enqueuePersistLocked(nil, false, false)
		s.bumpLocked()
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

// CancelByProfile cancels every task referencing profileID, blocks new enqueue
// or resume requests for that profile, and waits until all matching active
// workers and temporary-file cleanups have drained cleanly. Used by the
// app.DeleteSite saga.
func (s *Service) CancelByProfile(ctx context.Context, profileID string) error {
	if profileID == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	if s.closed || s.queue.Quitting || s.drainingProfiles[profileID] {
		s.mu.Unlock()
		return errcode.New("messageProcessing2")
	}
	if s.queue.StoreErr != nil {
		err := s.queue.StoreErr
		s.mu.Unlock()
		return err
	}
	s.drainingProfiles[profileID] = true

	for _, task := range slices.Clone(s.queue.Tasks) {
		if !matchesProfile(task.Session, profileID) {
			continue
		}
		delete(s.backgroundPaused, task.ID)
		if task.State == Done && task.Run == nil && !task.CleanupPending && !task.RemoveRequested {
			s.removeTaskPointerLocked(task)
			continue
		}
		if s.cancelTaskLocked(task) {
			s.cancelConflictLocked(task.ID)
		}
	}
	// Persist unconditionally so retrying after a prior WriteErr clears it and
	// lets cleanup workers run.
	firstPersist, persistErr := s.enqueuePersistLocked(ctx, false, s.opts.OnPersist != nil)
	if s.opts.OnPersist == nil {
		s.scheduleLocked()
	}
	s.bumpLocked()
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.drainingProfiles, profileID)
		s.bumpLocked()
		s.mu.Unlock()
		s.notifyDirty()
	}()

	s.notifyDirty()

	if persistErr != nil {
		return persistErr
	}
	if firstPersist != nil {
		select {
		case err := <-firstPersist:
			if err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		case <-s.rootCtx.Done():
			return s.rootCtx.Err()
		}
	}

	for {
		s.mu.Lock()
		if s.queue.StoreErr != nil {
			err := s.queue.StoreErr
			s.mu.Unlock()
			return err
		}
		if s.queue.WriteErr != nil && s.persistInFlight == 0 {
			err := s.queue.WriteErr
			s.mu.Unlock()
			return err
		}
		remaining := 0
		blocked := false
		for _, task := range s.queue.Tasks {
			if !matchesProfile(task.Session, profileID) {
				continue
			}
			remaining++
			if task.Run == nil && !task.RemoveRequested {
				blocked = true
				break
			}
		}
		if blocked {
			s.mu.Unlock()
			return errcode.New("sessionTransferCleanupBlocked")
		}
		if remaining == 0 && s.persistInFlight == 0 {
			if s.opts.OnPersist == nil {
				s.mu.Unlock()
				return nil
			}
			finalPersist, err := s.enqueuePersistLocked(ctx, false, true)
			s.mu.Unlock()
			if err != nil {
				return err
			}
			select {
			case err := <-finalPersist:
				return err
			case <-ctx.Done():
				return ctx.Err()
			case <-s.rootCtx.Done():
				return s.rootCtx.Err()
			}
		}
		ch := s.notifyCh
		s.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		case <-s.rootCtx.Done():
			return s.rootCtx.Err()
		}
	}
}

// PrepareQuit enters quitting state, pauses running/queued tasks, cancels all
// active runs and interactive conflict prompts, waits for all workers to
// relinquish their manifests, and flushes durable queue state. If flushing fails
// or ctx expires, Quitting is rolled back so paused tasks remain usable.
func (s *Service) PrepareQuit(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.queue.Quitting = true
	for _, task := range s.queue.Tasks {
		if task.State == Running || task.State == Queued {
			task.State = Paused
			task.Speed = 0
		}
		if task.Run != nil {
			task.Run.Cancel()
			task.Run.Request.Cancel()
		}
	}
	for _, waiter := range s.activeConflicts {
		waiter.deliver(conflictResult{err: ErrConflictCanceled})
	}
	s.bumpLocked()
	s.mu.Unlock()
	s.notifyDirty()

	rollbackQuit := func(err error) error {
		s.CancelPrepareQuit()
		return err
	}

	// Wait until every active worker has finished and released its manifest.
	for {
		s.mu.Lock()
		allIdle := s.activeWorkers == 0
		if allIdle {
			for _, task := range s.queue.Tasks {
				if task.Run != nil {
					allIdle = false
					break
				}
			}
		}
		if allIdle {
			s.mu.Unlock()
			break
		}
		ch := s.notifyCh
		s.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return rollbackQuit(ctx.Err())
		case <-s.rootCtx.Done():
			return rollbackQuit(s.rootCtx.Err())
		}
	}

	s.mu.Lock()
	if s.queue.StoreErr != nil {
		if len(s.queue.Tasks) == 0 {
			s.mu.Unlock()
			return nil
		}
		storeErr := s.queue.StoreErr
		s.mu.Unlock()
		return rollbackQuit(errcode.Wrap("messageTransferHistoryCouldNotBeReadOverwritingBlocked", storeErr))
	}
	if s.opts.OnPersist == nil {
		s.mu.Unlock()
		return nil
	}
	done, err := s.enqueuePersistLocked(ctx, true, true)
	s.mu.Unlock()
	if err != nil {
		return rollbackQuit(errcode.Wrap("messageInvalidTransferHistoryState", err))
	}

	select {
	case err := <-done:
		if err != nil {
			return rollbackQuit(err)
		}
		return nil
	case <-ctx.Done():
		return rollbackQuit(ctx.Err())
	case <-s.rootCtx.Done():
		return rollbackQuit(s.rootCtx.Err())
	}
}

// CancelPrepareQuit allows more work after an aborted shutdown. Transfers
// already paused during preparation remain paused for the user to resume.
func (s *Service) CancelPrepareQuit() {
	s.mu.Lock()
	if s.closed || !s.queue.Quitting {
		s.mu.Unlock()
		return
	}
	s.queue.Quitting = false
	s.bumpLocked()
	s.mu.Unlock()
	s.notifyDirty()
}

// OnBackground suspends queue scheduling when the application moves to the
// background (mobile/Pad lifecycle), pausing active non-cleanup transfers and
// waiting (bounded by ctx) for their checkpoints to flush.
func (s *Service) OnBackground(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	if s.background || s.closed || s.queue.Quitting {
		s.mu.Unlock()
		return
	}
	s.background = true
	pausedAny := false
	for _, task := range s.queue.Tasks {
		if task.Run == nil || task.RemoveRequested || task.CleanupPending || task.State != Running {
			continue
		}
		if task.Pause() {
			s.backgroundPaused[task.ID] = true
			s.cancelConflictLocked(task.ID)
			pausedAny = true
		}
	}
	s.bumpLocked()
	s.mu.Unlock()

	s.notifyDirty()

	if !pausedAny {
		return
	}

	// Wait for background-paused workers to flush checkpoints and release runs.
	for {
		s.mu.Lock()
		stillRunning := false
		for id := range s.backgroundPaused {
			if task := s.findTaskLocked(id); task != nil && task.Run != nil {
				stillRunning = true
				break
			}
		}
		if !stillRunning {
			if s.opts.OnPersist != nil {
				done, err := s.enqueuePersistLocked(ctx, false, true)
				s.mu.Unlock()
				if err == nil && done != nil {
					select {
					case <-done:
					case <-ctx.Done():
					case <-s.rootCtx.Done():
					}
				}
				return
			}
			s.mu.Unlock()
			return
		}
		ch := s.notifyCh
		s.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return
		case <-s.rootCtx.Done():
			return
		}
	}
}

// OnForeground resumes queue scheduling after returning from background,
// automatically re-queuing tasks that were paused by OnBackground while leaving
// user-paused tasks paused.
func (s *Service) OnForeground() {
	s.mu.Lock()
	if !s.background || s.closed || s.queue.Quitting {
		s.mu.Unlock()
		return
	}
	s.background = false
	pausedIDs := s.backgroundPaused
	s.backgroundPaused = make(map[int]bool)

	resumedAny := false
	for id := range pausedIDs {
		task := s.findTaskLocked(id)
		if task == nil || task.State != Paused || task.RemoveRequested || task.CleanupPending {
			continue
		}
		if s.isDrainingProfileLocked(task.Session) {
			continue
		}
		if task.Resume() {
			resumedAny = true
		}
	}
	s.bumpLocked()
	if resumedAny {
		_, _ = s.enqueuePersistLocked(nil, false, false)
	}
	if !resumedAny || s.opts.OnPersist == nil {
		s.scheduleLocked()
	}
	s.mu.Unlock()

	s.notifyDirty()
}

// ---------- Internal Scheduling, Worker Execution & Conflict Handling ----------

func (s *Service) scheduleLocked() {
	if s.closed || s.queue.Quitting || s.background || s.queue.StoreErr != nil || s.queue.WriteErr != nil {
		return
	}
	started := false
	needsPassword := func(spec *SessionSpec) bool {
		if spec == nil {
			return false
		}
		if s.opts.NeedsPassword != nil {
			return s.opts.NeedsPassword(cloneSessionSpec(*spec))
		}
		return spec.Endpoint.Protocol == "ftp" && spec.Endpoint.Auth != "anonymous" && !spec.Endpoint.PasswordSaved
	}
	s.queue.Schedule(s.maxConcurrent, s.opts.OnPersist != nil, needsPassword, func(task *Task[SessionSpec], cleanup bool) {
		started = true
		s.startTaskLocked(task, cleanup)
	})
	if started {
		s.bumpLocked()
		_, _ = s.enqueuePersistLocked(nil, false, false)
	}
}

func (s *Service) startTaskLocked(task *Task[SessionSpec], cleanup bool) {
	run := task.Begin(s.rootCtx, cleanup)
	job := task.Job
	if job.DestinationKey == "" {
		job.DestinationKey = "local"
		if !job.SourceRemote && task.Session != nil {
			h := task.Session.Endpoint
			job.DestinationKey = fmt.Sprintf("%q/%q/%q/%d", h.Protocol, h.User, strings.ToLower(h.Host), h.Port)
		}
	}

	run.Journal = func() error { return s.journalManifest(task.ID, run, job) }
	run.JournalNode = func(node *Node) error { return s.journalNode(task.ID, run, job, node) }
	run.DestinationChanged = func(sourceRemote bool, destination string) {
		s.handleDestinationChanged(task, run, sourceRemote, destination)
	}
	run.ProgressChanged = func(bytes, total int64, speed float64) {
		s.handleProgressChanged(task, run, bytes, total, speed)
	}
	run.ResolveConflict = func(ctx context.Context, dir string, entry fileclient.Entry) (int, error) {
		return s.resolveConflict(ctx, task, run, job, dir, entry)
	}

	needRemote := !(cleanup && job.SourceRemote)
	if !needRemote {
		run.AwaitingClient = false
	}

	var spec SessionSpec
	if task.Session != nil {
		spec = cloneSessionSpec(*task.Session)
	}
	locks := &s.queue.Locks

	s.activeWorkers++
	s.workers.Add(1)

	go s.runWorker(task, run, job, locks, spec, cleanup, needRemote)
}

func (s *Service) runWorker(
	task *Task[SessionSpec],
	run *Run,
	job *Job,
	locks *Locks,
	spec SessionSpec,
	cleanup bool,
	needRemote bool,
) {
	defer s.workers.Done()

	var openWG sync.WaitGroup
	workDone := make(chan struct{})
	if needRemote {
		openWG.Add(1)
		go func() {
			defer openWG.Done()
			var client fileclient.Client
			var openErr error
			if s.opts.OpenClient == nil {
				openErr = errors.New("transfer client opener is not configured")
			} else {
				client, openErr = s.opts.OpenClient(run.Context, spec)
			}
			if run.Context.Err() != nil {
				if client != nil {
					_ = client.Close()
					client = nil
				}
				if openErr == nil {
					openErr = run.Context.Err()
				}
			}
			s.markClientReady(task, run)
			select {
			case run.Ready <- ClientResult{Client: client, Err: openErr}:
			case <-workDone:
				if client != nil {
					_ = client.Close()
				}
			}
		}()
	}

	err := run.Work(job, locks, cleanup, nil)
	// Stop any in-flight OpenClient once Work exits (for instance if
	// opening the local directory failed before reading run.Ready).
	run.Cancel()
	close(workDone)
	openWG.Wait()
	select {
	case res := <-run.Ready:
		if res.Client != nil {
			_ = res.Client.Close()
		}
	default:
	}

	if journalErr := run.Journal(); journalErr != nil {
		err = errors.Join(err, errcode.Wrap("messageSaveTransferCheckpoint", journalErr))
	}

	s.finishTask(task, run, cleanup, err)
}

func (s *Service) markClientReady(task *Task[SessionSpec], run *Run) {
	s.mu.Lock()
	if task.Run == run && run.AwaitingClient {
		run.AwaitingClient = false
		s.scheduleLocked()
	}
	s.mu.Unlock()
}

func (s *Service) finishTask(task *Task[SessionSpec], run *Run, cleanup bool, err error) {
	var completedSnap *TaskSnapshot

	s.mu.Lock()
	s.activeWorkers--
	if task.Run != run {
		s.bumpLocked()
		s.mu.Unlock()
		return
	}

	s.cancelConflictLocked(task.ID)

	// Resume may already have requeued the task while the old run was saving.
	finishErr := err
	if !cleanup && errors.Is(err, ErrConflictCanceled) && !task.RemoveRequested &&
		(task.State == Paused || task.State == Queued || s.queue.Quitting) && run.Context.Err() != nil {
		finishErr = run.Context.Err()
	}

	completed := s.queue.Finish(task, run, cleanup, finishErr)
	if completed {
		snap := snapshotTask(task)
		completedSnap = &snap
	}

	if !s.queue.Quitting {
		_, _ = s.enqueuePersistLocked(nil, false, false)
	}
	s.scheduleLocked()
	s.bumpLocked()
	s.mu.Unlock()

	if completedSnap != nil && s.opts.OnTaskComplete != nil {
		s.opts.OnTaskComplete(*completedSnap)
	}
	s.notifyDirty()
}

func (s *Service) handleDestinationChanged(task *Task[SessionSpec], run *Run, sourceRemote bool, destination string) {
	name := Base(!sourceRemote, destination)
	dir := Dir(!sourceRemote, destination)
	s.mu.Lock()
	changed := false
	if task.Run == run {
		task.Entry.Name = name
		task.TargetPath = dir
		s.bumpLocked()
		changed = true
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

func (s *Service) handleProgressChanged(task *Task[SessionSpec], run *Run, bytes, total int64, speed float64) {
	s.mu.Lock()
	changed := false
	if task.Run == run && run.Context.Err() == nil {
		task.Transferred = bytes
		task.Total = total
		task.Speed = speed
		s.bumpLocked()
		changed = true
	}
	s.mu.Unlock()
	if changed {
		s.notifyDirty()
	}
}

func (s *Service) resolveConflict(
	ctx context.Context,
	task *Task[SessionSpec],
	run *Run,
	job *Job,
	dir string,
	entry fileclient.Entry,
) (int, error) {
	if policy := int(job.Batch.Policy.Load()); policy != 0 {
		return policy, nil
	}

	s.mu.Lock()
	if policy := int(job.Batch.Policy.Load()); policy != 0 {
		s.mu.Unlock()
		return policy, nil
	}
	if s.opts.ResolveConflict == nil || s.closed || s.queue.Quitting ||
		task.Run != run || task.RemoveRequested || task.State == Paused || ctx.Err() != nil {
		s.mu.Unlock()
		return 0, ErrConflictCanceled
	}

	owner := ownerOf(task)
	var conflictCtx context.Context
	var cancelConflict context.CancelFunc
	if s.opts.ConflictTimeout > 0 {
		conflictCtx, cancelConflict = context.WithTimeout(ctx, s.opts.ConflictTimeout)
	} else {
		conflictCtx, cancelConflict = context.WithCancel(ctx)
	}
	waiter := &conflictWaiter{
		taskID:  task.ID,
		batchID: job.Batch.ID,
		cancel:  cancelConflict,
		done:    make(chan conflictResult, 1),
	}
	s.activeConflicts[task.ID] = waiter

	viewID := ""
	if task.Session != nil {
		viewID = task.Session.ViewID
	}
	req := ConflictRequest{
		TaskID:       task.ID,
		BatchID:      job.Batch.ID,
		Owner:        ownerOf(task),
		ViewID:       viewID,
		ProfileID:    effectiveProfileID(task.Session),
		SourceRemote: task.SourceRemote,
		TargetDir:    dir,
		Entry:        entry,
	}
	resolver := s.opts.ResolveConflict
	s.mu.Unlock()

	defer func() {
		cancelConflict()
		s.mu.Lock()
		if s.activeConflicts[task.ID] == waiter {
			delete(s.activeConflicts, task.ID)
		}
		s.mu.Unlock()
	}()

	go func() {
		decision, err := resolver(conflictCtx, req)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrConflictCanceled) {
				waiter.deliver(conflictResult{err: ErrConflictCanceled})
				return
			}
			waiter.deliver(conflictResult{err: err})
			return
		}
		if decision.Action == ConflictPause {
			waiter.deliver(conflictResult{action: ConflictPause})
			return
		}
		if decision.Action < ConflictOverwrite || decision.Action > ConflictRename {
			waiter.deliver(conflictResult{err: ErrConflictCanceled, userCancel: true})
			return
		}
		waiter.deliver(conflictResult{action: decision.Action, applyAll: decision.ApplyAll})
	}()

	var res conflictResult
	select {
	case res = <-waiter.done:
	case <-conflictCtx.Done():
		waiter.deliver(conflictResult{err: ErrConflictCanceled})
		res = <-waiter.done
	}

	if res.err != nil {
		if res.userCancel {
			s.cancelBatchConflict(job.Batch, task.ID)
		}
		return 0, res.err
	}

	if res.action == ConflictPause {
		if err := s.Pause(task.ID, owner); err != nil {
			return 0, err
		}
		return 0, context.Canceled
	}
	if res.applyAll {
		s.applyBatchConflictPolicy(job.Batch, res.action)
	}
	return int(res.action), nil
}

func (s *Service) applyBatchConflictPolicy(batch *Batch, action ConflictAction) {
	s.mu.Lock()
	batch.Policy.Store(int32(action))
	for _, waiter := range s.activeConflicts {
		if waiter.batchID == batch.ID {
			waiter.deliver(conflictResult{action: action})
		}
	}
	_, _ = s.enqueuePersistLocked(nil, false, false)
	s.bumpLocked()
	s.mu.Unlock()
	s.notifyDirty()
}

func (s *Service) cancelBatchConflict(batch *Batch, originTaskID int) {
	s.mu.Lock()
	tasks := slices.Clone(s.queue.Tasks)
	// Pause queued rows of this batch first so cancelling siblings cannot start
	// another row of the same cancelled batch.
	for _, task := range tasks {
		if task.Job != nil && task.Job.Batch == batch && task.State == Queued {
			task.State = Paused
		}
	}
	for id, waiter := range s.activeConflicts {
		if waiter.batchID == batch.ID && id != originTaskID {
			waiter.deliver(conflictResult{err: ErrConflictCanceled})
		}
	}
	changed := false
	for _, task := range tasks {
		if task.Job != nil && task.Job.Batch == batch && task.State != Done {
			if s.cancelTaskLocked(task) {
				changed = true
			}
		}
	}
	if changed {
		_, _ = s.enqueuePersistLocked(nil, false, false)
		s.bumpLocked()
	}
	s.mu.Unlock()

	if changed {
		s.notifyDirty()
	}
}

func (s *Service) cancelConflictLocked(taskID int) {
	if waiter, ok := s.activeConflicts[taskID]; ok {
		waiter.deliver(conflictResult{err: ErrConflictCanceled})
	}
}

// ---------- Internal Helpers ----------

func (s *Service) checkEnqueueLocked(spec SessionSpec) error {
	if s.closed || s.queue.Quitting {
		return errcode.New("messageTheTransferQueueIsUnavailableOrAtCapacity")
	}
	if s.isDrainingProfileLocked(&spec) {
		return errcode.New("sessionUnavailableForTransfer")
	}
	if s.opts.OnPersist != nil && s.queue.StoreErr != nil {
		return errcode.Wrap("messageTransferStorageIsUnavailable", s.queue.StoreErr)
	}
	return nil
}

func (s *Service) isDrainingProfileLocked(spec *SessionSpec) bool {
	if spec == nil {
		return false
	}
	if spec.ProfileID != "" && s.drainingProfiles[spec.ProfileID] {
		return true
	}
	if spec.Endpoint.ID != "" && s.drainingProfiles[spec.Endpoint.ID] {
		return true
	}
	return false
}

func (s *Service) buildTaskLocked(
	spec *SessionSpec,
	sourceRemote bool,
	sourcePath, targetPath string,
	entry fileclient.Entry,
) *Task[SessionSpec] {
	var view *SessionSpec
	if spec.ViewID != "" {
		view = spec
	}
	return &Task[SessionSpec]{
		Session:      spec,
		View:         view,
		SourceRemote: sourceRemote,
		SourcePath:   sourcePath,
		TargetPath:   targetPath,
		Entry:        entry,
	}
}

func (s *Service) findTaskLocked(id int) *Task[SessionSpec] {
	for _, task := range s.queue.Tasks {
		if task.ID == id {
			return task
		}
	}
	return nil
}

func (s *Service) findBatchLocked(batchID int) *Batch {
	for _, task := range s.queue.Tasks {
		if task.Job != nil && task.Job.Batch != nil && task.Job.Batch.ID == batchID {
			return task.Job.Batch
		}
	}
	return nil
}

func (s *Service) cancelTaskLocked(task *Task[SessionSpec]) bool {
	return s.queue.Cancel(task)
}

func (s *Service) removeTaskPointerLocked(target *Task[SessionSpec]) bool {
	before := len(s.queue.Tasks)
	s.queue.Tasks = slices.DeleteFunc(s.queue.Tasks, func(candidate *Task[SessionSpec]) bool {
		return candidate == target
	})
	return len(s.queue.Tasks) != before
}

func (s *Service) bumpLocked() {
	s.rev++
	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
}

func (s *Service) notifyDirty() {
	if s.opts.OnDirty != nil {
		s.opts.OnDirty()
	}
}

func prepareSessionSpec(spec SessionSpec) *SessionSpec {
	cloned := cloneSessionSpec(spec)
	if cloned.RestoreID == "" && cloned.ViewID != "" {
		cloned.RestoreID = cloned.ViewID
	}
	return &cloned
}

func normalizeEnqueueItem(spec SessionSpec, sourceRemote bool, sourcePath, targetPath string, entry fileclient.Entry) (string, fileclient.Entry, error) {
	if sourcePath == "" {
		dir := spec.LocalDir
		if sourceRemote {
			dir = spec.RemoteDir
		}
		if dir != "" && entry.Name != "" {
			sourcePath = Join(sourceRemote, dir, entry.Name)
		}
	}
	if entry.Name == "" && sourcePath != "" {
		entry.Name = Base(sourceRemote, sourcePath)
	}
	if !ValidPaths(sourcePath, targetPath) {
		return "", fileclient.Entry{}, errcode.New("messageTransferPathEncodingInvalid")
	}
	if !SafeName(entry.Name) {
		return "", fileclient.Entry{}, errcode.New("messageTheFilenameCannotBeSafelyUsedInTheDestinationPath")
	}
	return sourcePath, entry, nil
}

func snapshotTask(task *Task[SessionSpec]) TaskSnapshot {
	snap := TaskSnapshot{
		ID:              task.ID,
		Owner:           ownerOf(task),
		ProfileID:       effectiveProfileID(task.Session),
		SourceRemote:    task.SourceRemote,
		SourcePath:      task.SourcePath,
		TargetPath:      task.TargetPath,
		Entry:           task.Entry,
		State:           task.State,
		Transferred:     task.Transferred,
		Total:           task.Total,
		Speed:           task.Speed,
		Started:         task.Started,
		Completed:       task.Completed,
		ErrorText:       cloneErrorText(task.ErrorText),
		Persisted:       task.Persisted,
		RemoveRequested: task.RemoveRequested,
		CleanupPending:  task.CleanupPending,
		FailureNotice:   task.FailureNotice,
		Active:          task.Run != nil,
	}
	if task.Session != nil {
		snap.ViewID = task.Session.ViewID
		snap.RestoreID = task.Session.RestoreID
		snap.Session = cloneSessionSpec(*task.Session)
	}
	if task.Job != nil {
		if task.Job.Batch != nil {
			snap.BatchID = task.Job.Batch.ID
			snap.BatchPolicy = int(task.Job.Batch.Policy.Load())
		}
	}
	if task.Run != nil {
		if bytes := task.Run.Bytes.Load(); bytes > snap.Transferred {
			snap.Transferred = bytes
		}
		if total := task.Run.Total.Load(); total > 0 {
			snap.Total = total
		}
		if m := task.Run.Manifest.Load(); m != nil && len(m.Temporary) > 0 {
			snap.HasTemporary = true
		}
	} else if task.Job != nil && len(task.Job.Temporary) > 0 {
		snap.HasTemporary = true
	}
	return snap
}
