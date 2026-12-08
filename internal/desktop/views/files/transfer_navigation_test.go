package filesview

import (
	"github.com/zeroy1024/Burrow/internal/service/transfer"
	"testing"
)

func TestTransferCompletionPreservesPendingNavigation(t *testing.T) {
	v := New(Deps{})
	defer v.Close()
	pane := newFilePane(false)
	pane.path, pane.loading = "/old", true
	run := &fileRuntime{ctx: t.Context(), cancel: func() {}, listing: true, sequence: 1,
		navigation: fileNavigation{path: "/new", historyIndex: -1}}
	v.sessions = []*fileSession{{restoreID: "view", local: pane, remote: newFilePane(true), localRuntime: run}}
	v.OnTransferComplete(transfer.TaskSnapshot{Owner: transfer.OwnerDesktop, ViewID: "view", SourceRemote: true, TargetPath: "/old"})
	if run.navigation.path != "/new" || run.sequence != 1 {
		t.Errorf("in-flight navigation overwritten by transfer refresh: path=%q revision=%d", run.navigation.path, run.sequence)
	}
}
