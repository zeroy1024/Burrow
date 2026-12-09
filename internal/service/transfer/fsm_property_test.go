package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
)

// --- Deterministic fault injection types ---

type faultKind int

const (
	faultNone faultKind = iota
	faultBeforeWrite
	faultMidWriteBeforeCheckpoint
	faultMidWriteAfterCheckpoint
	faultPostChmodBeforeRename
	faultPostRenameBeforeJournal
	faultConcurrentArrivalOnRename
	faultCancelAtPhase
)

type faultSpec struct {
	kind         faultKind
	midWriteCut  int
	extraTail    []byte
	arrivalData  []byte
	arrivalMode  fs.FileMode
	cancelPhase  NodePhase
	resumeUnsup  bool
	fired        bool
	mu           sync.Mutex
	renameDone   bool
	arrivedPath  string
	phaseHistory []NodePhase
}

func (f *faultSpec) recordPhase(p NodePhase) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.phaseHistory) == 0 || f.phaseHistory[len(f.phaseHistory)-1] != p {
		f.phaseHistory = append(f.phaseHistory, p)
	}
}

func (f *faultSpec) markFired() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fired {
		return false
	}
	f.fired = true
	return true
}

var errInjectedCrash = errors.New("injected crash")

// --- In-memory virtual filesystem backing mock SFTP and mock FTP clients ---

type vfsEntry struct {
	dir     bool
	mode    fs.FileMode
	owner   string
	modTime time.Time
	data    []byte
}

type vfs struct {
	mu              sync.Mutex
	entries         map[string]*vfsEntry
	caseInsensitive bool
	defaultOwner    string
	now             time.Time
}

func newVFS(caseInsensitive bool) *vfs {
	t0 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	v := &vfs{
		entries:         make(map[string]*vfsEntry),
		caseInsensitive: caseInsensitive,
		defaultOwner:    "1000:1000",
		now:             t0,
	}
	v.entries["/"] = &vfsEntry{dir: true, mode: fs.ModeDir | 0755, owner: v.defaultOwner, modTime: t0}
	return v
}

func (v *vfs) tick() time.Time {
	v.now = v.now.Add(time.Second)
	return v.now
}

func (v *vfs) resolveLocked(name string) (string, *vfsEntry, bool) {
	clean := path.Clean(name)
	if e, ok := v.entries[clean]; ok {
		return clean, e, true
	}
	if !v.caseInsensitive {
		return clean, nil, false
	}
	for k, e := range v.entries {
		if strings.EqualFold(k, clean) {
			return k, e, true
		}
	}
	return clean, nil, false
}

func (v *vfs) mkdirAll(dir string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	clean := path.Clean(dir)
	parts := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	cur := "/"
	for _, p := range parts {
		if p == "" {
			continue
		}
		cur = path.Join(cur, p)
		if _, _, ok := v.resolveLocked(cur); !ok {
			v.entries[cur] = &vfsEntry{dir: true, mode: fs.ModeDir | 0755, owner: v.defaultOwner, modTime: v.tick()}
		}
	}
}

func (v *vfs) writeFile(name string, data []byte, mode fs.FileMode) {
	v.mu.Lock()
	defer v.mu.Unlock()
	clean := path.Clean(name)
	cp := append([]byte(nil), data...)
	v.entries[clean] = &vfsEntry{dir: false, mode: mode.Perm(), owner: v.defaultOwner, modTime: v.tick(), data: cp}
}

func (v *vfs) readFileRaw(name string) ([]byte, fs.FileMode, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	_, e, ok := v.resolveLocked(name)
	if !ok || e.dir {
		return nil, 0, false
	}
	return append([]byte(nil), e.data...), e.mode, true
}

func (v *vfs) leftoverPartFiles(root string) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	prefix := strings.TrimSuffix(path.Clean(root), "/") + "/"
	var out []string
	for k := range v.entries {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		base := path.Base(k)
		if strings.HasPrefix(base, ".burrow-") && strings.HasSuffix(base, ".part") {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func (v *vfs) stat(name string) (fileclient.Entry, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	k, e, ok := v.resolveLocked(name)
	if !ok {
		return fileclient.Entry{}, fs.ErrNotExist
	}
	return fileclient.Entry{
		Name:      path.Base(k),
		Size:      int64(len(e.data)),
		Directory: e.dir,
		Modified:  e.modTime,
		Owner:     e.owner,
		Mode:      e.mode,
		ModeKnown: true,
	}, nil
}

func (v *vfs) readDir(dir string) ([]fileclient.Entry, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	resolved, e, ok := v.resolveLocked(dir)
	if !ok {
		return nil, fs.ErrNotExist
	}
	if !e.dir {
		return nil, fileclient.ErrNotDirectory
	}
	var out []fileclient.Entry
	for k, child := range v.entries {
		if k == resolved {
			continue
		}
		if path.Dir(k) == resolved {
			out = append(out, fileclient.Entry{
				Name:      path.Base(k),
				Size:      int64(len(child.data)),
				Directory: child.dir,
				Modified:  child.modTime,
				Owner:     child.owner,
				Mode:      child.mode,
				ModeKnown: true,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// --- Shared mock write stream with optional mid-write crash injection ---

type vfsWriter struct {
	v       *vfs
	key     string
	offset  int64
	fault   *faultSpec
	written int
}

func (w *vfsWriter) Write(p []byte) (int, error) {
	if w.fault != nil {
		w.fault.mu.Lock()
		kind := w.fault.kind
		cut := w.fault.midWriteCut
		tail := w.fault.extraTail
		fired := w.fault.fired
		w.fault.mu.Unlock()

		if !fired && (kind == faultMidWriteBeforeCheckpoint || kind == faultMidWriteAfterCheckpoint) {
			if w.written+len(p) >= cut {
				remain := max(cut-w.written, 0)
				if remain > 0 {
					w.applyBytes(p[:remain])
					w.written += remain
				}
				if len(tail) > 0 {
					// Simulate unconfirmed bytes arriving on the server after client disconnect.
					w.applyBytes(tail)
				}
				w.fault.markFired()
				if kind == faultMidWriteBeforeCheckpoint {
					// Return 0 bytes acknowledged to caller even though bytes landed on target.
					return 0, io.ErrUnexpectedEOF
				}
				return remain, io.ErrUnexpectedEOF
			}
		}
	}
	w.applyBytes(p)
	w.written += len(p)
	return len(p), nil
}

func (w *vfsWriter) applyBytes(p []byte) {
	w.v.mu.Lock()
	defer w.v.mu.Unlock()
	e, ok := w.v.entries[w.key]
	if !ok {
		return
	}
	end := int(w.offset) + len(p)
	if end > len(e.data) {
		grown := make([]byte, end)
		copy(grown, e.data)
		e.data = grown
	}
	copy(e.data[w.offset:], p)
	w.offset += int64(len(p))
	e.modTime = w.v.tick()
}

func (w *vfsWriter) Close() error { return nil }

// --- Mock SFTP client implementing PrivateStageDirectory, PrivateStageWriter, PermissionSetter, ExclusiveWriter ---

type mockSFTPClient struct {
	v     *vfs
	fault *faultSpec
	done  chan struct{}
}

var (
	_ fileclient.Client                = (*mockSFTPClient)(nil)
	_ fileclient.PrivateStageDirectory = (*mockSFTPClient)(nil)
	_ fileclient.PrivateStageWriter    = (*mockSFTPClient)(nil)
	_ fileclient.PermissionSetter      = (*mockSFTPClient)(nil)
	_ fileclient.ExclusiveWriter       = (*mockSFTPClient)(nil)
)

func newMockSFTPClient(v *vfs, fault *faultSpec) *mockSFTPClient {
	return &mockSFTPClient{v: v, fault: fault, done: make(chan struct{})}
}

func (c *mockSFTPClient) InitialPath(context.Context) (string, error) { return "/", nil }
func (c *mockSFTPClient) ReadDir(_ context.Context, d string) ([]fileclient.Entry, error) {
	return c.v.readDir(d)
}
func (c *mockSFTPClient) Stat(_ context.Context, name string) (fileclient.Entry, error) {
	return c.v.stat(name)
}

func (c *mockSFTPClient) OpenRead(_ context.Context, name string, offset int64) (io.ReadCloser, error) {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	_, e, ok := c.v.resolveLocked(name)
	if !ok {
		return nil, fs.ErrNotExist
	}
	if e.dir {
		return nil, fs.ErrInvalid
	}
	if e.mode.Perm()&0400 == 0 {
		return nil, fs.ErrPermission
	}
	if offset > int64(len(e.data)) {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	cp := append([]byte(nil), e.data[offset:]...)
	return io.NopCloser(bytes.NewReader(cp)), nil
}

func (c *mockSFTPClient) openWriteInternal(name string, offset int64, truncate, exclusive bool, mode fs.FileMode) (io.WriteCloser, bool, error) {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	clean := path.Clean(name)
	parentKey, parent, ok := c.v.resolveLocked(path.Dir(clean))
	if !ok || !parent.dir {
		return nil, false, fs.ErrNotExist
	}
	k, e, exists := c.v.resolveLocked(clean)
	if exclusive {
		if exists {
			return nil, false, fs.ErrExist
		}
		key := path.Join(parentKey, path.Base(clean))
		c.v.entries[key] = &vfsEntry{mode: mode.Perm(), owner: c.v.defaultOwner, modTime: c.v.tick()}
		return &vfsWriter{v: c.v, key: key, offset: offset, fault: c.fault}, true, nil
	}
	if !exists {
		key := path.Join(parentKey, path.Base(clean))
		c.v.entries[key] = &vfsEntry{mode: mode.Perm(), owner: c.v.defaultOwner, modTime: c.v.tick()}
		return &vfsWriter{v: c.v, key: key, offset: offset, fault: c.fault}, true, nil
	}
	if e.dir {
		return nil, false, fs.ErrInvalid
	}
	if truncate {
		e.data = nil
		e.modTime = c.v.tick()
	}
	return &vfsWriter{v: c.v, key: k, offset: offset, fault: c.fault}, false, nil
}

func (c *mockSFTPClient) OpenWrite(_ context.Context, name string, offset int64, truncate bool) (io.WriteCloser, error) {
	w, _, err := c.openWriteInternal(name, offset, truncate, false, 0644)
	return w, err
}

func (c *mockSFTPClient) OpenCreateExclusive(_ context.Context, name string) (io.WriteCloser, error) {
	w, _, err := c.openWriteInternal(name, 0, false, true, 0644)
	return w, err
}

func (c *mockSFTPClient) Mkdir(_ context.Context, name string) error {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	clean := path.Clean(name)
	parentKey, parent, ok := c.v.resolveLocked(path.Dir(clean))
	if !ok || !parent.dir {
		return fs.ErrNotExist
	}
	if _, _, exists := c.v.resolveLocked(clean); exists {
		return fs.ErrExist
	}
	c.v.entries[path.Join(parentKey, path.Base(clean))] = &vfsEntry{
		dir: true, mode: fs.ModeDir | 0755, owner: c.v.defaultOwner, modTime: c.v.tick(),
	}
	return nil
}

func (c *mockSFTPClient) MkdirPrivate(_ context.Context, name string) (bool, error) {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	clean := path.Clean(name)
	parentKey, parent, ok := c.v.resolveLocked(path.Dir(clean))
	if !ok || !parent.dir {
		return false, fs.ErrNotExist
	}
	if _, _, exists := c.v.resolveLocked(clean); exists {
		return false, fs.ErrExist
	}
	c.v.entries[path.Join(parentKey, path.Base(clean))] = &vfsEntry{
		dir: true, mode: fs.ModeDir | 0700, owner: c.v.defaultOwner, modTime: c.v.tick(),
	}
	return true, nil
}

func (c *mockSFTPClient) CheckPrivateDirectory(_ context.Context, name string, use fileclient.StageDirectoryUse) error {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	resolved, e, ok := c.v.resolveLocked(name)
	if !ok {
		return fileclient.ErrStageAbsent
	}
	if !e.dir || e.owner != c.v.defaultOwner {
		return errors.New("invalid private stage directory")
	}
	if use == fileclient.StageRemoveEmpty || use == fileclient.StageCancelPending && e.mode != fs.ModeDir|0700 {
		return nil
	}
	if e.mode != fs.ModeDir|0700 {
		return errors.New("stage dir permissions changed")
	}
	var children []string
	for k := range c.v.entries {
		if k != resolved && path.Dir(k) == resolved {
			children = append(children, path.Base(k))
		}
	}
	if len(children) == 0 {
		return nil
	}
	if use == fileclient.StageEmpty || len(children) != 1 || children[0] != "content" {
		return errors.New("unexpected entry in private stage dir")
	}
	child := c.v.entries[path.Join(resolved, "content")]
	if child.dir || child.owner != c.v.defaultOwner {
		return errors.New("invalid content entry")
	}
	if use == fileclient.StageCreatePending || use == fileclient.StageCancelPending {
		if len(child.data) != 0 {
			return errors.New("unrecognized pending stage content")
		}
		return fileclient.ErrPendingStageFile
	}
	return nil
}

func (c *mockSFTPClient) CheckLegacyStage(_ context.Context, name string, finalMode fs.FileMode) error {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	_, e, ok := c.v.resolveLocked(name)
	if !ok {
		return fileclient.ErrStageAbsent
	}
	if e.dir || (e.mode != finalMode && e.mode&0077 != 0) {
		return errors.New("invalid legacy stage")
	}
	return nil
}

func (c *mockSFTPClient) PreserveStageGroup(_ context.Context, stage, destination string) error {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	_, s, sok := c.v.resolveLocked(stage)
	_, d, dok := c.v.resolveLocked(destination)
	if !sok || !dok || s.dir || d.dir {
		return fs.ErrNotExist
	}
	s.owner = d.owner
	return nil
}

func (c *mockSFTPClient) OpenPrivateWrite(_ context.Context, name string, offset int64, truncate, create bool) (io.WriteCloser, bool, error) {
	if !create {
		c.v.mu.Lock()
		_, e, ok := c.v.resolveLocked(name)
		if !ok {
			c.v.mu.Unlock()
			return nil, false, fileclient.ErrStageAbsent
		}
		if e.dir {
			c.v.mu.Unlock()
			return nil, false, fs.ErrInvalid
		}
		// Match real sftpClient.OpenPrivateWrite: restore 0600 on the handle.
		e.mode = 0600
		c.v.mu.Unlock()
	}
	return c.openWriteInternal(name, offset, truncate, create, 0600)
}

func (c *mockSFTPClient) Chmod(_ context.Context, name string, mode fs.FileMode) error {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	_, e, ok := c.v.resolveLocked(name)
	if !ok {
		return fs.ErrNotExist
	}
	if e.dir {
		e.mode = fs.ModeDir | mode.Perm()
	} else {
		e.mode = mode.Perm()
	}
	return nil
}

func (c *mockSFTPClient) Rename(_ context.Context, from, to string, options ...fileclient.RenameOptions) error {
	noReplace := len(options) > 0 && options[0].NoReplace
	if c.fault != nil && c.fault.kind == faultConcurrentArrivalOnRename && noReplace && c.fault.markFired() {
		mode := c.fault.arrivalMode
		if mode == 0 {
			mode = 0644
		}
		c.v.writeFile(to, c.fault.arrivalData, mode)
		c.fault.mu.Lock()
		c.fault.arrivedPath = to
		c.fault.mu.Unlock()
	}
	c.v.mu.Lock()
	fromKey, fromEntry, ok := c.v.resolveLocked(from)
	if !ok {
		c.v.mu.Unlock()
		return fs.ErrNotExist
	}
	toClean := path.Clean(to)
	toKey, _, toExists := c.v.resolveLocked(toClean)
	if noReplace && toExists && toKey != fromKey {
		c.v.mu.Unlock()
		return fs.ErrExist
	}
	if toExists {
		delete(c.v.entries, toKey)
	}
	delete(c.v.entries, fromKey)
	c.v.entries[toClean] = fromEntry
	c.v.mu.Unlock()

	if c.fault != nil && c.fault.kind == faultPostRenameBeforeJournal && c.fault.markFired() {
		c.fault.mu.Lock()
		c.fault.renameDone = true
		c.fault.mu.Unlock()
		return io.EOF
	}
	return nil
}

func (c *mockSFTPClient) Remove(_ context.Context, name string, directory bool) error {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	k, e, ok := c.v.resolveLocked(name)
	if !ok {
		return fs.ErrNotExist
	}
	if directory != e.dir {
		return fs.ErrInvalid
	}
	if directory {
		for other := range c.v.entries {
			if other != k && path.Dir(other) == k {
				return errors.New("directory not empty")
			}
		}
	}
	delete(c.v.entries, k)
	return nil
}

func (c *mockSFTPClient) Done() <-chan struct{} { return c.done }
func (c *mockSFTPClient) Close() error          { return nil }

// --- Mock FTP client implementing PrivateDirectoryMaker + PermissionSetter (no PrivateStageDirectory) ---

type mockFTPClient struct {
	v     *vfs
	fault *faultSpec
	done  chan struct{}
}

var (
	_ fileclient.Client                = (*mockFTPClient)(nil)
	_ fileclient.PrivateDirectoryMaker = (*mockFTPClient)(nil)
	_ fileclient.PermissionSetter      = (*mockFTPClient)(nil)
)

func newMockFTPClient(v *vfs, fault *faultSpec) *mockFTPClient {
	return &mockFTPClient{v: v, fault: fault, done: make(chan struct{})}
}

func (c *mockFTPClient) InitialPath(context.Context) (string, error) { return "/", nil }
func (c *mockFTPClient) ReadDir(_ context.Context, d string) ([]fileclient.Entry, error) {
	return c.v.readDir(d)
}
func (c *mockFTPClient) Stat(_ context.Context, name string) (fileclient.Entry, error) {
	return c.v.stat(name)
}
func (c *mockFTPClient) OpenRead(_ context.Context, name string, offset int64) (io.ReadCloser, error) {
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	_, e, ok := c.v.resolveLocked(name)
	if !ok {
		return nil, fs.ErrNotExist
	}
	if e.dir {
		return nil, fs.ErrInvalid
	}
	if e.mode.Perm()&0400 == 0 {
		return nil, fs.ErrPermission
	}
	cp := append([]byte(nil), e.data[min(int(offset), len(e.data)):]...)
	return io.NopCloser(bytes.NewReader(cp)), nil
}

func (c *mockFTPClient) OpenWrite(_ context.Context, name string, offset int64, truncate bool) (io.WriteCloser, error) {
	if offset > 0 && c.fault != nil && c.fault.resumeUnsup {
		return nil, fileclient.ErrResumeUnsupported
	}
	c.v.mu.Lock()
	defer c.v.mu.Unlock()
	clean := path.Clean(name)
	parentKey, parent, ok := c.v.resolveLocked(path.Dir(clean))
	if !ok || !parent.dir {
		return nil, fs.ErrNotExist
	}
	k, e, exists := c.v.resolveLocked(clean)
	if !exists {
		key := path.Join(parentKey, path.Base(clean))
		c.v.entries[key] = &vfsEntry{mode: 0644, owner: c.v.defaultOwner, modTime: c.v.tick()}
		return &vfsWriter{v: c.v, key: key, offset: offset, fault: c.fault}, nil
	}
	if e.dir {
		return nil, fs.ErrInvalid
	}
	if truncate {
		e.data = nil
		e.modTime = c.v.tick()
	}
	return &vfsWriter{v: c.v, key: k, offset: offset, fault: c.fault}, nil
}

func (c *mockFTPClient) Mkdir(_ context.Context, name string) error {
	return (&mockSFTPClient{v: c.v}).Mkdir(context.Background(), name)
}

func (c *mockFTPClient) MkdirPrivate(_ context.Context, name string) (bool, error) {
	return (&mockSFTPClient{v: c.v}).MkdirPrivate(context.Background(), name)
}

func (c *mockFTPClient) Chmod(_ context.Context, name string, mode fs.FileMode) error {
	return (&mockSFTPClient{v: c.v}).Chmod(context.Background(), name, mode)
}

func (c *mockFTPClient) Rename(ctx context.Context, from, to string, options ...fileclient.RenameOptions) error {
	return (&mockSFTPClient{v: c.v, fault: c.fault}).Rename(ctx, from, to, options...)
}

func (c *mockFTPClient) Remove(ctx context.Context, name string, directory bool) error {
	return (&mockSFTPClient{v: c.v}).Remove(ctx, name, directory)
}

func (c *mockFTPClient) Done() <-chan struct{} { return c.done }
func (c *mockFTPClient) Close() error          { return nil }

// Mount the mock source under an OS-local path while its backing tree uses protocol paths.
type mountedLocalTestSource struct {
	*mockSFTPClient
	root string
}

func (s mountedLocalTestSource) sourcePath(name string) string {
	return path.Join("/src", filepath.ToSlash(strings.TrimPrefix(name, s.root)))
}

func (s mountedLocalTestSource) Stat(ctx context.Context, name string) (fileclient.Entry, error) {
	return s.mockSFTPClient.Stat(ctx, s.sourcePath(name))
}

func (s mountedLocalTestSource) ReadDir(ctx context.Context, name string) ([]fileclient.Entry, error) {
	return s.mockSFTPClient.ReadDir(ctx, s.sourcePath(name))
}

func (s mountedLocalTestSource) OpenRead(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	return s.mockSFTPClient.OpenRead(ctx, s.sourcePath(name), offset)
}

// --- Fault-injecting wrapper around real localClient preserving FileIdentity, PermissionSetter, ExclusiveWriter ---

type faultLocalClient struct {
	fileclient.Client
	fault *faultSpec
}

var (
	_ fileclient.Client           = (*faultLocalClient)(nil)
	_ fileclient.FileIdentity     = (*faultLocalClient)(nil)
	_ fileclient.PermissionSetter = (*faultLocalClient)(nil)
	_ fileclient.ExclusiveWriter  = (*faultLocalClient)(nil)
)

func (c *faultLocalClient) SameFile(ctx context.Context, a, b string) (bool, error) {
	return c.Client.(fileclient.FileIdentity).SameFile(ctx, a, b)
}

func (c *faultLocalClient) Chmod(ctx context.Context, name string, mode fs.FileMode) error {
	return c.Client.(fileclient.PermissionSetter).Chmod(ctx, name, mode)
}

func withLocalFault(client fileclient.Client, fault *faultSpec) fileclient.Client {
	wrapped := &faultLocalClient{Client: client, fault: fault}
	if preserver, ok := client.(fileclient.PermissionPreserver); ok {
		return struct {
			*faultLocalClient
			fileclient.PermissionPreserver
		}{wrapped, preserver}
	}
	return wrapped
}

func (c *faultLocalClient) OpenCreateExclusive(ctx context.Context, name string) (io.WriteCloser, error) {
	w, err := c.Client.(fileclient.ExclusiveWriter).OpenCreateExclusive(ctx, name)
	if err != nil || c.fault == nil {
		return w, err
	}
	return &faultLocalWriter{WriteCloser: w, fault: c.fault}, nil
}

func (c *faultLocalClient) OpenWrite(ctx context.Context, name string, offset int64, truncate bool) (io.WriteCloser, error) {
	w, err := c.Client.OpenWrite(ctx, name, offset, truncate)
	if err != nil || c.fault == nil {
		return w, err
	}
	return &faultLocalWriter{WriteCloser: w, fault: c.fault}, nil
}

func (c *faultLocalClient) Rename(ctx context.Context, from, to string, options ...fileclient.RenameOptions) error {
	noReplace := len(options) > 0 && options[0].NoReplace
	if c.fault != nil && c.fault.kind == faultConcurrentArrivalOnRename && noReplace && c.fault.markFired() {
		mode := c.fault.arrivalMode
		if mode == 0 {
			mode = 0644
		}
		if err := os.WriteFile(to, c.fault.arrivalData, mode); err != nil {
			return err
		}
		c.fault.mu.Lock()
		c.fault.arrivedPath = to
		c.fault.mu.Unlock()
	}
	if err := c.Client.Rename(ctx, from, to, options...); err != nil {
		return err
	}
	if c.fault != nil && c.fault.kind == faultPostRenameBeforeJournal && c.fault.markFired() {
		c.fault.mu.Lock()
		c.fault.renameDone = true
		c.fault.mu.Unlock()
		return io.EOF
	}
	return nil
}

type faultLocalWriter struct {
	io.WriteCloser
	fault   *faultSpec
	written int
}

func (w *faultLocalWriter) Write(p []byte) (int, error) {
	w.fault.mu.Lock()
	kind := w.fault.kind
	cut := w.fault.midWriteCut
	tail := w.fault.extraTail
	fired := w.fault.fired
	w.fault.mu.Unlock()

	if !fired && (kind == faultMidWriteBeforeCheckpoint || kind == faultMidWriteAfterCheckpoint) {
		if w.written+len(p) >= cut {
			remain := max(cut-w.written, 0)
			if remain > 0 {
				if _, err := w.WriteCloser.Write(p[:remain]); err != nil {
					return 0, err
				}
				w.written += remain
			}
			if len(tail) > 0 {
				_, _ = w.WriteCloser.Write(tail)
			}
			w.fault.markFired()
			if kind == faultMidWriteBeforeCheckpoint {
				return 0, io.ErrUnexpectedEOF
			}
			return remain, io.ErrUnexpectedEOF
		}
	}
	n, err := w.WriteCloser.Write(p)
	w.written += n
	return n, err
}

// --- Checkpoint JSON round-trip + Snapshot.Validate helper ---

func roundTripAndValidateJob(t *testing.T, job *Job) *Job {
	t.Helper()
	task := &Task[int]{
		ID:           1,
		Entry:        fileclient.Entry{Name: job.Name},
		SourceRemote: job.SourceRemote,
		SourcePath:   job.SourcePath,
		TargetPath:   job.TargetPath,
		State:        Paused,
		Total:        job.Total,
		Job:          job,
	}
	savedTask := task.Snapshot(1)
	if savedTask.Root != nil && savedTask.Root.Done {
		savedTask.State = Done
	}
	snap := SavedSnapshot{
		Version:     4,
		NextBatchID: 1,
		NextID:      1,
		Batches:     []SavedBatch{{ID: 1, Policy: int(job.Batch.Policy.Load())}},
		Sessions: []SavedSession{{
			ID: 1,
			Session: workspace.Session{
				Endpoint: profile.Endpoint{
					Name: "test", Host: "example.invalid", Protocol: "ftp", Port: 21,
					Config: profile.Config{ID: "site", Auth: "anonymous"},
				},
			},
		}},
		Tasks: []SavedTask{savedTask},
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("json.Marshal snapshot: %v", err)
	}
	var decoded SavedSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal snapshot: %v", err)
	}
	if err := decoded.Validate(); err != nil {
		t.Fatalf("Snapshot.Validate failed on crashed state: %v\njson: %s", err, raw)
	}
	restoredTask := RestoreTask[int](decoded.Tasks[0], job.Batch, nil, nil)
	restoredTask.Job.DestinationKey = job.DestinationKey
	assertSamePhases(t, job.Root, restoredTask.Job.Root)
	return restoredTask.Job
}

func assertSamePhases(t *testing.T, before, after *Node) {
	t.Helper()
	if before == nil && after == nil {
		return
	}
	if before == nil || after == nil {
		t.Fatalf("node presence mismatch across JSON round-trip: %v vs %v", before != nil, after != nil)
	}
	if before.Phase() != after.Phase() {
		t.Fatalf("Node.Phase changed across JSON round-trip: before=%s after=%s", before.Phase(), after.Phase())
	}
	if len(before.Children) != len(after.Children) {
		t.Fatalf("children count mismatch: %d vs %d", len(before.Children), len(after.Children))
	}
	for i := range before.Children {
		assertSamePhases(t, before.Children[i], after.Children[i])
	}
}

func assertNoLeakedLocks(t *testing.T, locks *Locks) {
	t.Helper()
	locks.mu.Lock()
	held := len(locks.held)
	locks.mu.Unlock()
	if held != 0 {
		t.Fatalf("destination lock leak detected: %d locks still held", held)
	}
}

func assertValidPhaseHistory(t *testing.T, history []NodePhase) {
	t.Helper()
	// JournalNode is called at durable checkpoints rather than every in-memory
	// transition (e.g. PhaseStaged is only journaled before a chmod that strips
	// owner r/w bits, and abortCommit on a NoReplace race returns to PhaseStaged
	// in memory before Skip discards the stage), so observed checkpoints may span
	// those un-journaled intermediate PhaseStaged steps.
	allowed := map[[2]NodePhase]bool{
		{PhasePlanned, PhaseStaging}:    true,
		{PhasePlanned, PhaseSkipped}:    true,
		{PhasePlanned, PhaseDone}:       true, // directory node
		{PhaseStaging, PhaseStaged}:     true,
		{PhaseStaging, PhaseCommitting}: true,
		{PhaseStaging, PhaseSkipped}:    true,
		{PhaseStaging, PhasePlanned}:    true, // vanished stage dir forgotten
		{PhaseStaged, PhaseCommitting}:  true,
		{PhaseStaged, PhaseSkipped}:     true,
		{PhaseStaged, PhaseStaging}:     true, // vanished temp file reset
		{PhaseCommitting, PhaseDone}:    true,
		{PhaseCommitting, PhaseStaged}:  true, // retryable error or commit recovery rollback
		{PhaseCommitting, PhaseSkipped}: true, // NoReplace race -> abortCommit -> Skip
		{PhaseCommitting, PhaseStaging}: true, // stage vanished on retry after rollback
		{PhaseCommitting, PhasePlanned}: true, // discarded via cleanup
	}
	for i := 1; i < len(history); i++ {
		edge := [2]NodePhase{history[i-1], history[i]}
		if !allowed[edge] {
			t.Fatalf("illegal NodePhase transition %s -> %s (full history: %v)", edge[0], edge[1], history)
		}
	}
}

func leftoverLocalParts(t *testing.T, dir string) []string {
	t.Helper()
	var parts []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		base := filepath.Base(p)
		if strings.HasPrefix(base, ".burrow-") && strings.HasSuffix(base, ".part") {
			parts = append(parts, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return parts
}

// --- Unit test for NodePhase derivation & JSON transparency ---

func TestNodePhaseDerivationAndJSONCompatibility(t *testing.T) {
	entry := fileclient.Entry{Name: "a.bin", Size: 4, Mode: 0600, ModeKnown: true}
	digest := strings.Repeat("a", 64)
	stageDir := "/dst/.burrow-" + strings.Repeat("b", 32) + ".part"
	temp := stageDir + "/content"

	cases := []struct {
		name string
		node *Node
		want NodePhase
		text string
	}{
		{"nil", nil, PhasePlanned, "planned"},
		{"planned", &Node{Source: "/src/a.bin", Entry: entry, Total: 4}, PhasePlanned, "planned"},
		{"staging dir only", &Node{Source: "/src/a.bin", Destination: "/dst/a.bin", StageDirectory: stageDir, Entry: entry, Total: 4}, PhaseStaging, "staging"},
		{"staging temp", &Node{Source: "/src/a.bin", Destination: "/dst/a.bin", Temporary: temp, Entry: entry, Total: 4}, PhaseStaging, "staging"},
		{"staged", &Node{Source: "/src/a.bin", Destination: "/dst/a.bin", Temporary: temp, Staged: &entry, Digest: digest, Entry: entry, Total: 4}, PhaseStaged, "staged"},
		{"committing", &Node{Source: "/src/a.bin", Destination: "/dst/a.bin", Temporary: temp, Staged: &entry, Digest: digest, Committing: true, Entry: entry, Total: 4}, PhaseCommitting, "committing"},
		{"skipped", &Node{Source: "/src/a.bin", Skipped: true, Entry: entry, Total: 4}, PhaseSkipped, "skipped"},
		{"done", &Node{Source: "/src/a.bin", Destination: "/dst/a.bin", Done: true, Staged: &entry, Digest: digest, Entry: entry, Total: 4}, PhaseDone, "done"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.node.Phase(); got != tc.want || got.String() != tc.text {
				t.Fatalf("Phase() = %v (%q), want %v (%q)", got, got.String(), tc.want, tc.text)
			}
			if tc.node == nil {
				return
			}
			saved := SnapshotNodeState(tc.node)
			raw, err := json.Marshal(saved)
			if err != nil {
				t.Fatal(err)
			}
			// Verify no unexpected "phase" field was added to the persisted JSON schema.
			var fields map[string]any
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			if _, hasPhase := fields["phase"]; hasPhase {
				t.Fatalf("SavedNode JSON unexpectedly contains phase field: %s", raw)
			}
			var decoded SavedNode
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			restored := RestoreNode(&decoded)
			if restored.Phase() != tc.want {
				t.Fatalf("restored Phase() = %v, want %v", restored.Phase(), tc.want)
			}
		})
	}
}

// --- Model-Based / State-Machine Property Test across Local + Mock SFTP + Mock FTP ---

func TestTransferFSMPropertyInterleavings(t *testing.T) {
	const trialsPerBackend = 60
	backends := []string{"local", "sftp", "ftp"}

	for bi, backend := range backends {
		t.Run(backend, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(0xB0220500+uint64(bi), 0xF5A17E57))
			for trial := range trialsPerBackend {
				runPropertyTrial(t, rng, backend, trial)
			}
		})
	}
}

func runPropertyTrial(t *testing.T, rng *rand.Rand, backend string, trial int) {
	t.Helper()
	ctx := t.Context()

	// Pick file payload (include 0-byte, small, and multi-KB sizes).
	sizeChoices := []int{0, 17, 128, 4096, 16384}
	size := sizeChoices[rng.IntN(len(sizeChoices))]
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte('a' + (i+trial)%26)
	}

	// Pick conflict policy: 1=overwrite, 2=skip, 3=rename(keep-both).
	policy := 1 + rng.IntN(3)
	// Decide whether a pre-existing destination file is present (and its mode).
	preExist := rng.IntN(2) == 0
	var preData []byte
	var preMode fs.FileMode
	if preExist {
		preData = []byte("existing-destination-original-bytes")
		modes := []fs.FileMode{0644, 0600, 0400, 0200}
		preMode = modes[rng.IntN(len(modes))]
		// Note: FTP cannot verify an unreadable 0200 target after an uncertain crash
		// if the staging file still exists (no atomic rename/inode proof); test FTP 0200
		// specifically on non-surviving-stage or normal paths, and test Local+SFTP 0200 everywhere.
		if backend == "ftp" && preMode == 0200 && policy == 1 {
			preMode = 0600
		}
	}

	// Decide fault sequence (1..3 faults followed by clean retry OR cancel+cleanup).
	faultKinds := []faultKind{
		faultNone,
		faultBeforeWrite,
		faultMidWriteBeforeCheckpoint,
		faultMidWriteAfterCheckpoint,
		faultPostChmodBeforeRename,
		faultPostRenameBeforeJournal,
		faultConcurrentArrivalOnRename,
		faultCancelAtPhase,
	}
	numFaults := 1 + rng.IntN(3)
	cancelAfterFaults := rng.IntN(5) == 0 // 20% of trials end in cancellation + cleanup

	// Prepare source & target environments per backend.
	var (
		sourcePath string
		targetDir  string
		destKey    string
		srcRemote  bool
		newClients func(*faultSpec) (fileclient.Client, fileclient.Client, func())
		readTarget func(string) ([]byte, fs.FileMode, bool)
		listParts  func() []string
	)

	fileName := "item.bin"
	checkMode := backend != "local" || runtime.GOOS != "windows"

	switch backend {
	case "local":
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		dstDir := filepath.Join(base, "dst")
		if err := os.MkdirAll(dstDir, 0700); err != nil {
			t.Fatal(err)
		}
		sourcePath = "/src/" + fileName
		srcFS := newVFS(false)
		srcFS.mkdirAll("/src")
		srcFS.writeFile(sourcePath, payload, 0600)
		if preExist {
			if err := os.WriteFile(filepath.Join(dstDir, fileName), preData, preMode); err != nil {
				t.Fatal(err)
			}
		}
		targetDir = dstDir
		destKey = "local"
		srcRemote = true
		newClients = func(f *faultSpec) (fileclient.Client, fileclient.Client, func()) {
			src := newMockSFTPClient(srcFS, nil)
			rawDst, err := fileclient.OpenLocalRoot(ctx, dstDir)
			if err != nil {
				t.Fatal(err)
			}
			dst := withLocalFault(rawDst, f)
			return src, dst, func() {
				_ = src.Close()
				_ = rawDst.Close()
			}
		}
		readTarget = func(p string) ([]byte, fs.FileMode, bool) {
			info, err := os.Lstat(p)
			if err != nil {
				return nil, 0, false
			}
			mode := info.Mode().Perm()
			if mode&0400 == 0 {
				_ = os.Chmod(p, 0600)
				defer func() { _ = os.Chmod(p, mode) }()
			}
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read local target %s: %v", p, err)
			}
			return data, mode, true
		}
		listParts = func() []string { return leftoverLocalParts(t, dstDir) }

	case "sftp", "ftp":
		localRoot := t.TempDir()
		srcFS := newVFS(false)
		dstFS := newVFS(false)
		srcFS.mkdirAll("/src")
		dstFS.mkdirAll("/dst")
		sourcePath = filepath.Join(localRoot, fileName)
		srcFS.writeFile("/src/"+fileName, payload, 0600)
		if preExist {
			dstFS.writeFile("/dst/"+fileName, preData, preMode)
		}
		targetDir = "/dst"
		destKey = "remote"
		srcRemote = false
		newClients = func(f *faultSpec) (fileclient.Client, fileclient.Client, func()) {
			src := mountedLocalTestSource{newMockSFTPClient(srcFS, nil), localRoot}
			var dst fileclient.Client
			if backend == "sftp" {
				dst = newMockSFTPClient(dstFS, f)
			} else {
				dst = newMockFTPClient(dstFS, f)
			}
			return src, dst, func() {
				_ = src.Close()
				_ = dst.Close()
			}
		}
		readTarget = func(p string) ([]byte, fs.FileMode, bool) { return dstFS.readFileRaw(p) }
		listParts = func() []string { return dstFS.leftoverPartFiles("/dst") }
	}

	batch := &Batch{ID: 1}
	batch.Policy.Store(int32(policy))
	job := &Job{
		SourceRemote:   srcRemote,
		SourcePath:     sourcePath,
		TargetPath:     targetDir,
		Name:           fileName,
		DestinationKey: destKey,
		Batch:          batch,
		Temporary:      make(map[string]struct{}),
	}
	var locks Locks
	expectedOriginalPath := Join(!srcRemote, targetDir, fileName)
	var arrivalPath string
	var arrivalData []byte
	var arrivalRestrictedOverwriteBlocked bool
	var history []NodePhase

	runAttempt := func(f *faultSpec) error {
		attemptCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		src, dst, closeClients := newClients(f)
		defer closeClients()

		run := &Run{
			JournalNode: func(n *Node) error {
				phase := n.Phase()
				f.recordPhase(phase)
				if len(history) == 0 || history[len(history)-1] != phase {
					history = append(history, phase)
				}
				switch f.kind {
				case faultBeforeWrite:
					if phase == PhaseStaging && n.Temporary != "" && f.markFired() {
						return errInjectedCrash
					}
				case faultPostChmodBeforeRename:
					if phase == PhaseCommitting && f.markFired() {
						return errInjectedCrash
					}
				case faultCancelAtPhase:
					if phase == f.cancelPhase && f.markFired() {
						cancel()
						return context.Canceled
					}
				}
				return nil
			},
		}
		err := job.Execute(attemptCtx, run, src, dst, &locks)
		assertNoLeakedLocks(t, &locks)
		if job.Root != nil {
			p := job.Root.Phase()
			if len(history) == 0 || history[len(history)-1] != p {
				history = append(history, p)
			}
		}
		if f.arrivedPath != "" {
			arrivalPath = f.arrivedPath
			arrivalData = f.arrivalData
			if !srcRemote && policy == 1 && f.arrivalMode&0044 != 0044 && job.Root != nil && job.Root.StageDirectory == "" {
				arrivalRestrictedOverwriteBlocked = true
			}
		}
		return err
	}

	var lastErr error
	for step := range numFaults {
		fk := faultKinds[rng.IntN(len(faultKinds))]
		// Mid-write faults need non-empty files.
		if size == 0 && (fk == faultMidWriteBeforeCheckpoint || fk == faultMidWriteAfterCheckpoint) {
			fk = faultPostChmodBeforeRename
		}
		// Concurrent arrival on Rename(NoReplace) only fires when no pre-existing file blocks it.
		if preExist && fk == faultConcurrentArrivalOnRename {
			fk = faultPostRenameBeforeJournal
		}
		// Avoid post-rename-before-journal on FTP with identical content? Not an issue here since payload differs.
		spec := &faultSpec{
			kind:        fk,
			midWriteCut: 1 + rng.IntN(max(size, 1)),
			arrivalData: []byte("concurrent-arrival-payload"),
			arrivalMode: 0644,
			resumeUnsup: backend == "ftp" && rng.IntN(3) == 0,
		}
		if fk == faultMidWriteAfterCheckpoint && rng.IntN(2) == 0 && spec.midWriteCut < size {
			// Inject unconfirmed trailing bytes shorter than remaining file size.
			extraLen := min(16, size-spec.midWriteCut)
			spec.extraTail = bytes.Repeat([]byte("Z"), extraLen)
		}
		if fk == faultConcurrentArrivalOnRename && rng.IntN(3) == 0 {
			// Sometimes a restricted (0600) file arrives concurrently on remote upload.
			spec.arrivalMode = 0600
		}
		if fk == faultCancelAtPhase {
			phases := []NodePhase{PhaseStaging, PhaseCommitting}
			spec.cancelPhase = phases[rng.IntN(len(phases))]
		}

		lastErr = runAttempt(spec)
		// Every persisted state after any attempt must round-trip cleanly through JSON + Validate!
		if job.Root != nil {
			job = roundTripAndValidateJob(t, job)
		}
		if lastErr == nil {
			break
		}
		// Restricted concurrent arrival onto an already-staged public remote temp file is
		// intentionally rejected (cannot overwrite restricted file from outside private dir).
		if arrivalRestrictedOverwriteBlocked {
			break
		}
		if cancelAfterFaults && step == numFaults-1 {
			break
		}
	}

	// If trial chose cancel + cleanup (or blocked restricted overwrite), run Cleanup and verify invariants!
	if lastErr != nil && (cancelAfterFaults || arrivalRestrictedOverwriteBlocked) {
		_, dst, closeClients := newClients(&faultSpec{})
		if err := Cleanup(ctx, dst, job); err != nil {
			closeClients()
			t.Fatalf("trial %d (%s): Cleanup failed: %v", trial, backend, err)
		}
		closeClients()
		if len(job.Temporary) != 0 {
			t.Fatalf("trial %d (%s): Cleanup left job.Temporary=%v", trial, backend, job.Temporary)
		}
		if parts := listParts(); len(parts) != 0 {
			t.Fatalf("trial %d (%s): Cleanup left part files on target: %v", trial, backend, parts)
		}
		if preExist && (job.Root == nil || job.Root.Phase() != PhaseDone) {
			got, mode, ok := readTarget(expectedOriginalPath)
			if !ok || !bytes.Equal(got, preData) || checkMode && mode != preMode {
				t.Fatalf("trial %d (%s): pre-existing file damaged on cancel: ok=%v mode=%o len=%d", trial, backend, ok, mode, len(got))
			}
		}
		if arrivalPath != "" && (job.Root == nil || job.Root.Phase() != PhaseDone) {
			got, _, ok := readTarget(arrivalPath)
			if !ok || !bytes.Equal(got, arrivalData) {
				t.Fatalf("trial %d (%s): concurrently arrived file damaged on cancel", trial, backend)
			}
		}
		assertValidPhaseHistory(t, history)
		return
	}

	// Clean retry phase: must converge within bounded attempts (zero stuck retries)!
	const maxCleanRetries = 3
	for attempt := 0; lastErr != nil && attempt < maxCleanRetries; attempt++ {
		lastErr = runAttempt(&faultSpec{})
		if job.Root != nil {
			job = roundTripAndValidateJob(t, job)
		}
	}
	if lastErr != nil {
		t.Fatalf("trial %d (%s, policy=%d, preExist=%v, preMode=%o): stuck retry after faults: %v (phase=%s)",
			trial, backend, policy, preExist, preMode, lastErr, job.Root.Phase())
	}

	// Assert terminal state, zero leftover temps, valid transitions, and zero data loss!
	assertValidPhaseHistory(t, history)
	if phase := job.Root.Phase(); phase != PhaseDone && phase != PhaseSkipped {
		t.Fatalf("trial %d (%s): non-terminal phase %s after nil error", trial, backend, phase)
	}
	if len(job.Temporary) != 0 {
		t.Fatalf("trial %d (%s): leaked job.Temporary=%v", trial, backend, job.Temporary)
	}
	if parts := listParts(); len(parts) != 0 {
		t.Fatalf("trial %d (%s): leftover part files after completion: %v", trial, backend, parts)
	}

	// Verify data integrity invariants.
	switch job.Root.Phase() {
	case PhaseDone:
		got, mode, ok := readTarget(job.Root.Destination)
		if !ok || !bytes.Equal(got, payload) {
			t.Fatalf("trial %d (%s): destination %q content mismatch (ok=%v got=%d want=%d)",
				trial, backend, job.Root.Destination, ok, len(got), len(payload))
		}
		if checkMode && preExist && policy == 1 && job.Root.Destination == expectedOriginalPath && mode != preMode {
			t.Fatalf("trial %d (%s): overwrite failed to preserve mode %o, got %o", trial, backend, preMode, mode)
		}
		if preExist && policy == 3 {
			// Keep-Both: original file MUST be completely untouched!
			if job.Root.Destination == expectedOriginalPath {
				t.Fatalf("trial %d (%s): keep-both overwrote original path", trial, backend)
			}
			orig, origMode, origOK := readTarget(expectedOriginalPath)
			if !origOK || !bytes.Equal(orig, preData) || checkMode && origMode != preMode {
				t.Fatalf("trial %d (%s): keep-both damaged original file", trial, backend)
			}
		}
		if arrivalPath != "" && policy == 3 {
			arr, _, arrOK := readTarget(arrivalPath)
			if !arrOK || !bytes.Equal(arr, arrivalData) {
				t.Fatalf("trial %d (%s): keep-both damaged concurrently arrived file", trial, backend)
			}
		}
	case PhaseSkipped:
		if preExist {
			orig, origMode, origOK := readTarget(expectedOriginalPath)
			if !origOK || !bytes.Equal(orig, preData) || checkMode && origMode != preMode {
				t.Fatalf("trial %d (%s): skip damaged pre-existing file", trial, backend)
			}
		}
		if arrivalPath != "" {
			arr, _, arrOK := readTarget(arrivalPath)
			if !arrOK || !bytes.Equal(arr, arrivalData) {
				t.Fatalf("trial %d (%s): skip damaged concurrently arrived file", trial, backend)
			}
		}
	}
}

// --- Focused invariant tests: write-only (0200) across phases & case-insensitive collisions ---

func TestTransferFSMWriteOnlyCommitRecoveryAcrossBackends(t *testing.T) {
	ctx := t.Context()
	payload := []byte("brand-new-secret-payload")
	original := []byte("old-secret")

	for _, backend := range []string{"local", "sftp"} {
		for _, scenario := range []struct {
			name  string
			fault faultKind
		}{
			{"post_chmod_before_rename", faultPostChmodBeforeRename},
			{"post_rename_before_journal", faultPostRenameBeforeJournal},
		} {
			t.Run(backend+"/"+scenario.name, func(t *testing.T) {
				var (
					job        *Job
					newClients func(*faultSpec) (fileclient.Client, fileclient.Client, func())
					verify     func(string)
					listParts  func() []string
				)
				batch := &Batch{ID: 1}
				batch.Policy.Store(1) // Overwrite

				if backend == "local" {
					base, err := filepath.EvalSymlinks(t.TempDir())
					if err != nil {
						t.Fatal(err)
					}
					dstDir := filepath.Join(base, "dst")
					if err := os.MkdirAll(dstDir, 0700); err != nil {
						t.Fatal(err)
					}
					const srcFile = "/secret.txt"
					srcFS := newVFS(false)
					srcFS.writeFile(srcFile, payload, 0600)
					dstFile := filepath.Join(dstDir, "secret.txt")
					writeRestrictedLocalTestFile(t, dstFile, original)
					job = &Job{
						SourceRemote: true, SourcePath: srcFile, TargetPath: dstDir,
						Name: "secret.txt", DestinationKey: "local", Batch: batch,
						Temporary: make(map[string]struct{}),
					}
					newClients = func(f *faultSpec) (fileclient.Client, fileclient.Client, func()) {
						s := newMockSFTPClient(srcFS, nil)
						d, err := fileclient.OpenLocalRoot(ctx, dstDir)
						if err != nil {
							t.Fatal(err)
						}
						return s, withLocalFault(d, f), func() { _ = s.Close(); _ = d.Close() }
					}
					verify = func(p string) { checkRestrictedLocalTestFile(t, p, payload) }
					listParts = func() []string { return leftoverLocalParts(t, dstDir) }
				} else {
					localRoot := t.TempDir()
					srcFS, dstFS := newVFS(false), newVFS(false)
					srcFS.mkdirAll("/src")
					dstFS.mkdirAll("/dst")
					srcFS.writeFile("/src/secret.txt", payload, 0600)
					dstFS.writeFile("/dst/secret.txt", original, 0200)
					job = &Job{
						SourceRemote: false, SourcePath: filepath.Join(localRoot, "secret.txt"), TargetPath: "/dst",
						Name: "secret.txt", DestinationKey: "remote", Batch: batch,
						Temporary: make(map[string]struct{}),
					}
					newClients = func(f *faultSpec) (fileclient.Client, fileclient.Client, func()) {
						s := mountedLocalTestSource{newMockSFTPClient(srcFS, nil), localRoot}
						d := newMockSFTPClient(dstFS, f)
						return s, d, func() { _ = s.Close(); _ = d.Close() }
					}
					verify = func(p string) {
						got, mode, ok := dstFS.readFileRaw(p)
						if !ok || mode != 0200 || !bytes.Equal(got, payload) {
							t.Fatalf("sftp write-only target: ok=%v mode=%o got=%q", ok, mode, got)
						}
					}
					listParts = func() []string { return dstFS.leftoverPartFiles("/dst") }
				}

				var locks Locks
				spec := &faultSpec{kind: scenario.fault}
				src, dst, closeFn := newClients(spec)
				err := job.Execute(ctx, &Run{
					JournalNode: func(n *Node) error {
						if spec.kind == faultPostChmodBeforeRename && n.Phase() == PhaseCommitting && spec.markFired() {
							return errInjectedCrash
						}
						return nil
					},
				}, src, dst, &locks)
				closeFn()
				assertNoLeakedLocks(t, &locks)
				if err == nil {
					t.Fatal("expected injected crash at PhaseCommitting")
				}
				if job.Root.Phase() != PhaseCommitting {
					t.Fatalf("phase = %s, want committing", job.Root.Phase())
				}
				job = roundTripAndValidateJob(t, job)

				// Retry must recover cleanly to PhaseDone with 0200 preserved and zero leftover temps.
				src2, dst2, closeFn2 := newClients(&faultSpec{})
				err = job.Execute(ctx, &Run{}, src2, dst2, &locks)
				closeFn2()
				assertNoLeakedLocks(t, &locks)
				if err != nil {
					t.Fatalf("retry failed: %v", err)
				}
				if job.Root.Phase() != PhaseDone {
					t.Fatalf("final phase = %s, want done", job.Root.Phase())
				}
				if len(job.Temporary) != 0 || len(listParts()) != 0 {
					t.Fatalf("leftover temps: job=%v fs=%v", job.Temporary, listParts())
				}
				verify(job.Root.Destination)
			})
		}
	}

	// Simulate a true SIGKILL right after PreservePermissions Chmod(0200) and
	// before PhaseCommitting is persisted: reload the LAST successfully journaled
	// snapshot (which still has PhaseStaged, Committing=false, Staged.Mode=0600)
	// while the staged file on disk is already 0200.
	for _, backendName := range []string{"local", "sftp", "ftp"} {
		t.Run(backendName+"/sigkill_post_chmod_pre_commit_journal", func(t *testing.T) {
			payload := []byte("sigkill-post-chmod-payload")
			original := []byte("old-write-only-content")
			batch := &Batch{ID: 1}
			batch.Policy.Store(1) // Overwrite

			var (
				job        *Job
				newClients func() (fileclient.Client, fileclient.Client, func())
				verify     func(string)
				listParts  func() []string
			)
			switch backendName {
			case "local":
				base, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				dstDir := filepath.Join(base, "dst")
				if err := os.MkdirAll(dstDir, 0700); err != nil {
					t.Fatal(err)
				}
				const srcFile = "/secret.txt"
				srcFS := newVFS(false)
				srcFS.writeFile(srcFile, payload, 0600)
				dstFile := filepath.Join(dstDir, "secret.txt")
				writeRestrictedLocalTestFile(t, dstFile, original)
				job = &Job{
					SourceRemote: true, SourcePath: srcFile, TargetPath: dstDir,
					Name: "secret.txt", DestinationKey: "local", Batch: batch,
					Temporary: make(map[string]struct{}),
				}
				newClients = func() (fileclient.Client, fileclient.Client, func()) {
					s := newMockSFTPClient(srcFS, nil)
					d, err := fileclient.OpenLocalRoot(ctx, dstDir)
					if err != nil {
						t.Fatal(err)
					}
					return s, d, func() { _ = s.Close(); _ = d.Close() }
				}
				verify = func(p string) { checkRestrictedLocalTestFile(t, p, payload) }
				listParts = func() []string { return leftoverLocalParts(t, dstDir) }
			case "sftp":
				localRoot := t.TempDir()
				srcFS := newVFS(false)
				dstFS := newVFS(false)
				srcFS.mkdirAll("/src")
				dstFS.mkdirAll("/dst")
				srcFS.writeFile("/src/secret.txt", payload, 0600)
				dstFS.writeFile("/dst/secret.txt", original, 0200)
				job = &Job{
					SourceRemote: false, SourcePath: filepath.Join(localRoot, "secret.txt"), TargetPath: "/dst",
					Name: "secret.txt", DestinationKey: "remote", Batch: batch,
					Temporary: make(map[string]struct{}),
				}
				newClients = func() (fileclient.Client, fileclient.Client, func()) {
					s := mountedLocalTestSource{newMockSFTPClient(srcFS, nil), localRoot}
					d := newMockSFTPClient(dstFS, nil)
					return s, d, func() { _ = s.Close(); _ = d.Close() }
				}
				verify = func(p string) {
					got, mode, ok := dstFS.readFileRaw(p)
					if !ok || mode != 0200 || !bytes.Equal(got, payload) {
						t.Fatalf("sftp target: ok=%v mode=%o got=%q", ok, mode, got)
					}
				}
				listParts = func() []string { return dstFS.leftoverPartFiles("/dst") }
			case "ftp":
				localRoot := t.TempDir()
				srcFS := newVFS(false)
				dstFS := newVFS(false)
				srcFS.mkdirAll("/src")
				dstFS.mkdirAll("/dst")
				srcFS.writeFile("/src/secret.txt", payload, 0600)
				dstFS.writeFile("/dst/secret.txt", original, 0200)
				job = &Job{
					SourceRemote: false, SourcePath: filepath.Join(localRoot, "secret.txt"), TargetPath: "/dst",
					Name: "secret.txt", DestinationKey: "remote", Batch: batch,
					Temporary: make(map[string]struct{}),
				}
				newClients = func() (fileclient.Client, fileclient.Client, func()) {
					s := mountedLocalTestSource{newMockSFTPClient(srcFS, nil), localRoot}
					d := newMockFTPClient(dstFS, nil)
					return s, d, func() { _ = s.Close(); _ = d.Close() }
				}
				verify = func(p string) {
					got, mode, ok := dstFS.readFileRaw(p)
					if !ok || mode != 0200 || !bytes.Equal(got, payload) {
						t.Fatalf("ftp target: ok=%v mode=%o got=%q", ok, mode, got)
					}
				}
				listParts = func() []string { return dstFS.leftoverPartFiles("/dst") }
			}

			var recovered *Job
			var locks Locks
			src, dst, closeFn := newClients()
			err := job.Execute(ctx, &Run{
				JournalNode: func(n *Node) error {
					if n.Phase() == PhaseCommitting {
						// Fail BEFORE persisting PhaseCommitting, simulating SIGKILL right after Chmod(0200).
						return errInjectedCrash
					}
					recovered = roundTripAndValidateJob(t, job)
					return nil
				},
			}, src, dst, &locks)
			closeFn()
			assertNoLeakedLocks(t, &locks)
			if err == nil {
				t.Fatal("expected injected SIGKILL crash before PhaseCommitting journal")
			}
			if recovered == nil {
				t.Fatal("no pre-Chmod journal snapshot recorded")
			}
			if recovered.Root.Phase() != PhaseStaged || recovered.Root.Staged == nil || recovered.Root.Staged.Mode.Perm()&0600 != 0600 {
				t.Fatalf("persisted snapshot phase=%s staged=%+v, want PhaseStaged with pre-Chmod rw mode", recovered.Root.Phase(), recovered.Root.Staged)
			}

			// Retry must recover cleanly to PhaseDone with 0200 preserved and zero leftover temps.
			src2, dst2, closeFn2 := newClients()
			err = recovered.Execute(ctx, &Run{}, src2, dst2, &locks)
			closeFn2()
			assertNoLeakedLocks(t, &locks)
			if err != nil {
				t.Fatalf("recovery after SIGKILL post-Chmod failed: %v", err)
			}
			if recovered.Root.Phase() != PhaseDone {
				t.Fatalf("final phase = %s, want done", recovered.Root.Phase())
			}
			if len(recovered.Temporary) != 0 || len(listParts()) != 0 {
				t.Fatalf("leftover temps: job=%v fs=%v", recovered.Temporary, listParts())
			}
			verify(recovered.Root.Destination)
		})
	}
}

func TestTransferFSMCaseInsensitiveDirectoryCollisionPreventsSilentOverwrite(t *testing.T) {
	ctx := t.Context()

	t.Run("local", func(t *testing.T) {
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		dstDir := filepath.Join(base, "dst")
		if err := os.MkdirAll(dstDir, 0700); err != nil {
			t.Fatal(err)
		}
		// Remote case-sensitive source containing both README.md and readme.md
		// downloaded to a local directory. On case-sensitive local filesystems,
		// skip the case-collision assertion only if the OS creates two distinct inodes.
		srcFS := newVFS(false)
		srcFS.mkdirAll("/src/docs")
		srcFS.writeFile("/src/docs/README.md", []byte("UPPERCASE-DOC"), 0644)
		srcFS.writeFile("/src/docs/readme.md", []byte("lowercase-doc"), 0644)
		probeA := filepath.Join(base, "ProbeCase")
		probeB := filepath.Join(base, "probecase")
		if err := os.WriteFile(probeA, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		_, probeErr := os.Lstat(probeB)
		localCaseInsensitive := probeErr == nil

		src := newMockSFTPClient(srcFS, nil)
		dst, err := fileclient.OpenLocalRoot(ctx, dstDir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = dst.Close() })

		batch := &Batch{ID: 1}
		batch.Policy.Store(1) // Overwrite
		job := &Job{
			SourceRemote: true, SourcePath: "/src/docs", TargetPath: dstDir,
			Name: "docs", DestinationKey: "local", Batch: batch,
			Temporary: make(map[string]struct{}),
		}
		var locks Locks
		err = job.Execute(ctx, &Run{}, src, dst, &locks)
		assertNoLeakedLocks(t, &locks)
		if localCaseInsensitive {
			if err == nil {
				t.Fatal("case-insensitive local filesystem allowed second sibling to silently overwrite first")
			}
			got, readErr := os.ReadFile(filepath.Join(dstDir, "docs", "README.md"))
			if readErr != nil || string(got) != "UPPERCASE-DOC" {
				t.Fatalf("first sibling damaged on local case collision: %q err=%v", got, readErr)
			}
			if cleanErr := Cleanup(ctx, dst, job); cleanErr != nil {
				t.Fatalf("Cleanup after local collision: %v", cleanErr)
			}
			if len(job.Temporary) != 0 || len(leftoverLocalParts(t, dstDir)) != 0 {
				t.Fatalf("leftover local temps after collision cleanup: job=%v fs=%v", job.Temporary, leftoverLocalParts(t, dstDir))
			}
		} else if err != nil {
			t.Fatalf("case-sensitive local filesystem failed on distinct-case siblings: %v", err)
		}
	})

	for _, backend := range []string{"sftp", "ftp"} {
		t.Run(backend, func(t *testing.T) {
			localRoot := t.TempDir()
			srcFS := newVFS(false) // case-sensitive source with both README.md and readme.md
			dstFS := newVFS(true)  // case-insensitive target server
			srcFS.mkdirAll("/src/docs")
			dstFS.mkdirAll("/dst")
			srcFS.writeFile("/src/docs/README.md", []byte("UPPERCASE-DOC"), 0644)
			srcFS.writeFile("/src/docs/readme.md", []byte("lowercase-doc"), 0644)

			src := mountedLocalTestSource{newMockSFTPClient(srcFS, nil), localRoot}
			var dst fileclient.Client
			if backend == "sftp" {
				dst = newMockSFTPClient(dstFS, nil)
			} else {
				dst = newMockFTPClient(dstFS, nil)
			}
			batch := &Batch{ID: 1}
			batch.Policy.Store(1) // Overwrite policy must NOT silently overwrite sibling from same transfer!
			job := &Job{
				SourceRemote: false, SourcePath: filepath.Join(localRoot, "docs"), TargetPath: "/dst",
				Name: "docs", DestinationKey: "remote", Batch: batch,
				Temporary: make(map[string]struct{}),
			}
			var locks Locks
			err := job.Execute(ctx, &Run{}, src, dst, &locks)
			assertNoLeakedLocks(t, &locks)
			if err == nil {
				t.Fatal("case-insensitive target allowed second sibling to silently overwrite first sibling")
			}

			// First entry's exact bytes MUST be preserved (zero silent overwrite).
			got, _, ok := dstFS.readFileRaw("/dst/docs/README.md")
			if !ok || string(got) != "UPPERCASE-DOC" {
				t.Fatalf("first sibling was overwritten or lost: ok=%v got=%q", ok, got)
			}
			// Cleanup must cleanly remove any remaining temp artifacts without touching committed sibling.
			if err := Cleanup(ctx, dst, job); err != nil {
				t.Fatalf("Cleanup after collision: %v", err)
			}
			if len(job.Temporary) != 0 || len(dstFS.leftoverPartFiles("/dst")) != 0 {
				t.Fatalf("leftover temps after collision cleanup: job=%v fs=%v", job.Temporary, dstFS.leftoverPartFiles("/dst"))
			}
			got, _, ok = dstFS.readFileRaw("/dst/docs/README.md")
			if !ok || string(got) != "UPPERCASE-DOC" {
				t.Fatalf("Cleanup damaged first committed sibling: ok=%v got=%q", ok, got)
			}
		})
	}
}

func TestTransferFSMDirectoryTreeCrashRecovery(t *testing.T) {
	ctx := t.Context()
	files := map[string][]byte{
		"a.txt":        []byte("alpha-file-contents"),
		"sub/b.bin":    bytes.Repeat([]byte("beta"), 256),
		"sub/zero.dat": {},
	}
	for _, backend := range []string{"local", "sftp", "ftp"} {
		t.Run(backend, func(t *testing.T) {
			var (
				job        *Job
				newClients func(*faultSpec) (fileclient.Client, fileclient.Client, func())
				verifyFile func(string, []byte)
				listParts  func() []string
			)
			batch := &Batch{ID: 1}
			batch.Policy.Store(1)

			if backend == "local" {
				base, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				const srcRoot = "/src/tree"
				srcFS := newVFS(false)
				srcFS.mkdirAll(srcRoot + "/sub")
				dstDir := filepath.Join(base, "dst")
				if err := os.MkdirAll(dstDir, 0700); err != nil {
					t.Fatal(err)
				}
				for rel, data := range files {
					srcFS.writeFile(path.Join(srcRoot, rel), data, 0600)
				}
				job = &Job{
					SourceRemote: true, SourcePath: srcRoot, TargetPath: dstDir,
					Name: "tree", DestinationKey: "local", Batch: batch,
					Temporary: make(map[string]struct{}),
				}
				newClients = func(f *faultSpec) (fileclient.Client, fileclient.Client, func()) {
					s := newMockSFTPClient(srcFS, nil)
					d, err := fileclient.OpenLocalRoot(ctx, dstDir)
					if err != nil {
						t.Fatal(err)
					}
					return s, withLocalFault(d, f), func() { _ = s.Close(); _ = d.Close() }
				}
				verifyFile = func(rel string, want []byte) {
					got, err := os.ReadFile(filepath.Join(dstDir, "tree", filepath.FromSlash(rel)))
					if err != nil || !bytes.Equal(got, want) {
						t.Fatalf("local %s mismatch: len=%d err=%v", rel, len(got), err)
					}
				}
				listParts = func() []string { return leftoverLocalParts(t, dstDir) }
			} else {
				localRoot := t.TempDir()
				srcFS, dstFS := newVFS(false), newVFS(false)
				srcFS.mkdirAll("/src/tree/sub")
				dstFS.mkdirAll("/dst")
				for rel, data := range files {
					srcFS.writeFile(path.Join("/src/tree", rel), data, 0600)
				}
				// Make one target file pre-exist with restricted 0600 mode to exercise private staging inside a directory tree.
				dstFS.mkdirAll("/dst/tree/sub")
				dstFS.writeFile("/dst/tree/sub/b.bin", []byte("old-restricted"), 0600)
				job = &Job{
					SourceRemote: false, SourcePath: filepath.Join(localRoot, "tree"), TargetPath: "/dst",
					Name: "tree", DestinationKey: "remote", Batch: batch,
					Temporary: make(map[string]struct{}),
				}
				newClients = func(f *faultSpec) (fileclient.Client, fileclient.Client, func()) {
					s := mountedLocalTestSource{newMockSFTPClient(srcFS, nil), localRoot}
					var d fileclient.Client
					if backend == "sftp" {
						d = newMockSFTPClient(dstFS, f)
					} else {
						d = newMockFTPClient(dstFS, f)
					}
					return s, d, func() { _ = s.Close(); _ = d.Close() }
				}
				verifyFile = func(rel string, want []byte) {
					got, _, ok := dstFS.readFileRaw(path.Join("/dst/tree", rel))
					if !ok || !bytes.Equal(got, want) {
						t.Fatalf("%s %s mismatch: ok=%v len=%d", backend, rel, ok, len(got))
					}
				}
				listParts = func() []string { return dstFS.leftoverPartFiles("/dst") }
			}

			var locks Locks
			// Crash mid-tree on the second file (mid-write), then crash on commit of the next retry, then recover cleanly.
			faults := []*faultSpec{
				{kind: faultMidWriteAfterCheckpoint, midWriteCut: 128},
				{kind: faultPostRenameBeforeJournal},
				{kind: faultNone},
			}
			var err error
			for _, spec := range faults {
				s, d, closeFn := newClients(spec)
				err = job.Execute(ctx, &Run{}, s, d, &locks)
				closeFn()
				assertNoLeakedLocks(t, &locks)
				if job.Root != nil {
					job = roundTripAndValidateJob(t, job)
				}
				if err == nil {
					break
				}
			}
			if err != nil {
				t.Fatalf("directory tree recovery failed: %v", err)
			}
			if job.Root.Phase() != PhaseDone {
				t.Fatalf("root phase = %s, want done", job.Root.Phase())
			}
			if len(job.Temporary) != 0 || len(listParts()) != 0 {
				t.Fatalf("leftover temps: job=%v fs=%v", job.Temporary, listParts())
			}
			for rel, want := range files {
				verifyFile(rel, want)
			}
		})
	}
}
