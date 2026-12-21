package monitor

import (
	"reflect"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
)

func displayFixture(now *time.Time, samples int) *Service {
	s := New(Options{Now: func() time.Time { return *now }})
	value := 21.5
	metrics := &hostinfo.Metrics{CPU: &value, Memory: &value, Down: &value, Up: &value}
	entry := &target{key: "sample", rev: s.nextRevLocked(), fresh: true, updatedAt: *now, freshUntil: now.Add(time.Second), metrics: metrics}
	for i := samples - 1; i >= 0; i-- {
		entry.history.add(now.Add(-time.Duration(i)*time.Second), *metrics, DefaultHistoryWindow, DefaultMaxHistoryPoints)
	}
	s.targets[entry.key] = entry
	return s
}

func TestDisplaySnapshotTracksTimeRevisionAndDetach(t *testing.T) {
	now := time.Unix(200, 0)
	s := displayFixture(&now, 120)
	var cache SnapshotCache
	verify := func() TargetSnapshot {
		t.Helper()
		want, exists := s.Snapshot("sample")
		got, ok := s.CachedSnapshot("sample", &cache)
		if ok != exists || !reflect.DeepEqual(got, want) {
			t.Fatal("cached and independent snapshots disagree")
		}
		return got
	}
	initial := verify()
	if !initial.Fresh || len(initial.History.CPU) != 120 || verify().Metrics != initial.Metrics {
		t.Fatal("did not reuse an unchanged snapshot")
	}
	readings := s.Readings("sample")
	if readings.CPU == nil || *readings.CPU != 21.5 || readings.Up == nil {
		t.Fatal("footer readings missing")
	}
	*readings.CPU = 0
	verify()
	now = now.Add(2 * time.Second)
	if aged := verify(); aged.Fresh || len(aged.History.CPU) != 119 || s.Readings("sample").CPU != nil {
		t.Fatal("expired values retained")
	}
	now = now.Add(-2 * time.Second)
	verify()
	s.TrimMemory()
	if len(verify().History.CPU) != DefaultLowMemoryHistoryPoints {
		t.Fatal("cache ignored memory trim")
	}
	entry := s.targets["sample"]
	entry.unsupported = true
	entry.rev = s.nextRevLocked()
	if !verify().Unsupported || !s.Readings("sample").Unsupported {
		t.Fatal("unsupported platform still shows readings")
	}
	delete(s.targets, "sample")
	if verify().Metrics != nil || s.Readings("sample").Memory != nil {
		t.Fatal("detached target retained")
	}
}

func TestDiskExpiresIndependentlyOfLiveBaseAndSnapshotRevision(t *testing.T) {
	now := time.Unix(200, 0)
	s := displayFixture(&now, 1)
	tgt := s.targets["sample"]
	tgt.metrics.DiskKey, tgt.diskIdentity = "root", "root"
	tgt.diskStats = &hostinfo.Usage{Total: 1000, Free: 280, Reserved: 100}
	tgt.diskUpdatedAt = now.Add(-34 * time.Second)
	var cache SnapshotCache
	first, _ := s.CachedSnapshot("sample", &cache)
	if first.DiskPercent == nil || *first.DiskPercent != 80 {
		t.Fatalf("expected fresh disk: %+v", first)
	}
	tgt.freshUntil = now.Add(DefaultSampleTimeout)
	now = now.Add(time.Second)
	cached, _ := s.CachedSnapshot("sample", &cache)
	direct, _ := s.Snapshot("sample")
	if !cached.Fresh || cached.Disk != nil || cached.DiskPercent != nil || cached.DiskTotal != 0 || direct.Disk != nil {
		t.Fatalf("stale disk displayed with live base: %+v", cached)
	}
}

func BenchmarkMonitorDisplay(b *testing.B) {
	now := time.Unix(200, 0)
	s := displayFixture(&now, 120)
	b.Run("Snapshot", func(b *testing.B) {
		for b.Loop() {
			s.Snapshot("sample")
		}
	})
	b.Run("CachedPanel", func(b *testing.B) {
		var cache SnapshotCache
		s.CachedSnapshot("sample", &cache)
		for b.Loop() {
			s.CachedSnapshot("sample", &cache)
		}
	})
	b.Run("Footer", func(b *testing.B) {
		for b.Loop() {
			s.Readings("sample")
		}
	})
}
