package mcpview

import (
	"github.com/egoist/mygo/ui"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/app/mcp"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

func TestAgentActivityRetainsRunningOperationsAndTrimsCompletedBurst(t *testing.T) {
	v := New(Deps{})
	activity := mcp.NewActivityStore(mcp.ActivityLimits{}, nil)
	defer activity.Close()
	event := mcp.Activity{
		KeyID:      "key",
		KeyName:    "deploy",
		Connection: mcp.ConnectionInfo{ID: "build-server", Name: "build-server", Host: "10.0.0.1", User: "ops", Port: 22},
		At:         time.Unix(1700000000, 0),
	}
	const burst = agentBlockLimit + 3
	for index := range burst {
		event.OperationID, event.Phase = strconv.Itoa(index), mcp.ActivityStarted
		activity.Record(event)
	}
	v.syncActivitySnapshot(activity.ActivitySnapshot())
	view := v.agents["key\x00build-server"]
	if view == nil {
		t.Fatal("expected agent view to be created")
	}
	if len(view.blocks) != burst || len(view.running) != burst {
		t.Fatal("burst discarded a running operation")
	}
	for index := range burst {
		event.OperationID, event.Phase, event.Status = strconv.Itoa(index), mcp.ActivityFinished, "completed"
		activity.Record(event)
	}
	v.syncActivitySnapshot(activity.ActivitySnapshot())
	if len(view.blocks) != agentBlockLimit || len(view.running) != 0 {
		t.Fatalf("retained %d cards and %d active operations after the burst", len(view.blocks), len(view.running))
	}
	if first := view.blocks[0].request.OperationID; first != "3" {
		t.Errorf("first retained operation is %q, want the fourth one", first)
	}
}

func TestAgentActivityTracksUnreadAndIdleCleanup(t *testing.T) {
	shell := &stubShellActions{section: host.SectionSSH}
	v, activity := newActivityFeed(t, Deps{Host: shell})
	t0 := time.Unix(1700000100, 0)
	activity.Record(mcp.Activity{
		OperationID: "op-1",
		Phase:       mcp.ActivityStarted,
		KeyID:       "key-1",
		KeyName:     "ci-bot",
		Tool:        "ssh_exec",
		Command:     "uname -a",
		Connection:  mcp.ConnectionInfo{ID: "srv-1", Name: "prod-1", Host: "10.0.0.10", User: "root", Port: 22},
		At:          t0,
	})
	activity.Record(mcp.Activity{
		OperationID: "op-2",
		Phase:       mcp.ActivityStarted,
		KeyID:       "key-1",
		KeyName:     "ci-bot",
		Tool:        "files_list",
		Path:        "/var/log",
		Connection:  mcp.ConnectionInfo{ID: "ftp-1", Name: "backup-ftp", Protocol: "ftp", Host: "10.0.0.20", User: "ftp", Port: 21},
		At:          t0.Add(time.Second),
	})

	sessions, running, unread := v.ActiveAgentCounts()
	if sessions != 2 || running != 2 || unread != 2 {
		t.Fatalf("ActiveAgentCounts() = (%d, %d, %d), want (2, 2, 2)", sessions, running, unread)
	}
	views := v.sortedAgentViews()
	if len(views) != 2 || views[0].endpoint.name != "backup-ftp" || views[1].endpoint.name != "prod-1" {
		t.Fatalf("sorted views = %+v, want latest-active first", views)
	}

	v.RevealSession(views[1].id)
	if shell.section != host.SectionMCP || v.ActiveTab() != TabSessions || v.state.selectedAgentID != views[1].id {
		t.Fatalf("RevealSession landed on section=%v tab=%d selected=%q", shell.section, v.ActiveTab(), v.state.selectedAgentID)
	}
	if views[1].unread {
		t.Fatal("revealed session remained unread")
	}
	if !views[0].unread {
		t.Fatal("unselected session unexpectedly cleared unread")
	}

	// Finish op-1; idle cleanup should remove only finished sessions.
	activity.Record(mcp.Activity{
		OperationID: "op-1",
		Phase:       mcp.ActivityFinished,
		Status:      "completed",
		KeyID:       "key-1",
		Connection:  mcp.ConnectionInfo{ID: "srv-1"},
		At:          t0.Add(2 * time.Second),
	})
	ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.agentSessionsTab(c)
	}, 900, 560).Frame()
	if views[1].unread {
		t.Fatal("visible session should not be marked unread on update")
	}
	if removed := v.clearIdleAgentSessions(); removed != 1 {
		t.Fatalf("clearIdleAgentSessions removed %d, want 1", removed)
	}
	if len(v.agents) != 1 || v.agents[views[0].id] == nil {
		t.Fatalf("running session was not preserved after clearing idle sessions")
	}
}

func recordOutput(t *testing.T, chunks ...string) mcp.ActivityOperationSnapshot {
	t.Helper()
	activity := mcp.NewActivityStore(mcp.ActivityLimits{}, nil)
	defer activity.Close()
	event := mcp.Activity{Phase: mcp.ActivityStarted, KeyID: "k", OperationID: "op", Connection: mcp.ConnectionInfo{ID: "test"}}
	activity.Record(event)
	for _, chunk := range chunks {
		event.Phase, event.Data = mcp.ActivityOutput, []byte(chunk)
		activity.Record(event)
	}
	event.Phase, event.Status, event.Data = mcp.ActivityFinished, "completed", nil
	activity.Record(event)
	return activity.ActivitySnapshot().Sessions[0].Operations[0]
}

func TestAgentLongOutputPreservesRunesSplitAcrossChunks(t *testing.T) {
	const tail = "𠮷色"
	prefix := strings.Repeat("a", mcp.DefaultMaxLineBytes)
	input := prefix + tail + "\n"
	for cut := 1; cut < len("𠮷"); cut++ {
		t.Run(strconv.Itoa(cut), func(t *testing.T) {
			block := new(agentBlock)
			split := len(prefix) + cut
			syncAgentBlockFromSnapshot(block, recordOutput(t, input[:split], input[split:]))
			var output strings.Builder
			for _, line := range block.lines {
				for _, span := range line {
					output.WriteString(span.Text)
				}
			}
			if got := output.String(); got != prefix+tail {
				t.Errorf("long output ends with %q, want %q", strings.TrimPrefix(got, prefix), tail)
			}
		})
	}
}

func TestAgentMemoryBoundsAndFilterStringReset(t *testing.T) {
	// 1. Cap v.agents at mcp.DefaultMaxAgentSessions (50), evicting oldest idle while keeping running.
	v := New(Deps{})
	activity := mcp.NewActivityStore(mcp.ActivityLimits{}, nil)
	defer activity.Close()
	base := time.Unix(1700001000, 0)
	for i := range mcp.DefaultMaxAgentSessions + 5 {
		op := "op-" + strconv.Itoa(i)
		conn := mcp.ConnectionInfo{ID: "srv-" + strconv.Itoa(i), Name: "srv"}
		activity.Record(mcp.Activity{
			OperationID: op, Phase: mcp.ActivityStarted, KeyID: "k", Connection: conn,
			At: base.Add(time.Duration(i) * time.Second),
		})
		// Keep the earliest session running so eviction must skip it and evict idle ones instead.
		if i > 0 {
			activity.Record(mcp.Activity{
				OperationID: op, Phase: mcp.ActivityFinished, Status: "completed", KeyID: "k", Connection: conn,
				At: base.Add(time.Duration(i)*time.Second + time.Millisecond),
			})
		}
	}
	v.syncActivitySnapshot(activity.ActivitySnapshot())
	if len(v.agents) != mcp.DefaultMaxAgentSessions {
		t.Fatalf("len(v.agents) = %d, want %d", len(v.agents), mcp.DefaultMaxAgentSessions)
	}
	if v.agents["k\x00srv-0"] == nil {
		t.Fatal("running oldest session was evicted")
	}
	if v.agents["k\x00srv-1"] != nil {
		t.Fatal("oldest idle session should have been evicted")
	}

	// 2. Per-line length cap (16 KiB) and per-block byte budget (512 KiB).
	block := new(agentBlock)
	hugeLine := strings.Repeat("x", mcp.DefaultMaxLineBytes*3+100) + "\n"
	syncAgentBlockFromSnapshot(block, recordOutput(t, hugeLine))
	if len(block.lines) != 4 {
		t.Fatalf("huge line split into %d lines, want 4", len(block.lines))
	}
	for i, line := range block.lines {
		if n := line.Bytes(); n > mcp.DefaultMaxLineBytes {
			t.Fatalf("line %d has %d bytes > %d", i, n, mcp.DefaultMaxLineBytes)
		}
	}

	// Exceeding 512 KiB trims older lines and updates dropped count.
	chunk := strings.Repeat("y", mcp.DefaultMaxLineBytes-1) + "\n"
	op := recordOutput(t, strings.Repeat(chunk, 45))
	syncAgentBlockFromSnapshot(block, op)
	if op.OutputBytes > mcp.DefaultMaxBytesPerOp || block.dropped == 0 {
		t.Fatalf("block budget failed: bytes=%d dropped=%d", op.OutputBytes, block.dropped)
	}

	// An unterminated escape sequence cannot hide all subsequent output.
	unterminated := "\x1b]0;" + strings.Repeat("a", mcp.DefaultMaxEscapeStringBytes-2) + "visible"
	got := recordOutput(t, unterminated).Lines[0].Text
	if got != "visible" {
		t.Fatalf("agentFilter swallowed trailing output after bound: got %q, want %q", got, "visible")
	}
}
