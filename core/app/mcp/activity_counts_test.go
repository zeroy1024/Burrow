package mcp

import (
	"bytes"
	"testing"
	"time"
)

func TestActivityCountsZeroAllocAndAccurate(t *testing.T) {
	store := NewActivityStore(ActivityLimits{
		MaxSessions:         20,
		MaxOpsPerSession:    100,
		MaxTotalOutputBytes: 8 << 20,
	}, nil)
	defer store.Close()

	now := time.Now()
	c1 := ConnectionInfo{ID: "c1", Name: "web-1", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "root"}
	c2 := ConnectionInfo{ID: "c2", Name: "web-2", Protocol: "ssh", Host: "10.0.0.2", Port: 22, User: "root"}

	store.Record(Activity{Phase: ActivityStarted, OperationID: "op1", KeyID: "k1", Connection: c1, Tool: "ssh_exec", Command: "tail", At: now})
	store.Record(Activity{Phase: ActivityOutput, OperationID: "op1", KeyID: "k1", Connection: c1, Data: bytes.Repeat([]byte("\x1b[32moutput-line\x1b[0m\n"), 200), At: now})
	store.Record(Activity{Phase: ActivityStarted, OperationID: "op2", KeyID: "k1", Connection: c2, Tool: "ssh_exec", Command: "ls", At: now})
	store.Record(Activity{Phase: ActivityFinished, OperationID: "op2", KeyID: "k1", Connection: c2, Status: "completed", At: now})

	got := store.ActivityCounts()
	if got.Sessions != 2 || got.Running != 1 || got.Unread != 2 || got.Idle != 1 || got.Rev == 0 {
		t.Fatalf("ActivityCounts() = %+v, want sessions=2 running=1 unread=2 idle=1 rev>0", got)
	}

	if allocs := testing.AllocsPerRun(100, func() {
		_ = store.ActivityCounts()
	}); allocs != 0 {
		t.Fatalf("ActivityCounts() allocated %.1f times/op, want 0", allocs)
	}
}

func BenchmarkActivityCountsVsSnapshot(b *testing.B) {
	store := NewActivityStore(ActivityLimits{
		MaxSessions:         20,
		MaxOpsPerSession:    200,
		MaxTotalOutputBytes: 16 << 20,
	}, nil)
	defer store.Close()

	now := time.Now()
	payload := bytes.Repeat([]byte("\x1b[38;5;42m2026-12-22 INFO worker processed batch item #12345\x1b[0m\n"), 500)
	for i := range 8 {
		conn := ConnectionInfo{ID: "c" + string(rune('0'+i)), Name: "host", Protocol: "ssh", Host: "10.0.0.1", Port: 22}
		opID := "op-" + string(rune('0'+i))
		store.Record(Activity{Phase: ActivityStarted, OperationID: opID, KeyID: "k1", Connection: conn, Tool: "ssh_exec", Command: "run", At: now})
		store.Record(Activity{Phase: ActivityOutput, OperationID: opID, KeyID: "k1", Connection: conn, Data: payload, At: now})
	}

	b.Run("ActivityCounts", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			c := store.ActivityCounts()
			if c.Sessions != 8 {
				b.Fatalf("sessions = %d", c.Sessions)
			}
		}
	})
	b.Run("ActivitySnapshot", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			s := store.ActivitySnapshot()
			if len(s.Sessions) != 8 {
				b.Fatalf("sessions = %d", len(s.Sessions))
			}
		}
	})
}
