package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/hostinfo"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"github.com/zeroy1024/Burrow/internal/workspace"
)

func TestServerStatusIdentifiesDisconnectedPinnedSession(t *testing.T) {
	const name = "Build server"
	a := &app{statusFactsOpen: true}
	session := &remoteSession{
		endpoint: host{name: name, session: sessionConfig{SSH: &sshOptions{Platform: string(hostinfo.Windows)}}},
	}
	a.tabs.Items = []*workspaceTab{{paneTab: workspace.NewTab(session)}}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		a.serverStatus(c)
	}, 320, 460)
	for _, label := range []string{locales.MessageServerStatus(), name, hostinfo.Windows.DisplayName()} {
		if _, ok := view.Find(label); !ok {
			t.Errorf("server status did not show %q", label)
		}
	}
}
