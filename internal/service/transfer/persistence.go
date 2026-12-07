package transfer

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	coretransfer "github.com/zeroy1024/Burrow/internal/transfer"
)

type persistRequest struct {
	ctx     context.Context
	payload PersistPayload
	isQuit  bool
	done    chan error
}

type checkpointHeader struct {
	EntryName   string
	Total, Done int64
}

// EncodeSnapshot builds a validated, deep-copied transfer.Snapshot suitable for
// atomic persistence (e.g. app/persist.go -> persistence.EncodeTransfers).
// It does not mutate service state.
func (s *Service) EncodeSnapshot() (*coretransfer.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.encodeSnapshotLocked()
}

func (s *Service) encodeSnapshotLocked() (*coretransfer.Snapshot, error) {
	result := &coretransfer.Snapshot{
		Version:     4,
		NextID:      s.queue.NextID,
		NextBatchID: s.queue.NextBatchID,
		Batches:     []coretransfer.SavedBatch{},
		Sessions:    []coretransfer.SavedSession{},
		Connections: []coretransfer.SavedConnection{},
		Tasks:       []coretransfer.SavedTask{},
	}

	type connEntry struct {
		id       int
		endpoint profile.Endpoint
	}
	connByKey := map[string]connEntry{}
	connIDFor := func(spec *SessionSpec) int {
		ep := normalizeTransferEndpoint(spec.Endpoint, spec.ProfileID)
		if ep.Protocol == "ftp" {
			return 0
		}
		if spec.ConnectionID != "" {
			if existing, ok := connByKey[spec.ConnectionID]; ok &&
				profile.SameTransferEndpoint(ep, existing.endpoint) &&
				profile.SameRoute(ep.GatewayRoute, existing.endpoint.GatewayRoute) {
				return existing.id
			}
		}
		id := len(result.Connections) + 1
		connEP := cloneEndpoint(ep)
		if connEP.Protocol != "" && connEP.Protocol != "sftp" {
			connEP.Protocol = "sftp"
		}
		var steps []profile.Endpoint
		if len(spec.ConnectionSteps) > 0 {
			steps = make([]profile.Endpoint, len(spec.ConnectionSteps))
			for i, step := range spec.ConnectionSteps {
				steps[i] = cloneEndpoint(step)
			}
		}
		result.Connections = append(result.Connections, coretransfer.SavedConnection{
			ID:       id,
			Endpoint: connEP,
			Steps:    steps,
		})
		if spec.ConnectionID != "" {
			connByKey[spec.ConnectionID] = connEntry{id: id, endpoint: connEP}
		}
		return id
	}

	sessions := map[*SessionSpec]int{}
	batches := map[*coretransfer.Batch]bool{}

	for _, task := range s.queue.Tasks {
		if task.MCP == nil && task.State == coretransfer.Done && s.opts.KeepCompletedForView != nil {
			viewID := ""
			if task.Session != nil {
				viewID = task.Session.ViewID
			}
			if viewID == "" || !s.opts.KeepCompletedForView(viewID) {
				continue
			}
		}
		sessionID := sessions[task.Session]
		if sessionID == 0 {
			sessionID = len(sessions) + 1
			sessions[task.Session] = sessionID
			spec := task.Session
			ep := normalizeTransferEndpoint(spec.Endpoint, spec.ProfileID)
			profileID := ""
			if !spec.Temporary {
				profileID = ep.ID
			}
			result.Sessions = append(result.Sessions, coretransfer.SavedSession{
				ID:     sessionID,
				ViewID: spec.RestoreID,
				Session: workspace.Session{
					ProfileID:  profileID,
					Endpoint:   ep,
					Temporary:  spec.Temporary,
					Connection: connIDFor(spec),
				},
				LocalPath:  spec.LocalDir,
				RemotePath: spec.RemoteDir,
			})
		}
		job := task.Job
		if !batches[job.Batch] {
			batches[job.Batch] = true
			result.Batches = append(result.Batches, coretransfer.SavedBatch{
				ID:     job.Batch.ID,
				Policy: int(job.Batch.Policy.Load()),
			})
		}
		stored := task.Snapshot(sessionID)
		if stored.MCP != nil {
			cp := *stored.MCP
			stored.MCP = &cp
		}
		result.Tasks = append(result.Tasks, stored)
	}

	if err := result.Validate(); err != nil {
		return nil, err
	}
	return result, nil
}

func normalizeTransferEndpoint(ep profile.Endpoint, profileID string) profile.Endpoint {
	ep = cloneEndpoint(ep)
	if ep.Protocol == "ssh" || ep.Protocol == "" {
		ep.Protocol = "sftp"
	}
	if ep.ID == "" && profileID != "" {
		ep.ID = profileID
	}
	return ep
}

// Restore hydrates persisted transfer queue records on startup. All non-Done
// and non-Failed tasks are restored in Paused state (matching transfer.RestoreTask).
// Any validation or MCP ownership verification error records StoreErr so
// subsequent saves or quit cannot overwrite an unreadable journal.
func (s *Service) Restore(saved *coretransfer.Snapshot, opts RestoreOptions) error {
	if saved == nil {
		s.mu.Lock()
		s.queue.StoreErr = nil
		s.bumpLocked()
		s.mu.Unlock()
		s.notifyDirty()
		return nil
	}
	if err := saved.Validate(); err != nil {
		s.SetStoreErr(err)
		return err
	}

	conns := make(map[int]coretransfer.SavedConnection, len(saved.Connections))
	for _, conn := range saved.Connections {
		conns[conn.ID] = conn
	}

	sessions := make(map[int]*SessionSpec, len(saved.Sessions))
	views := make(map[int]*SessionSpec, len(saved.Sessions))
	for _, stored := range saved.Sessions {
		profileID := stored.Session.ProfileID
		temporary := stored.Session.Temporary
		if opts.KnownProfiles != nil && profileID != "" && !opts.KnownProfiles[profileID] {
			profileID = ""
			temporary = true
		}
		if profileID == "" {
			temporary = true
		}
		viewID := stored.ViewID
		if opts.ActiveViews != nil {
			if viewID == "" || !opts.ActiveViews[viewID] {
				viewID = ""
			}
		}
		spec := &SessionSpec{
			ProfileID: profileID,
			ViewID:    viewID,
			RestoreID: stored.ViewID,
			Endpoint:  cloneEndpoint(stored.Session.Endpoint),
			LocalDir:  stored.LocalPath,
			RemoteDir: stored.RemotePath,
			Temporary: temporary,
		}
		if stored.Session.Connection > 0 {
			spec.ConnectionID = fmt.Sprintf("restored:%d", stored.Session.Connection)
			if conn, ok := conns[stored.Session.Connection]; ok && len(conn.Steps) > 0 {
				spec.ConnectionSteps = make([]profile.Endpoint, len(conn.Steps))
				for i, step := range conn.Steps {
					spec.ConnectionSteps[i] = cloneEndpoint(step)
				}
			}
		}
		if len(opts.SessionSpecs) > 0 {
			if override, ok := opts.SessionSpecs[spec.RestoreID]; ok {
				applySessionOverride(spec, override)
			} else if override, ok := opts.SessionSpecs[effectiveProfileID(spec)]; ok {
				applySessionOverride(spec, override)
			}
		}
		sessions[stored.ID] = spec
		if spec.ViewID != "" {
			views[stored.ID] = spec
		}
	}

	batches := make(map[int]*coretransfer.Batch, len(saved.Batches))
	for _, stored := range saved.Batches {
		batch := &coretransfer.Batch{ID: stored.ID}
		batch.Policy.Store(int32(stored.Policy))
		batches[stored.ID] = batch
	}

	tasks := make([]*coretransfer.Task[SessionSpec], 0, len(saved.Tasks))
	for _, stored := range saved.Tasks {
		var view *SessionSpec
		if stored.MCP == nil {
			view = views[stored.Session]
		}
		if stored.MCP != nil {
			cp := *stored.MCP
			stored.MCP = &cp
		}
		task := coretransfer.RestoreTask(stored, batches[stored.Batch], sessions[stored.Session], view)
		if task.MCP != nil {
			if task.Session != nil {
				task.Session.ViewID = ""
				if task.Session.GatewayScope == "" && task.Session.RestoreID != "" {
					task.Session.GatewayScope = "mcp:" + task.Session.RestoreID
				}
			}
			if opts.VerifyMCP != nil {
				outcome, err := opts.VerifyMCP(snapshotTask(task))
				if err != nil {
					s.SetStoreErr(err)
					return err
				}
				if task.State == coretransfer.Failed && (outcome == "intercepted" || outcome == "partial_intercepted") {
					task.MCP.Outcome = outcome
				}
			}
		}
		tasks = append(tasks, task)
	}

	s.mu.Lock()
	if s.closed || s.queue.Quitting || s.activeWorkers > 0 {
		s.mu.Unlock()
		return errcode.New("messageTheTransferQueueIsUnavailableOrAtCapacity")
	}
	for _, task := range tasks {
		if task.MCP != nil {
			s.attachMCPHooksLocked(task)
		}
	}
	s.queue.Tasks = tasks
	s.queue.NextID = saved.NextID
	s.queue.NextBatchID = saved.NextBatchID
	s.queue.StoreErr = nil
	s.queue.WriteErr = nil
	s.bumpLocked()
	s.mu.Unlock()
	s.notifyDirty()
	return nil
}

func applySessionOverride(dst *SessionSpec, override SessionSpec) {
	if override.GatewayScope != "" {
		dst.GatewayScope = override.GatewayScope
	}
	if override.ConnectionID != "" {
		dst.ConnectionID = override.ConnectionID
	}
	if override.LocalDir != "" && dst.LocalDir == "" {
		dst.LocalDir = override.LocalDir
	}
	if override.RemoteDir != "" && dst.RemoteDir == "" {
		dst.RemoteDir = override.RemoteDir
	}
}

func (s *Service) buildPersistPayloadLocked(markUnpersisted bool) (PersistPayload, error) {
	saved, err := s.encodeSnapshotLocked()
	if err != nil {
		return PersistPayload{}, err
	}
	s.persistRev++
	preserve := make(map[int]bool, len(s.queue.Tasks))
	var mcpTasks []TaskSnapshot
	for _, task := range s.queue.Tasks {
		active := task.Run != nil
		preserve[task.ID] = active
		if markUnpersisted && !active {
			task.Persisted = false
		}
		if task.MCP != nil {
			mcpTasks = append(mcpTasks, snapshotTask(task))
		}
	}
	return PersistPayload{
		Revision:         s.persistRev,
		Snapshot:         saved,
		PreserveManifest: preserve,
		MCPTasks:         mcpTasks,
	}, nil
}

func (s *Service) enqueuePersistLocked(ctx context.Context, isQuit bool, wantDone bool) (chan error, error) {
	if s.opts.OnPersist == nil {
		return nil, nil
	}
	if !isQuit && (s.queue.Quitting || s.queue.StoreErr != nil) {
		return nil, errcode.New("messageTransferStorageIsUnavailable")
	}
	payload, err := s.buildPersistPayloadLocked(!isQuit)
	if err != nil {
		s.queue.WriteErr = err
		s.bumpLocked()
		return nil, err
	}
	var done chan error
	if wantDone {
		done = make(chan error, 1)
	}
	s.persistInFlight++
	s.persistMu.Lock()
	if s.persistClosed {
		s.persistMu.Unlock()
		s.persistInFlight--
		return nil, errcode.New("messageTransferStorageIsUnavailable")
	}
	s.persistQueue = append(s.persistQueue, persistRequest{
		ctx:     ctx,
		payload: payload,
		isQuit:  isQuit,
		done:    done,
	})
	s.persistCond.Signal()
	s.persistMu.Unlock()
	return done, nil
}

func (s *Service) persistLoop() {
	defer close(s.persistStopped)
	for {
		s.persistMu.Lock()
		for len(s.persistQueue) == 0 && !s.persistClosed {
			s.persistCond.Wait()
		}
		if len(s.persistQueue) == 0 && s.persistClosed {
			s.persistMu.Unlock()
			return
		}
		req := s.persistQueue[0]
		s.persistQueue[0] = persistRequest{}
		s.persistQueue = s.persistQueue[1:]
		if len(s.persistQueue) == 0 {
			s.persistQueue = nil
		}
		s.persistMu.Unlock()

		callCtx, cancel := s.persistCallContext(req.ctx)
		err := s.opts.OnPersist(callCtx, req.payload)
		cancel()

		var pendingCallbacks []mcpNotification
		s.mu.Lock()
		s.persistInFlight--
		if err != nil {
			s.queue.WriteErr = err
		} else {
			s.queue.WriteErr = nil
			if req.payload.Revision == s.persistRev {
				savedIDs := make(map[int]bool, len(req.payload.Snapshot.Tasks))
				for _, savedTask := range req.payload.Snapshot.Tasks {
					savedIDs[savedTask.ID] = true
				}
				for _, task := range s.queue.Tasks {
					if savedIDs[task.ID] {
						task.Persisted = true
					}
				}
				if !req.isQuit {
					pendingCallbacks = s.scheduleLocked()
				}
			}
		}
		s.bumpLocked()
		s.mu.Unlock()

		if req.done != nil {
			req.done <- err
			close(req.done)
		}
		s.emitMCPNotifications(pendingCallbacks)
		s.notifyDirty()
	}
}

func (s *Service) persistCallContext(caller context.Context) (context.Context, context.CancelFunc) {
	timeout := s.opts.PersistTimeout
	if timeout <= 0 {
		timeout = defaultPersistTimeout
	}
	if caller != nil {
		if _, hasDeadline := caller.Deadline(); hasDeadline {
			return caller, func() {}
		}
		return context.WithTimeout(caller, timeout)
	}
	return context.WithTimeout(context.WithoutCancel(s.rootCtx), timeout)
}

func (s *Service) checkpointCallContext() (context.Context, context.CancelFunc) {
	timeout := s.opts.CheckpointTimeout
	if timeout <= 0 {
		timeout = defaultCheckpointTimeout
	}
	return context.WithTimeout(context.WithoutCancel(s.rootCtx), timeout)
}

func (s *Service) journalManifest(taskID int, run *coretransfer.Run, job *coretransfer.Job) error {
	m := coretransfer.SnapshotManifest(job)
	slices.Sort(m.Temporary)
	run.Manifest.Store(m)

	onMCPProgress := s.currentMCPHooks().OnMCPProgress
	if s.opts.SaveManifest == nil && (run.MCP == nil || onMCPProgress == nil) {
		return nil
	}
	ctx, cancel := s.checkpointCallContext()
	defer cancel()

	if s.opts.SaveManifest != nil {
		root, err := json.Marshal(m.Root)
		if err != nil {
			return err
		}
		temporary, err := json.Marshal(m.Temporary)
		if err != nil {
			return err
		}
		name := job.Name
		if m.Root != nil && m.Root.Destination != "" {
			name = coretransfer.Base(!job.SourceRemote, m.Root.Destination)
		}
		if err := s.opts.SaveManifest(ctx, ManifestUpdate{
			TaskID:     taskID,
			Root:       root,
			Temporary:  temporary,
			Total:      m.Total,
			Done:       m.Done,
			SourcePath: m.SourcePath,
			TargetPath: m.TargetPath,
			EntryName:  name,
		}); err != nil {
			return err
		}
	}
	return s.journalMCPProgress(ctx, taskID, run)
}

func (s *Service) journalNode(taskID int, run *coretransfer.Run, job *coretransfer.Job, node *coretransfer.Node) error {
	onMCPProgress := s.currentMCPHooks().OnMCPProgress
	if s.opts.SaveCheckpoint == nil && (run.MCP == nil || onMCPProgress == nil) {
		return nil
	}
	ctx, cancel := s.checkpointCallContext()
	defer cancel()

	if s.opts.SaveCheckpoint != nil {
		state, err := json.Marshal(coretransfer.SnapshotNodeState(node))
		if err != nil {
			return err
		}
		name := job.Name
		if job.Root != nil && job.Root.Destination != "" {
			name = coretransfer.Base(!job.SourceRemote, job.Root.Destination)
		}
		header, err := json.Marshal(checkpointHeader{
			EntryName: name,
			Total:     job.Total,
			Done:      job.DoneBytes,
		})
		if err != nil {
			return err
		}
		if err := s.opts.SaveCheckpoint(ctx, CheckpointUpdate{
			TaskID: taskID,
			Source: node.Source,
			Node:   state,
			Header: header,
		}); err != nil {
			return err
		}
	}
	return s.journalMCPProgress(ctx, taskID, run)
}

func (s *Service) journalMCPProgress(ctx context.Context, taskID int, run *coretransfer.Run) error {
	if onMCPProgress := s.currentMCPHooks().OnMCPProgress; run.MCP != nil && onMCPProgress != nil {
		return onMCPProgress(ctx, taskID, max(run.Bytes.Load(), 0), max(run.Total.Load(), 0))
	}
	return nil
}
