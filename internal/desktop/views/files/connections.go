package filesview

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

type connState int

const (
	connDisconnected connState = iota
	connConnected
	connConnecting
	connFailed
)

func connectionIndicatorState(state connState) uikit.ConnState {
	return [...]uikit.ConnState{
		connDisconnected: uikit.ConnDisconnected,
		connConnected:    uikit.ConnConnected,
		connConnecting:   uikit.ConnConnecting,
		connFailed:       uikit.ConnError,
	}[state]
}

type fileConnectionGroup = app.FileGroup

type fileSession struct {
	endpoint       profile.Endpoint
	temporary      bool
	tempPassword   string
	connection     *fileConnectionGroup
	gatewayErr     error
	gatewayScope   string
	runtime        *fileRuntime
	localRuntime   *fileRuntime
	id             int
	restoreID      string
	transferScroll ui.ScrollState
	hostID         string
	state          connState
	errorText      locales.Text
	connectedAt    time.Time
	local          *filePaneState
	remote         *filePaneState
}

type fileNavigation struct {
	path         string
	historyIndex int        // -1 appends a directory only after it was read successfully.
	link         *fileEntry // Only an explicit Open may resolve a directory link.
}

type fileBrowser interface {
	List(context.Context, string, bool) (string, []app.FileItem, error)
	Apply(context.Context, app.FileAction) (string, error)
}

type fileRuntime struct {
	ctx            context.Context
	cancel         context.CancelFunc
	client         fileBrowser
	listing        bool
	sequence       int
	navigation     fileNavigation
	reveal         string
	refreshTargets map[string]struct{}
}

func (v *View) newConnectionGroup(ep profile.Endpoint) *fileConnectionGroup {
	if v.deps.App == nil {
		return &fileConnectionGroup{ID: profile.NewID(), Endpoint: profile.CloneEndpoint(ep)}
	}
	return v.deps.App.NewFileGroup(ep)
}

func (v *View) newFileSession(hostID string, ep profile.Endpoint, temporary bool, connection *fileConnectionGroup, tempPassword string) *fileSession {
	var gatewayErr error
	v.nextSession++
	if v.deps.App != nil {
		ep, connection, gatewayErr = v.deps.App.PrepareFiles(ep, connection)
	} else {
		ep = app.FileEndpoint(ep)
		if connection == nil && !app.IsFTP(ep.Protocol) {
			connection = v.newConnectionGroup(ep)
		}
	}
	session := &fileSession{
		id:           v.nextSession,
		restoreID:    profile.NewID(),
		hostID:       hostID,
		endpoint:     ep,
		temporary:    temporary,
		tempPassword: tempPassword,
		connection:   connection,
		gatewayErr:   gatewayErr,
		local:        newFilePane(false),
		remote:       newFilePane(true),
	}
	v.restoreSessionInitialDirs(session)
	return session
}

func (v *View) fileSiteKey(session *fileSession) string {
	if session == nil || session.temporary {
		return ""
	}
	return session.endpoint.ID
}

func (v *View) restoreSessionInitialDirs(session *fileSession) {
	// New tabs use configured directories; workspace restoration reapplies saved paths separately.
	local := v.preferences().DefaultLocalDir
	if options := session.endpoint.Files; options != nil {
		if options.LocalDir != "" {
			local = options.LocalDir
		}
		if options.RemoteDir != "" {
			session.remote.path = options.RemoteDir
			session.remote.history = []string{options.RemoteDir}
			session.remote.historyIndex = 0
		}
	}
	if local != "" {
		session.local.path = local
		session.local.history = []string{local}
		session.local.historyIndex = 0
	}
}

func (v *View) refreshSessionInitialDirs(session *fileSession, previous profile.FileOptions) {
	options := session.endpoint.Files
	if options == nil {
		return
	}
	reset := func(pane *filePaneState, location string) {
		pane.path, pane.history, pane.historyIndex = location, nil, -1
		pane.directories = map[string][]fileEntry{}
		pane.query, pane.errorText, pane.reveal, pane.hoverFolder = "", locales.Text{}, "", ""
		pane.table.Clear()
		pane.table.List.ScrollTo(0, 0)
		pane.scroll = ui.ScrollState{Handle: pane.scroll.Handle}
	}
	if options.RemoteDir != previous.RemoteDir {
		reset(session.remote, options.RemoteDir)
	}
	if options.LocalDir != previous.LocalDir {
		// Cancel an outstanding listing before the old runtime can publish its path.
		v.closeLocalFiles(session)
		location := options.LocalDir
		if location == "" {
			location = v.preferences().DefaultLocalDir
		}
		if location == "" {
			location = "~"
		}
		reset(session.local, location)
		if key := v.fileSiteKey(session); key != "" {
			v.localPaths[key] = location
		}
	}
}

func (v *View) openFileClient(ctx context.Context, session *fileSession, complete func(*app.FileBrowser, error)) {
	if !v.businessReady() || v.deps.App == nil {
		complete(nil, errAppUnavailable)
		return
	}
	if session.gatewayErr != nil {
		complete(nil, session.gatewayErr)
		return
	}
	spec, password := v.transferSessionSpec(session), session.tempPassword
	v.goWorker(func() {
		client, err := v.deps.App.OpenFiles(ctx, spec, password)
		if ctx.Err() != nil {
			if client != nil {
				_ = client.Close()
			}
			return
		}
		v.runOnUI(func() { complete(client, err); v.markDirty() })
	})
}

func (v *View) reconnectSession(session *fileSession) {
	v.startSession(session, true)
}

func (v *View) startSession(session *fileSession, refresh bool) {
	v.disconnectSession(session)
	if refresh && v.deps.App != nil {
		var previous profile.FileOptions
		if session.endpoint.Files != nil {
			previous = *session.endpoint.Files
		}
		session.endpoint, session.hostID, session.connection, session.gatewayErr = v.deps.App.ReconnectFiles(v.lifetimeCtx(), session.endpoint, session.temporary, session.connection)
		v.refreshSessionInitialDirs(session, previous)
	}
	v.ensureLocalFiles(session)
	ctx, cancel := context.WithCancel(v.lifetimeCtx())
	run := &fileRuntime{ctx: ctx, cancel: cancel, navigation: fileNavigation{historyIndex: -1}}
	session.runtime, session.state, session.errorText = run, connConnecting, locales.Text{}
	session.remote.loading, session.remote.errorText = true, locales.Text{}
	v.openFileClient(ctx, session, func(client *app.FileBrowser, err error) {
		if session.runtime != run || ctx.Err() != nil {
			if client != nil {
				v.goWorker(func() { _ = client.Close() })
			}
			return
		}
		if err != nil {
			cancel()
			session.state, session.errorText = connFailed, locales.ErrorText(err)
			if errors.Is(err, app.ErrCanceled) || errors.Is(err, context.Canceled) {
				session.state, session.errorText = connDisconnected, locales.Text{}
			}
			session.remote.loading = false
			return
		}
		run.client = client
		initial := client.InitialPath()
		session.state, session.errorText, session.connectedAt = connConnected, locales.Text{}, time.Now()
		navigation := run.navigation
		if navigation.path == "" {
			navigation = fileNavigation{path: session.remote.path, historyIndex: session.remote.historyIndex}
		}
		if navigation.path == "" {
			navigation = fileNavigation{path: initial, historyIndex: -1}
		}
		v.queueDirectory(session, session.remote, navigation)
		v.markDirty()
		v.goWorker(func() {
			select {
			case <-ctx.Done():
				return
			case <-client.Done():
			}
			v.runOnUI(func() {
				if session.runtime != run || ctx.Err() != nil {
					return
				}
				publish := func() {
					if session.runtime == run && ctx.Err() == nil {
						session.state, session.errorText, session.remote.loading = connFailed, locales.Key("messageFileConnectionClosed"), false
						v.markDirty()
					}
				}
				if drag := v.drag; drag != nil && drag.session == session {
					drag.publishDisconnect = publish
					return
				}
				publish()
			})
		})
	})
}

func (v *View) ensureLocalFiles(session *fileSession) {
	if session.localRuntime != nil {
		return
	}
	v.ensureLocalFilesIfNeeded(session)
	v.queueDirectory(session, session.local, fileNavigation{path: session.local.path, historyIndex: session.local.historyIndex})
}

// No recursive call to queueDirectory: it owns the first request as well.
func (v *View) ensureLocalFilesIfNeeded(session *fileSession) {
	if session.localRuntime != nil {
		return
	}
	ctx, cancel := context.WithCancel(v.lifetimeCtx())
	client := app.LocalFiles()
	session.localRuntime = &fileRuntime{ctx: ctx, cancel: cancel, client: client}
	v.goWorker(func() {
		<-ctx.Done()
		_ = client.Close()
	})
}

func (v *View) closeLocalFiles(session *fileSession) {
	if run := session.localRuntime; run != nil {
		session.localRuntime = nil
		run.cancel()
	}
}

func (v *View) disconnectSession(session *fileSession) {
	if run := session.runtime; run != nil {
		session.runtime = nil
		run.cancel()
	}
	session.state, session.errorText, session.remote.loading = connDisconnected, locales.Text{}, false
}

func (v *View) refreshPane(session *fileSession, pane *filePaneState) {
	v.queueDirectory(session, pane, fileNavigation{path: pane.path, historyIndex: pane.historyIndex})
}

func (v *View) queueDirectory(session *fileSession, pane *filePaneState, navigation fileNavigation) {
	if !pane.remote {
		v.ensureLocalFilesIfNeeded(session)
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
	run.refreshTargets = nil
	reveal := pane.reveal
	if reveal == "" {
		reveal = run.reveal
	}
	cleanPath := navigation.path
	if pane.remote {
		cleanPath = path.Clean(navigation.path)
	} else if navigation.path != app.LocalDrivesPath {
		cleanPath = filepath.Clean(navigation.path)
	}
	if reveal != "" && app.FileParent(pane.remote, reveal) == cleanPath {
		run.reveal = reveal
	} else {
		run.reveal = ""
	}
	pane.reveal = ""
	pane.loading, pane.errorText = true, locales.Text{}
	if run.client != nil && (!pane.remote || session.state == connConnected) && !run.listing {
		v.readDirectory(session, pane, run)
	}
}

func (v *View) readDirectory(session *fileSession, pane *filePaneState, run *fileRuntime) {
	run.listing = true
	sequence, navigation := run.sequence, run.navigation
	v.goWorker(func() {
		location, entries, err := run.client.List(run.ctx, navigation.path, navigation.link != nil)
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
				v.readDirectory(session, pane, run)
				return
			}
			_, refresh := run.refreshTargets[location]
			run.refreshTargets = nil
			if err == nil && refresh {
				v.readDirectory(session, pane, run)
				return
			}
			pane.loading = false
			if navigation.link != nil && errors.Is(err, app.ErrNotDirectory) {
				if v.currentSession() != session || !v.isFilesSectionActive() || v.modalOpen() {
					return
				}
				v.setDialog(&fileActionDialog{session: session, pane: pane, kind: "preview", preview: *navigation.link})
				v.markDirty()
				return
			}
			if err != nil {
				if len(pane.directories[pane.path]) == 0 {
					pane.errorText = locales.ErrorText(err)
				}
				v.showToast(host.Toast{
					ID:         "directory-error",
					Tone:       uikit.ToneDanger,
					TitleText:  locales.Key("messageUnableToReadDirectory"),
					DetailText: locales.ErrorText(err),
				})
				v.markDirty()
				return
			}
			files := fileRows(entries)
			changed := pane.path != location
			if len(pane.history) == 0 {
				pane.history, pane.historyIndex = []string{location}, 0
			} else if navigation.historyIndex >= 0 && navigation.historyIndex < len(pane.history) {
				pane.historyIndex = navigation.historyIndex
				pane.history[pane.historyIndex] = location
			} else if changed {
				pane.history = append(pane.history[:pane.historyIndex+1], location)
				pane.historyIndex = len(pane.history) - 1
			}
			pane.path, pane.directories, pane.errorText = location, map[string][]fileEntry{location: files}, locales.Text{}
			if changed {
				pane.query = ""
				pane.table.Clear()
				pane.table.List.ScrollTo(0, 0)
				pane.scroll.X, pane.scroll.Y = 0, 0
				v.notifyWorkspaceChanged()
			}
			if target := run.reveal; target != "" {
				run.reveal = ""
				pane.revealEntry(target, v.hideDotfiles)
			}
			if !pane.remote && location != app.LocalDrivesPath {
				if key := v.fileSiteKey(session); key != "" {
					v.localPaths[key] = location
				}
				if err := v.writeFilePreferences(); err != nil {
					v.showToast(host.Toast{
						ID:         "file-directory-history-error",
						Tone:       uikit.ToneDanger,
						TitleText:  locales.Key("messageUnableToSaveFileTransferPreferences2"),
						DetailText: locales.Concat(locales.Key("messageSaveDirectoryHistory"), locales.ErrorText(err)),
					})
				}
			}
			v.markDirty()
		}
		v.runOnUI(func() {
			current := session.localRuntime
			if pane.remote {
				current = session.runtime
			}
			if current != run || run.ctx.Err() != nil {
				return
			}
			if drag := v.drag; drag != nil && drag.session == session && drag.remote == pane.remote {
				// Keep the pressed row mounted until the SDK receives release.
				// The listing guard also holds later navigation requests here.
				drag.publishDirectory = publish
				return
			}
			publish()
		})
	})
}
