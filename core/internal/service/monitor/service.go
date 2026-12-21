package monitor

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	sshsession "github.com/zeroy1024/Burrow/core/internal/infra/session"
)

// Options configures a headless monitor Service. Zero values use defaults
// matching the desktop monitor cadence and window.
type Options struct {
	// PollInterval is the delay between completed samples when polling is active.
	// Defaults to DefaultPollInterval (2s).
	PollInterval time.Duration
	// SampleTimeout is the per-sample timeout and wall-clock jump threshold.
	// Defaults to DefaultSampleTimeout (5s).
	SampleTimeout time.Duration
	// FreshWindow is how long a successful sample stays fresh before expiring.
	// Defaults to PollInterval + SampleTimeout (7s when using default timings).
	FreshWindow time.Duration
	// HistoryWindow is the time span retained in History series.
	// Defaults to DefaultHistoryWindow (2m).
	HistoryWindow time.Duration
	// MaxHistoryPoints caps points retained per series (supports Desktop/Tablet/Phone budgets).
	// Defaults to DefaultMaxHistoryPoints (120).
	MaxHistoryPoints int
	// LowMemoryHistoryPoints caps points retained per series after TrimMemory.
	// Defaults to min(DefaultLowMemoryHistoryPoints, max(1, MaxHistoryPoints/2)).
	LowMemoryHistoryPoints int
	// DiskInterval is the minimum interval between automatic root-disk probes.
	// Defaults to DefaultDiskInterval (30s).
	DiskInterval time.Duration
	// DiskTimeout is the per-disk-probe timeout.
	// Defaults to DefaultDiskTimeout (3s).
	DiskTimeout time.Duration
	// OnDirty is called outside the service mutex whenever a target snapshot changes.
	OnDirty func(targetKey string)
	// NewSampler optionally overrides hostinfo.For(platform).NewSampler(runner).
	NewSampler func(platform hostinfo.Platform, runner hostinfo.Runner) hostinfo.Sampler
	// Now optionally overrides time.Now for deterministic tests.
	Now func() time.Time
}

// Service is the single mutex-protected serial owner of remote host monitor
// state, polling lifecycles, disk probes, and versioned snapshots.
type Service struct {
	pollInterval           time.Duration
	sampleTimeout          time.Duration
	freshWindow            time.Duration
	historyWindow          time.Duration
	maxHistoryPoints       int
	lowMemoryHistoryPoints int
	diskInterval           time.Duration
	diskTimeout            time.Duration
	onDirty                func(targetKey string)
	newSampler             func(platform hostinfo.Platform, runner hostinfo.Runner) hostinfo.Sampler
	nowFn                  func() time.Time

	mu            sync.Mutex
	closed        bool
	rev           uint64
	targets       map[string]*target
	defaultDemand Demand
	overrides     map[string]Demand

	wg sync.WaitGroup
}

type diskFlight struct {
	key    string
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

type detailSchedule struct {
	next    time.Time
	last    time.Time
	backoff time.Duration
}

type target struct {
	key           string
	ctx           context.Context
	cancel        context.CancelFunc
	runner        hostinfo.Runner
	transportDone <-chan struct{}
	retain        func() (func(), error)

	// sampleSem serializes sampler.Sample and sampler.Reset calls (never overlap).
	sampleSem chan struct{}
	// pokeCh reschedules a poll after a manual refresh or demand change.
	pokeCh chan struct{}
	// Sampling cadence is owned exclusively by the holder of sampleSem.
	lastSampleAt time.Time
	lastInterval time.Duration
	detail       detailSchedule

	// All fields below are protected by Service.mu.
	rev             uint64
	platform        hostinfo.Platform
	sampler         hostinfo.Sampler
	samplerGen      uint64
	supported       bool
	unsupported     bool
	visible         bool
	demand          Demand
	immediate       bool
	resetDetail     bool
	detailCancel    context.CancelFunc
	polling         bool
	pollCancel      context.CancelFunc
	pollGen         uint64
	needsReset      bool
	fresh           bool
	freshUntil      time.Time
	freshTimer      *time.Timer
	freshGen        uint64
	lastErr         error
	errorText       errcode.Text
	metrics         *hostinfo.Metrics
	history         History
	updatedAt       time.Time
	diskIdentity    string
	diskStats       *hostinfo.Usage
	diskErr         error
	diskErrorText   errcode.Text
	diskUnsupported bool
	diskNext        time.Time
	diskUpdatedAt   time.Time
	diskFlight      *diskFlight
}

// New constructs a headless monitor Service.
func New(opts Options) *Service {
	pollInterval := opts.PollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultPollInterval
	}
	sampleTimeout := opts.SampleTimeout
	if sampleTimeout <= 0 {
		sampleTimeout = DefaultSampleTimeout
	}
	freshWindow := opts.FreshWindow
	if freshWindow <= 0 {
		freshWindow = pollInterval + sampleTimeout
	}
	historyWindow := opts.HistoryWindow
	if historyWindow <= 0 {
		historyWindow = DefaultHistoryWindow
	}
	maxHistoryPoints := opts.MaxHistoryPoints
	if maxHistoryPoints <= 0 {
		maxHistoryPoints = DefaultMaxHistoryPoints
	}
	lowMemoryHistoryPoints := opts.LowMemoryHistoryPoints
	if lowMemoryHistoryPoints <= 0 {
		lowMemoryHistoryPoints = min(DefaultLowMemoryHistoryPoints, max(1, maxHistoryPoints/2))
	} else if lowMemoryHistoryPoints > maxHistoryPoints {
		lowMemoryHistoryPoints = maxHistoryPoints
	}
	diskInterval := opts.DiskInterval
	if diskInterval <= 0 {
		diskInterval = DefaultDiskInterval
	}
	diskTimeout := opts.DiskTimeout
	if diskTimeout <= 0 {
		diskTimeout = DefaultDiskTimeout
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Service{
		pollInterval:           pollInterval,
		sampleTimeout:          sampleTimeout,
		freshWindow:            freshWindow,
		historyWindow:          historyWindow,
		maxHistoryPoints:       maxHistoryPoints,
		lowMemoryHistoryPoints: lowMemoryHistoryPoints,
		diskInterval:           diskInterval,
		diskTimeout:            diskTimeout,
		onDirty:                opts.OnDirty,
		newSampler:             opts.NewSampler,
		nowFn:                  nowFn,
		targets:                make(map[string]*target),
	}
}

func (s *Service) now() time.Time {
	return s.nowFn().Round(0)
}

func (s *Service) nextRevLocked() uint64 {
	s.rev++
	return s.rev
}

func (s *Service) notifyDirty(targetKey string) {
	if s.onDirty != nil {
		s.onDirty(targetKey)
	}
}

func (s *Service) buildSampler(platform hostinfo.Platform, runner hostinfo.Runner) hostinfo.Sampler {
	if platform == "" {
		return nil
	}
	if s.newSampler != nil {
		return s.newSampler(platform, runner)
	}
	if runner == nil && platform == hostinfo.Linux {
		return nil
	}
	return hostinfo.For(platform).NewSampler(runner)
}

// Attach registers (or replaces) a monitored target and starts periodic polling
// immediately when platform is known and a sampler can be constructed.
func (s *Service) Attach(targetKey string, runner hostinfo.Runner, platform hostinfo.Platform) {
	s.attachInternal(targetKey, runner, platform, nil, nil, nil)
}

// AttachWithContext registers (or replaces) a monitored target bound to ctx.
// Canceling ctx stops polling and in-flight probes for this target generation.
func (s *Service) AttachWithContext(ctx context.Context, targetKey string, runner hostinfo.Runner, platform hostinfo.Platform) {
	s.attachInternal(targetKey, runner, platform, ctx, nil, nil)
}

// AttachShellServices registers (or replaces) a monitored target bound to the
// lifetime and SSH connection lease of services.
func (s *Service) AttachShellServices(targetKey string, services *sshsession.ShellServices, runner hostinfo.Runner, platform hostinfo.Platform) {
	var (
		lifetime      context.Context
		transportDone <-chan struct{}
		retain        func() (func(), error)
	)
	if services != nil {
		lifetime = services.Context()
		if conn := services.Connection(); conn != nil {
			transportDone = conn.Done()
			retain = conn.Retain
		}
	}
	s.attachInternal(targetKey, runner, platform, lifetime, transportDone, retain)
}

func (s *Service) attachInternal(
	targetKey string,
	runner hostinfo.Runner,
	platform hostinfo.Platform,
	lifetime context.Context,
	transportDone <-chan struct{},
	retain func() (func(), error),
) {
	if targetKey == "" {
		return
	}
	if lifetime == nil {
		lifetime = context.Background()
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}

	visible := true
	if old, exists := s.targets[targetKey]; exists {
		visible = old.visible
		s.stopTargetLocked(old)
	}

	ctx, cancel := context.WithCancel(lifetime)
	sampler := s.buildSampler(platform, runner)
	t := &target{
		key:           targetKey,
		ctx:           ctx,
		cancel:        cancel,
		runner:        runner,
		transportDone: transportDone,
		retain:        retain,
		sampleSem:     make(chan struct{}, 1),
		pokeCh:        make(chan struct{}, 1),
		rev:           s.nextRevLocked(),
		platform:      platform,
		sampler:       sampler,
		supported:     sampler != nil,
		visible:       visible,
		demand:        s.demandFor(targetKey),
	}
	s.targets[targetKey] = t

	if t.visible && t.sampler != nil && t.ctx.Err() == nil && !transportClosed(t.transportDone) {
		s.startPollLocked(t)
	}
	s.mu.Unlock()

	s.notifyDirty(targetKey)
}

// SetPlatform updates the detected or pinned platform of an already attached
// target. If the platform changed or monitoring had not started yet, polling
// starts cleanly when the target is visible.
func (s *Service) SetPlatform(targetKey string, platform hostinfo.Platform) {
	if targetKey == "" || platform == "" {
		return
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	t, ok := s.targets[targetKey]
	if !ok {
		s.mu.Unlock()
		return
	}
	if t.platform == platform && (t.sampler != nil || t.unsupported) {
		s.mu.Unlock()
		return
	}

	s.stopPollLocked(t)
	s.stopFreshTimerLocked(t)
	t.platform = platform
	t.sampler = s.buildSampler(platform, t.runner)
	t.samplerGen++
	t.metrics = nil
	t.history = History{}
	t.updatedAt = time.Time{}
	t.resetDisk("")
	t.supported = t.sampler != nil
	t.unsupported = false
	t.lastErr = nil
	t.errorText = errcode.Text{}
	t.fresh = false
	t.freshUntil = time.Time{}
	t.needsReset = true
	t.rev = s.nextRevLocked()

	if t.visible && t.sampler != nil && t.ctx.Err() == nil && !transportClosed(t.transportDone) {
		s.startPollLocked(t)
	}
	s.mu.Unlock()

	s.notifyDirty(targetKey)
}

// SetError records an external collection or platform-detection error on an
// attached target (for example, when host facts failed before monitoring started).
func (s *Service) SetError(targetKey string, err error) {
	if targetKey == "" {
		return
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	t, ok := s.targets[targetKey]
	if !ok {
		s.mu.Unlock()
		return
	}
	if errors.Is(err, hostinfo.ErrUnsupported) {
		s.stopPollLocked(t)
		s.stopFreshTimerLocked(t)
		t.supported = false
		t.unsupported = true
		t.fresh = false
		t.freshUntil = time.Time{}
		t.lastErr = nil
		t.errorText = errcode.Text{}
	} else {
		t.lastErr = err
		t.errorText = errcode.FromError(err)
		if err != nil {
			s.stopFreshTimerLocked(t)
			t.fresh = false
			t.freshUntil = time.Time{}
		}
	}
	t.rev = s.nextRevLocked()
	s.mu.Unlock()

	s.notifyDirty(targetKey)
}

// Detach stops polling and in-flight probes for targetKey and removes it from
// the service.
func (s *Service) Detach(targetKey string) {
	if targetKey == "" {
		return
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	t, ok := s.targets[targetKey]
	if !ok {
		s.mu.Unlock()
		return
	}
	delete(s.targets, targetKey)
	s.stopTargetLocked(t)
	s.mu.Unlock()

	s.notifyDirty(targetKey)
}

// SetVisible toggles whether targetKey is actively observed. Setting visible
// to false pauses background polling and marks the sampler baseline for reset;
// setting visible to true resumes polling immediately if supported.
func (s *Service) SetVisible(targetKey string, visible bool) {
	if targetKey == "" {
		return
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	t, ok := s.targets[targetKey]
	if !ok || t.visible == visible {
		s.mu.Unlock()
		return
	}

	t.visible = visible
	if visible {
		if t.sampler != nil && !t.unsupported && t.ctx.Err() == nil && !transportClosed(t.transportDone) {
			s.startPollLocked(t)
		}
	} else {
		s.stopPollLocked(t)
		t.needsReset = true
	}
	t.rev = s.nextRevLocked()
	s.mu.Unlock()

	s.notifyDirty(targetKey)
}

// RefreshNow collects a single sample immediately, serialized against any
// active polling loop so hostinfo.Sampler.Sample calls never overlap.
func (s *Service) RefreshNow(ctx context.Context, targetKey string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	t, ok := s.targets[targetKey]
	if !ok {
		s.mu.Unlock()
		return ErrTargetNotFound
	}
	if t.unsupported {
		s.mu.Unlock()
		return hostinfo.ErrUnsupported
	}
	if t.sampler == nil {
		s.mu.Unlock()
		return ErrPlatformUnknown
	}
	if t.ctx.Err() != nil || transportClosed(t.transportDone) {
		s.mu.Unlock()
		return ErrTargetDetached
	}
	s.mu.Unlock()

	// Retry at most once on a wall-clock jump during sampling.
	for attempt := range 2 {
		retry, err := s.executeSample(ctx, t, false)
		if !retry {
			if err == nil {
				select {
				case t.pokeCh <- struct{}{}:
				default:
				}
			}
			return err
		}
		if attempt == 1 {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return context.DeadlineExceeded
		}
	}
	return nil
}

// RefreshDisk triggers an immediate root-filesystem usage probe for targetKey,
// bypassing the automatic DiskInterval cooldown and deduplicating against any
// probe already in flight for the same root disk identity.
func (s *Service) RefreshDisk(ctx context.Context, targetKey string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	t, ok := s.targets[targetKey]
	if !ok {
		s.mu.Unlock()
		return ErrTargetNotFound
	}
	if t.unsupported {
		s.mu.Unlock()
		return hostinfo.ErrUnsupported
	}
	if t.sampler == nil {
		s.mu.Unlock()
		return ErrPlatformUnknown
	}
	if t.ctx.Err() != nil || transportClosed(t.transportDone) {
		s.mu.Unlock()
		return ErrTargetDetached
	}
	key := t.diskIdentity
	if key == "" && t.metrics != nil {
		key = t.metrics.DiskKey
		if key != "" {
			t.diskIdentity = key
		}
	}
	if key == "" {
		s.mu.Unlock()
		return ErrDiskKeyUnknown
	}
	flight, started := s.startDiskProbeLocked(t, key)
	if started {
		t.rev = s.nextRevLocked()
	}
	tCtx := t.ctx
	s.mu.Unlock()

	if started {
		s.notifyDirty(targetKey)
	}
	if flight == nil {
		return ErrTargetDetached
	}

	select {
	case <-flight.done:
		return flight.err
	case <-ctx.Done():
		return ctx.Err()
	case <-tCtx.Done():
		return ErrTargetDetached
	}
}

func (t *target) freshAt(now time.Time) bool {
	return t.fresh && !t.freshUntil.IsZero() && !now.Before(t.updatedAt) && now.Before(t.freshUntil)
}

// Readings is the small set of current values used by a terminal footer.
// Missing or stale values are nil. No history or process lists are copied.
type Readings struct {
	CPU, Memory, Down, Up *float64
	Unsupported           bool
}

func (s *Service) Readings(key string) Readings {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.targets[key]
	if t == nil {
		return Readings{}
	}
	if t.unsupported || t.metrics == nil || !t.freshAt(s.now()) {
		return Readings{Unsupported: t.unsupported}
	}
	m := t.metrics
	return Readings{CPU: cloneFloat64(m.CPU), Memory: cloneFloat64(m.Memory), Down: cloneFloat64(m.Down), Up: cloneFloat64(m.Up)}
}

// SnapshotCache belongs to one reader. Its borrowed snapshots are read-only.
// Other consumers continue to get independent copies from Snapshot.
type SnapshotCache struct {
	service  *Service
	at       time.Time
	snapshot TargetSnapshot
}

func (s *Service) CachedSnapshot(key string, cache *SnapshotCache) (TargetSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.targets[key]
	if t == nil {
		*cache = SnapshotCache{}
		return TargetSnapshot{}, false
	}
	now := s.now()
	snap := &cache.snapshot
	if cache.service != s || snap.Key != key || snap.Rev != t.rev || now.Before(cache.at) {
		cache.service = s
		*snap = s.snapshotLocked(t, now)
	} else {
		// Freshness and the sliding history window can change between samples.
		snap.Fresh = t.freshAt(now)
		if snap.Disk != nil && !s.diskFresh(t, now) {
			snap.Disk, snap.DiskPercent = nil, nil
			snap.DiskUsed, snap.DiskTotal = 0, 0
		}
		h := &snap.History
		for _, series := range []*[]SamplePoint{&h.CPU, &h.Memory, &h.Load, &h.NetIn, &h.NetOut} {
			*series = dropExpiredSamples(*series, now, s.historyWindow)
		}
	}
	cache.at = now
	return *snap, true
}

// Snapshot returns a deep-copied, immutable snapshot of targetKey.
func (s *Service) Snapshot(targetKey string) (TargetSnapshot, bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return TargetSnapshot{}, false
	}
	t, ok := s.targets[targetKey]
	if !ok {
		s.mu.Unlock()
		return TargetSnapshot{}, false
	}
	snap := s.snapshotLocked(t, s.now())
	s.mu.Unlock()
	return snap, true
}

// Keys returns the sorted list of currently attached target keys.
func (s *Service) Keys() []string {
	s.mu.Lock()
	if s.closed || len(s.targets) == 0 {
		s.mu.Unlock()
		return nil
	}
	keys := make([]string, 0, len(s.targets))
	for k := range s.targets {
		keys = append(keys, k)
	}
	s.mu.Unlock()
	slices.Sort(keys)
	return keys
}

// TrimMemory drops older sparkline points across all attached targets down to
// the configured low-memory floor and compacts slice backing arrays.
func (s *Service) TrimMemory() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	var dirty []string
	for key, t := range s.targets {
		if t.history.trim(s.lowMemoryHistoryPoints) {
			t.rev = s.nextRevLocked()
			dirty = append(dirty, key)
		}
	}
	s.mu.Unlock()

	slices.Sort(dirty)
	for _, key := range dirty {
		s.notifyDirty(key)
	}
}

// Close stops all polling loops, disk probes, and freshness timers and waits
// until every background goroutine has exited.
func (s *Service) Close() {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		for key, t := range s.targets {
			s.stopTargetLocked(t)
			delete(s.targets, key)
		}
	}
	s.mu.Unlock()

	s.wg.Wait()
}

func (s *Service) diskFresh(t *target, now time.Time) bool {
	age := now.Sub(t.diskUpdatedAt)
	return age >= 0 && age < s.diskInterval+s.pollInterval+s.diskTimeout
}

func (s *Service) snapshotLocked(t *target, now time.Time) TargetSnapshot {
	snap := TargetSnapshot{
		Key:             t.key,
		Rev:             t.rev,
		Platform:        t.platform,
		Supported:       t.supported,
		Unsupported:     t.unsupported,
		Visible:         t.visible,
		Polling:         t.polling,
		Fresh:           t.freshAt(now),
		FreshUntil:      t.freshUntil,
		CollectingDisk:  t.diskFlight != nil && t.diskFlight.key == t.diskIdentity,
		LastError:       t.lastErr,
		ErrorText:       cloneErrText(t.errorText),
		Metrics:         cloneMetrics(t.metrics),
		History:         t.history.Window(now, s.historyWindow),
		UpdatedAt:       t.updatedAt,
		DiskKey:         t.diskIdentity,
		DiskError:       t.diskErr,
		DiskErrorText:   cloneErrText(t.diskErrorText),
		DiskUnsupported: t.diskUnsupported,
		DiskUpdatedAt:   t.diskUpdatedAt,
	}
	if t.diskStats != nil && s.diskFresh(t, now) && (t.metrics == nil || t.diskIdentity == t.metrics.DiskKey) {
		snap.Disk = cloneUsage(t.diskStats)
		if pct, used, total, ok := DiskUsagePercent(t.diskStats); ok {
			snap.DiskPercent = cloneFloat64(&pct)
			snap.DiskUsed = used
			snap.DiskTotal = total
		}
	}
	return snap
}

func (s *Service) stopTargetLocked(t *target) {
	s.stopPollLocked(t)
	s.stopFreshTimerLocked(t)
	t.cancel()
}

func (s *Service) startPollLocked(t *target) {
	if t.polling || t.sampler == nil || t.unsupported || t.ctx.Err() != nil {
		return
	}
	pollCtx, pollCancel := context.WithCancel(t.ctx)
	t.pollGen++
	gen := t.pollGen
	t.pollCancel = pollCancel
	t.polling = true

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.pollLoop(t, pollCtx, gen)
	}()
}

func (s *Service) stopPollLocked(t *target) {
	if t.pollCancel != nil {
		t.pollCancel()
		t.pollCancel = nil
	}
	t.pollGen++
	t.polling = false
}

func (s *Service) armFreshTimerLocked(t *target, delay time.Duration) {
	s.stopFreshTimerLocked(t)
	if s.closed || delay <= 0 {
		return
	}
	gen := t.freshGen
	s.wg.Add(1)
	t.freshTimer = time.AfterFunc(delay, func() {
		defer s.wg.Done()
		s.expireFresh(t, gen)
	})
}

func (s *Service) stopFreshTimerLocked(t *target) {
	if t.freshTimer != nil {
		if t.freshTimer.Stop() {
			s.wg.Done()
		}
		t.freshTimer = nil
	}
	t.freshGen++
}

func (s *Service) expireFresh(t *target, gen uint64) {
	s.mu.Lock()
	if s.closed || s.targets[t.key] != t || t.freshGen != gen {
		s.mu.Unlock()
		return
	}
	t.freshTimer = nil
	if !t.fresh {
		s.mu.Unlock()
		return
	}
	t.fresh = false
	t.rev = s.nextRevLocked()
	s.mu.Unlock()

	s.notifyDirty(t.key)
}

func (s *Service) pollLoop(t *target, pollCtx context.Context, gen uint64) {
	defer func() {
		dirty := false
		s.mu.Lock()
		if !s.closed && s.targets[t.key] == t && t.pollGen == gen && t.polling {
			t.polling = false
			t.pollCancel = nil
			if t.ctx.Err() != nil {
				s.stopFreshTimerLocked(t)
			}
			t.rev = s.nextRevLocked()
			dirty = true
		}
		s.mu.Unlock()
		if dirty {
			s.notifyDirty(t.key)
		}
	}()

	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-pollCtx.Done():
			return
		case <-t.transportDone:
			t.cancel()
			return
		case <-t.pokeCh:
			timer.Reset(s.pollDelay(t, true, false))
			continue
		case <-timer.C:
		}

		retry, err := s.executeSample(pollCtx, t, true)
		if pollCtx.Err() != nil || t.ctx.Err() != nil {
			return
		}
		if errors.Is(err, hostinfo.ErrUnsupported) {
			return
		}
		if retry {
			timer.Reset(0)
			continue
		}
		timer.Reset(s.pollDelay(t, false, err == nil))
	}
}

func (s *Service) executeSample(callerCtx context.Context, t *target, fromPoll bool) (retry bool, err error) {
	// Acquire per-target sampler semaphore while respecting caller, target, and transport cancellation.
	select {
	case t.sampleSem <- struct{}{}:
	case <-callerCtx.Done():
		return false, callerCtx.Err()
	case <-t.ctx.Done():
		return false, ErrTargetDetached
	case <-t.transportDone:
		t.cancel()
		return false, ErrTargetDetached
	}
	defer func() { <-t.sampleSem }()
	if err := callerCtx.Err(); err != nil {
		return false, err
	}

	s.mu.Lock()
	if s.closed || s.targets[t.key] != t || t.ctx.Err() != nil || transportClosed(t.transportDone) {
		s.mu.Unlock()
		return false, ErrTargetDetached
	}
	if t.unsupported {
		s.mu.Unlock()
		return false, hostinfo.ErrUnsupported
	}
	sampler := t.sampler
	samplerGen := t.samplerGen
	if sampler == nil {
		s.mu.Unlock()
		return false, ErrPlatformUnknown
	}
	needsReset, resetDetail, demand := t.needsReset, t.resetDetail, t.demand
	t.needsReset, t.resetDetail = false, false
	s.mu.Unlock()

	if needsReset {
		sampler.Reset()
		t.lastSampleAt = time.Time{}
		t.lastInterval = 0
		t.detail = detailSchedule{}
	}

	var release func()
	if t.retain != nil {
		var retainErr error
		release, retainErr = t.retain()
		if retainErr != nil {
			if callerCtx.Err() != nil || t.ctx.Err() != nil || transportClosed(t.transportDone) {
				return false, retainErr
			}
			s.publishSample(t, samplerGen, s.now(), hostinfo.Metrics{}, retainErr, fromPoll, false)
			return false, retainErr
		}
		defer release()
	}

	started := s.now()
	base, hasBase := sampler.(hostinfo.BaseSampler)
	sample := sampler.Sample
	interval := s.interval(demand)
	// An intentional slower cadence is not a sleep gap, including the first
	// interval after switching back to a foreground tab.
	gap := s.freshWindow + max(t.lastInterval, interval) - s.pollInterval
	if hasBase && !t.lastSampleAt.IsZero() && (started.Before(t.lastSampleAt) || started.Sub(t.lastSampleAt) > gap) {
		sampler.Reset()
		t.detail = detailSchedule{}
	}
	if hasBase {
		sample = base.SampleBase
		if resetDetail || !t.detail.last.IsZero() && started.Sub(t.detail.last) > DefaultDetailInterval+s.freshWindow {
			base.ResetDetailRates()
			t.detail = detailSchedule{}
		}
	}
	sampleCtx, cancel := context.WithTimeout(callerCtx, s.sampleTimeout)
	defer cancel()
	stopTargetCancel := context.AfterFunc(t.ctx, cancel)
	defer stopTargetCancel()

	metrics, sampleErr := sample(sampleCtx)
	if t.ctx.Err() != nil || transportClosed(t.transportDone) {
		return false, ErrTargetDetached
	}
	if callerCtx.Err() != nil {
		sampler.Reset()
		t.lastSampleAt = time.Time{}
		t.detail = detailSchedule{}
		return false, callerCtx.Err()
	}

	at := s.now()
	detail := hasBase && (!fromPoll || demand == Panel && !at.Before(t.detail.next))
	if sampleErr == nil {
		if at.Before(started) || at.Sub(started) > s.sampleTimeout {
			sampler.Reset()
			t.lastSampleAt = time.Time{}
			t.detail = detailSchedule{}
			return true, nil
		}
		if !t.lastSampleAt.IsZero() && (at.Before(t.lastSampleAt) || at.Sub(t.lastSampleAt) > gap) {
			metrics.CPU, metrics.Down, metrics.Up, metrics.Top = nil, nil, nil, nil
			if hasBase {
				base.ResetDetailRates()
				clearDetails(&metrics)
				t.detail = detailSchedule{}
			}
		}
		t.lastSampleAt = at
		t.lastInterval = interval
		if t.detail.backoff > 0 {
			markDetailsUnavailable(&metrics)
		}
	} else if !errors.Is(sampleErr, hostinfo.ErrSamplingDeferred) {
		t.detail = detailSchedule{}
	}

	s.publishSample(t, samplerGen, at, metrics, sampleErr, fromPoll, detail)
	if sampleErr == nil && detail {
		detailErr := s.collectDetail(callerCtx, t, base, samplerGen, fromPoll)
		if !fromPoll {
			return false, detailErr
		}
	}
	return false, sampleErr
}

func (s *Service) publishSample(t *target, samplerGen uint64, at time.Time, metrics hostinfo.Metrics, err error, fromPoll, detailPending bool) {
	s.mu.Lock()
	if s.closed || s.targets[t.key] != t || t.ctx.Err() != nil || t.samplerGen != samplerGen {
		s.mu.Unlock()
		return
	}

	if errors.Is(err, hostinfo.ErrUnsupported) {
		s.stopPollLocked(t)
		s.stopFreshTimerLocked(t)
		t.supported = false
		t.unsupported = true
		t.fresh = false
		t.freshUntil = time.Time{}
		t.lastErr = nil
		t.errorText = errcode.Text{}
		t.rev = s.nextRevLocked()
		s.mu.Unlock()
		s.notifyDirty(t.key)
		return
	}

	t.history.add(at, metrics, s.historyWindow, s.maxHistoryPoints)
	if errors.Is(err, hostinfo.ErrSamplingDeferred) {
		t.rev = s.nextRevLocked()
		s.mu.Unlock()
		s.notifyDirty(t.key)
		return
	}
	if err != nil {
		s.stopFreshTimerLocked(t)
		t.fresh = false
		t.freshUntil = time.Time{}
		t.lastErr = err
		t.errorText = errcode.FromError(err)
		t.rev = s.nextRevLocked()
		s.mu.Unlock()
		s.notifyDirty(t.key)
		return
	}

	t.metrics = cloneMetrics(&metrics)
	if t.resetDetail {
		clearDetails(t.metrics)
	}
	t.lastErr = nil
	t.errorText = errcode.Text{}
	t.updatedAt = at
	t.fresh = true
	t.freshUntil = at.Add(s.freshWindow)
	if fromPoll || t.visible {
		s.armFreshTimerLocked(t, s.freshWindow)
	} else {
		s.stopFreshTimerLocked(t)
	}

	if !detailPending && t.demand == Panel && !t.resetDetail {
		s.maybeStartAutoDiskLocked(t, metrics.DiskKey, at)
	}
	t.rev = s.nextRevLocked()
	s.mu.Unlock()

	s.notifyDirty(t.key)
}

func (t *target) resetDisk(key string) {
	if t.diskFlight != nil {
		t.diskFlight.cancel()
	}
	t.diskIdentity = key
	t.diskFlight = nil
	t.diskStats = nil
	t.diskErr = nil
	t.diskErrorText = errcode.Text{}
	t.diskNext = time.Time{}
	t.diskUpdatedAt = time.Time{}
	t.diskUnsupported = false
}

func (s *Service) maybeStartAutoDiskLocked(t *target, key string, now time.Time) {
	if t.diskIdentity != key {
		t.resetDisk(key)
	}
	if key == "" || t.diskUnsupported || (!t.diskNext.IsZero() && now.Before(t.diskNext)) {
		return
	}
	if t.diskFlight != nil && t.diskFlight.key == key {
		return
	}
	s.startDiskProbeLocked(t, key)
}

func (s *Service) startDiskProbeLocked(t *target, key string) (*diskFlight, bool) {
	if s.closed || t.ctx.Err() != nil || t.sampler == nil || key == "" {
		return nil, false
	}
	if t.diskFlight != nil && t.diskFlight.key == key {
		return t.diskFlight, false
	}
	tCtx, cancel := context.WithCancel(t.ctx)
	flight := &diskFlight{
		key:    key,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	t.diskFlight = flight
	sampler := t.sampler
	samplerGen := t.samplerGen
	retain := t.retain

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		s.runDiskProbe(t, flight, sampler, samplerGen, retain, tCtx)
	}()
	return flight, true
}

func (s *Service) runDiskProbe(
	t *target,
	flight *diskFlight,
	sampler hostinfo.Sampler,
	samplerGen uint64,
	retain func() (func(), error),
	tCtx context.Context,
) {
	var (
		usage hostinfo.Usage
		err   error
	)
	if retain != nil {
		var release func()
		release, err = retain()
		if err == nil {
			defer release()
		}
	}
	if err == nil {
		diskCtx, cancel := context.WithTimeout(tCtx, s.diskTimeout)
		usage, err = sampler.Disk(diskCtx, flight.key)
		cancel()
	}

	dirty := false
	s.mu.Lock()
	flight.err = err
	close(flight.done)

	if !s.closed && s.targets[t.key] == t && tCtx.Err() == nil && !transportClosed(t.transportDone) && t.samplerGen == samplerGen {
		if t.diskFlight == flight {
			t.diskFlight = nil
			now := s.now()
			deferred := errors.Is(err, hostinfo.ErrSamplingDeferred)
			if deferred {
				t.diskNext = time.Time{}
			} else {
				t.diskNext = now.Add(s.diskInterval)
			}
			if deferred {
				// A user channel took precedence; retain the last disk reading.
			} else if err != nil {
				t.diskStats = nil
				t.diskErr = err
				t.diskErrorText = errcode.FromError(err)
				t.diskUnsupported = errors.Is(err, errors.ErrUnsupported) || errors.Is(err, hostinfo.ErrUnsupported)
			} else {
				u := usage
				t.diskStats = &u
				t.diskErr = nil
				t.diskErrorText = errcode.Text{}
				t.diskUnsupported = false
				t.diskUpdatedAt = now
			}
			t.rev = s.nextRevLocked()
			dirty = true
		}
	}
	s.mu.Unlock()

	if dirty {
		s.notifyDirty(t.key)
	}
}

func transportClosed(ch <-chan struct{}) bool {
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
