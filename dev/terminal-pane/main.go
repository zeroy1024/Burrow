// Command terminal-pane opens one independent SSH pane against a Burrow
// integration fixture. It does not load the user's Burrow configuration.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/internal/terminalpane"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"golang.org/x/crypto/ssh"
)

const header, footer, side = 38, 32, 12

var labFont = terminal.Font{Family: "Menlo, PingFang SC, monospace", Size: 16, LineHeight: 1.2}

func connectFixture(ctx context.Context, dir string, cols, rows int, wake func()) (*terminalpane.Terminal, error) {
	var fixture struct{ Address, User string }
	data, err := os.ReadFile(filepath.Join(dir, "server.json"))
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &fixture); err != nil {
		return nil, err
	}
	host, port, err := net.SplitHostPort(fixture.Address)
	if err != nil {
		return nil, err
	}
	if !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("expected a loopback SSH fixture")
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return nil, err
	}
	pub, err := os.ReadFile(filepath.Join(dir, "host.pub"))
	if err != nil {
		return nil, err
	}
	pinned, _, _, _, err := ssh.ParseAuthorizedKey(pub)
	if err != nil {
		return nil, err
	}
	client, err := sshclient.Dial(ctx, sshclient.Config{Host: host, Port: n, User: fixture.User, Auth: "key", KeyPath: filepath.Join(dir, "key_plain"), HostKey: ssh.FixedHostKey(pinned)})
	if err != nil {
		return nil, err
	}
	stream, err := client.OpenShell(ctx, sshclient.ShellOptions{Columns: cols, Rows: rows})
	if err != nil {
		client.Close()
		return nil, err
	}
	t, err := terminalpane.New(terminal.Options{Conn: stream, Theme: terminal.DarkTheme(), Font: labFont}, cols, rows, wake)
	if err != nil {
		stream.Close()
	}
	return t, err
}
func pane(c *ui.Context, t *terminalpane.Terminal) {
	bg := terminal.DarkTheme().Background
	ui.Box(c).Fill().Background(bg).Clip().Children(func() {
		terminalpane.View(c, t, header, footer, side).Absolute().Fill().AutoFocus().Label("SSH pane")
		for _, edge := range []uikit.Edge{uikit.EdgeTop, uikit.EdgeBottom} {
			h := float32(header)
			if edge == uikit.EdgeBottom {
				h = footer
			}
			uikit.ScrollFade(c, edge, uikit.ScrollFadeProps{Height: h, Background: bg, Translucent: true})
		}
		cols, rows := t.Size()
		ui.Text(c, "SSH  ·  OpenSSH").Absolute().Left(side).Top(9).TextColor(ui.RGB(245, 245, 248)).PassThrough()
		ui.Text(c, fmt.Sprintf("%d × %d", cols, rows)).Absolute().Right(side).Bottom(7).TextColor(ui.RGB(245, 245, 248)).PassThrough()
	})
}
func main() {
	dir := flag.String("fixture", "", "integration fixture directory containing server.json and its pinned host.pub")
	flag.Parse()
	if *dir == "" {
		log.Fatal("-fixture is required")
	}
	mygo.App.WhenReady(func() {
		var t *terminalpane.Terminal
		var started bool
		var window *mygo.Window
		ctx, cancel := context.WithCancel(context.Background())
		content := ui.View(func(c *ui.Context) {
			if t != nil {
				pane(c, t)
				return
			}
			ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
				if started || r.W < 1 || r.H < 1 {
					return
				}
				started = true
				l := terminalpane.Measure(r.W, r.H, header, footer, side, labFont, p.Scale())
				go func() {
					term, err := connectFixture(ctx, *dir, l.Columns, l.Rows, window.Invalidate)
					if err != nil {
						if ctx.Err() == nil {
							log.Print(err)
							mygo.App.Quit()
						}
						return
					}
					window.Update(func() {
						if ctx.Err() != nil {
							term.Close()
							return
						}
						t = term
					})
				}()
			})
		})
		window = mygo.NewWindow(mygo.WindowOptions{Title: "Burrow · SSH Pane Lab", Width: 700, Height: 424, UseContentSize: true, Content: content})
		window.OnClosed(func() {
			cancel()
			if t != nil {
				t.Close()
			}
			mygo.App.Quit()
		})
		window.Focus()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
