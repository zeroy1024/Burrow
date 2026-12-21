package app

import (
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

type endpointEncoder struct{ values map[string]store.Endpoint }

func (e *endpointEncoder) add(value *profile.Endpoint) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	id := store.EndpointID(data)
	if e.values == nil {
		e.values = map[string]store.Endpoint{}
	}
	e.values[id] = store.Endpoint{ID: id, KeyID: value.KeyID, Value: data}
	*value = profile.Endpoint{}
	return id, nil
}
func (e *endpointEncoder) endpoints() []store.Endpoint {
	result := make([]store.Endpoint, 0, len(e.values))
	for _, v := range e.values {
		result = append(result, v)
	}
	return result
}

type endpointDecoder map[string]store.Endpoint

func newEndpointDecoder(values []store.Endpoint) (endpointDecoder, error) {
	d := endpointDecoder{}
	for _, v := range values {
		if v.ID != store.EndpointID(v.Value) {
			return nil, errors.New("immutable endpoint digest mismatch")
		}
		d[v.ID] = v
	}
	return d, nil
}
func (d endpointDecoder) get(id string, value *profile.Endpoint) error {
	data, exists := d[id]
	if !exists {
		return errors.New("missing immutable endpoint " + id)
	}
	if err := json.Unmarshal(data.Value, value); err != nil {
		return err
	}
	if value.KeyID != data.KeyID {
		return errors.New("snapshot key reference mismatch")
	}
	return nil
}

func visitWorkspace(w *workspace.Snapshot, visit func(*profile.Endpoint, *string) error) error {
	for i := range w.Connections {
		v := &w.Connections[i]
		if err := visit(&v.Endpoint, &v.EndpointRef); err != nil {
			return err
		}
	}
	var walk func(*workspace.Layout[workspace.Session]) error
	walk = func(n *workspace.Layout[workspace.Session]) error {
		if n == nil {
			return nil
		}
		if n.Session != nil {
			if n.Session.Managed != nil {
				if n.Session.Endpoint != (profile.Endpoint{}) || n.Session.EndpointRef != "" {
					return errors.New("managed session contains endpoint")
				}
				return nil
			}
			return visit(&n.Session.Endpoint, &n.Session.EndpointRef)
		}
		if err := walk(n.First); err != nil {
			return err
		}
		return walk(n.Second)
	}
	for i := range w.Tabs {
		if err := walk(w.Tabs[i].Root); err != nil {
			return err
		}
	}
	for i := range w.FileTabs {
		v := &w.FileTabs[i].Session
		if err := visit(&v.Endpoint, &v.EndpointRef); err != nil {
			return err
		}
	}
	return nil
}

func EncodeWorkspace(value *workspace.Snapshot) (store.Workspace, error) {
	// Copy before replacing full endpoints with database references.
	data, err := json.Marshal(value)
	if err != nil {
		return store.Workspace{}, err
	}
	var w workspace.Snapshot
	if err := json.Unmarshal(data, &w); err != nil {
		return store.Workspace{}, err
	}
	e := endpointEncoder{}
	err = visitWorkspace(&w, func(v *profile.Endpoint, id *string) error { var err error; *id, err = e.add(v); return err })
	if err != nil {
		return store.Workspace{}, err
	}
	data, err = json.Marshal(w)
	return store.Workspace{Layout: data, Endpoints: e.endpoints()}, err
}

func DecodeWorkspace(value store.Workspace) (*workspace.Snapshot, error) {
	d, err := newEndpointDecoder(value.Endpoints)
	if err != nil {
		return nil, err
	}
	var w workspace.Snapshot
	if err := json.Unmarshal(value.Layout, &w); err != nil {
		return nil, err
	}
	err = visitWorkspace(&w, func(v *profile.Endpoint, id *string) error { return d.get(*id, v) })
	return &w, err
}

func EncodeTransfers(saved *transfer.SavedSnapshot) (store.Transfers, error) {
	q := store.Transfers{NextID: saved.NextID, NextBatchID: saved.NextBatchID}
	e := endpointEncoder{}
	for _, b := range saved.Batches {
		q.Batches = append(q.Batches, store.TransferBatch{ID: b.ID, Policy: b.Policy})
	}
	for _, v := range saved.Sessions {
		var err error
		v.Session.EndpointRef, err = e.add(&v.Session.Endpoint)
		if err != nil {
			return q, err
		}
		data, err := json.Marshal(v)
		if err != nil {
			return q, err
		}
		q.Sessions = append(q.Sessions, store.TransferValue{ID: v.ID, Value: data})
	}
	for _, v := range saved.Connections {
		var err error
		v.EndpointRef, err = e.add(&v.Endpoint)
		if err != nil {
			return q, err
		}
		// Rebuild StepRefs from Steps so re-encoding a decoded snapshot is idempotent.
		v.StepRefs = nil
		if len(v.Steps) > 0 {
			v.StepRefs = make([]string, 0, len(v.Steps))
		}
		for _, step := range v.Steps {
			id, err := e.add(&step)
			if err != nil {
				return q, err
			}
			v.StepRefs = append(v.StepRefs, id)
		}
		v.Steps = nil
		data, err := json.Marshal(v)
		if err != nil {
			return q, err
		}
		q.Connections = append(q.Connections, store.TransferValue{ID: v.ID, Value: data})
	}
	for _, v := range saved.Tasks {
		data, err := json.Marshal(v)
		if err != nil {
			return q, err
		}
		q.Tasks = append(q.Tasks, store.TransferTask{ID: v.ID, BatchID: v.Batch, SessionID: v.Session, Value: data})
	}
	q.Endpoints = e.endpoints()
	return q, nil
}

func DecodeTransfers(q store.Transfers) (*transfer.SavedSnapshot, error) {
	w := &transfer.SavedSnapshot{Version: 4, NextID: q.NextID, NextBatchID: q.NextBatchID}
	d, err := newEndpointDecoder(q.Endpoints)
	if err != nil {
		return nil, err
	}
	for _, b := range q.Batches {
		w.Batches = append(w.Batches, transfer.SavedBatch{ID: b.ID, Policy: b.Policy})
	}
	for _, v := range q.Sessions {
		var s transfer.SavedSession
		if err := json.Unmarshal(v.Value, &s); err != nil {
			return nil, err
		}
		if s.ID != v.ID {
			return nil, errors.New("transfer session identity mismatch")
		}
		if err := d.get(s.Session.EndpointRef, &s.Session.Endpoint); err != nil {
			return nil, err
		}
		w.Sessions = append(w.Sessions, s)
	}
	for _, v := range q.Connections {
		var c transfer.SavedConnection
		if err := json.Unmarshal(v.Value, &c); err != nil {
			return nil, err
		}
		if c.ID != v.ID {
			return nil, errors.New("connection identity mismatch")
		}
		if err := d.get(c.EndpointRef, &c.Endpoint); err != nil {
			return nil, err
		}
		for _, id := range c.StepRefs {
			var s profile.Endpoint
			if err := d.get(id, &s); err != nil {
				return nil, err
			}
			c.Steps = append(c.Steps, s)
		}
		w.Connections = append(w.Connections, c)
	}
	checkpoints := make(map[int][]store.TransferCheckpoint)
	for _, part := range q.Checkpoints {
		checkpoints[part.TaskID] = append(checkpoints[part.TaskID], part)
	}
	for _, v := range q.Tasks {
		var t transfer.SavedTask
		if err := json.Unmarshal(v.Value, &t); err != nil {
			return nil, err
		}
		if t.ID != v.ID || t.Batch != v.BatchID || t.Session != v.SessionID {
			return nil, errors.New("transfer task identity mismatch")
		}
		if parts := checkpoints[t.ID]; len(parts) > 0 {
			if err := applyTransferCheckpoints(&t, parts); err != nil {
				return nil, err
			}
			delete(checkpoints, t.ID)
		}
		w.Tasks = append(w.Tasks, t)
	}
	if len(checkpoints) != 0 {
		return nil, errors.New("transfer checkpoint has no task")
	}
	w.RepairLegacyTasks()
	return w, nil
}

type transferCheckpointHeader struct {
	EntryName   string
	Total, Done int64
}

func EncodeTransferCheckpoint(job *transfer.Job, node *transfer.Node) (state, header []byte, err error) {
	state, err = json.Marshal(transfer.SnapshotNodeState(node))
	if err != nil {
		return nil, nil, err
	}
	name := job.Name
	if job.Root.Destination != "" {
		name = transfer.Base(!job.SourceRemote, job.Root.Destination)
	}
	header, err = json.Marshal(transferCheckpointHeader{EntryName: name, Total: job.Total, Done: job.DoneBytes})
	return state, header, err
}

func applyTransferCheckpoints(task *transfer.SavedTask, parts []store.TransferCheckpoint) error {
	nodes := map[string]*transfer.SavedNode{}
	var index func(*transfer.SavedNode)
	index = func(node *transfer.SavedNode) {
		if node == nil {
			return
		}
		nodes[node.Source] = node
		for _, child := range node.Children {
			index(child)
		}
	}
	index(task.Root)
	paths := make(map[string]int, len(task.Temporary))
	for _, name := range task.Temporary {
		paths[name]++
	}
	var header *transferCheckpointHeader
	for _, part := range parts {
		if part.Source == "" {
			if header != nil {
				return errors.New("duplicate transfer checkpoint header")
			}
			if err := json.Unmarshal(part.Value, &header); err != nil {
				return err
			}
			continue
		}
		node := nodes[part.Source]
		if node == nil {
			return errors.New("transfer checkpoint has no manifest node")
		}
		var patch transfer.SavedNode
		if err := json.Unmarshal(part.Value, &patch); err != nil {
			return err
		}
		if patch.Source != node.Source || len(patch.Children) != 0 {
			return errors.New("invalid transfer checkpoint node identity")
		}
		for _, name := range []string{node.StageDirectory, node.Temporary} {
			if name != "" && paths[name] > 0 {
				paths[name]--
			}
		}
		for _, name := range []string{patch.StageDirectory, patch.Temporary} {
			if name != "" {
				paths[name]++
			}
		}
		patch.Children = node.Children
		*node = patch
	}
	if header == nil {
		return errors.New("missing transfer checkpoint header")
	}
	task.Entry.Name, task.Total, task.DoneBytes = header.EntryName, header.Total, header.Done
	task.Temporary = task.Temporary[:0]
	for name, count := range paths {
		for range count {
			task.Temporary = append(task.Temporary, name)
		}
	}
	slices.Sort(task.Temporary)
	return nil
}

type request struct {
	work func() error
	done func(error)
}

// Writer executes database writes in order and dispatches their results to the owner.
type Writer struct {
	post    func(func())
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []request
	closed  bool
	stopped chan struct{}
}

func NewWriter(post func(func())) *Writer {
	p := &Writer{post: post, stopped: make(chan struct{})}
	p.cond = sync.NewCond(&p.mu)
	go func() {
		defer close(p.stopped)
		for {
			p.mu.Lock()
			for len(p.queue) == 0 && !p.closed {
				p.cond.Wait()
			}
			if len(p.queue) == 0 && p.closed {
				p.mu.Unlock()
				return
			}
			r := p.queue[0]
			p.queue[0] = request{}
			p.queue = p.queue[1:]
			if len(p.queue) == 0 {
				p.queue = nil
			}
			p.mu.Unlock()

			var err error
			if r.work != nil {
				err = r.work()
			}
			if r.done != nil && p.post != nil {
				p.mu.Lock()
				closing := p.closed
				p.mu.Unlock()
				if !closing {
					done := r.done
					p.post(func() { done(err) })
				}
			}
		}
	}()
	return p
}

func (p *Writer) Close() {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		p.cond.Broadcast()
	}
	p.mu.Unlock()
	<-p.stopped
}

func (p *Writer) Submit(work func() error, done func(error)) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.queue = append(p.queue, request{work: work, done: done})
	p.cond.Signal()
	p.mu.Unlock()
}
