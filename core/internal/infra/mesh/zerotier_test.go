package mesh

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

func TestZeroTierStopReleasesSlotCleanly(t *testing.T) {
	zeroPoisoned.Store(false)
	if err := acquireZeroSlot(); err != nil {
		t.Fatalf("acquireZeroSlot: %v", err)
	}
	if err := acquireZeroSlot(); !errcode.IsCode(err, "meshZTBusy") {
		t.Fatalf("concurrent acquireZeroSlot = %v, want meshZTBusy", err)
	}

	var calls atomic.Int32
	stopped := releaseZeroSlot(
		func() int32 {
			calls.Add(1)
			return 0
		},
		func() int32 {
			if calls.Load() >= 1 {
				return 1
			}
			return 0
		},
		200*time.Millisecond,
	)
	if !stopped {
		t.Fatal("expected clean releaseZeroSlot")
	}
	if zeroPoisoned.Load() {
		t.Fatal("zeroPoisoned unexpectedly set after clean stop")
	}
	if err := acquireZeroSlot(); err != nil {
		t.Fatalf("re-acquire after clean stop failed: %v", err)
	}
	zeroActive.Unlock()
}

func TestZeroTierStopTimeoutPoisonsAndKeepsMutexLocked(t *testing.T) {
	zeroPoisoned.Store(false)
	t.Cleanup(func() {
		zeroPoisoned.Store(false)
		// Restore mutex state for subsequent tests in the same package process.
		if !zeroActive.TryLock() {
			zeroActive.Unlock()
		} else {
			zeroActive.Unlock()
		}
	})

	if err := acquireZeroSlot(); err != nil {
		t.Fatalf("acquireZeroSlot: %v", err)
	}
	start := time.Now()
	stopped := releaseZeroSlot(
		func() int32 { return 0 },
		func() int32 { return 0 }, // never stops
		60*time.Millisecond,
	)
	elapsed := time.Since(start)
	if stopped {
		t.Fatal("expected timeout failure when libzt never stops")
	}
	if elapsed > time.Second {
		t.Fatalf("releaseZeroSlot took %v, expected bounded timeout", elapsed)
	}
	if !zeroPoisoned.Load() {
		t.Fatal("expected zeroPoisoned=true after stop timeout")
	}
	if zeroActive.TryLock() {
		zeroActive.Unlock()
		t.Fatal("zeroActive mutex was unlocked despite libzt stop timeout")
	}
	if err := acquireZeroSlot(); !errcode.IsCode(err, "meshZTRestartRequired") {
		t.Fatalf("acquireZeroSlot after poison = %v, want meshZTRestartRequired", err)
	}
}
