package desktop

import (
	"strconv"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/mcpserver"
)

func TestAgentActivityRetainsRunningOperationsAndTrimsCompletedBurst(t *testing.T) {
	view := &agentView{running: map[string]*agentBlock{}, session: &remoteSession{}, open: true}
	a := &app{
		ctx:    t.Context(),
		prefs:  appPreferences{ShowAgentSessions: true},
		agents: map[string]*agentView{"key\x00build-server": view},
	}
	event := mcpserver.Activity{KeyID: "key", Connection: mcpserver.Connection{ID: "build-server"}}
	const burst = agentBlockLimit + 3
	for index := range burst {
		event.OperationID, event.Phase = strconv.Itoa(index), mcpserver.ActivityStarted
		a.agentActivity(event)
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
