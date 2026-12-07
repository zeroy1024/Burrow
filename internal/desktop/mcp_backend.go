package desktop

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/fileclient"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/localfs"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
	"github.com/zeroy1024/Burrow/internal/profile"
	sshsession "github.com/zeroy1024/Burrow/internal/session"
	"github.com/zeroy1024/Burrow/internal/sshclient"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/transfer"
	"github.com/zeroy1024/Burrow/internal/wggateway"
)

type mcpDesktop struct {
	a           *app
	service     *mcpserver.Service
	sessions    map[string]*fileSession // Window-thread owned, independent of terminal groups.
	refreshing  bool
	refreshDue  bool
	busy        bool
	keys        []store.MCPKey
	policies    []store.MCPPolicy
	connections []mcpserver.Connection
}

func mcpOnUI[T any](ctx context.Context, b *mcpDesktop, fn func() (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}
	ready := make(chan result, 1)
	b.a.window.Update(func() {
		if err := ctx.Err(); err != nil {
			ready <- result{err: err}
			return
		}
		v, err := fn()
		ready <- result{v, err}
	})
	select {
	case r := <-ready:
		return r.value, r.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	case <-b.a.ctx.Done():
		var zero T
		return zero, b.a.ctx.Err()
	}
}

func (b *mcpDesktop) Available(ctx context.Context) error {
	_, err := mcpOnUI(ctx, b, func() (bool, error) {
		if !b.a.businessReady() {
			return false, errAppUnavailable
		}
		return true, nil
	})
	return err
}

func (b *mcpDesktop) Connections(ctx context.Context) ([]mcpserver.Connection, error) {
	return mcpOnUI(ctx, b, func() ([]mcpserver.Connection, error) {
		if !b.a.businessReady() {
			return nil, errAppUnavailable
		}
		return b.captureConnections()
	})
}

func (b *mcpDesktop) captureConnections() ([]mcpserver.Connection, error) {
	if !b.a.businessReady() && b.a.security.initialized {
		return nil, errAppUnavailable
	}
	connections := make([]mcpserver.Connection, 0, len(b.a.hosts))
	seen := make(map[string]struct{}, len(b.a.hosts))
	for _, h := range b.a.hosts {
		id := hostID(h.session.ID)
		h = cloneHostEndpoint(h)
		protocol := h.protocol
		if protocol == "" {
			protocol = "ssh"
		}
		type identity struct {
			Protocol, Host, User, Auth, KeyID, Revision, KeyFingerprint string
			Port                                                        int
			Files                                                       *fileOptions
			SOCKS                                                       *socksGateway     `json:",omitempty"`
			WireGuard                                                   *wggateway.Config `json:",omitempty"`
		}
		makeIdentity := func(endpoint host) identity {
			var options *fileOptions
			if endpoint.session.Files != nil {
				cp := *endpoint.session.Files
				cp.LocalDir, cp.RemoteDir = "", ""
				options = &cp
			}
			fingerprint := ""
			for _, key := range b.a.keys {
				if key.ID == endpoint.session.KeyID {
					fingerprint = key.Fingerprint
				}
			}
			return identity{Protocol: endpoint.protocol, Host: endpoint.address, User: endpoint.user,
				Auth: endpoint.session.Auth, KeyID: endpoint.session.KeyID, Revision: endpoint.session.PasswordRevision,
				Port: endpoint.port, Files: options, KeyFingerprint: fingerprint}
		}
		plan, err := b.a.captureSSHPlan(h)
		if err != nil {
			return nil, err
		}
		chain := make([]identity, 0, len(plan.route)+1)
		sshIndex := 0
		for _, hop := range plan.route {
			switch {
			case hop.WG != nil:
				chain = append(chain, identity{WireGuard: hop.WG})
			case hop.Kind == "socks5":
				chain = append(chain, identity{SOCKS: hop.SOCKS})
			default:
				chain = append(chain, makeIdentity(plan.steps[sshIndex].endpoint))
				sshIndex++
			}
		}
		chain = append(chain, makeIdentity(h))
		data, err := json.Marshal(chain)
		if err != nil {
			return nil, err
		}
		digest := store.EndpointID(data)
		sessionKey := h.session.ID + ":" + digest
		seen[sessionKey] = struct{}{}
		session := b.sessions[sessionKey]
		if session == nil || !profile.SameRoute(session.endpoint.session.GatewayRoute, &plan.route) {
			route := plan.route
			h.session.GatewayRoute = &route
			fileEndpoint := h
			if protocol == "ssh" {
				fileEndpoint.protocol = "sftp"
			}
			session = b.a.newFileSession(id, fileEndpoint, false, nil)
			session.gatewayScope = "mcp:" + session.restoreID
			b.observeGroup(session.connection)
			b.sessions[sessionKey] = session
		}
		session.host = id
		if protocol == "ftp" && h.session.Files != nil && h.session.Files.FTPTLS != "" && h.session.Files.FTPTLS != "none" {
			protocol = "ftps"
		}
		// Leave CaseSensitive nil: remote filesystem case sensitivity is not probed,
		// so mcpserver keeps its conservative OS-based matching default.
		conn := mcpserver.Connection{
			ID: h.session.ID, Name: h.name, Protocol: protocol,
			Host: h.address, Port: h.port, User: h.user, Identity: digest, Runtime: session,
			CanonicalPaths: mcpCanonicalPaths(protocol),
		}
		if protocol == "ssh" {
			platform := b.a.knownPlatform(h)
			conn.OS = string(platform)
			if facts := b.a.savedHostFacts(h); facts != nil && facts.Platform == platform {
				conn.OSName, conn.Arch, conn.Shell = facts.OSName, facts.Arch, facts.Shell
			}
		}
		connections = append(connections, conn)
	}
	maps.DeleteFunc(b.sessions, func(k string, _ *fileSession) bool { _, ok := seen[k]; return !ok })
	b.groupConnections(connections)
	return connections, nil
}

func mcpCanonicalPaths(protocol string) *bool {
	switch protocol {
	case "ssh", "sftp":
		v := true
		return &v
	case "ftp", "ftps":
		v := false
		return &v
	default:
		return nil
	}
}

func (b *mcpDesktop) OpenFiles(ctx context.Context, c mcpserver.Connection) (fileclient.Client, error) {
	ready := make(chan transferClientResult, 1)
	_, err := mcpOnUI(ctx, b, func() (bool, error) {
		if !b.a.businessReady() {
			return false, errAppUnavailable
		}
		b.a.openFileClient(ctx, c.Runtime.(*fileSession), func(client fileclient.Client, err error) {
			ready <- transferClientResult{Client: client, Err: err}
		})
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	select {
	case result := <-ready:
		return result.Client, result.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *mcpDesktop) Exec(ctx context.Context, c mcpserver.Connection, command string, observe func(stderr bool, data []byte)) (sshclient.ExecResult, error) {
	type result struct {
		output sshclient.ExecResult
		err    error
	}
	ready := make(chan result, 1)
	_, err := mcpOnUI(ctx, b, func() (bool, error) {
		if !b.a.businessReady() {
			return false, errAppUnavailable
		}
		request := &sshsession.Request{Context: ctx}
		request.Failed = func(err error) { ready <- result{err: err} }
		request.Ready = func(connection *sshclient.Connection) {
			b.a.sshWorkers.Go(func() {
				output, err := connection.ExecObserved(ctx, command, observe)
				ready <- result{output, err}
				b.a.window.Update(func() { request.Complete() })
			})
		}
		context.AfterFunc(ctx, func() { b.a.window.Update(func() { request.Cancel() }) })
		b.a.acquireSSH(c.Runtime.(*fileSession).connection, request)
		return true, nil
	})
	if err != nil {
		return sshclient.ExecResult{}, err
	}
	select {
	case r := <-ready:
		return r.output, r.err
	case <-ctx.Done():
		return sshclient.ExecResult{}, ctx.Err()
	}
}

func (b *mcpDesktop) WriteText(ctx context.Context, c mcpserver.Connection, remotePath, text, mode string,
	check func(context.Context, fileclient.Client, string) error) (result error) {
	name := path.Base(remotePath)
	if !transfer.SafeName(name) {
		return fs.ErrInvalid
	}
	stagingRoot := os.TempDir()
	if b.a.dataDirectory != "" {
		stagingRoot = filepath.Join(b.a.dataDirectory, "mcp-staging")
		if err := localfs.MkdirAll(stagingRoot, 0700); err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp(stagingRoot, "burrow-mcp-text-*")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.Remove(dir)) }()
	file, err := localfs.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.Remove(file.Name())) }()
	_, writeErr := file.WriteString(text)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	local, err := fileclient.OpenLocalSource(ctx, file.Name())
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, local.Close()) }()
	remote, err := b.OpenFiles(ctx, c)
	if err != nil {
		return err
	}
	defer func() {
		if remote != nil {
			result = errors.Join(result, remote.Close())
		}
	}()
	batch := &transferBatch{}
	batch.Policy.Store(1)
	job := &transferJob{
		SourcePath: file.Name(), TargetPath: path.Dir(remotePath), Name: name, Batch: batch, Temporary: make(map[string]struct{}),
		DestinationKey: fmt.Sprintf("%q/%q/%q/%d", c.Runtime.(*fileSession).endpoint.protocol, c.User, c.Host, c.Port),
		MCPCheck: func(ctx context.Context, source, target fileclient.Client, node *transferNode, destination string) error {
			// Enforce authorization and interception rules before probing
			// remote path existence or type.
			if err := check(ctx, target, destination); err != nil {
				return err
			}
			entry, err := target.Stat(ctx, destination)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if err == nil && (entry.Symlink || entry.Directory) {
				return fs.ErrInvalid
			}
			if mode == "create" && err == nil {
				return fs.ErrExist
			}
			if mode == "replace" && errors.Is(err, fs.ErrNotExist) {
				return fs.ErrNotExist
			}
			return nil
		},
	}
	run := &transferRun{Context: ctx}
	task := &transferTask{Job: job, Run: run}
	var locks *transferLocks
	if _, err = mcpOnUI(ctx, b, func() (bool, error) { locks = &b.a.transfers.Locks; return true, nil }); err != nil {
		return err
	}
	b.a.bindTransferEvents(task, run)
	err = job.Execute(ctx, run, local, remote, locks)
	if err != nil && len(job.Temporary) > 0 {
		err = errors.Join(err, remote.Close())
		remote = nil
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		cleanupClient, cleanupErr := b.OpenFiles(cleanupCtx, c)
		if cleanupErr == nil {
			cleanupErr = errors.Join(transfer.Cleanup(cleanupCtx, cleanupClient, job), cleanupClient.Close())
		}
		cancel()
		err = errors.Join(err, cleanupErr)
		if len(job.Temporary) > 0 {
			err = errors.Join(err, b.keepWriteCleanup(ctx, c, job, dir, err))
		}
	}
	return err
}

func (b *mcpDesktop) keepWriteCleanup(ctx context.Context, c mcpserver.Connection, job *transferJob, root string, cause error) error {
	saveCtx, cancel := context.WithTimeout(b.a.ctx, 30*time.Second)
	defer cancel()
	operationID, _ := mcpserver.OperationID(ctx)
	op, err := b.a.store.MCPOperation(saveCtx, operationID)
	if err != nil {
		return b.service.FailStorage(err)
	}
	ready := make(chan error, 1)
	task, err := mcpOnUI(saveCtx, b, func() (*transferTask, error) {
		a := b.a
		a.transfers.NextID++
		a.transfers.NextBatchID++
		job.Batch.ID = a.transfers.NextBatchID
		owner := &mcpTransferOwner{
			KeyID: op.KeyID, OperationID: op.ID, ConnectionID: c.ID, Identity: c.Identity, PolicyConnectionID: c.CanonicalID,
			LocalRoot: root, Conflict: "overwrite", CleanupOnly: true, CreatedAt: time.Now().UTC(),
		}
		task := &transferTask{
			ID: a.transfers.NextID, MCP: owner, Job: job, Session: a.snapshotTransferSession(c.Runtime.(*fileSession)),
			State: transferFailed, CleanupPending: true,
			ErrorText:  errcode.Concat("", errcode.Key("messageTemporaryFileAwaitingCleanupAfterWriting"), errcode.FromError(cause)),
			SourcePath: job.SourcePath, TargetPath: job.TargetPath, Total: job.Total, Transferred: job.DoneBytes,
			Entry: fileclient.Entry{Name: job.Name, Size: job.Root.Entry.Size},
		}
		a.transfers.Tasks = append(a.transfers.Tasks, task)
		a.persistTransfersDone(func(err error) {
			if err != nil {
				a.transfers.Tasks = slices.DeleteFunc(a.transfers.Tasks, func(candidate *transferTask) bool {
					return candidate == task && !candidate.Persisted
				})
			}
			ready <- err
		})
		return task, nil
	})
	if err == nil {
		select {
		case err = <-ready:
		case <-saveCtx.Done():
			err = saveCtx.Err()
			if task != nil && b.a.window != nil {
				b.a.window.Update(func() {
					b.a.transfers.Tasks = slices.DeleteFunc(b.a.transfers.Tasks, func(candidate *transferTask) bool {
						return candidate == task && !candidate.Persisted
					})
				})
			}
		}
	}
	if err != nil {
		return b.service.FailStorage(err)
	}
	return locales.Err("messageAnOwnedTemporaryFileStillNeedsCleanupACleanupTaskHasBeenSaved")
}

func (b *mcpDesktop) Enqueue(ctx context.Context, request mcpserver.TransferRequest) (store.MCPTask, error) {
	if !transfer.ValidPaths(request.LocalPath, request.RemotePath) {
		return store.MCPTask{}, locales.Err("messageTransferPathEncodingInvalid")
	}
	root := ""
	dirs := request.Key.UploadDirs
	if request.Download {
		dirs = request.Key.DownloadDirs
	}
	for _, dir := range dirs {
		if rel, err := filepath.Rel(dir, request.LocalPath); err == nil && filepath.IsLocal(rel) {
			root = dir
			break
		}
	}
	if root == "" {
		return store.MCPTask{}, fs.ErrPermission
	}
	checkSource := func(side, p string, client fileclient.Client, stat func() (fileclient.Entry, error)) (fileclient.Entry, error) {
		check := func(action string) error {
			return b.service.CheckFileForConnection(ctx, request.Key.ID, request.Connection, side, p, action, client, request.Connection.CanonicalID)
		}
		if err := check("browse"); err != nil {
			return fileclient.Entry{}, err
		}
		entry, err := stat()
		if err != nil {
			if checkErr := check("read"); checkErr != nil {
				return fileclient.Entry{}, checkErr
			}
			return fileclient.Entry{}, err
		}
		if !entry.Directory {
			if err := check("read"); err != nil {
				return fileclient.Entry{}, err
			}
		}
		return entry, nil
	}
	var entry fileclient.Entry
	if request.Download {
		client, err := b.OpenFiles(ctx, request.Connection)
		if err != nil {
			return store.MCPTask{}, err
		}
		entry, err = checkSource("remote", request.RemotePath, client, func() (fileclient.Entry, error) { return client.Stat(ctx, request.RemotePath) })
		if err = errors.Join(err, client.Close()); err != nil {
			return store.MCPTask{}, err
		}
	} else {
		var err error
		entry, err = checkSource("local", request.LocalPath, nil, func() (fileclient.Entry, error) {
			info, err := os.Lstat(request.LocalPath)
			if err != nil {
				return fileclient.Entry{}, err
			}
			return fileclient.Entry{Name: info.Name(), Size: info.Size(), Directory: info.IsDir(), Symlink: info.Mode()&os.ModeSymlink != 0,
				Mode: info.Mode(), ModeKnown: true, Modified: info.ModTime()}, nil
		})
		if err != nil {
			return store.MCPTask{}, err
		}
	}
	if entry.Symlink || !entry.Directory && entry.ModeKnown && !entry.Mode.IsRegular() {
		return store.MCPTask{}, fs.ErrInvalid
	}
	acceptCtx, cancel := context.WithTimeout(b.a.ctx, 30*time.Second)
	defer cancel()
	ready := make(chan error, 1)
	var saved store.MCPTask
	_, err := mcpOnUI(acceptCtx, b, func() (bool, error) {
		a := b.a
		if a.siteDeletionPending(request.Connection.ID) || !a.hasHost(hostID(request.Connection.ID)) {
			return false, locales.Err("sessionUnavailableForTransfer")
		}
		if !a.businessReady() || !b.service.Accepting() || len(a.transfers.Tasks) >= 1000 || a.transfers.StoreErr != nil || a.transfers.WriteErr != nil {
			return false, locales.Err("messageTheTransferQueueIsUnavailableOrAtCapacity")
		}
		batch := a.transfers.NewBatch(transfer.ParsePolicy(request.Conflict))
		source, target := request.LocalPath, request.RemotePath
		if request.Download {
			source, target = request.RemotePath, request.LocalPath
		}
		owner := &mcpTransferOwner{
			KeyID: request.Key.ID, OperationID: request.Operation.ID, ConnectionID: request.Connection.ID,
			Identity: request.Connection.Identity, PolicyConnectionID: request.Connection.CanonicalID, LocalRoot: root,
			Conflict: request.Conflict, CreatedAt: time.Now().UTC(),
		}
		task := &transferTask{
			Session: a.snapshotTransferSession(request.Connection.Runtime.(*fileSession)), SourceRemote: request.Download,
			SourcePath: source, TargetPath: target, MCP: owner,
			Entry: fileclient.Entry{Name: transfer.Base(request.Download, source), Size: entry.Size, Directory: entry.Directory,
				Symlink: entry.Symlink, Modified: entry.Modified, Permissions: entry.Permissions, Owner: entry.Owner},
		}
		a.transfers.Enqueue(task, batch)
		b.attachTransfer(task)
		now := time.Now().UTC()
		saved = store.MCPTask{ID: task.ID, KeyID: owner.KeyID, OperationID: owner.OperationID, ConnectionID: owner.ConnectionID, State: "queued", Total: max(entry.Size, 0), CreatedAt: now, UpdatedAt: now}
		a.persistTransfersDone(func(err error) {
			if err != nil {
				a.transfers.Tasks = slices.DeleteFunc(a.transfers.Tasks, func(t *transferTask) bool { return t == task })
			} else {
				a.mcpTransferChanged(task, nil)
			}
			ready <- err
		})
		return true, nil
	})
	if err != nil {
		return store.MCPTask{}, err
	}
	select {
	case err = <-ready:
		return saved, err
	case <-acceptCtx.Done():
		return store.MCPTask{}, acceptCtx.Err()
	}
}

func (b *mcpDesktop) ControlTask(ctx context.Context, id int, action string) error {
	if action == "resume" && !b.service.Accepting() {
		return locales.Err("messageTheMcpServiceIsOffThisTaskCannotBeResumed")
	}
	_, err := mcpOnUI(ctx, b, func() (bool, error) {
		if action == "resume" && !b.a.businessReady() {
			return false, errAppUnavailable
		}
		for _, t := range b.a.transfers.Tasks {
			if t.ID != id || t.MCP == nil {
				continue
			}
			switch action {
			case "cancel":
				b.a.cancelTransfer(t)
			case "pause":
				b.a.pauseTransfer(t)
			case "resume":
				b.a.resumeTransfer(t)
			default:
				return false, errors.New("unknown task action")
			}
			return true, nil
		}
		return true, nil
	})
	return err
}

func (b *mcpDesktop) Quiesce(ctx context.Context, keyID string, pause bool) error {
	var key store.MCPKey
	var err error
	if keyID != "" {
		if key, err = b.a.store.MCPKey(ctx, keyID); err != nil {
			return err
		}
	}
	_, err = mcpOnUI(ctx, b, func() (bool, error) {
		for _, t := range slices.Clone(b.a.transfers.Tasks) {
			if t.MCP == nil || t.MCP.CleanupOnly || keyID != "" && t.MCP.KeyID != keyID || t.State == transferDone {
				continue
			}
			if keyID != "" && key.State == "active" && mcpTaskAllowed(key, t) {
				continue
			}
			if pause {
				if t.State == transferQueued || t.State == transferRunning {
					b.a.pauseTransfer(t)
				}
			} else {
				b.a.cancelTransfer(t)
			}
		}
		return true, nil
	})
	return err
}

func mcpTaskAllowed(key store.MCPKey, task *transferTask) bool {
	for _, g := range key.Grants {
		if g.ConnectionID == task.MCP.ConnectionID && g.EndpointDigest == task.MCP.Identity && (task.SourceRemote && g.Read || !task.SourceRemote && g.Write) {
			local, dirs := task.SourcePath, key.UploadDirs
			if task.SourceRemote {
				local, dirs = task.TargetPath, key.DownloadDirs
			}
			for _, dir := range dirs {
				if rel, err := filepath.Rel(dir, local); err == nil && filepath.IsLocal(rel) {
					return true
				}
			}
		}
	}
	return false
}

// ---------- Connection Grouping & Grants ----------

func (b *mcpDesktop) groupConnections(connections []mcpserver.Connection) {
	var ssh []int
	for i, c := range connections {
		if c.Protocol == "ssh" {
			ssh = append(ssh, i)
		}
	}
	slices.SortFunc(ssh, func(l, r int) int { return strings.Compare(connections[l].ID, connections[r].ID) })
	for i, c := range connections {
		if c.Protocol != "sftp" {
			continue
		}
		for _, index := range ssh {
			primary := connections[index]
			if b.a.sameMCPSSH(primary.Runtime.(*fileSession).endpoint, c.Runtime.(*fileSession).endpoint) {
				connections[i].CanonicalID = primary.ID
				break
			}
		}
	}
}

func (a *app) mcpConnectionFilterIDs(id string) []string {
	if id == "all" {
		return nil
	}
	ids := []string{id}
	for _, c := range a.mcpBackend.connections {
		if c.CanonicalID == id {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

func (a *app) sameMCPSSH(left, right host) bool {
	l, r := left.session, right.session
	if left.address != right.address || left.port != right.port || left.user != right.user ||
		l.Auth != r.Auth || l.KeyID != r.KeyID || l.PasswordSaved != r.PasswordSaved || !profile.SameRoute(l.GatewayRoute, r.GatewayRoute) {
		return false
	}
	if r.Files != nil && r.Files.Encoding != "" && !strings.EqualFold(r.Files.Encoding, "UTF-8") {
		return false
	}
	if !l.PasswordSaved {
		return true
	}
	if a.vault == nil {
		return false
	}
	first, firstErr := a.sessionPassword(left)
	second, secondErr := a.sessionPassword(right)
	if firstErr != nil || secondErr != nil {
		return false
	}
	fb, sb := []byte(first), []byte(second)
	defer clear(fb)
	defer clear(sb)
	return subtle.ConstantTimeCompare(fb, sb) == 1
}

func cloneMCPGrants(grants []mcpKeyGrant) []mcpKeyGrant {
	cloned := slices.Clone(grants)
	for i := range cloned {
		cloned[i].Sources = slices.Clone(cloned[i].Sources)
	}
	return cloned
}

func (g *mcpKeyGrant) updatePermissions() {
	g.AllowRead, g.AllowWrite, g.AllowExec = false, false, false
	for _, s := range g.Sources {
		g.AllowRead, g.AllowWrite, g.AllowExec = g.AllowRead || s.Read, g.AllowWrite || s.Write, g.AllowExec || s.Exec
	}
}

func (g *mcpKeyGrant) setPermission(capability string, enabled bool) {
	for i := range g.Sources {
		if enabled && i != 0 {
			continue
		}
		switch capability {
		case "read":
			g.Sources[i].Read = enabled
		case "write":
			g.Sources[i].Write = enabled
		case "exec":
			g.Sources[i].Exec = enabled
		}
	}
	g.updatePermissions()
}

func (g *mcpKeyGrant) loadPermissions(grants []store.MCPGrant) {
	legacyFiles := false
	for i := range g.Sources {
		source := &g.Sources[i]
		for _, grant := range grants {
			if grant.ConnectionID != source.ConnectionID {
				continue
			}
			if grant.EndpointDigest != source.EndpointDigest {
				g.Warning = locales.Key("messageConnectionDetailsChangedAndThePreviousGrantIsInvalidSelectPermissionsAgainAnd")
				continue
			}
			source.Read, source.Write, source.Exec = grant.Read, grant.Write, grant.Exec
			legacyFiles = legacyFiles || i > 0 && (grant.Read || grant.Write)
		}
	}
	if legacyFiles && g.Warning.Empty() {
		g.Warning = locales.Key("messageShownAsOneConnectionExistingFileGrantsRetainTheOriginalSftpSettingsNew")
	}
	g.updatePermissions()
}

func (a *app) mcpGrants() []mcpKeyGrant {
	if a.mcpBackend == nil {
		return nil
	}
	connections := a.mcpBackend.connections
	byID := make(map[string]mcpserver.Connection, len(connections))
	for _, c := range connections {
		byID[c.ID] = c
	}
	var grants []mcpKeyGrant
	indices := map[string]int{}
	for _, c := range connections {
		id := c.DisplayID()
		index, found := indices[id]
		if !found {
			primary := byID[id]
			index = len(grants)
			indices[id] = index
			grants = append(grants, mcpKeyGrant{
				ConnectionID: id, EndpointDigest: primary.Identity, Name: primary.Name, Protocol: primary.Protocol,
				Endpoint:      primary.User + "@" + net.JoinHostPort(primary.Host, strconv.Itoa(primary.Port)),
				SupportsFiles: primary.Supports("read"), SupportsSSH: primary.Supports("exec"),
				Sources: []store.MCPGrant{{ConnectionID: id, EndpointDigest: primary.Identity}},
			})
		}
		if c.ID != id {
			grants[index].Sources = append(grants[index].Sources, store.MCPGrant{ConnectionID: c.ID, EndpointDigest: c.Identity})
		}
	}
	return grants
}

// ---------- Prompt Observation ----------

type mcpPromptObserverKey struct{}

func (a *app) mcpPromptChanged(ctx context.Context, waiting bool, detail string) {
	if observer, ok := ctx.Value(mcpPromptObserverKey{}).(func(bool, string)); ok {
		observer(waiting, detail)
	}
	if id, taskID := mcpserver.OperationID(ctx); id != "" {
		a.window.Update(func() { a.recordMCPWaiting(id, taskID, waiting, detail) })
	}
}

func (b *mcpDesktop) observeGroup(group *sshConnectionGroup) {
	if group == nil {
		return
	}
	group.plan.gatewayScope = "mcp:" + strconv.Itoa(group.id)
	group.plan.promptChanged = func(waiting bool, detail string) {
		b.a.window.Update(func() {
			for ctx := range group.transport.Waiting() {
				if id, taskID := mcpserver.OperationID(ctx); id != "" {
					b.a.recordMCPWaiting(id, taskID, waiting, detail)
				}
			}
		})
	}
}

func (a *app) recordMCPWaiting(id string, taskID int, waiting bool, detail string) {
	if a.mcpBackend == nil || a.mcpBackend.service == nil {
		return
	}
	a.persist(func() error {
		op, err := a.store.MCPOperation(a.ctx, id)
		if err != nil {
			return err
		}
		if !op.FinishedAt.IsZero() || op.Status != "running" && op.Status != "queued" && op.Status != "waiting_user" {
			return nil
		}
		op.Status = "running"
		if waiting {
			op.Status = "waiting_user"
		}
		now := time.Now().UTC()
		op.Timeline = append(op.Timeline, store.MCPEvent{Stage: op.Status, Detail: detail, At: now})
		if taskID > 0 {
			task, err := a.store.MCPTask(a.ctx, taskID)
			if err != nil {
				return err
			}
			if task.State != "running" && task.State != "queued" && task.State != "waiting_user" {
				return nil
			}
			task.State, task.UpdatedAt = op.Status, now
			if err := a.store.MCPSaveTask(a.ctx, task); err != nil {
				return err
			}
		}
		return a.store.MCPFinish(a.ctx, op)
	}, func(err error) {
		if err != nil {
			a.persistenceNotice(locales.Fn("messageUnableToRecordMcpWaitingState"), err)
			a.mcpBackend.service.FailStorage(err)
		}
		a.refreshMCPBackend()
	})
}

// ---------- Transfer Enforcement & Audit ----------

func (b *mcpDesktop) authorizeTransfer(ctx context.Context, task *transferTask, identityErrMsg string) (store.MCPKey, mcpserver.Connection, error) {
	capability := "write"
	if task.SourceRemote {
		capability = "read"
	}
	key, connection, err := b.service.Authorize(ctx, task.MCP.KeyID, task.MCP.ConnectionID, capability)
	if err != nil {
		return store.MCPKey{}, mcpserver.Connection{}, err
	}
	if connection.Identity != task.MCP.Identity {
		return store.MCPKey{}, mcpserver.Connection{}, &mcpserver.Failure{Code: "permission_denied", Message: identityErrMsg}
	}
	return key, connection, nil
}

func (b *mcpDesktop) preflightTransfer(ctx context.Context, task *transferTask) error {
	key, _, err := b.authorizeTransfer(ctx, task, locales.T("messageTheTaskSConnectionIdentityHasChanged"))
	if err != nil {
		return err
	}
	local := task.Job.SourcePath
	if task.SourceRemote {
		local = task.Job.TargetPath
	}
	_, err = mcpserver.AuthorizeLocal(key, local, task.SourceRemote)
	return err
}

func (b *mcpDesktop) checkTransfer(ctx context.Context, task *transferTask, name, side, action string, client fileclient.Client) error {
	key, connection, err := b.authorizeTransfer(ctx, task, locales.T("messageTheTransferEndpointIdentityHasChangedAuthorizationIsRequiredAgain"))
	if err != nil {
		return err
	}
	if side == "local" {
		if _, err := mcpserver.AuthorizeLocal(key, name, task.SourceRemote); err != nil {
			return err
		}
	}
	return b.service.CheckFileForConnection(ctx, task.MCP.KeyID, connection, side, name, action, client, task.MCP.ConnectionID, task.MCP.PolicyConnectionID)
}

func (b *mcpDesktop) attachTransfer(task *transferTask) {
	b.observeGroup(task.Session.connection)
	job := task.Job
	job.MCPFailConflict = task.MCP.Conflict == "error"
	job.MCPCheck = func(ctx context.Context, source, target fileclient.Client, node *transferNode, destination string) error {
		sourceSide, targetSide := "local", "remote"
		if task.SourceRemote {
			sourceSide, targetSide = "remote", "local"
		}
		sourceAction := "read"
		if node.Entry.Directory {
			sourceAction = "browse"
		}
		node.MCPPath, node.MCPSide, node.MCPAction = node.Source, sourceSide, sourceAction
		if err := b.checkTransfer(ctx, task, node.Source, sourceSide, sourceAction, source); err != nil {
			return err
		}
		existing, err := target.Stat(ctx, destination)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err == nil && existing.Symlink {
			return fs.ErrInvalid
		}
		if err == nil && node.Entry.Directory && existing.Directory {
			node.MCPPath, node.MCPSide, node.MCPAction = destination, targetSide, "merge"
			return nil
		}
		action := "create"
		if err == nil {
			action = "write"
		}
		node.MCPPath, node.MCPSide, node.MCPAction = destination, targetSide, action
		if err := b.checkTransfer(ctx, task, destination, targetSide, action, target); err != nil {
			return err
		}
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := b.a.store.MCPAddFile(auditCtx, store.MCPFileEvent{OperationID: task.MCP.OperationID,
			Path: destination, Side: targetSide, Action: action, Status: "running", At: time.Now().UTC()}); err != nil {
			return b.service.FailStorage(err)
		}
		return nil
	}
	job.MCPFinish = func(ctx context.Context, node *transferNode, result error) error {
		if node.Skipped {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			sourceSide := "local"
			if task.SourceRemote {
				sourceSide = "remote"
			}
			now := time.Now().UTC()
			if err := b.a.store.MCPAddFiles(ctx, []store.MCPFileEvent{
				{OperationID: task.MCP.OperationID, Path: node.MCPPath, Side: node.MCPSide, Action: node.MCPAction, Status: "skipped", At: now},
				{OperationID: task.MCP.OperationID, Path: node.Source, Side: sourceSide, Action: "read", Status: "skipped", At: now},
			}); err != nil {
				return b.service.FailStorage(err)
			}
			return nil
		}
		return b.service.FileEvent(ctx, task.MCP.OperationID, node.MCPPath, node.MCPSide, node.MCPAction, result, max(node.Entry.Size, 0))
	}
}

type mcpSourceClient struct {
	fileclient.Client
	b       *mcpDesktop
	task    *transferTask
	side    string
	entries int
}

func (b *mcpDesktop) sourceClient(task *transferTask, client fileclient.Client) fileclient.Client {
	side := "local"
	if task.SourceRemote {
		side = "remote"
	}
	return &mcpSourceClient{Client: client, b: b, task: task, side: side}
}

func (c *mcpSourceClient) ResolveDirectory(ctx context.Context, name string) (string, error) {
	if r, ok := c.Client.(fileclient.DirectoryResolver); ok {
		return r.ResolveDirectory(ctx, name)
	}
	return "", fs.ErrInvalid
}

func (c *mcpSourceClient) ResolveCanonicalDirectory(ctx context.Context, name string) (string, error) {
	if r, ok := c.Client.(fileclient.CanonicalDirectoryResolver); ok {
		return r.ResolveCanonicalDirectory(ctx, name)
	}
	return "", fs.ErrInvalid
}

func (c *mcpSourceClient) ReadDir(ctx context.Context, name string) ([]fileclient.Entry, error) {
	if err := c.b.checkTransfer(ctx, c.task, name, c.side, "browse", c.Client); err != nil {
		return nil, err
	}
	entries, err := c.Client.ReadDir(ctx, name)
	c.entries += len(entries)
	if len(entries) > 10000 || c.entries > 100000 {
		err = locales.Err("messageMcpDirectoryLimitExceededEntriesPerDirectoryPerTask")
	}
	if auditErr := c.b.service.FileEvent(context.WithoutCancel(ctx), c.task.MCP.OperationID, name, c.side, "browse", err, 0); auditErr != nil {
		err = errors.Join(err, auditErr)
	}
	if err == nil {
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		events, now := make([]store.MCPFileEvent, 0, len(entries)), time.Now().UTC()
		for _, entry := range entries {
			status := "pending"
			if entry.Symlink {
				status = "skipped"
			}
			events = append(events, store.MCPFileEvent{OperationID: c.task.MCP.OperationID,
				Path: transfer.Join(c.task.SourceRemote, name, entry.Name), Side: c.side, Action: "enumerated", Status: status, At: now})
		}
		if addErr := c.b.a.store.MCPAddFiles(auditCtx, events); addErr != nil {
			return nil, c.b.service.FailStorage(addErr)
		}
	}
	return entries, err
}

func (c *mcpSourceClient) OpenRead(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	if err := c.b.checkTransfer(ctx, c.task, name, c.side, "read", c.Client); err != nil {
		return nil, err
	}
	reader, err := c.Client.OpenRead(ctx, name, offset)
	if err != nil {
		return nil, err
	}
	return &mcpReadStream{ReadCloser: reader, done: func(size int64, result error) error {
		return c.b.service.FileEvent(context.WithoutCancel(ctx), c.task.MCP.OperationID, name, c.side, "read", result, size)
	}}, nil
}

type mcpReadStream struct {
	io.ReadCloser
	bytes int64
	err   error
	done  func(int64, error) error
}

func (r *mcpReadStream) Read(data []byte) (int, error) {
	n, err := r.ReadCloser.Read(data)
	r.bytes += int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

func (r *mcpReadStream) Close() error {
	err := errors.Join(r.err, r.ReadCloser.Close())
	return errors.Join(err, r.done(r.bytes, err))
}

func (a *app) mcpTaskSnapshot(task *transferTask, result error) store.MCPTask {
	owner := task.MCP
	state := map[transferState]string{transferQueued: "queued", transferRunning: "running", transferPaused: "paused", transferDone: "completed", transferFailed: "failed"}[task.State]
	if task.State == transferFailed && owner.Outcome != "" {
		state = owner.Outcome
	}
	if task.RemoveRequested {
		state = "cancelled"
		if task.Run != nil {
			state = "cancel_requested"
		}
	}
	if owner.CleanupOnly {
		state = "cleanup_pending"
		if task.Run != nil {
			state = "cleaning"
		} else if len(task.Job.Temporary) == 0 {
			state = "completed"
		}
	}
	message := task.ErrorText.String()
	if result != nil && task.State != transferPaused {
		message = result.Error()
	}
	if owner.CleanupOnly && state == "completed" {
		message = ""
	}
	done, total := task.Transferred, task.Total
	if task.Run != nil {
		done, total = task.Run.Bytes.Load(), task.Run.Total.Load()
	}
	return store.MCPTask{ID: task.ID, KeyID: owner.KeyID, OperationID: owner.OperationID,
		ConnectionID: owner.ConnectionID, State: state, Error: message, Done: max(done, 0),
		Total: max(total, done), CreatedAt: owner.CreatedAt, UpdatedAt: time.Now().UTC()}
}

func (a *app) mcpTransferChanged(task *transferTask, result error) {
	if task.MCP == nil || a.mcpBackend == nil {
		return
	}
	if errors.Is(result, context.Canceled) && (task.State == transferQueued || task.State == transferPaused || task.State == transferRunning) {
		result = nil
	}
	setMCPTransferOutcome(task, result)
	snapshot := a.mcpTaskSnapshot(task, result)
	cleanupOnly := task.MCP.CleanupOnly
	if !cleanupOnly {
		a.agentTransferChanged(snapshot.OperationID, snapshot.State, snapshot.Error)
	}
	a.persist(func() error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 10*time.Second)
		defer cancel()
		if cleanupOnly {
			return a.store.MCPSaveTaskEvent(ctx, snapshot)
		}
		if err := a.store.MCPSaveTask(ctx, snapshot); err != nil {
			return err
		}
		op, err := a.store.MCPOperation(ctx, snapshot.OperationID)
		if err != nil {
			return err
		}
		op.Status, op.Error = snapshot.State, snapshot.Error
		if snapshot.State == "queued" || snapshot.State == "running" || snapshot.State == "paused" {
			op.FinishedAt, op.ErrorCode = time.Time{}, ""
		}
		if result != nil {
			var failure *mcpserver.Failure
			if errors.As(result, &failure) {
				op.ErrorCode = failure.Code
				for _, hit := range failure.Hits {
					if !slices.Contains(op.Hits, hit) {
						op.Hits = append(op.Hits, hit)
					}
				}
			}
		}
		if snapshot.State == "completed" || snapshot.State == "failed" || snapshot.State == "cancelled" || snapshot.State == "intercepted" || snapshot.State == "partial_intercepted" {
			op.FinishedAt = time.Now().UTC()
		}
		op.Timeline = append(op.Timeline, store.MCPEvent{Stage: op.Status, Detail: op.Error, At: time.Now().UTC()})
		return a.store.MCPFinish(ctx, op)
	}, func(err error) {
		if err != nil {
			a.persistenceNotice(locales.Fn("messageUnableToSaveMcpTask"), err)
			a.mcpBackend.service.FailStorage(err)
		}
		a.refreshMCPBackend()
	})
}

func setMCPTransferOutcome(task *transferTask, result error) {
	if task.MCP == nil {
		return
	}
	if task.State == transferQueued || task.State == transferRunning {
		task.MCP.Outcome = ""
	}
	var failure *mcpserver.Failure
	if task.Run == nil && errors.As(result, &failure) && failure.Code == "intercepted" {
		task.MCP.Outcome = "intercepted"
		if task.Job.DoneBytes > 0 {
			task.MCP.Outcome = "partial_intercepted"
		}
	}
}
