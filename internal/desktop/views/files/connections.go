package filesview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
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

// fileConnectionGroup references a ScopeTerminal SSH transport group shared by
// an SFTP session and its transfers inside core.Conn().
type fileConnectionGroup struct {
	id       string
	endpoint profile.Endpoint
	planErr  error
}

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

type fileRuntime struct {
	ctx            context.Context
	cancel         context.CancelFunc
	client         fileclient.Client
	listing        bool
	sequence       int
	navigation     fileNavigation
	initial        string
	reveal         string
	refreshTargets map[string]struct{}
}

func (v *View) nextGroupID() string {
	v.nextGroup++
	return fmt.Sprintf("files:%d", v.nextGroup)
}

func (v *View) connEndpointSpec(groupID string, ep profile.Endpoint, temporary bool, gatewayScope, tempPassword string) svcconn.EndpointSpec {
	cloned := svccatalog.CloneEndpoint(ep)
	var route []profile.GatewayHop
	if cloned.GatewayRoute != nil {
		route = *cloned.GatewayRoute
	}
	var tempPtr *string
	if tempPassword != "" {
		pw := tempPassword
		tempPtr = &pw
	}
	return svcconn.EndpointSpec{
		ProfileID:    cloned.ID,
		GroupID:      groupID,
		Endpoint:     cloned,
		Route:        route,
		GatewayScope: gatewayScope,
		TempPassword: tempPtr,
		Temporary:    temporary,
	}
}

func (v *View) newConnectionGroup(ep profile.Endpoint) *fileConnectionGroup {
	ep = svccatalog.CloneEndpoint(ep)
	var planErr error
	if v.deps.App != nil {
		frozen, err := v.deps.App.Catalog().FreezeGatewayRoute(ep)
		if err == nil {
			ep = frozen
		}
		planErr = err
	}
	return &fileConnectionGroup{
		id:       v.nextGroupID(),
		endpoint: ep,
		planErr:  planErr,
	}
}

func (v *View) reconnectConnectionGroup(previous *fileConnectionGroup, ep profile.Endpoint) *fileConnectionGroup {
	ep = svccatalog.CloneEndpoint(ep)
	var planErr error
	if v.deps.App != nil {
		frozen, err := v.deps.App.Catalog().FreezeGatewayRoute(ep)
		if err == nil {
			ep = frozen
		}
		planErr = err
	}
	if planErr == nil && previous != nil && previous.planErr == nil && v.deps.App != nil {
		spec := v.connEndpointSpec(previous.id, ep, false, "", "")
		groupID, recErr := v.deps.App.Conn().ReconnectGroup(v.lifetimeCtx(), svcconn.ScopeTerminal, previous.id, spec)
		if recErr == nil && groupID == previous.id {
			return previous
		}
		if recErr == nil && groupID != "" {
			return &fileConnectionGroup{id: groupID, endpoint: svccatalog.CloneEndpoint(ep)}
		}
		if recErr != nil {
			return &fileConnectionGroup{id: v.nextGroupID(), endpoint: svccatalog.CloneEndpoint(ep), planErr: recErr}
		}
	}
	return &fileConnectionGroup{id: v.nextGroupID(), endpoint: svccatalog.CloneEndpoint(ep), planErr: planErr}
}

func (v *View) newFileSession(hostID string, ep profile.Endpoint, temporary bool, connection *fileConnectionGroup, tempPassword string) *fileSession {
	var gatewayErr error
	ep = svccatalog.CloneEndpoint(ep)
	if ep.Files == nil {
		ep.Files = &profile.FileOptions{Encoding: "UTF-8"}
	}
	v.nextSession++
	if connection == nil && !isFTPProtocol(ep.Protocol) {
		connection = v.newConnectionGroup(ep)
	}
	if connection != nil && connection.planErr == nil {
		ep.GatewayRoute = connection.endpoint.GatewayRoute
	} else if isFTPProtocol(ep.Protocol) && ep.GatewayRoute == nil && v.deps.App != nil {
		frozen, err := v.deps.App.Catalog().FreezeGatewayRoute(ep)
		if err == nil {
			ep = frozen
		}
		gatewayErr = err
	}
	session := &fileSession{
		id:           v.nextSession,
		restoreID:    svccatalog.NewID(),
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

func (v *View) latestEndpoint(current profile.Endpoint, temporary bool) (profile.Endpoint, string) {
	if temporary || v.deps.App == nil {
		return svccatalog.CloneEndpoint(current), ""
	}
	ep, id, _ := v.deps.App.Catalog().LatestEndpoint(current, temporary)
	if id == "" {
		return svccatalog.CloneEndpoint(current), ""
	}
	return ep, id
}

// Each browser gets its own FTP control connection or SFTP subsystem via
// App.Conn().OpenFiles (ScopeTerminal).
func (v *View) openFileClient(ctx context.Context, session *fileSession, complete func(fileclient.Client, error)) {
	if !v.businessReady() || v.deps.App == nil {
		complete(nil, errAppUnavailable)
		return
	}
	if session.gatewayErr != nil {
		complete(nil, session.gatewayErr)
		return
	}
	ep := svccatalog.CloneEndpoint(session.endpoint)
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
		captured, err := v.deps.App.Catalog().CaptureGatewayRoute(ep)
		if err != nil {
			complete(nil, err)
			return
		}
		route = captured
	}
	if groupID == "" && isFTPProtocol(ep.Protocol) {
		groupID = session.restoreID
	}
	spec := v.connEndpointSpec(groupID, ep, session.temporary, session.gatewayScope, session.tempPassword)
	spec.Route = route
	v.goWorker(func() {
		client, err := v.deps.App.Conn().OpenFiles(ctx, svcconn.ScopeTerminal, spec)
		v.runOnUI(func() {
			if ctx.Err() != nil {
				if client != nil {
					v.goWorker(func() { _ = client.Close() })
				}
				complete(nil, ctx.Err())
				return
			}
			complete(client, err)
			v.markDirty()
		})
	})
}

func (v *View) reconnectSession(session *fileSession) {
	v.startSession(session, true)
}

func (v *View) startSession(session *fileSession, refresh bool) {
	v.disconnectSession(session)
	if refresh {
		session.gatewayErr = nil
		var previousFiles profile.FileOptions
		if session.endpoint.Files != nil {
			previousFiles = *session.endpoint.Files
		}
		ep, id := v.latestEndpoint(session.endpoint, session.temporary)
		if ep.Files == nil {
			ep.Files = &profile.FileOptions{Encoding: "UTF-8"}
		}
		session.endpoint, session.hostID = ep, id
		v.refreshSessionInitialDirs(session, previousFiles)
		if isFTPProtocol(ep.Protocol) {
			session.connection = nil
			if v.deps.App != nil {
				frozen, err := v.deps.App.Catalog().FreezeGatewayRoute(ep)
				if err == nil {
					session.endpoint = frozen
				}
				session.gatewayErr = err
			}
		} else {
			session.connection = v.reconnectConnectionGroup(session.connection, ep)
			if session.connection.planErr == nil {
				session.endpoint.GatewayRoute = session.connection.endpoint.GatewayRoute
			}
		}
	}
	v.ensureLocalFiles(session)
	ctx, cancel := context.WithCancel(v.lifetimeCtx())
	run := &fileRuntime{ctx: ctx, cancel: cancel, navigation: fileNavigation{historyIndex: -1}}
	session.runtime, session.state, session.errorText = run, connConnecting, locales.Text{}
	session.remote.loading, session.remote.errorText = true, locales.Text{}
	v.openFileClient(ctx, session, func(client fileclient.Client, err error) {
		if session.runtime != run || ctx.Err() != nil {
			if client != nil {
				v.goWorker(func() { _ = client.Close() })
			}
			return
		}
		if err != nil {
			cancel()
			session.state, session.errorText = connFailed, locales.ErrorText(err)
			if errors.Is(err, svcconn.ErrCanceled) || errors.Is(err, context.Canceled) {
				session.state, session.errorText = connDisconnected, locales.Text{}
			}
			session.remote.loading = false
			return
		}
		run.client = client
		v.goWorker(func() {
			initial, err := client.InitialPath(ctx)
			v.runOnUI(func() {
				if session.runtime != run || ctx.Err() != nil {
					return
				}
				if err != nil {
					cancel()
					session.state, session.errorText = connFailed, locales.ErrorText(err)
					session.remote.loading = false
					v.markDirty()
					return
				}
				run.initial = initial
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
			})
		})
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
	client := fileclient.NewLocal()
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
	cleanPath := filepath.Clean(navigation.path)
	if pane.remote {
		cleanPath = path.Clean(navigation.path)
	}
	if reveal != "" && svctransfer.Dir(pane.remote, reveal) == cleanPath {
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
			if navigation.link != nil && errors.Is(err, fileclient.ErrNotDirectory) {
				v.setDialog(&fileActionDialog{session: session, pane: pane, kind: "preview", preview: *navigation.link})
				v.markDirty()
				return
			}
			if err != nil {
				pane.errorText = locales.ErrorText(err)
				v.showToast(host.Toast{
					ID:         "directory-error",
					Tone:       uikit.ToneDanger,
					TitleText:  locales.Key("messageUnableToReadDirectory"),
					DetailText: locales.ErrorText(err),
				})
				v.markDirty()
				return
			}
			files := make([]fileEntry, 0, len(entries))
			for _, entry := range entries {
				name := path.Join(location, entry.Name)
				if !pane.remote {
					name = filepath.Join(location, entry.Name)
				}
				files = append(files, fileEntry{
					name:        entry.Name,
					path:        name,
					size:        entry.Size,
					dir:         entry.Directory,
					symlink:     entry.Symlink,
					modified:    entry.Modified,
					permissions: entry.Permissions,
					owner:       entry.Owner,
				})
			}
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
				pane.scroll.Y = 0
				v.notifyWorkspaceChanged()
			}
			if run.reveal != "" && svctransfer.Dir(pane.remote, run.reveal) == location {
				pane.reveal = run.reveal
				pane.table.Select(pane.reveal)
				run.reveal = ""
			}
			if !pane.remote {
				if key := v.fileSiteKey(session); key != "" {
					v.localPaths[key] = location
				}
				if err := v.writeFilePreferences(); err != nil {
					pane.errorText = locales.Concat(locales.Key("messageSaveDirectoryHistory"), locales.ErrorText(err))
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
