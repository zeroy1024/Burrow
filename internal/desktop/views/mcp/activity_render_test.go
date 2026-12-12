package mcpview

import (
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/app/mcp"
)

func TestAgentTransferStatusChangesWithoutChangingResultLength(t *testing.T) {
	core, ctrl := bootAppAndMCPController(t)
	v := New(Deps{App: core, MCP: ctrl})
	activity := ctrl.Activity()
	event := mcp.Activity{
		Phase: mcp.ActivityStarted, OperationID: "batch", KeyID: "key", Tool: "files_download",
		Connection: mcp.ConnectionInfo{ID: "host", Name: "host", Protocol: "sftp"}, At: time.Now(),
	}
	activity.Record(event)
	event.Phase, event.Status = mcp.ActivityFinished, "queued"
	activity.Record(event)
	activity.RecordTransferState(event.OperationID, "running", "")
	v.SyncFromController()
	block := v.agents["key\x00host"].blocks[0]
	if len(block.results) != 2 || block.results[1].status != "running" {
		t.Fatalf("initial result = %+v", block.results)
	}
	activity.RecordTransferState(event.OperationID, "cancel_requested", "")
	v.SyncFromController()
	source := activity.ActivitySnapshot().Sessions[0].Operations[0]
	if source.Results[1].Status != "cancel_requested" {
		t.Fatalf("bad fixture: %+v", source.Results)
	}
	if block.results[1].status != "cancel_requested" {
		t.Errorf("displayed status = %q, actual latest state = %q", block.results[1].status, source.Results[1].Status)
	}
}

func TestWrapCacheTracksPartialLineGrowth(t *testing.T) {
	var block agentBlock
	op := mcp.ActivityOperationSnapshot{OperationID: "output", Running: true, PendingStdout: "hello"}
	syncAgentBlockFromSnapshot(&block, op)
	tail := block.tailLines
	first := block.ensureWrapPrefix(block.totalLineCount(), tail, 80, 8)
	if first != 1 {
		t.Fatalf("bad fixture: initial row count = %d", first)
	}
	op.PendingStdout = strings.Repeat("hello", 12)
	syncAgentBlockFromSnapshot(&block, op)
	tail = block.tailLines
	expected := estimateAgentLineRows(tail[0], 80, 8)
	if got := block.ensureWrapPrefix(block.totalLineCount(), tail, 80, 8); got != expected {
		t.Errorf("wrapped rows = %d, latest partial line needs %d", got, expected)
	}
}

func TestDuplicateQueuedEventDoesNotMutatePublishedState(t *testing.T) {
	_, ctrl := bootAppAndMCPController(t)
	activity := ctrl.Activity()
	event := mcp.Activity{
		Phase: mcp.ActivityStarted, OperationID: "batch", KeyID: "key", Tool: "files_download", At: time.Now(),
		Connection: mcp.ConnectionInfo{ID: "host", Name: "host", Protocol: "sftp"},
	}
	activity.Record(event)
	activity.RecordTransferState(event.OperationID, "running", "")
	activity.MarkAllRead()
	initial := activity.ActivitySnapshot()
	event.Phase, event.Status, event.At = mcp.ActivityFinished, "queued", time.Now()
	activity.Record(event)
	current := activity.ActivitySnapshot()
	if initial.Rev != current.Rev || initial.UnreadCount != current.UnreadCount || !initial.Sessions[0].LastAt.Equal(current.Sessions[0].LastAt) {
		t.Fatalf("ignore path mutated snapshot without publication: before rev=%d unread=%d; after rev=%d unread=%d", initial.Rev, initial.UnreadCount, current.Rev, current.UnreadCount)
	}
}
