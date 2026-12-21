package sshclient

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestMonitorCloseBudgetAppliesOncePerChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		connection := &Connection{ctx: ctx}
		waitForOpen := func(want time.Duration) {
			t.Helper()
			started := time.Now()
			release, err := connection.prioritizeChannelOpen(ctx)
			if err != nil {
				t.Fatal(err)
			}
			release()
			if elapsed := time.Since(started); elapsed != want {
				t.Fatalf("user open waited %v, want %v", elapsed, want)
			}
		}

		for range 2 {
			monitorCtx, op, err := connection.beginMonitor(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			waitForOpen(monitorFinishGrace + monitorCloseBudget)
			if !errors.Is(context.Cause(monitorCtx), ErrMonitorYield) {
				t.Fatal("monitor channel was not asked to yield")
			}
			waitForOpen(0)
			if _, _, err := connection.beginMonitor(ctx, nil); !errors.Is(err, ErrMonitorYield) {
				t.Fatalf("second monitor started before the first closed: %v", err)
			}
			connection.finishMonitor(op)
		}
	})
}
