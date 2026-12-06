package persistence

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

func TestWriterUnboundedNonBlockingOrderAndCloseDrain(t *testing.T) {
	var postMu sync.Mutex
	var posted []func()
	w := NewWriter(func(fn func()) {
		postMu.Lock()
		posted = append(posted, fn)
		postMu.Unlock()
	})

	started := make(chan struct{})
	release := make(chan struct{})
	var executed []int
	var doneCount atomic.Int32

	w.Submit(func() error {
		close(started)
		<-release
		executed = append(executed, 0)
		return nil
	}, func(error) {
		doneCount.Add(1)
	})
	<-started

	// Queue > 64 items while worker is blocked: Submit must never block.
	const total = 128
	for i := 1; i < total; i++ {
		idx := i
		w.Submit(func() error {
			executed = append(executed, idx)
			return errors.New("work err")
		}, func(error) {
			doneCount.Add(1)
		})
	}

	close(release)
	w.Close()

	// Close() must drain all pending work() calls.
	if len(executed) != total {
		t.Fatalf("executed %d works, want %d", len(executed), total)
	}
	for i, got := range executed {
		if got != i {
			t.Fatalf("work order[%d] = %d, want %d", i, got, i)
		}
	}

	// Drain any callbacks posted before Close began and verify doneCount does not panic.
	postMu.Lock()
	callbacks := append([]func(){}, posted...)
	postMu.Unlock()
	for _, fn := range callbacks {
		fn()
	}

	// Close() is idempotent and Submit() after Close() is a safe no-op.
	w.Close()
	var afterClose atomic.Bool
	w.Submit(func() error {
		afterClose.Store(true)
		return nil
	}, func(error) {
		afterClose.Store(true)
	})
	if afterClose.Load() {
		t.Fatal("Submit after Close executed work")
	}
}

func TestWriterStopsPostingAfterCloseBegins(t *testing.T) {
	postStarted := make(chan struct{})
	var postCalls atomic.Int32
	w := NewWriter(func(fn func()) {
		postCalls.Add(1)
		fn()
	})

	firstStarted := make(chan struct{})
	firstRelease := make(chan struct{})
	w.Submit(func() error {
		close(firstStarted)
		<-firstRelease
		return nil
	}, func(error) {
		close(postStarted)
	})
	w.Submit(func() error { return nil }, func(error) {
		t.Error("post should not be invoked for queued item after Close begins")
	})

	<-firstStarted
	closeDone := make(chan struct{})
	go func() {
		w.Close()
		close(closeDone)
	}()
	for {
		w.mu.Lock()
		closing := w.closed
		w.mu.Unlock()
		if closing {
			break
		}
		runtime.Gosched()
	}
	close(firstRelease)
	<-closeDone
	_ = postStarted
	if postCalls.Load() != 0 {
		t.Fatalf("unexpected postCalls = %d after Close began", postCalls.Load())
	}
}
