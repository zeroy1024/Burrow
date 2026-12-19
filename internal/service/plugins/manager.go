package plugins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/infra/localfs"
	"github.com/zeroy1024/Burrow/internal/infra/pluginrpc"
	"golang.org/x/mod/semver"
)

type Fetch func(context.Context, string) (io.ReadCloser, error)
type Source struct {
	Fetch   Fetch
	Preview bool
}

type Info struct {
	ID, Name, Version, Previous, Latest string
	Installed, Enabled, Broken, Update  bool
	NeedsConsent                        bool
	PreviouslyInstalled, Unavailable    bool
	Running                             int
	Bytes, DownloadBytes                int64
}

type version struct {
	Slot, Version string
	Grant         string `json:",omitempty"`
	DevDigest     string `json:",omitempty"`
	Bytes         int64
}
type record struct {
	Current, Previous version
	Highest           string
	Enabled           bool
}
type state struct {
	Activity map[string]map[string]Use `json:",omitempty"`
	Entries  map[string]record
	// The legacy high-water mark may come from either feed. Preview includes
	// stable releases, so only that feed inherits the old bound.
	IndexTime       int64
	StableIndexTime int64 `json:",omitempty"`
}

// Manager serializes installation changes independently of live transports.
// The mutex never spans a network request, process launch or RPC.
type Manager struct {
	cleanupErr  error
	auditErr    error
	root        string
	dirty       func()
	admission   func() error
	localSource Fetch

	edit       sync.Mutex
	mu         sync.RWMutex
	state      state
	ready      bool
	broken     map[string]bool
	available  map[string]plugin.Artifact
	expires    int64
	preview    bool
	catalogErr error
	pending    *pendingInstall
	running    map[string]map[*instance]bool
}
type instance struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func New(dataDir string, admission func() error, dirty func()) *Manager {
	if dirty == nil {
		dirty = func() {}
	}
	if admission == nil {
		admission = func() error { return nil }
	}
	return &Manager{root: filepath.Join(dataDir, "plugins"), dirty: dirty, admission: admission,
		state: state{Entries: make(map[string]record)}, broken: make(map[string]bool), running: make(map[string]map[*instance]bool)}
}

func (m *Manager) Load(ctx context.Context) error {
	m.edit.Lock()
	defer m.edit.Unlock()
	if !filepath.IsAbs(m.root) {
		return plugin.ErrInvalid
	}
	if err := localfs.MkdirAll(m.root, 0700); err != nil {
		return err
	}
	if !regularDir(m.root) {
		return plugin.ErrInvalid
	}
	b, err := localfs.ReadRegularLimited(filepath.Join(m.root, "state.json"), plugin.MaxMetadata)
	var st state
	if err == nil {
		if json.Unmarshal(b, &st) != nil || st.Entries == nil {
			return plugin.ErrInvalid
		}
	} else if errors.Is(err, os.ErrNotExist) {
		st.Entries = make(map[string]record)
	} else {
		return err
	}
	broken := map[string]bool{}
	for id, r := range st.Entries {
		if !plugin.Known(id) || !validVersion(r.Highest) {
			return plugin.ErrInvalid
		}
		for _, v := range []version{r.Current, r.Previous} {
			if v.Slot != "" && (!validSlot(id, v.Slot) || !validVersion(v.Version) || older(r.Highest, v.Version)) {
				return plugin.ErrInvalid
			}
		}
		if r.Current.Slot == "" && (r.Previous.Slot != "" || r.Enabled) || r.Current.Slot != "" && r.Previous.Slot == r.Current.Slot {
			return plugin.ErrInvalid
		}
		if r.Current.Slot != "" {
			meta, err := m.inspect(ctx, id, r.Current.Slot, false)
			broken[id] = err != nil || meta.Version != r.Current.Version
			if !broken[id] && !receipt(r.Current.Grant).matches(meta) {
				r.Current.Grant = ""
				r.Enabled = false
				st.Entries[id] = r
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var cleanupErr error
	if !m.ready {
		cleanupErr = cleanupOrphans(m.root, st)
	}
	m.mu.Lock()
	if cleanupErr != nil {
		m.cleanupErr = errcode.Wrap("pluginCleanupFailed", cleanupErr)
	}
	m.state, m.broken, m.ready = st, broken, true
	m.mu.Unlock()
	return nil
}

func older(a, b string) bool { return b != "" && semver.Compare("v"+a, "v"+b) < 0 }

func (m *Manager) saveLocked(st state) error {
	if !m.ready || !regularDir(m.root) {
		return plugin.ErrInvalid
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if len(b) > plugin.MaxMetadata {
		return plugin.ErrInvalid
	}
	file, err := os.CreateTemp(m.root, ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(b); err == nil {
		err = file.Sync()
	}
	if e := file.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(file.Name(), filepath.Join(m.root, "state.json")); err != nil {
		return err
	}
	m.state = st
	return nil
}

func (m *Manager) checkLocked(id string) error {
	if !m.ready || !plugin.Known(id) {
		return plugin.ErrInvalid
	}
	r := m.state.Entries[id]
	if r.Current.Slot == "" {
		return plugin.Missing(id)
	}
	if m.broken[id] {
		return errcode.Named("pluginDamaged", "name", plugin.Name(id))
	}
	if r.Current.Grant == "" {
		return errcode.New("pluginConsentRequired")
	}
	if !r.Enabled {
		return errcode.Named("pluginDisabled", "name", plugin.Name(id))
	}
	return nil
}
func (m *Manager) Check(id string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.checkLocked(id)
}
func (m *Manager) Enabled(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r := m.state.Entries[id]
	return m.ready && r.Enabled && r.Current.Slot != "" && r.Current.Grant != "" && !m.broken[id]
}

func (m *Manager) List(preview bool) []Info {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Info
	current := m.expires > time.Now().Unix() && (m.localSource != nil || m.preview == preview)
	for _, id := range plugin.IDs() {
		r := m.state.Entries[id]
		i := Info{ID: id, Name: plugin.Name(id), Version: r.Current.Version, Previous: r.Previous.Version,
			NeedsConsent: r.Current.Slot != "" && r.Current.Grant == "", Installed: r.Current.Slot != "", PreviouslyInstalled: r.Highest != "", Enabled: r.Enabled, Broken: m.broken[id], Running: len(m.running[id]), Bytes: r.Current.Bytes + r.Previous.Bytes}
		if a, ok := m.available[id]; ok && current && !older(a.Version, r.Highest) {
			i.Latest = a.Version
			rebuilt := m.localSource != nil && i.Version == a.Version && r.Current.DevDigest != "" && r.Current.DevDigest != a.Archive.SHA256
			i.Update = i.Installed && (older(i.Version, a.Version) || rebuilt)
			i.DownloadBytes = a.Archive.Size
		} else if current {
			i.Unavailable = true
		}
		out = append(out, i)
	}
	return out
}

func (m *Manager) CatalogError() error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.catalogErr != nil {
		return m.catalogErr
	}
	return m.cleanupErr
}

func (m *Manager) Refresh(ctx context.Context, source Source) error {
	if m.localSource != nil {
		source = Source{Fetch: m.localSource}
	}
	fetch := source.Fetch
	if fetch == nil {
		return errcode.New("pluginNoSource")
	}
	r, err := fetch(ctx, plugin.IndexName(plugin.Target()))
	if err != nil {
		return err
	}
	defer r.Close()
	raw, err := readSmall(r)
	if err != nil {
		return err
	}
	idx, err := validateIndex(raw, time.Now().Unix())
	if err != nil {
		return err
	}
	m.edit.Lock()
	defer m.edit.Unlock()
	defer m.dirty()
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	st := m.state
	watermark := &st.StableIndexTime
	if source.Preview || m.localSource != nil {
		watermark = &st.IndexTime
	}
	if idx.Issued < *watermark {
		return plugin.ErrInvalid
	}
	*watermark = idx.Issued
	if err := m.saveLocked(st); err != nil {
		return err
	}
	m.available = make(map[string]plugin.Artifact, len(idx.Artifacts))
	m.expires = idx.Expires
	m.preview = source.Preview
	m.catalogErr = nil
	for _, a := range idx.Artifacts {
		m.available[a.ID] = a
	}
	return nil
}

func (m *Manager) Download(ctx context.Context, id string, source Source) error {
	if !plugin.Known(id) {
		return plugin.ErrInvalid
	}
	if err := m.Refresh(ctx, source); err != nil {
		return err
	}
	m.mu.RLock()
	a, ok := m.available[id]
	ok = ok && (m.localSource != nil || source.Preview == m.preview)
	high := m.state.Entries[id].Highest
	m.mu.RUnlock()
	if !ok {
		return errcode.New("pluginNotListed")
	}
	if older(a.Version, high) {
		return plugin.ErrInvalid
	}
	fetch := source.Fetch
	if m.localSource != nil {
		fetch = m.localSource
	}
	return m.download(ctx, a, fetch, m.localSource == nil && source.Preview)
}

func (m *Manager) download(ctx context.Context, a plugin.Artifact, fetch Fetch, preview bool) error {
	body, err := fetch(ctx, a.Archive.Name)
	if err != nil {
		return err
	}
	defer body.Close()
	if !regularDir(m.root) {
		return plugin.ErrInvalid
	}
	tmp, err := os.CreateTemp(m.root, ".package-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err = copyVerified(ctx, body, tmp, a.Archive); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return m.install(ctx, tmp, &a, preview)
}

// Import validates the package format and target before requesting consent.
func (m *Manager) Import(ctx context.Context, path string) error {
	f, err := localfs.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return m.install(ctx, f, nil, false)
}

func (m *Manager) install(ctx context.Context, f *os.File, expected *plugin.Artifact, preview bool) error {
	m.edit.Lock()
	defer m.edit.Unlock()
	if !regularDir(m.root) {
		return plugin.ErrInvalid
	}
	stage, err := os.MkdirTemp(m.root, ".install-*")
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(stage)
		}
	}()
	meta, err := extract(ctx, f, stage)
	if err != nil {
		return err
	}
	if expected != nil && expected.Release != meta.Release {
		return plugin.ErrInvalid
	}
	m.mu.RLock()
	current := m.state.Entries[meta.ID]
	m.mu.RUnlock()
	if older(meta.Version, current.Highest) {
		return plugin.ErrInvalid
	}
	review := m.officialReview(ctx, meta, stage)
	if err = review.authorize(ctx, current.Current.Grant); err != nil {
		var required *Review
		if !errors.As(err, &required) {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		pending := &pendingInstall{owner: m, stage: stage, receipt: review.Receipt(), expected: expected, preview: preview, previous: current, expires: time.Now().Add(5 * time.Minute)}
		if expected == nil {
			pending.path = f.Name()
		}
		m.mu.Lock()
		old := m.pending
		m.pending = pending
		pending.timer = time.AfterFunc(time.Until(pending.expires), pending.discard)
		m.mu.Unlock()
		if old != nil {
			old.cleanup()
		}
		keep = true
		required.pending = pending
		return required
	}
	return m.publish(ctx, stage, meta, review, expected, preview)
}

// publish runs under edit for both unattended updates and confirmed installs.
func (m *Manager) publish(ctx context.Context, stage string, meta plugin.Manifest, review Review, expected *plugin.Artifact, preview bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var nonce [16]byte
	rand.Read(nonce[:])
	next := version{Grant: review.Receipt(), Slot: meta.ID + "-" + hex.EncodeToString(nonce[:]), Version: meta.Version}
	if m.localSource != nil && expected != nil {
		next.DevDigest = expected.Archive.SHA256
	}
	for _, file := range meta.Files {
		next.Bytes += file.Size
	}
	if err := os.Rename(stage, filepath.Join(m.root, next.Slot)); err != nil {
		return err
	}
	err := m.commit(ctx, meta.ID, func(r *record) error {
		if older(meta.Version, r.Highest) {
			return plugin.ErrInvalid
		}
		if expected != nil && (m.preview != preview || m.available[meta.ID] != *expected || m.expires <= time.Now().Unix()) {
			return plugin.ErrInvalid
		}
		if r.Current.Slot == "" || r.Current.Grant == "" {
			r.Enabled = true
		}
		if r.Current.Slot != "" && r.Current.Version != next.Version && !m.broken[meta.ID] {
			r.Previous = r.Current
		}
		r.Current, r.Highest = next, next.Version
		return nil
	})
	if err != nil && !errcode.IsCode(err, "pluginCleanupFailed") {
		_ = os.RemoveAll(filepath.Join(m.root, next.Slot))
	}
	return err
}

func (m *Manager) commit(ctx context.Context, id string, change func(*record) error) error {
	defer m.dirty()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !plugin.Known(id) || !m.ready {
		return plugin.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(m.running[id]) > 0 {
		return plugin.ErrBusy
	}
	before := m.state.Entries[id]
	r := before
	if err := change(&r); err != nil {
		return err
	}
	st := m.state
	st.Entries = maps.Clone(m.state.Entries)
	st.Entries[id] = r
	if r.Current.Slot == "" {
		st.Activity = maps.Clone(st.Activity)
		delete(st.Activity, id)
	}
	if err := m.saveLocked(st); err != nil {
		return err
	}
	if r.Current.Slot != before.Current.Slot || r.Enabled {
		delete(m.broken, id)
	}
	for _, v := range []version{before.Current, before.Previous} {
		if validSlot(id, v.Slot) && v.Slot != r.Current.Slot && v.Slot != r.Previous.Slot {
			if err := os.RemoveAll(filepath.Join(m.root, v.Slot)); err != nil {
				return errcode.Wrap("pluginCleanupFailed", err)
			}
		}
	}
	return nil
}

func (m *Manager) Change(ctx context.Context, id, action string) error {
	m.edit.Lock()
	defer m.edit.Unlock()
	m.mu.RLock()
	r := m.state.Entries[id]
	m.mu.RUnlock()
	if !plugin.Known(id) || r.Current.Slot == "" {
		return plugin.ErrInvalid
	}
	var grant string
	if action == "enable" || action == "rollback" {
		v := r.Current
		if action == "rollback" {
			v = r.Previous
		}
		meta, err := m.inspect(ctx, id, v.Slot, true)
		if err != nil || meta.Version != v.Version {
			return plugin.ErrInvalid
		}
		review := m.officialReview(ctx, meta, filepath.Join(m.root, v.Slot))
		if err = review.authorize(ctx, v.Grant); err != nil {
			return err
		}
		grant = review.Receipt()

	}
	return m.commit(ctx, id, func(next *record) error {
		switch action {
		case "enable", "disable":
			next.Enabled = action == "enable"
			if next.Enabled {
				next.Current.Grant = grant
			}
		case "rollback":
			next.Current, next.Previous = next.Previous, next.Current
			next.Current.Grant = grant
		case "uninstall":
			*next = record{Highest: next.Highest}
		default:
			return plugin.ErrInvalid
		}
		return nil
	})
}

func (m *Manager) Start(parent context.Context, id string, h pluginrpc.Handler) (*pluginrpc.Process, error) {
	if err := m.admission(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	ref := &instance{cancel: cancel, done: make(chan struct{})}
	m.mu.Lock()
	err := m.checkLocked(id)
	if err == nil && id == plugin.ZeroTier && len(m.running[id]) != 0 {
		err = errcode.New("meshZTBusy")
	}
	if err != nil {
		m.mu.Unlock()
		cancel()
		return nil, err
	}
	v := m.state.Entries[id].Current
	if m.running[id] == nil {
		m.running[id] = make(map[*instance]bool)
	}
	m.running[id][ref] = true
	m.mu.Unlock()
	m.dirty()
	release := func() {
		cancel()
		m.mu.Lock()
		delete(m.running[id], ref)
		m.flushActivityLocked()
		close(ref.done)
		m.mu.Unlock()
		m.dirty()
	}
	if err := m.admission(); err != nil {
		release()
		return nil, err
	}
	meta, err := m.inspect(ctx, id, v.Slot, true)
	if err != nil || meta.Version != v.Version {
		if ctx.Err() == nil {
			m.mu.Lock()
			m.broken[id] = true
			m.mu.Unlock()
		}
		release()
		if err != nil {
			return nil, err
		}
		return nil, plugin.ErrInvalid
	}
	grant := receipt(v.Grant)
	if !grant.matches(meta) {
		release()
		return nil, errcode.New("pluginConsentRequired")
	}
	audit := m.recorder(id, ref)
	p, err := pluginrpc.LaunchManifest(ctx, filepath.Join(m.root, v.Slot, meta.Executable()), meta, pluginrpc.Guard(id, h, audit))
	if err == nil {
		p.Observe(audit)
	}
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if errors.Is(err, plugin.ErrProtocol) {
			m.mu.Lock()
			m.broken[id] = true
			m.mu.Unlock()
		} else {
			// OS launch errors and handshake timeouts can be transient.
			err = errcode.Wrap("pluginOperationFailed", err)
		}
		release()
		return nil, err
	}
	return p.WithRelease(release), nil
}

// StopAll is called after admission has closed on vault lock or shutdown.
func (m *Manager) StopAll() {
	var active []*instance
	m.mu.Lock()
	pending := m.pending
	m.pending = nil
	for _, group := range m.running {
		for ref := range group {
			active = append(active, ref)
		}
	}
	m.mu.Unlock()
	if pending != nil {
		pending.cleanup()
	}
	for _, ref := range active {
		ref.cancel()
	}
	for _, ref := range active {
		<-ref.done
	}
}
