package desktop

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	"github.com/zeroy1024/Burrow/internal/service/transfer"
)

type fileNavigation struct {
	path         string
	historyIndex int        // -1 appends a directory only after it was read successfully.
	link         *fileEntry // Only an explicit Open may resolve a directory link.
}

type fileRuntime struct {
	ctx        context.Context
	cancel     context.CancelFunc
	client     fileclient.Client
	listing    bool
	sequence   int
	navigation fileNavigation
	initial    string
	reveal     string
}

// Each browser gets its own FTP control connection or SFTP subsystem via
// core.Conn().OpenFiles (ScopeTerminal).
func (a *app) openFileClient(ctx context.Context, session *fileSession, complete func(fileclient.Client, error)) {
	if !a.businessReady() || a.core == nil {
		complete(nil, errAppUnavailable)
		return
	}
	if session.gatewayErr != nil {
		complete(nil, session.gatewayErr)
		return
	}
	h := cloneHostEndpoint(session.endpoint)
	ep := endpointFromHost(h)
	groupID := ""
	if session.connection != nil {
		if session.connection.planErr != nil {
			complete(nil, session.connection.planErr)
			return
		}
		groupID = session.connection.id
	}
	var route []profile.GatewayHop
	if ep.GatewayRoute != nil {
		route = *ep.GatewayRoute
	} else {
		captured, err := a.catalogSvc().CaptureGatewayRoute(ep)
		if err != nil {
			complete(nil, err)
			return
		}
		route = captured
	}
	spec := svcconn.EndpointSpec{
		ProfileID:    ep.ID,
		GroupID:      groupID,
		Endpoint:     ep,
		Route:        route,
		GatewayScope: session.gatewayScope,
		Temporary:    session.temporary,
	}
	a.sshWorkers.Go(func() {
		client, err := a.core.Conn().OpenFiles(ctx, svcconn.ScopeTerminal, spec)
		a.dispatchUI(func() {
			if ctx.Err() != nil {
				if client != nil {
					a.sshWorkers.Go(func() { client.Close() })
				}
				complete(nil, ctx.Err())
				return
			}
			complete(client, err)
		})
	})
}

func (a *app) reconnectFileSession(session *fileSession) { a.startFileSession(session, true) }

func (a *app) startFileSession(session *fileSession, refresh bool) {
	a.disconnectFileSession(session)
	if refresh {
		session.gatewayErr = nil
		previousFiles := *session.config.Files
		endpoint, id, _ := a.latestSessionEndpoint(session.endpoint, session.temporary)
		session.endpoint, session.config, session.host = endpoint, endpoint.session, id
		a.refreshFileInitialDirectories(session, previousFiles)
		if endpoint.protocol == "ftp" {
			session.connection = nil
			frozen, err := a.catalogSvc().FreezeGatewayRoute(endpointFromHost(endpoint))
			if err == nil {
				session.endpoint = hostFromEndpoint(frozen)
			}
			session.gatewayErr = err
			session.config = session.endpoint.session
		} else {
			session.connection = a.reconnectSSHGroup(session.connection, endpoint)
			if session.connection.planErr == nil {
				session.endpoint.session.GatewayRoute = session.connection.endpoint.session.GatewayRoute
				session.config = session.endpoint.session
			}
		}
	}
	a.ensureLocalFiles(session)
	ctx, cancel := context.WithCancel(a.appCtx())
	run := &fileRuntime{ctx: ctx, cancel: cancel, navigation: fileNavigation{historyIndex: -1}}
	session.runtime, session.state, session.errorText = run, connecting, locales.Text{}
	session.remote.loading, session.remote.errorText = true, locales.Text{}
	a.openFileClient(ctx, session, func(client fileclient.Client, err error) {
		if session.runtime != run || ctx.Err() != nil {
			if client != nil {
				a.sshWorkers.Go(func() { client.Close() })
			}
			return
		}
		if err != nil {
			cancel()
			session.state, session.errorText = connectionFailed, locales.ErrorText(err)
			if errors.Is(err, svcconn.ErrCanceled) || errors.Is(err, context.Canceled) {
				session.state, session.errorText = disconnected, locales.Text{}
			}
			session.remote.loading = false
			return
		}
		run.client = client
		a.sshWorkers.Go(func() {
			initial, err := client.InitialPath(ctx)
			a.window.Update(func() {
				if session.runtime != run || ctx.Err() != nil {
					return
				}
				if err != nil {
					cancel()
					session.state, session.errorText = connectionFailed, locales.ErrorText(err)
					session.remote.loading = false
					return
				}
				run.initial = initial
				session.state, session.errorText, session.connectedAt = connected, locales.Text{}, time.Now()
				navigation := run.navigation
				if navigation.path == "" {
					navigation = fileNavigation{path: session.remote.path, historyIndex: session.remote.historyIndex}
				}
				if navigation.path == "" {
					navigation = fileNavigation{path: initial, historyIndex: -1}
				}
				a.queueFileDirectory(session, session.remote, navigation)
			})
		})
		a.sshWorkers.Go(func() {
			select {
			case <-ctx.Done():
				return
			case <-client.Done():
			}
			a.window.Update(func() {
				if session.runtime != run || ctx.Err() != nil {
					return
				}
				publish := func() {
					if session.runtime == run && ctx.Err() == nil {
						session.state, session.errorText, session.remote.loading = connectionFailed, locales.Key("messageFileConnectionClosed"), false
					}
				}
				if drag := a.files.drag; drag != nil && drag.session == session {
					drag.publishDisconnect = publish
					return
				}
				publish()
			})
		})
	})
}

func (a *app) ensureLocalFiles(session *fileSession) {
	if session.localRuntime != nil {
		return
	}
	a.ensureLocalFilesIfNeeded(session)
	a.queueFileDirectory(session, session.local, fileNavigation{path: session.local.path, historyIndex: session.local.historyIndex})
}

func (a *app) closeLocalFiles(session *fileSession) {
	if run := session.localRuntime; run != nil {
		session.localRuntime = nil
		run.cancel()
	}
}

func (a *app) disconnectFileSession(session *fileSession) {
	if run := session.runtime; run != nil {
		session.runtime = nil
		run.cancel()
	}
	session.state, session.errorText, session.remote.loading = disconnected, locales.Text{}, false
}

func (a *app) refreshFilePane(session *fileSession, pane *filePaneState) {
	a.queueFileDirectory(session, pane, fileNavigation{path: pane.path, historyIndex: pane.historyIndex})
}

func (a *app) queueFileDirectory(session *fileSession, pane *filePaneState, navigation fileNavigation) {
	if !pane.remote {
		a.ensureLocalFilesIfNeeded(session)
	}
	run := session.localRuntime
	if pane.remote {
		run = session.runtime
	}
	if run == nil {
		pane.errorText = locales.Key("messageFileSessionIsNotConnected")
		return
	}
	run.sequence++
	run.navigation = navigation
	reveal := pane.reveal
	if reveal == "" {
		reveal = run.reveal
	}
	cleanPath := filepath.Clean(navigation.path)
	if pane.remote {
		cleanPath = path.Clean(navigation.path)
	}
	if reveal != "" && transfer.Dir(pane.remote, reveal) == cleanPath {
		run.reveal = reveal
	} else {
		run.reveal = ""
	}
	pane.reveal = ""
	pane.loading, pane.errorText = true, locales.Text{}
	if run.client != nil && (!pane.remote || session.state == connected) && !run.listing {
		a.readFileDirectory(session, pane, run)
	}
}

// No recursive call to queueFileDirectory: it owns the first request as well.
func (a *app) ensureLocalFilesIfNeeded(session *fileSession) {
	if session.localRuntime != nil {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	client := fileclient.NewLocal()
	session.localRuntime = &fileRuntime{ctx: ctx, cancel: cancel, client: client}
	a.sshWorkers.Go(func() { <-ctx.Done(); client.Close() })
}

func (a *app) readFileDirectory(session *fileSession, pane *filePaneState, run *fileRuntime) {
	run.listing = true
	sequence, navigation := run.sequence, run.navigation
	a.sshWorkers.Go(func() {
		location := navigation.path
		var err error
		if pane.remote {
			location = remoteFileLocation(run.initial, location)
		} else {
			location, err = localFileLocation(location)
		}
		var entries []fileclient.Entry
		if err == nil && navigation.link != nil {
			resolver, ok := run.client.(fileclient.DirectoryResolver)
			if !ok {
				err = locales.Err("messageThisFileConnectionCannotResolveDirectoryLinks")
			} else {
				location, err = resolver.ResolveDirectory(run.ctx, location)
			}
		}
		if err == nil {
			entries, err = run.client.ReadDir(run.ctx, location)
		}
		publish := func() {
			current := session.localRuntime
			if pane.remote {
				current = session.runtime
			}
			if current != run || run.ctx.Err() != nil {
				return
			}
			run.listing = false
			if sequence != run.sequence {
				a.readFileDirectory(session, pane, run)
				return
			}
			pane.loading = false
			if navigation.link != nil && errors.Is(err, fileclient.ErrNotDirectory) {
				a.files.dialog = &fileActionDialog{session: session, pane: pane, kind: "preview", preview: *navigation.link}
				return
			}
			if err != nil {
				pane.errorText = locales.ErrorText(err)
				a.files.notice = &uikit.ToastProps{ID: "directory-error", Tone: uikit.ToneDanger, Title: locales.Key("messageUnableToReadDirectory"), Detail: locales.ErrorText(
					err,
				)}
				return
			}
			files := make([]fileEntry, 0, len(entries))
			for _, entry := range entries {
				name := path.Join(location, entry.Name)
				if !pane.remote {
					name = filepath.Join(location, entry.Name)
				}
				files = append(files, fileEntry{name: entry.Name, path: name, size: entry.Size, dir: entry.Directory, symlink: entry.Symlink, modified: entry.Modified, permissions: entry.Permissions, owner: entry.Owner})
			}
			changed := pane.path != location
			if len(pane.history) == 0 {
				pane.history, pane.historyIndex = []string{location}, 0
			} else if navigation.historyIndex >= 0 && navigation.historyIndex < len(pane.history) {
				pane.historyIndex = navigation.historyIndex
				pane.history[pane.historyIndex] = location
			} else if changed || len(pane.history) == 0 {
				pane.history = append(pane.history[:pane.historyIndex+1], location)
				pane.historyIndex = len(pane.history) - 1
			}
			pane.path, pane.directories, pane.errorText = location, map[string][]fileEntry{location: files}, locales.Text{}
			if changed {
				pane.query = ""
				pane.table.Clear()
				pane.table.List.ScrollTo(0, 0)
				pane.scroll.Y = 0
			}
			if run.reveal != "" && transfer.Dir(pane.remote, run.reveal) == location {
				pane.reveal = run.reveal
				pane.table.Select(pane.reveal)
				run.reveal = ""
			}
			if !pane.remote {
				if key := a.fileSiteKey(session); key != "" {
					a.files.localPaths[key] = location
				}
				if err := a.writeFilePreferences(); err != nil {
					pane.errorText = locales.Concat(locales.Key("messageSaveDirectoryHistory"), locales.ErrorText(err))
				}
			}
		}
		a.window.Update(func() {
			current := session.localRuntime
			if pane.remote {
				current = session.runtime
			}
			if current != run || run.ctx.Err() != nil {
				return
			}
			if drag := a.files.drag; drag != nil && drag.session == session && drag.remote == pane.remote {
				// Keep the pressed row mounted until the SDK receives release.
				// The listing guard also holds later navigation requests here.
				drag.publishDirectory = publish
				return
			}
			publish()
		})
	})
}

func remoteFileLocation(initial, location string) string {
	if location == "" || location == "~" {
		return path.Clean(initial)
	}
	if strings.HasPrefix(location, "~/") {
		return path.Join(initial, location[2:])
	}
	if !path.IsAbs(location) {
		return path.Join(initial, location)
	}
	return path.Clean(location)
}

func localFileLocation(location string) (string, error) {
	if location == "~" || strings.HasPrefix(location, "~/") || strings.HasPrefix(location, "~"+string(filepath.Separator)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		rest := strings.TrimPrefix(location, "~")
		rest = strings.TrimPrefix(rest, "/")
		rest = strings.TrimPrefix(rest, string(filepath.Separator))
		location = filepath.Join(home, rest)
	}
	if location == "" {
		return "", locales.Errf("messageDirectoryCannotBeEmpty")
	}
	return filepath.Abs(location)
}
