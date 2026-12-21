package mcpadmin

import (
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

func TestAuditTimingsSeparateMultipleApprovals(t *testing.T) {
	start := time.Unix(300, 0)
	op := Operation{StartedAt: start, Status: "waiting_user", Timeline: []store.MCPEvent{
		{Approval: "pending", At: start.Add(time.Second)},
		{Approval: "allowed", At: start.Add(4 * time.Second)},
		{Approval: "pending", At: start.Add(6 * time.Second)},
	}}
	got := ComputeAuditTimings(op, start.Add(8*time.Second))
	if !got.Waiting || got.ApprovalWait != 5*time.Second || got.ProcessingTime != 3*time.Second {
		t.Fatalf("waiting: %+v", got)
	}
	op.Status, op.FinishedAt = "done", start.Add(10*time.Second)
	op.Timeline = append(op.Timeline, store.MCPEvent{Approval: "allowed", At: start.Add(7 * time.Second)})
	got = ComputeAuditTimings(op, start.Add(time.Hour))
	if got.Waiting || got.ApprovalWait != 4*time.Second || got.ProcessingTime != 6*time.Second {
		t.Fatalf("completed: %+v", got)
	}
}

func TestAuditPayloadAndFileSummaries(t *testing.T) {
	events := []FileEvent{{Side: "local", Path: "a"}, {Side: "remote", Path: "a"}, {Side: "local", Path: "a", Bytes: 42}}
	if got := DeduplicateFileEvents(events); len(got) != 2 || got[0].Bytes != 42 || got[1].Side != "remote" {
		t.Fatalf("file summaries: %+v", got)
	}
	op := Operation{Action: "ssh_exec"}
	data := &AuditPayload{
		Request:  []byte(`{"params":{"arguments":{"command":"example"}}}`),
		Response: []byte(`{"data":{"sse_events":[{"result":{"structuredContent":{"stdout":"ok","stderr":"note"}}}]}}`),
	}
	got, err := ParseAuditPayload(op, data)
	if err != nil || got.CommandText != "example" || got.Stdout != "ok" || got.Stderr != "note" {
		t.Fatalf("stored event: %+v, %v", got, err)
	}
	data.Response = []byte(`{"capture_truncated":true}`)
	got, err = ParseAuditPayload(op, data)
	if err != nil || !got.ResponseTruncated || got.Stdout != "" {
		t.Fatalf("truncation: %+v, %v", got, err)
	}
}
