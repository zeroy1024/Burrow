package mcpview

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app/mcp"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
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
	layout := agentTextLayout{width: 80, font: ui.Font{Family: "monospace", Size: 13, LineHeight: 19.0 / 13}, lineHeight: 19, scheme: termtheme.Current()}
	first := block.ensureWrapPrefix(layout)
	if first != layout.lineHeight {
		t.Fatalf("bad fixture: initial height = %g", first)
	}
	op.PendingStdout = strings.Repeat("hello", 12)
	syncAgentBlockFromSnapshot(&block, op)
	_, expected := ui.ShapeText(op.PendingStdout, layout.font, layout.width).Size()
	if got := block.ensureWrapPrefix(layout); got != expected {
		t.Errorf("wrapped height = %g, latest partial line needs %g", got, expected)
	}
}

func TestAgentOutputEvictionRetainsMeasuredLinesAndANSIState(t *testing.T) {
	var block agentBlock
	op := mcp.ActivityOperationSnapshot{Running: true, Lines: []mcp.ActivityLine{
		{Text: "\x1b[32mfirst"}, {Text: "retained"}, {Text: "retained stderr", Stderr: true},
	}, PendingStdout: "old"}
	layout := agentTextLayout{width: 80, font: ui.Font{Family: "monospace", Size: 13, LineHeight: 19.0 / 13}, lineHeight: 19, scheme: termtheme.Current()}
	syncAgentBlockFromSnapshot(&block, op)
	block.ensureWrapPrefix(layout)
	kept := &block.lines[1][0]
	keptHeight := block.wrapPrefix[3] - block.wrapPrefix[1]

	op.DroppedLines++
	op.Lines = append(op.Lines[1:], mcp.ActivityLine{Text: "old line completed"})
	op.PendingStdout = "next"
	syncAgentBlockFromSnapshot(&block, op)
	if len(block.wrapPrefix) != 3 || block.wrapPrefix[0] != 0 || block.wrapPrefix[2] != keptHeight {
		t.Fatalf("only the two retained lines should still have measured heights: %v", block.wrapPrefix)
	}
	if &block.lines[0][0] != kept || block.lines[2][0].Foreground != vt.IndexedColor(2) ||
		!block.lines[1][0].Foreground.IsDefault() {
		t.Fatalf("eviction replaced the retained line or changed stdout/stderr colors: %v", block.lines)
	}
	want := float32(keptHeight) + layout.height(block.lines[2]) + layout.height(block.tailLines[0])
	if got := block.ensureWrapPrefix(layout); got != want {
		t.Fatalf("measured height after eviction = %g, want %g", got, want)
	}
}

func TestAgentStderrUsesProgramColorsAndDefaultForeground(t *testing.T) {
	var block agentBlock
	op := mcp.ActivityOperationSnapshot{
		Running: true,
		Lines: []mcp.ActivityLine{
			{Text: "\x1b[32mstdout"},
			{Text: "\x1b[41mon red\x1b[34mblue", Stderr: true},
		},
		PendingStderr: "still blue\x1b[39mdefault\x1b[0mplain",
	}
	syncAgentBlockFromSnapshot(&block, op)
	check := func(line vt.TextLine) {
		t.Helper()
		if len(line) != 3 || line[0].Foreground != vt.IndexedColor(4) || !line[1].Foreground.IsDefault() ||
			line[1].Background != vt.IndexedColor(1) || line[2] != (vt.TextSpan{Text: "plain"}) {
			t.Fatalf("stderr lost its styles or reset: %+v", line)
		}
	}
	if first := block.lines[1][0]; !first.Foreground.IsDefault() || first.Background != vt.IndexedColor(1) {
		t.Fatalf("default foreground on red background was replaced: %+v", first)
	}
	check(block.tailLines[0])
	op.Lines = append(op.Lines, mcp.ActivityLine{Text: op.PendingStderr, Stderr: true})
	op.PendingStderr = ""
	syncAgentBlockFromSnapshot(&block, op)
	check(block.lines[2])
	if got := vt.PlainText(block.lines); got != "stdout\non redblue\nstill bluedefaultplain" {
		t.Fatalf("copied text changed: %q", got)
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
