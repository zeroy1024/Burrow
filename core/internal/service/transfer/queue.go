package transfer

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	sshsession "github.com/zeroy1024/Burrow/core/internal/infra/session"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

type State int

const (
	Queued State = iota
	Running
	Paused
	Done
	Failed
)

type Task[S any] struct {
	MCP       *MCPOwner
	ID        int
	Persisted bool
	Session   *S
	// View is the owning tab; destination reveal never transfers ownership.
	View                   *S
	Entry                  fileclient.Entry
	SourceRemote           bool
	SourcePath, TargetPath string
	State                  State
	Transferred, Total     int64
	Speed                  float64
	Started, Completed     time.Time
	ErrorText              errcode.Text
	Job                    *Job
	Run                    *Run
	RemoveRequested        bool
	FailureNotice          bool
	CleanupPending         bool
	mcpFinalizedAt         time.Time
}

type Summary struct {
	Running, Queued, Paused, Done int
	Bytes, Total                  int64
	Speed                         float64
}

// Queue is owned by one serial caller. Workers publish progress through Run.
type Queue[S any] struct {
	Tasks               []*Task[S]
	NextID, NextBatchID int
	Locks               Locks
	Quitting            bool
	StoreErr, WriteErr  error
}

func (q *Queue[S]) NewBatch(policy int) *Batch {
	q.NextBatchID++
	batch := &Batch{ID: q.NextBatchID}
	batch.Policy.Store(int32(policy))
	return batch
}

// Enqueue binds the source and target paths to this task before any asynchronous work starts.
func (q *Queue[S]) Enqueue(task *Task[S], batch *Batch) {
	q.NextID++
	task.ID, task.State = q.NextID, Queued
	task.Job = &Job{
		SourceRemote: task.SourceRemote, SourcePath: task.SourcePath, TargetPath: task.TargetPath,
		Name: task.Entry.Name, Batch: batch, Temporary: make(map[string]struct{}),
	}
	q.Tasks = append(q.Tasks, task)
}

// Schedule calls start synchronously. start must attach its run before returning.
func (q *Queue[S]) Schedule(limit int, durable bool, needsPassword func(*S) bool, start func(*Task[S], bool)) {
	if q.Quitting || q.StoreErr != nil || q.WriteErr != nil {
		return
	}
	active := 0
	for _, task := range q.Tasks {
		if task.Run != nil {
			active++
		}
	}
	for _, task := range q.Tasks {
		if active >= limit {
			break
		}
		if task.Run == nil && task.RemoveRequested && (!durable || task.Persisted) {
			start(task, true)
			active++
			continue
		}
		if task.State != Queued || task.Run != nil || task.RemoveRequested || durable && !task.Persisted {
			continue
		}
		if needsPassword(task.Session) {
			waiting := slices.ContainsFunc(q.Tasks, func(other *Task[S]) bool {
				return other.Session == task.Session && other.Run != nil && other.Run.AwaitingClient
			})
			if waiting {
				continue
			}
		}
		start(task, false)
		active++
	}
}

func Summarize[S any](tasks []*Task[S]) Summary {
	s := Summary{}
	for _, task := range tasks {
		s.Bytes += task.Transferred
		s.Total += task.Total
		switch task.State {
		case Running:
			s.Running++
			s.Speed += task.Speed
		case Queued:
			s.Queued++
		case Paused:
			s.Paused++
		case Done:
			s.Done++
		}
	}
	return s
}

func (task *Task[S]) Begin(base context.Context, cleanup bool) *Run {
	ctx, cancel := context.WithCancel(base)
	run := &Run{Context: ctx, Cancel: cancel, Ready: make(chan ClientResult, 1), AwaitingClient: true, MCP: task.MCP}
	run.Manifest.Store(SnapshotManifest(task.Job))
	run.Bytes.Store(task.Transferred)
	run.Total.Store(task.Total)
	task.Run, task.Speed = run, 0
	if !cleanup {
		task.State, task.ErrorText = Running, errcode.Text{}
		if task.Started.IsZero() {
			task.Started = time.Now()
		}
	}
	return run
}

// Finish releases the active attempt and reports a newly completed copy.
func (q *Queue[S]) Finish(task *Task[S], run *Run, cleanup bool, err error) bool {
	task.Run = nil
	run.Cancel()
	run.Request.Cancel()
	task.Speed = 0
	if cleanup {
		if err == nil {
			q.Tasks = slices.DeleteFunc(q.Tasks, func(candidate *Task[S]) bool { return candidate == task })
		} else {
			task.RemoveRequested, task.CleanupPending = false, true
			task.State, task.ErrorText = Failed, errcode.Concat("", errcode.Key("messageUnableToCleanUpTemporaryFilesAfterCancellation"), errcode.FromError(err))
			task.FailureNotice = true
		}
	} else {
		task.Transferred, task.Total = run.Bytes.Load(), run.Total.Load()
		if err == nil && (task.Job == nil || len(task.Job.Temporary) == 0) {
			// The destination is already committed; report completion instead of
			// dropping the task if a cancellation raced after the worker finished.
			task.RemoveRequested = false
			task.State, task.Completed = Done, time.Now()
			if task.Job != nil && task.Job.Root != nil {
				if destination := task.Job.Root.Destination; destination != "" {
					task.Entry.Name = Base(!task.SourceRemote, destination)
					task.TargetPath = Dir(!task.SourceRemote, destination)
				}
				compactCompletedRoot(task.Job)
			}
			return true
		}
		if task.RemoveRequested || errors.Is(err, ErrConflictCanceled) {
			task.RemoveRequested = true
			if len(task.Job.Temporary) == 0 {
				q.Tasks = slices.DeleteFunc(q.Tasks, func(candidate *Task[S]) bool { return candidate == task })
			} else if q.Quitting {
				task.RemoveRequested, task.CleanupPending = false, true
				task.State, task.ErrorText = Failed, errcode.Key("messageTemporaryFilesAwaitingCleanupAfterCancellation")
			} else {
				task.CleanupPending = true
				task.State = Failed
			}
		} else if task.State == Paused || task.State == Queued {
			// A pause may already have been followed by resume. The old worker
			// still has to finish before the new attempt can own its manifest.
		} else {
			task.State, task.ErrorText, task.FailureNotice = Failed, errcode.FromError(err), true
		}
	}
	return false
}

func (task *Task[S]) Pause() bool {
	if task.RemoveRequested || task.CleanupPending {
		return false
	}
	if task.State != Running && task.State != Queued {
		return false
	}
	task.State, task.Speed = Paused, 0
	if task.Run != nil {
		task.Run.Cancel()
		task.Run.Request.Cancel()
	}
	return true
}

func (task *Task[S]) Resume() bool {
	if task.State == Running || task.State == Done || task.CleanupPending || task.RemoveRequested {
		return false
	}
	task.State, task.ErrorText, task.FailureNotice = Queued, errcode.Text{}, false
	return true
}

func (q *Queue[S]) Cancel(task *Task[S]) bool {
	if q.Quitting {
		return false
	}
	if task.RemoveRequested {
		return false
	}
	task.RemoveRequested, task.FailureNotice = true, false
	if task.Run != nil {
		task.Run.Cancel()
		task.Run.Request.Cancel()
	} else if task.Job == nil || len(task.Job.Temporary) == 0 {
		q.Tasks = slices.DeleteFunc(q.Tasks, func(candidate *Task[S]) bool { return candidate == task })
	} else {
		task.CleanupPending = true
		task.State = Failed
	}
	return true
}

var ErrConflictCanceled = errcode.New("messageTransferCancelled")

type ClientResult struct {
	Client fileclient.Client
	Err    error
}

// A Run represents one attempt. Configure worker callbacks before starting it.
// ResolveConflict is required for jobs whose batch policy asks the user.
type Run struct {
	ProgressChanged    func(bytes, total int64, speed float64)
	DestinationChanged func(sourceRemote bool, destination string)
	ResolveConflict    func(context.Context, string, fileclient.Entry) (int, error)

	MCP            *MCPOwner
	Manifest       atomic.Pointer[Manifest]
	Journal        func() error
	JournalNode    func(*Node) error
	Context        context.Context
	Cancel         context.CancelFunc
	Request        *sshsession.Request
	Ready          chan ClientResult
	Bytes          atomic.Int64
	Written        atomic.Int64
	Total          atomic.Int64
	AwaitingClient bool

	localCompleted map[string][]string
	targetRemote   bool
}

func (run *Run) journalNode(node *Node) error {
	if run.JournalNode != nil {
		return run.JournalNode(node)
	}
	if run.Journal != nil {
		return run.Journal()
	}
	return nil
}

// A job and its manifest have one worker owner at a time. The next attempt only
// starts after the preceding worker has returned and the queue has processed its result.
type Job struct {
	MCPFailConflict        bool
	MCPCheck               func(context.Context, fileclient.Client, fileclient.Client, *Node, string) error
	MCPFinish              func(context.Context, *Node, error) error
	SourceRemote           bool
	SourcePath, TargetPath string
	Name, DestinationKey   string

	Batch            *Batch
	Root             *Node
	Total, DoneBytes int64
	Temporary        map[string]struct{}
}

type Batch struct {
	ID     int
	Policy atomic.Int32
}

type Node struct {
	StageSetupFailed               bool
	StageDirectory                 string
	MCPPath, MCPSide, MCPAction    string
	Source, Destination, Temporary string
	Entry                          fileclient.Entry
	Children                       []*Node
	Approved                       *fileclient.Entry
	Staged                         *fileclient.Entry
	Partial                        *fileclient.Entry
	Checkpoint                     *Checkpoint
	Digest                         string
	Committing                     bool
	Total                          int64
	Done, Skipped                  bool
}

// Only a digest and acknowledged offset are persisted, never file bytes or a
// hash implementation's internal buffer. Resume verifies the target and source
// prefixes before appending newly read bytes.
type Checkpoint struct {
	Offset int64  `json:"offset"`
	Digest string `json:"digest"`
}

func ParsePolicy(policy string) int {
	return map[string]int{"overwrite": 1, "skip": 2, "rename": 3}[policy]
}

type Locks struct {
	mu      sync.Mutex
	held    map[*transferLock]struct{}
	changed chan struct{}
}

type transferLock struct {
	key, path string
	directory bool
	owner     *Job
}

func (l *Locks) acquire(ctx context.Context, key, name string, directory bool, owner *Job) (func(), error) {
	if key == "local" {
		// Serialize aliases conservatively; actual filesystem paths and conflict
		// decisions retain their original spelling. Exclusive rename seals the
		// remaining race with processes outside this queue.
		name = localPathKey(name)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		l.mu.Lock()
		if l.changed == nil {
			l.changed = make(chan struct{})
			l.held = map[*transferLock]struct{}{}
		}
		blocked := false
		for existing := range l.held {
			if existing.owner == owner || existing.key != key {
				continue
			}
			if existing.path == name || (existing.directory && transferWithin(existing.path, name)) ||
				(directory && transferWithin(name, existing.path)) {
				blocked = true
				break
			}
		}
		if !blocked {
			lock := &transferLock{key, name, directory, owner}
			l.held[lock] = struct{}{}
			l.mu.Unlock()
			return sync.OnceFunc(func() {
				l.mu.Lock()
				delete(l.held, lock)
				close(l.changed)
				l.changed = make(chan struct{})
				l.mu.Unlock()
			}), nil
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func localPathKey(name string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(filepath.ToSlash(resolveLocalLockPath(name)))))
}

func remotePathKey(name string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(path.Clean(name))))
}

// resolveLocalLockPath resolves existing ancestor symlinks without following a
// leaf symlink so local lock keys match across symlinked parent directories.
func resolveLocalLockPath(name string) string {
	clean := filepath.Clean(name)
	cur := filepath.Dir(clean)
	if cur == clean {
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			return resolved
		}
		return clean
	}
	tail := []string{filepath.Base(clean)}
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, 1+len(tail))
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Join(parts...)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func transferWithin(parent, child string) bool {
	return strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
}

// Work owns the protocol clients for one attempt. The caller supplies an authorized
// remote client on Ready; downloads open their local directory before waiting for it.
func (run *Run) Work(job *Job, locks *Locks, cleanup bool, wrapSource func(fileclient.Client) fileclient.Client) error {
	ctx := run.Context
	var local, remote fileclient.Client
	var err error
	if run.MCP != nil && !(cleanup && !job.SourceRemote) {
		local, err = fileclient.OpenLocalRoot(ctx, run.MCP.LocalRoot)
	} else if job.SourceRemote {
		// Anchor the selected destination before authentication or a conflict
		// can leave time for another process to replace its descendants.
		local, err = fileclient.OpenLocalRoot(ctx, job.TargetPath)
	} else if !cleanup {
		// Keep upload reads inside the selected source while authentication
		// and conflict dialogs run. Remote cleanup does not need the source.
		local, err = fileclient.OpenLocalSource(ctx, job.SourcePath)
	}
	if err == nil && !(cleanup && job.SourceRemote) {
		select {
		case result := <-run.Ready:
			remote, err = result.Client, result.Err
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		source, target := local, remote
		if job.SourceRemote {
			source, target = remote, local
		}
		if wrapSource != nil {
			source = wrapSource(source)
		}
		if cleanup {
			err = Cleanup(ctx, target, job)
		} else {
			stopProgress := make(chan struct{})
			var progress sync.WaitGroup
			if run.ProgressChanged != nil {
				progress.Go(func() { run.trackProgress(stopProgress) })
			}
			err = job.Execute(ctx, run, source, target, locks)
			close(stopProgress)
			progress.Wait()
		}
	}
	var closeErr error
	if local != nil {
		closeErr = local.Close()
	}
	if remote != nil {
		closeErr = errors.Join(closeErr, remote.Close())
	}
	if err == nil {
		err = closeErr
	}
	return err
}

func (run *Run) trackProgress(stopped <-chan struct{}) {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	previous, previousAt := int64(0), time.Now()
	for {
		select {
		case now := <-ticker.C:
			bytes, total, written := run.Bytes.Load(), run.Total.Load(), run.Written.Load()
			speed := float64(max(written-previous, 0)) / now.Sub(previousAt).Seconds()
			previous, previousAt = written, now
			run.ProgressChanged(bytes, total, speed)
		case <-stopped:
			return
		case <-run.Context.Done():
			return
		}
	}
}
