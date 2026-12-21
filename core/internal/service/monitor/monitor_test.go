package monitor_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/session"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/service/monitor"
	"golang.org/x/crypto/ssh"
)

func f64(v float64) *float64 { return &v }
func iptr(v int) *int        { return &v }

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

type fakeSampler struct {
	sampleFn func(ctx context.Context, call int) (hostinfo.Metrics, error)
	diskFn   func(ctx context.Context, key string, call int) (hostinfo.Usage, error)

	sampleCalls atomic.Int32
	diskCalls   atomic.Int32
	resetCalls  atomic.Int32
	inFlight    atomic.Int32
	overlapped  atomic.Bool
}

func (f *fakeSampler) Sample(ctx context.Context) (hostinfo.Metrics, error) {
	if f.inFlight.Add(1) > 1 {
		f.overlapped.Store(true)
	}
	defer f.inFlight.Add(-1)
	call := int(f.sampleCalls.Add(1))
	if f.sampleFn != nil {
		return f.sampleFn(ctx, call)
	}
	return hostinfo.Metrics{
		CPU:    f64(25),
		Memory: f64(50),
		Load:   "0.50 0.40 0.30",
		Cores:  4,
		Down:   f64(1024),
		Up:     f64(512),
	}, nil
}

func (f *fakeSampler) Reset() {
	if f.inFlight.Load() > 0 {
		f.overlapped.Store(true)
	}
	f.resetCalls.Add(1)
}

func (f *fakeSampler) Disk(ctx context.Context, key string) (hostinfo.Usage, error) {
	call := int(f.diskCalls.Add(1))
	if f.diskFn != nil {
		return f.diskFn(ctx, key, call)
	}
	return hostinfo.Usage{Total: 1000, Free: 400}, nil
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

type cadenceSampler struct {
	*fakeSampler
	clock *fakeClock
	calls chan bool
}

func (f cadenceSampler) SampleDetail(ctx context.Context) (hostinfo.Metrics, error) {
	select {
	case f.calls <- true:
	case <-ctx.Done():
		return hostinfo.Metrics{}, ctx.Err()
	}
	return f.fakeSampler.Sample(ctx)
}

func (f cadenceSampler) SampleBase(ctx context.Context) (hostinfo.Metrics, error) {
	f.clock.Advance(monitor.DefaultPollInterval)
	select {
	case f.calls <- false:
	case <-ctx.Done():
		return hostinfo.Metrics{}, ctx.Err()
	}
	return f.fakeSampler.Sample(ctx)
}

func (cadenceSampler) ResetDetailRates() {}

type demandSampler struct {
	*fakeSampler
	details  atomic.Int32
	detailFn func(context.Context, int) (hostinfo.Metrics, error)
}

func (d *demandSampler) SampleBase(ctx context.Context) (hostinfo.Metrics, error) {
	m, err := d.Sample(ctx)
	if d.details.Load() != 0 && d.detailFn == nil {
		m.DiskKey = "root"
	}
	return m, err
}

func (d *demandSampler) SampleDetail(ctx context.Context) (hostinfo.Metrics, error) {
	call := d.details.Add(1)
	if d.detailFn != nil {
		return d.detailFn(ctx, int(call))
	}
	return hostinfo.Metrics{CPU: f64(25), Processes: iptr(5), DiskKey: "root"}, nil
}

func (*demandSampler) ResetDetailRates() {}

func TestMonitorDemandSwitchesWithoutLosingHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sampler := &demandSampler{fakeSampler: &fakeSampler{}}
		svc := monitor.New(monitor.Options{NewSampler: func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler }})
		defer svc.Close()
		svc.SetDemand(monitor.Hidden, nil)
		svc.Attach("host", nil, hostinfo.Linux)
		synctest.Wait()
		for _, tc := range []struct {
			mode     monitor.Demand
			interval time.Duration
		}{{monitor.Hidden, 30 * time.Second}, {monitor.OtherPage, 15 * time.Second}, {monitor.BackgroundTab, 10 * time.Second}, {monitor.Footer, 2 * time.Second}} {
			svc.SetDemand(tc.mode, nil)
			synctest.Wait()
			count := sampler.sampleCalls.Load()
			time.Sleep(tc.interval - time.Millisecond)
			synctest.Wait()
			if sampler.sampleCalls.Load() != count {
				t.Fatalf("early poll in mode %v", tc.mode)
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
			snap, _ := svc.Snapshot("host")
			if sampler.sampleCalls.Load() != count+1 || sampler.details.Load() != 0 || sampler.diskCalls.Load() != 0 || snap.Metrics.CPU == nil {
				t.Fatalf("bad cadence or lost baseline in mode %v: %+v", tc.mode, snap)
			}
		}
		before, _ := svc.Snapshot("host")
		svc.SetDemand(monitor.BackgroundTab, map[string]monitor.Demand{"host": monitor.Panel})
		synctest.Wait()
		panel, _ := svc.Snapshot("host")
		if sampler.details.Load() != 1 || panel.Disk == nil || len(panel.History.CPU) != len(before.History.CPU)+1 {
			t.Fatalf("panel did not refresh immediately or duplicated history: %+v", panel)
		}
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if sampler.details.Load() != 4 || sampler.diskCalls.Load() != 2 {
			t.Fatalf("30s panel details=%d disk=%d", sampler.details.Load(), sampler.diskCalls.Load())
		}
		svc.SetDemand(monitor.Footer, nil)
		synctest.Wait()
		time.Sleep(32 * time.Second)
		synctest.Wait()
		if sampler.details.Load() != 4 || sampler.diskCalls.Load() != 2 {
			t.Fatal("closed panel continued collecting details")
		}
	})
}

func TestDetailTimeoutKeepsBaseLiveAndBacksOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sampler := &demandSampler{fakeSampler: &fakeSampler{}, detailFn: func(ctx context.Context, n int) (hostinfo.Metrics, error) {
			if n == 1 {
				<-ctx.Done()
				return hostinfo.Metrics{}, ctx.Err()
			}
			return hostinfo.Metrics{Processes: iptr(7)}, nil
		}}
		svc := monitor.New(monitor.Options{NewSampler: func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler }})
		defer svc.Close()
		svc.Attach("host", nil, hostinfo.Linux)
		synctest.Wait()
		if r := svc.Readings("host"); r.CPU == nil {
			t.Fatal("base blocked on details")
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		snap, _ := svc.Snapshot("host")
		if !snap.Fresh || snap.LastError != nil || snap.Metrics.CPU == nil || len(snap.History.CPU) != 6 || sampler.details.Load() != 1 || !slices.Contains(snap.UnavailableMetrics(), hostinfo.MetricTopProcesses) {
			t.Fatalf("timeout interrupted base or retried too soon: %+v", snap)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		snap, _ = svc.Snapshot("host")
		if sampler.details.Load() != 2 || snap.Metrics.Processes == nil || *snap.Metrics.Processes != 7 || snap.Metrics.Memory == nil || len(snap.UnavailableMetrics()) != 0 {
			t.Fatalf("details did not recover: %+v", snap)
		}
	})
}

func TestClosingPanelCancelsOnlyPendingDetail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		canceled := make(chan struct{})
		sampler := &demandSampler{fakeSampler: &fakeSampler{}, detailFn: func(ctx context.Context, n int) (hostinfo.Metrics, error) {
			if n == 1 {
				<-ctx.Done()
				close(canceled)
				return hostinfo.Metrics{}, ctx.Err()
			}
			return hostinfo.Metrics{Processes: iptr(7)}, nil
		}}
		svc := monitor.New(monitor.Options{NewSampler: func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler }})
		defer svc.Close()
		svc.Attach("host", nil, hostinfo.Linux)
		synctest.Wait()
		svc.SetDemand(monitor.Footer, nil)
		synctest.Wait()
		select {
		case <-canceled:
		default:
			t.Fatal("closing the panel left the detail command running")
		}
		snap, _ := svc.Snapshot("host")
		if !snap.Fresh || snap.LastError != nil || snap.Metrics.CPU == nil || len(snap.UnavailableMetrics()) != 0 {
			t.Fatalf("detail cancellation invalidated base: %+v", snap)
		}
		svc.SetDemand(monitor.Panel, nil)
		synctest.Wait()
		snap, _ = svc.Snapshot("host")
		if sampler.details.Load() != 2 || snap.Metrics.Processes == nil {
			t.Fatal("reopening the panel did not refresh details")
		}
	})
}

func TestLinuxDetailSamplesRunLessOftenThanBaseSamples(t *testing.T) {
	clock := newFakeClock(time.Unix(100, 0))
	sampler := cadenceSampler{fakeSampler: &fakeSampler{}, clock: clock, calls: make(chan bool, 32)}
	svc := monitor.New(monitor.Options{
		PollInterval: 5 * time.Millisecond,
		FreshWindow:  monitor.DefaultPollInterval + monitor.DefaultSampleTimeout,
		Now:          clock.Now,
		NewSampler:   func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})
	defer svc.Close()
	svc.Attach("linux", nil, hostinfo.Linux)
	deadline := time.After(time.Second)
	for index, want := range []bool{false, true, false, true, false, false, false, false, false, true} {
		select {
		case full := <-sampler.calls:
			if full != want {
				t.Fatalf("sample %d full = %v, want %v", index, full, want)
			}
		case <-deadline:
			t.Fatalf("missing sample %d", index)
		}
	}
}

func TestDeferredSampleKeepsLastReadingAndRecordsGap(t *testing.T) {
	clock := newFakeClock(time.Unix(100, 0))
	var deferred atomic.Bool
	sampler := &fakeSampler{sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
		if deferred.Load() {
			return hostinfo.Metrics{}, hostinfo.ErrSamplingDeferred
		}
		return hostinfo.Metrics{CPU: f64(25)}, nil
	}}
	svc := monitor.New(monitor.Options{
		Now: clock.Now, NewSampler: func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})
	defer svc.Close()
	svc.Attach("linux", nil, hostinfo.Linux)
	svc.SetVisible("linux", false)
	if err := svc.RefreshNow(t.Context(), "linux"); err != nil {
		t.Fatal(err)
	}
	clock.Advance(2 * time.Second)
	deferred.Store(true)
	if err := svc.RefreshNow(t.Context(), "linux"); !errors.Is(err, hostinfo.ErrSamplingDeferred) {
		t.Fatalf("refresh returned %v", err)
	}
	snap, ok := svc.Snapshot("linux")
	if !ok || snap.LastError != nil || snap.Metrics == nil || snap.Metrics.CPU == nil || *snap.Metrics.CPU != 25 ||
		len(snap.History.CPU) != 2 || snap.History.CPU[1].Value != nil {
		t.Fatalf("deferred sample did not preserve the reading and record a gap: %+v", snap)
	}
}

func TestSplitUptimeBounds(t *testing.T) {
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1), 1e15 + 1, 2e19} {
		v := bad
		if _, _, _, ok := monitor.SplitUptime(&v); ok {
			t.Fatalf("SplitUptime(%v) reported ok=true, want false", bad)
		}
	}
	if _, _, _, ok := monitor.SplitUptime(nil); ok {
		t.Fatal("SplitUptime(nil) reported ok=true, want false")
	}

	d, h, m, ok := monitor.SplitUptime(f64(90061))
	if !ok || d != 1 || h != 1 || m != 1 {
		t.Fatalf("SplitUptime(90061) = (%d,%d,%d,%v), want (1,1,1,true)", d, h, m, ok)
	}

	d, h, m, ok = monitor.SplitUptime(f64(0))
	if !ok || d != 0 || h != 0 || m != 0 {
		t.Fatalf("SplitUptime(0) = (%d,%d,%d,%v), want (0,0,0,true)", d, h, m, ok)
	}

	d, h, m, ok = monitor.SplitUptime(f64(1e15))
	if !ok || d < 0 || h < 0 || h >= 24 || m < 0 || m >= 60 {
		t.Fatalf("SplitUptime(1e15) = (%d,%d,%d,%v), want valid non-negative decomposition", d, h, m, ok)
	}
}

func TestFormatByteRate(t *testing.T) {
	cases := []struct {
		in         float64
		wantNumber string
		wantUnit   string
	}{
		{0, "0", "B/s"},
		{512, "512", "B/s"},
		{1500, "1.5", "KB/s"},
		{2.5e6, "2.5", "MB/s"},
		{2.5e9, "2.5", "GB/s"},
		{-1, "—", ""},
		{math.NaN(), "—", ""},
		{math.Inf(1), "—", ""},
		{math.Inf(-1), "—", ""},
	}
	for _, tc := range cases {
		num, unit := monitor.FormatByteRate(tc.in)
		if num != tc.wantNumber || unit != tc.wantUnit {
			t.Fatalf("FormatByteRate(%v) = (%q, %q), want (%q, %q)", tc.in, num, unit, tc.wantNumber, tc.wantUnit)
		}
	}
}

func TestDiskUsagePercentGuardsInvalidStats(t *testing.T) {
	for _, invalid := range []*hostinfo.Usage{
		nil,
		{Total: 0, Free: 0},
		{Total: 100, Free: 200},
		{Total: 100, Free: 25, Reserved: 26},
		{Total: 100, Free: 100, Reserved: 100},
	} {
		pct, used, total, ok := monitor.DiskUsagePercent(invalid)
		if ok || pct != 0 || used != 0 || total != 0 || math.IsNaN(pct) {
			t.Fatalf("DiskUsagePercent(%+v) = (%v, %d, %d, %v), want invalid zero", invalid, pct, used, total, ok)
		}
	}

	pct, used, total, ok := monitor.DiskUsagePercent(&hostinfo.Usage{Total: 1000, Free: 250})
	if !ok || used != 750 || total != 1000 || math.Abs(pct-75.0) > 1e-9 {
		t.Fatalf("DiskUsagePercent(1000,250) = (%v, %d, %d, %v), want (75, 750, 1000, true)", pct, used, total, ok)
	}
	pct, used, total, ok = monitor.DiskUsagePercent(&hostinfo.Usage{Total: 1000, Free: 280, Reserved: 100})
	if !ok || used != 720 || total != 1000 || pct != 80 {
		t.Fatalf("reserved blocks should only change the percentage: %v %d %d %v", pct, used, total, ok)
	}
}

func TestParseLoadCPUScaleAndFilesystemLabel(t *testing.T) {
	fields, load1m, high := monitor.ParseLoad("1.50/0.80/0.40", 1)
	if !slices.Equal(fields, []string{"1.50", "0.80", "0.40"}) || load1m == nil || *load1m != 1.50 || !high {
		t.Fatalf("ParseLoad(high) = (%v, %v, %v)", fields, load1m, high)
	}
	fields, load1m, high = monitor.ParseLoad("0.50 0.40 0.30", 4)
	if !slices.Equal(fields, []string{"0.50", "0.40", "0.30"}) || load1m == nil || *load1m != 0.50 || high {
		t.Fatalf("ParseLoad(normal) = (%v, %v, %v)", fields, load1m, high)
	}
	if fields, load1m, high := monitor.ParseLoad("", 4); fields != nil || load1m != nil || high {
		t.Fatalf("ParseLoad(empty) = (%v, %v, %v), want empty", fields, load1m, high)
	}

	if got := monitor.CPUScale(3); got != 5 {
		t.Fatalf("CPUScale(3) = %v, want 5", got)
	}
	if got := monitor.CPUScale(6); got != 10 {
		t.Fatalf("CPUScale(6) = %v, want 10", got)
	}
	if got := monitor.CPUScale(90); got != 100 {
		t.Fatalf("CPUScale(90) = %v, want 100", got)
	}

	if got := monitor.FilesystemLabel("overlay", "overlay"); got != "overlay" {
		t.Fatalf("FilesystemLabel(overlay) = %q, want overlay", got)
	}
	if got := monitor.FilesystemLabel("/dev/vda1", "ext4"); got != "/dev/vda1 · ext4" {
		t.Fatalf("FilesystemLabel(vda1,ext4) = %q", got)
	}
	if got := monitor.FilesystemLabel("", "tmpfs"); got != "tmpfs" {
		t.Fatalf("FilesystemLabel('',tmpfs) = %q", got)
	}
	if got := monitor.FilesystemLabel("/dev/vda1", ""); got != "/dev/vda1" {
		t.Fatalf("FilesystemLabel(vda1,'') = %q", got)
	}
}

func TestUnavailableCanonicalMetricIDs(t *testing.T) {
	snap := monitor.TargetSnapshot{
		Metrics: &hostinfo.Metrics{
			Unavailable: []string{
				hostinfo.MetricCPU,
				hostinfo.MetricMemory,
				hostinfo.MetricMount,
				hostinfo.MetricCPU,
			},
		},
		DiskError: errors.New("sftp unavailable"),
	}
	want := []string{hostinfo.MetricCPU, hostinfo.MetricMemory, hostinfo.MetricMount, monitor.MetricDisk}
	if got := snap.UnavailableMetrics(); !slices.Equal(got, want) {
		t.Fatalf("UnavailableMetrics() = %v, want %v", got, want)
	}

	empty := monitor.TargetSnapshot{}
	if got := empty.UnavailableMetrics(); got != nil {
		t.Fatalf("UnavailableMetrics(empty) = %v, want nil", got)
	}
}

func TestUnsupportedHostStopsPolling(t *testing.T) {
	sampler := &fakeSampler{
		sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
			return hostinfo.Metrics{}, hostinfo.ErrUnsupported
		},
	}

	var dirtyCount atomic.Int32
	svc := monitor.New(monitor.Options{
		PollInterval: 5 * time.Millisecond,
		OnDirty:      func(string) { dirtyCount.Add(1) },
		NewSampler:   func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})
	defer svc.Close()

	svc.Attach("host-darwin", nil, hostinfo.Darwin)

	waitUntil(t, 2*time.Second, func() bool {
		snap, ok := svc.Snapshot("host-darwin")
		return ok && snap.Unsupported && !snap.Polling
	}, "unsupported state to stop polling")

	snap, ok := svc.Snapshot("host-darwin")
	if !ok {
		t.Fatal("missing snapshot for host-darwin")
	}
	if snap.Supported || !snap.Unsupported || snap.Polling || snap.Fresh {
		t.Fatalf("unexpected unsupported snapshot flags: %+v", snap)
	}
	if snap.LastError != nil || !snap.ErrorText.Empty() {
		t.Fatalf("expected nil LastError on ErrUnsupported, got err=%v text=%q", snap.LastError, snap.ErrorText.String())
	}
	if len(snap.History.CPU) != 0 {
		t.Fatalf("expected empty history on ErrUnsupported, got %d points", len(snap.History.CPU))
	}

	callsBefore := sampler.sampleCalls.Load()
	svc.SetVisible("host-darwin", false)
	svc.SetVisible("host-darwin", true)
	time.Sleep(25 * time.Millisecond)
	if got := sampler.sampleCalls.Load(); got != callsBefore {
		t.Fatalf("unsupported target resumed polling: calls=%d want=%d", got, callsBefore)
	}
	if err := svc.RefreshNow(t.Context(), "host-darwin"); !errors.Is(err, hostinfo.ErrUnsupported) {
		t.Fatalf("RefreshNow on unsupported target = %v, want ErrUnsupported", err)
	}
	if err := svc.RefreshDisk(t.Context(), "host-darwin"); !errors.Is(err, hostinfo.ErrUnsupported) {
		t.Fatalf("RefreshDisk on unsupported target = %v, want ErrUnsupported", err)
	}
}

func TestDefaultUnsupportedPlatformDarwin(t *testing.T) {
	svc := monitor.New(monitor.Options{
		PollInterval: 5 * time.Millisecond,
	})
	defer svc.Close()

	svc.Attach("mac-1", nil, hostinfo.Darwin)
	waitUntil(t, 2*time.Second, func() bool {
		snap, ok := svc.Snapshot("mac-1")
		return ok && snap.Unsupported && !snap.Polling
	}, "default Darwin collector to report ErrUnsupported")
}

func TestUnknownPlatformThenSetPlatformAndSetError(t *testing.T) {
	sampler := &fakeSampler{}
	svc := monitor.New(monitor.Options{
		PollInterval: 10 * time.Millisecond,
		NewSampler:   func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})
	defer svc.Close()

	svc.Attach("host-1", nil, "")
	snap, ok := svc.Snapshot("host-1")
	if !ok {
		t.Fatal("expected snapshot for unknown-platform target")
	}
	if snap.Supported || snap.Unsupported || snap.Polling {
		t.Fatalf("expected idle unknown-platform snapshot, got %+v", snap)
	}
	if err := svc.RefreshNow(t.Context(), "host-1"); !errors.Is(err, monitor.ErrPlatformUnknown) {
		t.Fatalf("RefreshNow before platform known = %v, want ErrPlatformUnknown", err)
	}

	factsErr := errcode.New("messageUnableToDetectTheRemoteSystemSetItManuallyInSessionSettings")
	svc.SetError("host-1", factsErr)
	snap, _ = svc.Snapshot("host-1")
	if !errors.Is(snap.LastError, factsErr) || snap.ErrorText.Empty() {
		t.Fatalf("SetError not reflected in snapshot: err=%v text=%+v", snap.LastError, snap.ErrorText)
	}

	svc.SetPlatform("host-1", hostinfo.Linux)
	waitUntil(t, 2*time.Second, func() bool {
		s, ok := svc.Snapshot("host-1")
		return ok && s.Supported && s.Metrics != nil && s.Fresh && s.LastError == nil
	}, "sampling after SetPlatform")
}

func TestPollCollectsMetricsHistoryAndFreshnessExpiry(t *testing.T) {
	blockSecond := make(chan struct{})
	defer close(blockSecond)

	sampler := &fakeSampler{
		sampleFn: func(ctx context.Context, call int) (hostinfo.Metrics, error) {
			if call == 1 {
				return hostinfo.Metrics{
					CPU:    f64(37.5),
					Memory: f64(64.0),
					Load:   "1.20 0.90 0.70",
					Cores:  4,
					Down:   f64(2048),
					Up:     f64(1024),
					Uptime: f64(3600),
				}, nil
			}
			select {
			case <-blockSecond:
			case <-ctx.Done():
				return hostinfo.Metrics{}, ctx.Err()
			}
			return hostinfo.Metrics{}, nil
		},
	}

	dirtyCh := make(chan string, 32)
	svc := monitor.New(monitor.Options{
		PollInterval:  10 * time.Millisecond,
		SampleTimeout: 2 * time.Second,
		FreshWindow:   60 * time.Millisecond,
		OnDirty: func(key string) {
			select {
			case dirtyCh <- key:
			default:
			}
		},
		NewSampler: func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})
	defer svc.Close()

	svc.Attach("host-fresh", nil, hostinfo.Linux)

	waitUntil(t, 2*time.Second, func() bool {
		s, ok := svc.Snapshot("host-fresh")
		return ok && s.Metrics != nil && s.Fresh
	}, "initial fresh sample")

	snap, _ := svc.Snapshot("host-fresh")
	if !snap.IsFreshAt(snap.UpdatedAt) {
		t.Fatal("expected IsFreshAt(UpdatedAt) == true")
	}
	if snap.IsFreshAt(snap.UpdatedAt.Add(-time.Millisecond)) {
		t.Fatal("expected IsFreshAt(before UpdatedAt) == false")
	}
	if snap.IsFreshAt(snap.FreshUntil) {
		t.Fatal("expected IsFreshAt(FreshUntil) == false")
	}
	if len(snap.History.CPU) != 1 || *snap.History.CPU[0].Value != 37.5 ||
		len(snap.History.Memory) != 1 || *snap.History.Memory[0].Value != 64.0 ||
		len(snap.History.Load) != 1 || *snap.History.Load[0].Value != 1.20 ||
		len(snap.History.NetIn) != 1 || *snap.History.NetIn[0].Value != 2048 ||
		len(snap.History.NetOut) != 1 || *snap.History.NetOut[0].Value != 1024 {
		t.Fatalf("unexpected history values: %+v", snap.History)
	}
	revFresh := snap.Rev

	// While sample #2 is blocked, service-owned freshness timer must expire Fresh -> false and notify OnDirty.
	waitUntil(t, 2*time.Second, func() bool {
		s, ok := svc.Snapshot("host-fresh")
		return ok && !s.Fresh && s.Rev > revFresh
	}, "service-owned freshness expiration")
}

func TestHistoryRingCapTimeWindowAndTrimMemory(t *testing.T) {
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)

	var seq atomic.Int32
	sampler := &fakeSampler{
		sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
			n := float64(seq.Add(1))
			return hostinfo.Metrics{
				CPU:    f64(n),
				Memory: f64(n * 2),
				Load:   strconv.FormatFloat(n/10, 'f', 2, 64) + " 0.10 0.10",
				Cores:  4,
				Down:   f64(n * 100),
				Up:     f64(n * 50),
			}, nil
		},
	}

	var dirtyCount atomic.Int32
	svc := monitor.New(monitor.Options{
		PollInterval:           time.Hour,
		SampleTimeout:          5 * time.Second,
		FreshWindow:            30 * time.Second,
		HistoryWindow:          2 * time.Minute,
		MaxHistoryPoints:       6,
		LowMemoryHistoryPoints: 2,
		OnDirty:                func(string) { dirtyCount.Add(1) },
		NewSampler:             func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
		Now:                    clk.Now,
	})
	defer svc.Close()

	svc.Attach("host-cap", nil, hostinfo.Linux)
	svc.SetVisible("host-cap", false)
	waitUntil(t, time.Second, func() bool {
		s, _ := svc.Snapshot("host-cap")
		return !s.Polling
	}, "paused polling")

	// Push 10 samples 10s apart; cap of 6 keeps the newest 6.
	for range 10 {
		clk.Advance(10 * time.Second)
		if err := svc.RefreshNow(t.Context(), "host-cap"); err != nil {
			t.Fatalf("RefreshNow failed: %v", err)
		}
	}

	snap, _ := svc.Snapshot("host-cap")
	if len(snap.History.CPU) != 6 || len(snap.History.Memory) != 6 || len(snap.History.Load) != 6 ||
		len(snap.History.NetIn) != 6 || len(snap.History.NetOut) != 6 {
		t.Fatalf("expected all 5 series capped at 6, got cpu=%d mem=%d load=%d in=%d out=%d",
			len(snap.History.CPU), len(snap.History.Memory), len(snap.History.Load),
			len(snap.History.NetIn), len(snap.History.NetOut))
	}
	newestBeforeTrim := *snap.History.CPU[len(snap.History.CPU)-1].Value
	secondNewest := *snap.History.CPU[len(snap.History.CPU)-2].Value

	revBeforeTrim := snap.Rev
	dirtyBeforeTrim := dirtyCount.Load()
	svc.TrimMemory()

	snap, _ = svc.Snapshot("host-cap")
	if len(snap.History.CPU) != 2 || len(snap.History.Memory) != 2 || len(snap.History.Load) != 2 ||
		len(snap.History.NetIn) != 2 || len(snap.History.NetOut) != 2 {
		t.Fatalf("expected TrimMemory to drop all series to 2, got cpu=%d mem=%d load=%d in=%d out=%d",
			len(snap.History.CPU), len(snap.History.Memory), len(snap.History.Load),
			len(snap.History.NetIn), len(snap.History.NetOut))
	}
	if *snap.History.CPU[0].Value != secondNewest || *snap.History.CPU[1].Value != newestBeforeTrim {
		t.Fatalf("TrimMemory did not preserve newest points: got [%v, %v], want [%v, %v]",
			*snap.History.CPU[0].Value, *snap.History.CPU[1].Value, secondNewest, newestBeforeTrim)
	}
	if snap.Rev <= revBeforeTrim || dirtyCount.Load() <= dirtyBeforeTrim {
		t.Fatalf("TrimMemory should bump Rev and notify OnDirty")
	}

	// Second TrimMemory when already at floor is a no-op.
	revAfterFirstTrim := snap.Rev
	dirtyAfterFirstTrim := dirtyCount.Load()
	svc.TrimMemory()
	snap, _ = svc.Snapshot("host-cap")
	if snap.Rev != revAfterFirstTrim || dirtyCount.Load() != dirtyAfterFirstTrim {
		t.Fatalf("redundant TrimMemory unexpectedly bumped Rev or fired OnDirty")
	}

	// Advancing past HistoryWindow expires old samples on Snapshot and next append.
	clk.Advance(3 * time.Minute)
	snap, _ = svc.Snapshot("host-cap")
	if len(snap.History.CPU) != 0 {
		t.Fatalf("expected expired history to be empty, got %d points", len(snap.History.CPU))
	}
	if err := svc.RefreshNow(t.Context(), "host-cap"); err != nil {
		t.Fatal(err)
	}
	snap, _ = svc.Snapshot("host-cap")
	if len(snap.History.CPU) != 1 {
		t.Fatalf("expected 1 fresh point after window expiry, got %d", len(snap.History.CPU))
	}

	// Backward clock jump resets series cleanly.
	clk.Advance(-5 * time.Second)
	if err := svc.RefreshNow(t.Context(), "host-cap"); err != nil {
		t.Fatal(err)
	}
	snap, _ = svc.Snapshot("host-cap")
	if len(snap.History.CPU) != 1 {
		t.Fatalf("expected series reset on backward clock jump, got %d points", len(snap.History.CPU))
	}
}

func TestTransientErrorPreservesLastMetricsAndAppendsGap(t *testing.T) {
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)
	boom := errors.New("temporary ssh timeout")

	var mode atomic.Int32
	sampler := &fakeSampler{
		sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
			switch mode.Load() {
			case 0:
				return hostinfo.Metrics{CPU: f64(33), Memory: f64(44)}, nil
			case 1:
				return hostinfo.Metrics{}, boom
			default:
				return hostinfo.Metrics{CPU: f64(55), Memory: f64(66)}, nil
			}
		},
	}

	svc := monitor.New(monitor.Options{
		PollInterval: time.Hour,
		FreshWindow:  30 * time.Second,
		NewSampler:   func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
		Now:          clk.Now,
	})
	defer svc.Close()

	svc.Attach("host-err", nil, hostinfo.Linux)
	svc.SetVisible("host-err", false)
	if err := svc.RefreshNow(t.Context(), "host-err"); err != nil {
		t.Fatalf("initial RefreshNow failed: %v", err)
	}

	mode.Store(1)
	clk.Advance(2 * time.Second)
	if err := svc.RefreshNow(t.Context(), "host-err"); !errors.Is(err, boom) {
		t.Fatalf("expected boom error, got %v", err)
	}
	snap, _ := svc.Snapshot("host-err")
	if snap.Metrics == nil || snap.Metrics.CPU == nil || *snap.Metrics.CPU != 33 {
		t.Fatalf("expected last good metrics preserved on transient error, got %+v", snap.Metrics)
	}
	if !errors.Is(snap.LastError, boom) || snap.ErrorText.String() != boom.Error() || snap.Fresh {
		t.Fatalf("unexpected error state: err=%v text=%q fresh=%v", snap.LastError, snap.ErrorText.String(), snap.Fresh)
	}
	if n := len(snap.History.CPU); n < 2 || snap.History.CPU[n-1].Value != nil {
		t.Fatalf("expected nil gap point appended on transient error, got %+v", snap.History.CPU)
	}

	mode.Store(2)
	clk.Advance(2 * time.Second)
	if err := svc.RefreshNow(t.Context(), "host-err"); err != nil {
		t.Fatalf("recovery sample failed: %v", err)
	}
	snap, _ = svc.Snapshot("host-err")
	if snap.LastError != nil || !snap.ErrorText.Empty() || !snap.Fresh || *snap.Metrics.CPU != 55 {
		t.Fatalf("expected recovery after transient error, got %+v", snap)
	}
}

func TestClockJumpAndSleepGapHandling(t *testing.T) {
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)

	var jumpOnce atomic.Bool
	sampler := &fakeSampler{
		sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
			if jumpOnce.CompareAndSwap(true, false) {
				// Simulate process sleep / wall-clock jump > SampleTimeout during Sample.
				clk.Advance(10 * time.Second)
			}
			return hostinfo.Metrics{
				CPU:       f64(42),
				Memory:    f64(60),
				Load:      "0.50 0.40 0.30",
				Uptime:    f64(7200),
				Down:      f64(5000),
				Up:        f64(2500),
				Processes: iptr(128),
				Top:       []hostinfo.Process{{Name: "sshd", CPU: 12.5}},
			}, nil
		},
	}

	svc := monitor.New(monitor.Options{
		PollInterval:  time.Hour,
		SampleTimeout: 5 * time.Second,
		FreshWindow:   7 * time.Second,
		NewSampler:    func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
		Now:           clk.Now,
	})
	defer svc.Close()

	svc.Attach("host-jump", nil, hostinfo.Linux)
	svc.SetVisible("host-jump", false)
	if err := svc.RefreshNow(t.Context(), "host-jump"); err != nil {
		t.Fatalf("initial RefreshNow failed: %v", err)
	}

	// Gap > FreshWindow between samples must clear rate metrics while keeping instantaneous readings.
	clk.Advance(15 * time.Second)
	if err := svc.RefreshNow(t.Context(), "host-jump"); err != nil {
		t.Fatalf("RefreshNow after gap failed: %v", err)
	}
	snap, _ := svc.Snapshot("host-jump")
	if snap.Metrics.CPU != nil || snap.Metrics.Down != nil || snap.Metrics.Up != nil || len(snap.Metrics.Top) != 0 {
		t.Fatalf("expected rate metrics cleared after sleep gap, got %+v", snap.Metrics)
	}
	if snap.Metrics.Memory == nil || *snap.Metrics.Memory != 60 || snap.Metrics.Processes == nil || *snap.Metrics.Processes != 128 {
		t.Fatalf("expected instantaneous metrics preserved after sleep gap, got %+v", snap.Metrics)
	}

	// Wall-clock jump during Sample resets sampler and retries cleanly.
	resetsBefore := sampler.resetCalls.Load()
	jumpOnce.Store(true)
	clk.Advance(2 * time.Second)
	if err := svc.RefreshNow(t.Context(), "host-jump"); err != nil {
		t.Fatalf("RefreshNow with single clock jump failed: %v", err)
	}
	if sampler.resetCalls.Load() <= resetsBefore {
		t.Fatal("expected sampler.Reset() on wall-clock jump during Sample")
	}
	snap, _ = svc.Snapshot("host-jump")
	if snap.Metrics.CPU == nil || *snap.Metrics.CPU != 42 {
		t.Fatalf("expected retried sample to populate CPU=42, got %+v", snap.Metrics)
	}
}

func TestSetVisiblePausesAndResumesWithSamplerReset(t *testing.T) {
	sampler := &fakeSampler{}
	svc := monitor.New(monitor.Options{
		PollInterval: 8 * time.Millisecond,
		NewSampler:   func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})
	defer svc.Close()

	svc.Attach("host-vis", nil, hostinfo.Linux)
	waitUntil(t, 2*time.Second, func() bool {
		return sampler.sampleCalls.Load() >= 2
	}, "active polling samples")

	svc.SetVisible("host-vis", false)
	waitUntil(t, 2*time.Second, func() bool {
		s, ok := svc.Snapshot("host-vis")
		return ok && !s.Visible && !s.Polling
	}, "polling paused")

	time.Sleep(25 * time.Millisecond)
	pausedCalls := sampler.sampleCalls.Load()
	time.Sleep(30 * time.Millisecond)
	if got := sampler.sampleCalls.Load(); got != pausedCalls {
		t.Fatalf("expected no polling while hidden: got %d want %d", got, pausedCalls)
	}

	resetsBefore := sampler.resetCalls.Load()
	svc.SetVisible("host-vis", true)
	waitUntil(t, 2*time.Second, func() bool {
		return sampler.sampleCalls.Load() > pausedCalls && sampler.resetCalls.Load() > resetsBefore
	}, "polling resumed with sampler reset")

	snap, _ := svc.Snapshot("host-vis")
	if !snap.Visible || !snap.Polling {
		t.Fatalf("expected Visible=true Polling=true after resume, got %+v", snap)
	}
}

func TestRefreshNowSerializesWithPollingAndWorksWhileHidden(t *testing.T) {
	sampler := &fakeSampler{
		sampleFn: func(ctx context.Context, _ int) (hostinfo.Metrics, error) {
			select {
			case <-time.After(5 * time.Millisecond):
			case <-ctx.Done():
				return hostinfo.Metrics{}, ctx.Err()
			}
			return hostinfo.Metrics{CPU: f64(18), Memory: f64(40)}, nil
		},
	}

	svc := monitor.New(monitor.Options{
		PollInterval: 5 * time.Millisecond,
		NewSampler:   func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})
	defer svc.Close()

	svc.Attach("host-ser", nil, hostinfo.Linux)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 5 {
				_ = svc.RefreshNow(t.Context(), "host-ser")
			}
		}()
	}
	wg.Wait()

	if sampler.overlapped.Load() {
		t.Fatal("hostinfo.Sampler.Sample or Reset overlapped concurrently")
	}

	// RefreshNow also works while hidden.
	svc.SetVisible("host-ser", false)
	before := sampler.sampleCalls.Load()
	if err := svc.RefreshNow(t.Context(), "host-ser"); err != nil {
		t.Fatalf("RefreshNow while hidden failed: %v", err)
	}
	if sampler.sampleCalls.Load() <= before {
		t.Fatal("RefreshNow while hidden did not invoke sampler")
	}
}

func TestPlatformChangeDiscardsOldMetricsAndDiskProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		linux := &fakeSampler{
			sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
				return hostinfo.Metrics{DiskKey: "root", CPU: f64(80)}, nil
			},
			diskFn: func(ctx context.Context, _ string, call int) (hostinfo.Usage, error) {
				if call == 1 {
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
				return hostinfo.Usage{Total: uint64(call) * 1000, Free: 400}, nil
			},
		}
		svc := monitor.New(monitor.Options{NewSampler: func(p hostinfo.Platform, _ hostinfo.Runner) hostinfo.Sampler {
			if p == hostinfo.Linux {
				return linux
			}
			return nil
		}})
		defer svc.Close()
		svc.Attach("host", nil, hostinfo.Linux)
		synctest.Wait()
		svc.SetPlatform("host", hostinfo.Darwin)
		synctest.Wait()
		if snap, _ := svc.Snapshot("host"); snap.CollectingDisk || snap.Metrics != nil || !snap.UpdatedAt.IsZero() {
			t.Fatalf("old platform metrics retained: %+v", snap)
		}
		svc.SetPlatform("host", hostinfo.Linux)
		synctest.Wait()
		close(release)
		synctest.Wait()
		if snap, _ := svc.Snapshot("host"); snap.DiskTotal != 2000 || snap.CollectingDisk {
			t.Fatalf("old probe blocked or replaced the new reading: %+v", snap)
		}
	})
}

func TestFirstDiskProbeDeferredRetriesOnNextPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sampler := &fakeSampler{
			sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
				return hostinfo.Metrics{DiskKey: "root"}, nil
			},
			diskFn: func(_ context.Context, _ string, call int) (hostinfo.Usage, error) {
				if call == 1 {
					return hostinfo.Usage{}, hostinfo.ErrSamplingDeferred
				}
				return hostinfo.Usage{Total: 1000, Free: 400}, nil
			},
		}
		svc := monitor.New(monitor.Options{
			NewSampler: func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
		})
		defer svc.Close()
		svc.Attach("linux", nil, hostinfo.Linux)
		synctest.Wait()
		if snap, _ := svc.Snapshot("linux"); snap.Disk != nil || sampler.diskCalls.Load() != 1 {
			t.Fatalf("expected a deferred first probe, got %+v", snap)
		}
		time.Sleep(monitor.DefaultPollInterval)
		synctest.Wait()
		if snap, _ := svc.Snapshot("linux"); snap.DiskTotal != 1000 || sampler.diskCalls.Load() != 2 {
			t.Fatalf("next poll did not recover disk stats: %+v", snap)
		}
	})
}

func TestDiskRefreshConcurrencyDedupCooldownAndInvalidStats(t *testing.T) {
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)

	diskStarted := make(chan int, 8)
	diskRelease := make(chan struct{})
	var diskReply atomic.Pointer[hostinfo.Usage]
	diskReply.Store(&hostinfo.Usage{Total: 1000, Free: 400})

	sampler := &fakeSampler{
		sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
			return hostinfo.Metrics{
				CPU:        f64(12),
				Memory:     f64(34),
				DiskKey:    "root-1",
				DiskDevice: "/dev/vda1",
				Filesystem: "ext4",
			}, nil
		},
		diskFn: func(ctx context.Context, key string, call int) (hostinfo.Usage, error) {
			diskStarted <- call
			if call == 1 {
				select {
				case <-diskRelease:
				case <-ctx.Done():
					return hostinfo.Usage{}, ctx.Err()
				}
			}
			return *diskReply.Load(), nil
		},
	}

	svc := monitor.New(monitor.Options{
		PollInterval: time.Hour,
		DiskInterval: 10 * time.Second,
		DiskTimeout:  2 * time.Second,
		NewSampler:   func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
		Now:          clk.Now,
	})
	defer svc.Close()

	svc.Attach("host-disk", nil, hostinfo.Linux)
	svc.SetVisible("host-disk", false)
	if err := svc.RefreshNow(t.Context(), "host-disk"); err != nil {
		t.Fatalf("initial RefreshNow failed: %v", err)
	}

	// Wait for auto disk probe #1 to start.
	select {
	case call := <-diskStarted:
		if call != 1 {
			t.Fatalf("unexpected first disk call %d", call)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for auto disk probe")
	}

	snap, _ := svc.Snapshot("host-disk")
	if !snap.CollectingDisk {
		t.Fatal("expected CollectingDisk == true while disk probe in flight")
	}

	// Launch 5 concurrent RefreshDisk calls: all must coalesce onto probe #1.
	errs := make(chan error, 5)
	for range 5 {
		go func() {
			errs <- svc.RefreshDisk(t.Context(), "host-disk")
		}()
	}
	time.Sleep(20 * time.Millisecond)
	if got := sampler.diskCalls.Load(); got != 1 {
		t.Fatalf("expected disk probes to deduplicate to 1, got %d", got)
	}

	close(diskRelease)
	for range 5 {
		if err := <-errs; err != nil {
			t.Fatalf("deduplicated RefreshDisk returned error: %v", err)
		}
	}

	snap, _ = svc.Snapshot("host-disk")
	if snap.CollectingDisk || snap.Disk == nil || snap.DiskPercent == nil ||
		*snap.DiskPercent != 60.0 || snap.DiskUsed != 600 || snap.DiskTotal != 1000 ||
		snap.DiskUpdatedAt.IsZero() {
		t.Fatalf("unexpected disk snapshot after probe: %+v", snap)
	}

	// Another sample within DiskInterval (10s) must NOT trigger an automatic disk probe.
	clk.Advance(3 * time.Second)
	if err := svc.RefreshNow(t.Context(), "host-disk"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if got := sampler.diskCalls.Load(); got != 1 {
		t.Fatalf("auto disk probe ignored DiskInterval cooldown: calls=%d", got)
	}

	// Explicit RefreshDisk bypasses cooldown and guards invalid disk stats without NaN.
	diskReply.Store(&hostinfo.Usage{Total: 100, Free: 200})
	if err := svc.RefreshDisk(t.Context(), "host-disk"); err != nil {
		t.Fatal(err)
	}
	snap, _ = svc.Snapshot("host-disk")
	if snap.DiskPercent != nil || snap.DiskUsed != 0 || snap.DiskTotal != 0 {
		t.Fatalf("invalid disk stats should yield nil DiskPercent and zero totals, got %+v", snap)
	}

	diskReply.Store(&hostinfo.Usage{Total: 0, Free: 0})
	if err := svc.RefreshDisk(t.Context(), "host-disk"); err != nil {
		t.Fatal(err)
	}
	snap, _ = svc.Snapshot("host-disk")
	if snap.DiskPercent != nil || snap.DiskUsed != 0 || snap.DiskTotal != 0 {
		t.Fatalf("zero-total disk stats should yield nil DiskPercent, got %+v", snap)
	}
}

func TestDiskIdentityChangeIgnoresStaleProbeAndUnsupportedStopsAutoDisk(t *testing.T) {
	var currentKey atomic.Pointer[string]
	k1 := "root-a"
	k2 := "root-b"
	currentKey.Store(&k1)

	var rootAOnce sync.Once
	rootAStarted := make(chan struct{})
	rootARelease := make(chan struct{})
	rootBDone := make(chan struct{})

	sampler := &fakeSampler{
		sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
			return hostinfo.Metrics{CPU: f64(10), DiskKey: *currentKey.Load()}, nil
		},
		diskFn: func(ctx context.Context, key string, _ int) (hostinfo.Usage, error) {
			if key == "root-a" {
				rootAOnce.Do(func() { close(rootAStarted) })
				select {
				case <-rootARelease:
				case <-ctx.Done():
					return hostinfo.Usage{}, ctx.Err()
				}
				return hostinfo.Usage{Total: 999, Free: 1}, nil
			}
			defer func() {
				select {
				case <-rootBDone:
				default:
					close(rootBDone)
				}
			}()
			return hostinfo.Usage{Total: 500, Free: 250}, nil
		},
	}

	svc := monitor.New(monitor.Options{
		PollInterval: time.Hour,
		DiskInterval: 10 * time.Second,
		NewSampler:   func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})
	defer svc.Close()

	svc.Attach("host-id", nil, hostinfo.Linux)
	svc.SetVisible("host-id", false)
	if err := svc.RefreshNow(t.Context(), "host-id"); err != nil {
		t.Fatalf("initial RefreshNow failed: %v", err)
	}
	<-rootAStarted

	// Switch DiskKey to root-b while root-a is still in flight.
	currentKey.Store(&k2)
	if err := svc.RefreshNow(t.Context(), "host-id"); err != nil {
		t.Fatal(err)
	}
	<-rootBDone
	waitUntil(t, time.Second, func() bool {
		s, _ := svc.Snapshot("host-id")
		return s.DiskKey == "root-b" && s.DiskTotal == 500
	}, "root-b disk stats")

	// Now let stale root-a probe complete; it must NOT overwrite root-b.
	close(rootARelease)
	time.Sleep(25 * time.Millisecond)
	snap, _ := svc.Snapshot("host-id")
	if snap.DiskKey != "root-b" || snap.DiskTotal != 500 || snap.DiskUsed != 250 {
		t.Fatalf("stale root-a disk probe overwrote root-b stats: %+v", snap)
	}

	// Unsupported disk error stops future auto disk probes.
	unsupSampler := &fakeSampler{
		sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
			return hostinfo.Metrics{CPU: f64(10), DiskKey: "root-x"}, nil
		},
		diskFn: func(context.Context, string, int) (hostinfo.Usage, error) {
			return hostinfo.Usage{}, errors.ErrUnsupported
		},
	}
	svc2 := monitor.New(monitor.Options{
		PollInterval: time.Hour,
		DiskInterval: time.Nanosecond,
		NewSampler:   func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return unsupSampler },
	})
	defer svc2.Close()

	svc2.Attach("host-nodisk", nil, hostinfo.Linux)
	svc2.SetVisible("host-nodisk", false)
	if err := svc2.RefreshNow(t.Context(), "host-nodisk"); err != nil {
		t.Fatalf("initial RefreshNow failed: %v", err)
	}
	waitUntil(t, time.Second, func() bool {
		s, _ := svc2.Snapshot("host-nodisk")
		return s.DiskUnsupported && s.DiskError != nil
	}, "disk unsupported state")

	if err := svc2.RefreshNow(t.Context(), "host-nodisk"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if got := unsupSampler.diskCalls.Load(); got != 1 {
		t.Fatalf("expected no further auto disk probes after ErrUnsupported, got %d", got)
	}
}

func TestSnapshotImmutabilityJSONAndOnDirtyOutsideMutex(t *testing.T) {
	sampler := &fakeSampler{
		sampleFn: func(context.Context, int) (hostinfo.Metrics, error) {
			return hostinfo.Metrics{
				CPU:         f64(22),
				Memory:      f64(48),
				Load:        "0.25 0.20 0.15",
				Cores:       2,
				Down:        f64(1200),
				Up:          f64(600),
				Processes:   iptr(42),
				Top:         []hostinfo.Process{{Name: "nginx", CPU: 4.2}},
				DiskKey:     "root-imm",
				Unavailable: []string{hostinfo.MetricUptime},
			}, nil
		},
	}

	var svc *monitor.Service
	var reentrantOK atomic.Bool
	svc = monitor.New(monitor.Options{
		PollInterval: time.Hour,
		OnDirty: func(key string) {
			// Must NOT deadlock when calling Service methods from inside OnDirty.
			_, _ = svc.Snapshot(key)
			_ = svc.Keys()
			reentrantOK.Store(true)
		},
		NewSampler: func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})
	defer svc.Close()

	svc.Attach("host-imm", nil, hostinfo.Linux)
	waitUntil(t, 2*time.Second, func() bool {
		s, ok := svc.Snapshot("host-imm")
		return ok && s.Metrics != nil && s.Disk != nil
	}, "metrics and disk snapshot")

	if !reentrantOK.Load() {
		t.Fatal("OnDirty did not execute re-entrant calls")
	}

	snap1, ok := svc.Snapshot("host-imm")
	if !ok {
		t.Fatal("missing snapshot")
	}
	// Mutate every slice and pointer in snap1.
	*snap1.Metrics.CPU = 999
	*snap1.Metrics.Processes = 9999
	snap1.Metrics.Top[0].Name = "tampered"
	snap1.Metrics.Unavailable[0] = "tampered"
	*snap1.History.CPU[0].Value = 999
	snap1.Disk.Total = 123456
	*snap1.DiskPercent = 99.9

	snap2, _ := svc.Snapshot("host-imm")
	if *snap2.Metrics.CPU != 22 || *snap2.Metrics.Processes != 42 ||
		snap2.Metrics.Top[0].Name != "nginx" || snap2.Metrics.Unavailable[0] != hostinfo.MetricUptime ||
		*snap2.History.CPU[0].Value != 22 || snap2.Disk.Total != 1000 || *snap2.DiskPercent != 60 {
		t.Fatalf("mutating returned snapshot leaked into service state: %+v", snap2)
	}

	data, err := json.Marshal(snap2)
	if err != nil {
		t.Fatalf("json.Marshal(TargetSnapshot) failed: %v", err)
	}
	var decoded monitor.TargetSnapshot
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(TargetSnapshot) failed: %v", err)
	}
	if decoded.Key != "host-imm" || decoded.Rev != snap2.Rev || decoded.Metrics == nil || *decoded.Metrics.CPU != 22 {
		t.Fatalf("JSON round-trip mismatch: %+v", decoded)
	}
}

func TestDetachReattachAndCloseNoGoroutineLeaks(t *testing.T) {
	var closed atomic.Bool
	var callbackAfterClose atomic.Bool

	sampler := &fakeSampler{
		sampleFn: func(ctx context.Context, _ int) (hostinfo.Metrics, error) {
			select {
			case <-time.After(2 * time.Millisecond):
				return hostinfo.Metrics{CPU: f64(15), DiskKey: "root"}, nil
			case <-ctx.Done():
				return hostinfo.Metrics{}, ctx.Err()
			}
		},
	}

	svc := monitor.New(monitor.Options{
		PollInterval: 5 * time.Millisecond,
		FreshWindow:  25 * time.Millisecond,
		OnDirty: func(string) {
			if closed.Load() {
				callbackAfterClose.Store(true)
			}
		},
		NewSampler: func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})

	runtime.GC()
	baseline := runtime.NumGoroutine()

	svc.Attach("k1", nil, hostinfo.Linux)
	svc.Attach("k2", nil, hostinfo.Linux)
	waitUntil(t, 2*time.Second, func() bool {
		s1, ok1 := svc.Snapshot("k1")
		s2, ok2 := svc.Snapshot("k2")
		return ok1 && ok2 && s1.Metrics != nil && s2.Metrics != nil
	}, "k1 and k2 metrics")

	snapBeforeDetach, _ := svc.Snapshot("k1")
	svc.Detach("k1")
	if _, ok := svc.Snapshot("k1"); ok {
		t.Fatal("detached target k1 still returned by Snapshot")
	}

	// Re-attaching k1 must receive a strictly higher Rev.
	svc.Attach("k1", nil, hostinfo.Linux)
	snapAfterReattach, ok := svc.Snapshot("k1")
	if !ok || snapAfterReattach.Rev <= snapBeforeDetach.Rev {
		t.Fatalf("re-attached k1 Rev=%d must exceed previous Rev=%d", snapAfterReattach.Rev, snapBeforeDetach.Rev)
	}

	svc.Close()
	closed.Store(true)
	// Idempotent second Close.
	svc.Close()

	if err := svc.RefreshNow(t.Context(), "k1"); !errors.Is(err, monitor.ErrClosed) {
		t.Fatalf("RefreshNow after Close = %v, want ErrClosed", err)
	}
	if err := svc.RefreshDisk(t.Context(), "k1"); !errors.Is(err, monitor.ErrClosed) {
		t.Fatalf("RefreshDisk after Close = %v, want ErrClosed", err)
	}
	if _, ok := svc.Snapshot("k2"); ok {
		t.Fatal("Snapshot after Close returned ok=true")
	}

	time.Sleep(40 * time.Millisecond)
	if callbackAfterClose.Load() {
		t.Fatal("OnDirty fired after Close returned")
	}

	waitUntil(t, 2*time.Second, func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= baseline+2
	}, "goroutines to drain after Close")
}

func TestAttachShellServicesStopsWhenSessionCloses(t *testing.T) {
	cfg := startTestSSHServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	loopCtx, stopLoop := context.WithCancel(ctx)
	post, drain := startOwnerLoop(loopCtx)
	defer func() {
		stopLoop()
		drain()
	}()

	var g session.Group
	sh := session.NewShell(ctx)
	shReady := make(chan struct{})
	sh.Request.Ready = func(conn *sshclient.Connection) {
		go sh.Open(conn, sshclient.ShellOptions{Columns: 80, Rows: 24}, post, func() {
			close(shReady)
		})
	}
	sh.Request.Failed = func(err error) { t.Errorf("shell failed: %v", err) }

	dialCh := make(chan *session.Dial, 1)
	post(func() { dialCh <- g.Acquire(ctx, &sh.Request) })
	d := <-dialCh
	dialDone := make(chan struct{})
	go func() {
		defer close(dialDone)
		d.Run(func(c context.Context) (*sshclient.Connection, error) { return sshclient.Dial(c, cfg) }, post)
	}()
	<-shReady

	gotSvcs := make(chan *session.ShellServices, 1)
	post(func() { gotSvcs <- sh.Services() })
	svcs := <-gotSvcs

	sampler := &fakeSampler{}
	svc := monitor.New(monitor.Options{
		PollInterval: 10 * time.Millisecond,
		NewSampler:   func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})
	defer svc.Close()

	svc.AttachShellServices("ssh-group-1", svcs, nil, hostinfo.Linux)
	waitUntil(t, 2*time.Second, func() bool {
		s, ok := svc.Snapshot("ssh-group-1")
		return ok && s.Metrics != nil && s.Polling
	}, "ShellServices monitor sample")

	// Closing the last shell cancels ShellServices.Context() and must stop polling automatically.
	post(func() { sh.Close() })
	waitUntil(t, 2*time.Second, func() bool {
		s, ok := svc.Snapshot("ssh-group-1")
		return ok && !s.Polling
	}, "ShellServices monitor to stop on shell close")

	<-dialDone
}

func TestConcurrentStressUnderRace(t *testing.T) {
	sampler := &fakeSampler{
		sampleFn: func(ctx context.Context, call int) (hostinfo.Metrics, error) {
			return hostinfo.Metrics{
				CPU:     f64(float64(call % 100)),
				Memory:  f64(float64((call * 3) % 100)),
				Load:    "0.42 0.38 0.35",
				Cores:   4,
				Down:    f64(1000),
				Up:      f64(500),
				DiskKey: "root-stress",
			}, nil
		},
		diskFn: func(context.Context, string, int) (hostinfo.Usage, error) {
			return hostinfo.Usage{Total: 2048, Free: 512}, nil
		},
	}

	svc := monitor.New(monitor.Options{
		PollInterval:           3 * time.Millisecond,
		FreshWindow:            15 * time.Millisecond,
		DiskInterval:           10 * time.Millisecond,
		MaxHistoryPoints:       16,
		LowMemoryHistoryPoints: 4,
		OnDirty:                func(string) {},
		NewSampler:             func(hostinfo.Platform, hostinfo.Runner) hostinfo.Sampler { return sampler },
	})

	keys := []string{"g1", "g2", "g3", "g4"}
	for _, k := range keys {
		svc.Attach(k, nil, hostinfo.Linux)
	}

	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()

	// Concurrent Snapshot readers.
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				for _, k := range keys {
					if snap, ok := svc.Snapshot(k); ok {
						_ = snap.UnavailableMetrics()
					}
				}
			}
		}()
	}

	// Concurrent visibility, refresh, disk, trim, re-attach mutators.
	wg.Add(1)
	go func() {
		defer wg.Done()
		vis := false
		for ctx.Err() == nil {
			vis = !vis
			for _, k := range keys {
				svc.SetVisible(k, vis)
				_ = svc.RefreshNow(ctx, k)
				_ = svc.RefreshDisk(ctx, k)
			}
			svc.TrimMemory()
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			svc.Detach("g4")
			svc.Attach("g4", nil, hostinfo.Linux)
			time.Sleep(5 * time.Millisecond)
		}
	}()

	wg.Wait()
	svc.Close()
}

func startTestSSHServer(t *testing.T) sshclient.Config {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		server, channels, requests, err := ssh.NewServerConn(raw, config)
		if err != nil {
			return
		}
		defer server.Close()
		var wg sync.WaitGroup
		wg.Go(func() { ssh.DiscardRequests(requests) })
		for incoming := range channels {
			wg.Go(func() {
				ch, reqs, err := incoming.Accept()
				if err != nil {
					return
				}
				defer ch.Close()
				var chWG sync.WaitGroup
				chWG.Go(func() { io.Copy(ch, ch) })
				for req := range reqs {
					req.Reply(req.Type == "pty-req" || req.Type == "shell", nil)
				}
				chWG.Wait()
			})
		}
		wg.Wait()
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	host, portStr, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	return sshclient.Config{
		Host: host, Port: port, User: "tester", Auth: "password",
		HostKey: ssh.FixedHostKey(signer.PublicKey()),
	}
}

func startOwnerLoop(ctx context.Context) (post func(func()), drain func()) {
	ch := make(chan func(), 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case fn := <-ch:
				fn()
			}
		}
	}()
	post = func(fn func()) {
		select {
		case ch <- fn:
		case <-ctx.Done():
		}
	}
	drain = func() { <-done }
	return post, drain
}
