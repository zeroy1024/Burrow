package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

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
		value, err := fn()
		ready <- result{value, err}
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
	for i, h := range b.a.hosts {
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
				copy := *endpoint.session.Files
				copy.LocalDir, copy.RemoteDir = "", ""
				options = &copy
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
			if hop.WG != nil {
				chain = append(chain, identity{WireGuard: hop.WG})
				continue
			}
			if hop.Kind == "socks5" {
				chain = append(chain, identity{SOCKS: hop.SOCKS})
				continue
			}
			chain = append(chain, makeIdentity(plan.steps[sshIndex].endpoint))
			sshIndex++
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
				// Queue snapshots are file endpoints, even when the grant belongs
				// to an SSH profile. Keep the original identity above unchanged.
				fileEndpoint.protocol = "sftp"
			}
			session = b.a.newFileSession(hostID(i), fileEndpoint, false, nil)
			session.gatewayScope = "mcp:" + session.restoreID
			b.observeGroup(session.connection)
			b.sessions[sessionKey] = session
		}
		session.host = hostID(i)
		if protocol == "ftp" && h.session.Files != nil && h.session.Files.FTPTLS != "" && h.session.Files.FTPTLS != "none" {
			protocol = "ftps"
		}
		connection := mcpserver.Connection{ID: h.session.ID, Name: h.name, Protocol: protocol,
			Host: h.address, Port: h.port, User: h.user, Identity: digest, Runtime: session}
		if protocol == "ssh" {
			platform := b.a.knownPlatform(h)
			connection.OS = string(platform)
			if facts := b.a.savedHostFacts(h); facts != nil && facts.Platform == platform {
				connection.OSName, connection.Arch, connection.Shell = facts.OSName, facts.Arch, facts.Shell
			}
		}
		connections = append(connections, connection)
	}
	maps.DeleteFunc(b.sessions, func(k string, _ *fileSession) bool {
		_, ok := seen[k]
		return !ok
	})
	b.groupConnections(connections)
	return connections, nil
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
	check func(context.Context, fileclient.Client, string, bool) error) (result error) {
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
	job := &transferJob{SourcePath: file.Name(), TargetPath: path.Dir(remotePath), Name: name,
		Batch: batch, Temporary: make(map[string]struct{}), DestinationKey: fmt.Sprintf("%q/%q/%q/%d", c.Runtime.(*fileSession).endpoint.protocol, c.User, c.Host, c.Port),
		MCPCheck: func(ctx context.Context, source, target fileclient.Client, node *transferNode, destination string) error {
			entry, err := target.Stat(ctx, destination)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if err == nil && (entry.Symlink || entry.Directory) {
				return fs.ErrInvalid
			}
			return check(ctx, target, destination, err == nil)
		}}
	run := &transferRun{Context: ctx}
	task := &transferTask{Job: job, Run: run}
	var locks *transferLocks
	_, err = mcpOnUI(ctx, b, func() (bool, error) { locks = &b.a.transfers.Locks; return true, nil })
	if err != nil {
		return err
	}
	b.a.bindTransferEvents(task, run)
	err = job.Execute(ctx, run, local, remote, locks)
	if err != nil && len(job.Temporary) > 0 {
		err = errors.Join(err, remote.Close())
		remote = nil
		// Cancellation closes the original protocol client. Cleanup owns a new
		// bounded connection and can never restart the business write.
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
	// This is already-owned remote work, so service/key shutdown or the normal
	// business queue limit must not discard its cleanup journal.
	saveCtx, cancel := context.WithTimeout(b.a.ctx, 30*time.Second)
	defer cancel()
	operationID, _ := mcpserver.OperationID(ctx)
	op, err := b.a.store.MCPOperation(saveCtx, operationID)
	if err != nil {
		return b.service.FailStorage(err)
	}
	ready := make(chan error, 1)
	_, err = mcpOnUI(saveCtx, b, func() (bool, error) {
		a := b.a
		a.transfers.NextID++
		a.transfers.NextBatchID++
		job.Batch.ID = a.transfers.NextBatchID
		owner := &mcpTransferOwner{KeyID: op.KeyID, OperationID: op.ID, ConnectionID: c.ID, Identity: c.Identity, PolicyConnectionID: c.CanonicalID,
			LocalRoot: root, Conflict: "overwrite", CleanupOnly: true, CreatedAt: time.Now().UTC()}
		task := &transferTask{ID: a.transfers.NextID, MCP: owner, Job: job,
			Session: a.snapshotTransferSession(c.Runtime.(*fileSession)),
			State:   transferFailed, CleanupPending: true, ErrorText: locales.Concat(
				locales.Deferred(locales.MessageTemporaryFileAwaitingCleanupAfterWriting),
				locales.ErrorText(cause),
			),
			SourcePath: job.SourcePath, TargetPath: job.TargetPath, Total: job.Total, Transferred: job.DoneBytes,
			Entry: fileclient.Entry{Name: job.Name, Size: job.Root.Entry.Size}}
		a.transfers.Tasks = append(a.transfers.Tasks, task)
		a.persistTransfersDone(func(err error) {
			ready <- err
		})
		return true, nil
	})
	if err == nil {
		select {
		case err = <-ready:
		case <-saveCtx.Done():
			err = saveCtx.Err()
		}
	}
	if err != nil {
		return b.service.FailStorage(err)
	}
	return locales.NewError(locales.MessageAnOwnedTemporaryFileStillNeedsCleanupACleanupTaskHasBeenSaved)
}

func (b *mcpDesktop) Enqueue(ctx context.Context, request mcpserver.TransferRequest) (store.MCPTask, error) {
	if !transfer.ValidPaths(request.LocalPath, request.RemotePath) {
		return store.MCPTask{}, locales.NewError(locales.MessageTransferPathEncodingInvalid)
	}
	root := ""
	dirs := request.Key.UploadDirs
	if request.Download {
		dirs = request.Key.DownloadDirs
	}
	for _, dir := range dirs {
		rel, relErr := filepath.Rel(dir, request.LocalPath)
		if relErr == nil && filepath.IsLocal(rel) {
			root = dir
			break
		}
	}
	if root == "" {
		return store.MCPTask{}, fs.ErrPermission
	}
	var entry fileclient.Entry
	if request.Download {
		client, openErr := b.OpenFiles(ctx, request.Connection)
		if openErr != nil {
			return store.MCPTask{}, openErr
		}
		if err := b.service.CheckFile(ctx, request.Key.ID, request.Connection.ID, "remote", request.RemotePath, "browse", client, request.Connection.CanonicalID, request.Connection.DisplayID()); err != nil {
			return store.MCPTask{}, errors.Join(err, client.Close())
		}
		var err error
		entry, err = client.Stat(ctx, request.RemotePath)
		if err != nil {
			if checkErr := b.service.CheckFile(ctx, request.Key.ID, request.Connection.ID, "remote", request.RemotePath, "read", client, request.Connection.CanonicalID, request.Connection.DisplayID()); checkErr != nil {
				return store.MCPTask{}, errors.Join(checkErr, client.Close())
			}
			return store.MCPTask{}, errors.Join(err, client.Close())
		}
		if !entry.Directory {
			if err := b.service.CheckFile(ctx, request.Key.ID, request.Connection.ID, "remote", request.RemotePath, "read", client, request.Connection.CanonicalID, request.Connection.DisplayID()); err != nil {
				return store.MCPTask{}, errors.Join(err, client.Close())
			}
		}
		if err := client.Close(); err != nil {
			return store.MCPTask{}, err
		}
	} else {
		if err := b.service.CheckFile(ctx, request.Key.ID, request.Connection.ID, "local", request.LocalPath, "browse", nil, request.Connection.CanonicalID, request.Connection.DisplayID()); err != nil {
			return store.MCPTask{}, err
		}
		info, statErr := os.Lstat(request.LocalPath)
		if statErr != nil {
			if checkErr := b.service.CheckFile(ctx, request.Key.ID, request.Connection.ID, "local", request.LocalPath, "read", nil, request.Connection.CanonicalID, request.Connection.DisplayID()); checkErr != nil {
				return store.MCPTask{}, checkErr
			}
			return store.MCPTask{}, statErr
		}
		entry = fileclient.Entry{Name: info.Name(), Size: info.Size(), Directory: info.IsDir(), Symlink: info.Mode()&os.ModeSymlink != 0,
			Mode: info.Mode(), ModeKnown: true, Modified: info.ModTime()}
		if !entry.Directory {
			if err := b.service.CheckFile(ctx, request.Key.ID, request.Connection.ID, "local", request.LocalPath, "read", nil, request.Connection.CanonicalID, request.Connection.DisplayID()); err != nil {
				return store.MCPTask{}, err
			}
		}
	}
	if entry.Symlink || !entry.Directory && entry.ModeKnown && !entry.Mode.IsRegular() {
		return store.MCPTask{}, fs.ErrInvalid
	}
	// Once inserted into the application queue, acceptance outlives the HTTP
	// request. The reply is delivered only after the queue and ownership commit.
	acceptCtx, cancel := context.WithTimeout(b.a.ctx, 30*time.Second)
	defer cancel()
	ready := make(chan error, 1)
	var saved store.MCPTask
	_, err := mcpOnUI(acceptCtx, b, func() (bool, error) {
		a := b.a
		if a.siteDeletionPending(request.Connection.ID) || !slices.ContainsFunc(a.hosts, func(h host) bool { return h.session.ID == request.Connection.ID }) {
			return false, locales.NewError(locales.SessionUnavailableForTransfer)
		}
		if !a.businessReady() || !b.service.Accepting() || a.quitPending || len(a.transfers.Tasks) >= 1000 || a.transfers.Quitting || a.transfers.StoreErr != nil || a.transfers.WriteErr != nil {
			return false, locales.NewError(locales.MessageTheTransferQueueIsUnavailableOrAtCapacity)
		}
		batch := a.transfers.NewBatch(transfer.ParsePolicy(request.Conflict))
		source, target := request.LocalPath, request.RemotePath
		if request.Download {
			source, target = request.RemotePath, request.LocalPath
		}
		owner := &mcpTransferOwner{KeyID: request.Key.ID, OperationID: request.Operation.ID,
			ConnectionID: request.Connection.ID, Identity: request.Connection.Identity, PolicyConnectionID: request.Connection.CanonicalID, LocalRoot: root,
			Conflict: request.Conflict, CreatedAt: time.Now().UTC()}
		session := a.snapshotTransferSession(request.Connection.Runtime.(*fileSession))
		task := &transferTask{Session: session, SourceRemote: request.Download,
			SourcePath: source, TargetPath: target, MCP: owner,
			Entry: fileclient.Entry{Name: transfer.Base(request.Download, source), Size: entry.Size, Directory: entry.Directory,
				Symlink: entry.Symlink, Modified: entry.Modified, Permissions: entry.Permissions, Owner: entry.Owner}}
		a.transfers.Enqueue(task, batch)
		b.attachTransfer(task)
		saved = store.MCPTask{ID: task.ID, KeyID: owner.KeyID, OperationID: owner.OperationID, ConnectionID: owner.ConnectionID,
			State: "queued", Total: max(entry.Size, 0), CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
		a.persistTransfersDone(func(err error) {
			if err != nil {
				a.transfers.Tasks = slices.DeleteFunc(a.transfers.Tasks, func(t *transferTask) bool { return t == task })
			}
			if err == nil {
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
		return locales.NewError(locales.MessageTheMcpServiceIsOffThisTaskCannotBeResumed)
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
		return true, nil // A finished task remains queryable in its audit identity.
	})
	return err
}

func (b *mcpDesktop) Quiesce(ctx context.Context, keyID string, pause bool) error {
	var key store.MCPKey
	var err error
	if keyID != "" {
		key, err = b.a.store.MCPKey(ctx, keyID)
		if err != nil {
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
			if pause && t.State != transferQueued && t.State != transferRunning {
				continue
			}
			if pause {
				b.a.pauseTransfer(t)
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
			local := task.SourcePath
			if task.SourceRemote {
				local = task.TargetPath
			}
			dirs := key.UploadDirs
			if task.SourceRemote {
				dirs = key.DownloadDirs
			}
			for _, dir := range dirs {
				rel, err := filepath.Rel(dir, local)
				if err == nil && filepath.IsLocal(rel) {
					return true
				}
			}
		}
	}
	return false
}
