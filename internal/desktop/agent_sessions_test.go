package desktop

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/mcpserver"
)

func TestAgentActivityRetainsRunningOperationsAndTrimsCompletedBurst(t *testing.T) {
	a := &app{ctx: t.Context()}
	event := mcpserver.Activity{
		KeyID:      "key",
		KeyName:    "deploy",
		Connection: mcpserver.Connection{ID: "build-server", Name: "build-server", Host: "10.0.0.1", User: "ops", Port: 22},
		At:         time.Unix(1700000000, 0),
	}
	const burst = agentBlockLimit + 3
	for index := range burst {
		event.OperationID, event.Phase = strconv.Itoa(index), mcpserver.ActivityStarted
		a.agentActivity(event)
	}
	view := a.agents["key\x00build-server"]
	if view == nil {
		t.Fatal("expected agent view to be created")
	}
	if len(view.blocks) != burst || len(view.running) != burst {
		t.Fatal("burst discarded a running operation")
	}
	for index := range burst {
		event.OperationID, event.Phase, event.Status = strconv.Itoa(index), mcpserver.ActivityFinished, "completed"
		a.agentActivity(event)
	}
	if len(view.blocks) != agentBlockLimit || len(view.running) != 0 {
		t.Fatalf("retained %d cards and %d active operations after the burst", len(view.blocks), len(view.running))
	}
	if first := view.blocks[0].request.OperationID; first != "3" {
		t.Errorf("first retained operation is %q, want the fourth one", first)
	}
}

func TestAgentActivityDoesNotOpenSSHTabsAndTracksUnread(t *testing.T) {
	a := &app{ctx: t.Context(), section: sectionSSH}
	t0 := time.Unix(1700000100, 0)
	a.agentActivity(mcpserver.Activity{
		OperationID: "op-1",
		Phase:       mcpserver.ActivityStarted,
		KeyID:       "key-1",
		KeyName:     "ci-bot",
		Tool:        "ssh_exec",
		Command:     "uname -a",
		Connection:  mcpserver.Connection{ID: "srv-1", Name: "prod-1", Host: "10.0.0.10", User: "root", Port: 22},
		At:          t0,
	})
	a.agentActivity(mcpserver.Activity{
		OperationID: "op-2",
		Phase:       mcpserver.ActivityStarted,
		KeyID:       "key-1",
		KeyName:     "ci-bot",
		Tool:        "files_list",
		Path:        "/var/log",
		Connection:  mcpserver.Connection{ID: "ftp-1", Name: "backup-ftp", Protocol: "ftp", Host: "10.0.0.20", User: "ftp", Port: 21},
		At:          t0.Add(time.Second),
	})

	if len(a.tabs.Items) != 0 {
		t.Fatalf("agent activity opened %d SSH tabs, want 0", len(a.tabs.Items))
	}
	if got := a.agentRunningCount(); got != 2 {
		t.Fatalf("running count = %d, want 2", got)
	}
	if got := a.agentUnreadCount(); got != 2 {
		t.Fatalf("unread count = %d, want 2", got)
	}
	views := a.sortedAgentViews()
	if len(views) != 2 || views[0].endpoint.name != "backup-ftp" || views[1].endpoint.name != "prod-1" {
		t.Fatalf("sorted views = %+v, want latest-active first", views)
	}

	a.revealAgentSession(views[1])
	if a.section != sectionMCP || a.mcp.activeTab != mcpTabSessions || a.mcp.selectedAgentID != views[1].id {
		t.Fatalf("revealAgentSession landed on section=%v tab=%d selected=%q", a.section, a.mcp.activeTab, a.mcp.selectedAgentID)
	}
	if views[1].unread {
		t.Fatal("revealed session remained unread")
	}
	if !views[0].unread {
		t.Fatal("unselected session unexpectedly cleared unread")
	}

	// Finish op-1; idle cleanup should remove only finished sessions.
	a.agentActivity(mcpserver.Activity{
		OperationID: "op-1",
		Phase:       mcpserver.ActivityFinished,
		Status:      "completed",
		KeyID:       "key-1",
		Connection:  mcpserver.Connection{ID: "srv-1"},
		At:          t0.Add(2 * time.Second),
	})
	if views[1].unread {
		t.Fatal("visible session should not be marked unread on update")
	}
	if removed := a.clearIdleAgentSessions(); removed != 1 {
		t.Fatalf("clearIdleAgentSessions removed %d, want 1", removed)
	}
	if len(a.agents) != 1 || a.agents[views[0].id] == nil {
		t.Fatalf("running session was not preserved after clearing idle sessions")
	}
}

func TestAgentLongOutputPreservesRunesSplitAcrossChunks(t *testing.T) {
	const tail = "𠮷色"
	prefix := strings.Repeat("a", agentPendingLimit)
	input := prefix + tail + "\n"
	for cut := 1; cut < len("𠮷"); cut++ {
		t.Run(strconv.Itoa(cut), func(t *testing.T) {
			block := new(agentBlock)
			split := len(prefix) + cut
			block.write(0, []byte(input[:split]))
			block.write(0, []byte(input[split:]))
			block.flush()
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
	// 1. Cap a.agents at agentSessionLimit (50), evicting oldest idle while keeping running.
	a := &app{ctx: t.Context()}
	base := time.Unix(1700001000, 0)
	for i := range agentSessionLimit + 5 {
		op := "op-" + strconv.Itoa(i)
		conn := mcpserver.Connection{ID: "srv-" + strconv.Itoa(i), Name: "srv"}
		a.agentActivity(mcpserver.Activity{
			OperationID: op, Phase: mcpserver.ActivityStarted, KeyID: "k", Connection: conn,
			At: base.Add(time.Duration(i) * time.Second),
		})
		// Keep the earliest session running so eviction must skip it and evict idle ones instead.
		if i > 0 {
			a.agentActivity(mcpserver.Activity{
				OperationID: op, Phase: mcpserver.ActivityFinished, Status: "completed", KeyID: "k", Connection: conn,
				At: base.Add(time.Duration(i)*time.Second + time.Millisecond),
			})
		}
	}
	if len(a.agents) != agentSessionLimit {
		t.Fatalf("len(a.agents) = %d, want %d", len(a.agents), agentSessionLimit)
	}
	if a.agents["k\x00srv-0"] == nil {
		t.Fatal("running oldest session was evicted")
	}
	if a.agents["k\x00srv-1"] != nil {
		t.Fatal("oldest idle session should have been evicted")
	}

	// 2. Per-line length cap (16 KiB) and per-block byte budget (512 KiB).
	block := new(agentBlock)
	hugeLine := strings.Repeat("x", agentPendingLimit*3+100) + "\n"
	block.write(0, []byte(hugeLine))
	if len(block.lines) != 4 {
		t.Fatalf("huge line split into %d lines, want 4", len(block.lines))
	}
	for i, line := range block.lines {
		if n := terminalLineBytes(line); n > agentPendingLimit {
			t.Fatalf("line %d has %d bytes > %d", i, n, agentPendingLimit)
		}
	}

	// Exceeding 512 KiB trims older lines and updates dropped count.
	chunk := strings.Repeat("y", agentPendingLimit-1) + "\n"
	for range 45 {
		block.write(0, []byte(chunk))
	}
	if block.bytes > agentBlockByteLimit || block.dropped == 0 {
		t.Fatalf("block budget failed: bytes=%d dropped=%d", block.bytes, block.dropped)
	}

	// 3. agentFilter bounds unterminated OSC/string sequences at 4 KiB.
	var filter agentFilter
	unterminated := "\x1b]0;" + strings.Repeat("a", agentStringLimit-2) + "visible"
	got := string(filter.filter([]byte(unterminated)))
	if got != "visible" {
		t.Fatalf("agentFilter swallowed trailing output after bound: got %q, want %q", got, "visible")
	}
}
