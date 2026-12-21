package mcp

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/localfs"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

// AppBackend implements Backend directly over Burrow's headless L2/L3
// services without any UI-thread dispatch. Every transport dial runs strictly
// inside conn.ScopeMCP so MCP sessions stay isolated from terminal sessions.
type AppBackend struct {
	app     *app.App
	ctrl    *Controller
	service *Service
	// Preflight checks the source before the transfer worker exists. Hand
	// that decision to the first attempt only, never a retry or restored task.
	sourceApprovals sync.Map
}

var _ Backend = (*AppBackend)(nil)

type connectionRuntime struct {
	profileID    string
	sessionKey   string
	groupID      string
	gatewayScope string
	endpoint     profile.Endpoint
	fileEndpoint profile.Endpoint
	route        []profile.GatewayHop
	digest       string
}

func (r *connectionRuntime) sshEndpointSpec() conn.EndpointSpec {
	return conn.EndpointSpec{
		ProfileID:    r.profileID,
		GroupID:      r.groupID,
		Endpoint:     catalog.CloneEndpoint(r.endpoint),
		Route:        cloneGatewayHops(r.route),
		GatewayScope: r.gatewayScope,
	}
}

func (r *connectionRuntime) fileEndpointSpec() conn.EndpointSpec {
	return conn.EndpointSpec{
		ProfileID:    r.profileID,
		GroupID:      r.groupID,
		Endpoint:     catalog.CloneEndpoint(r.fileEndpoint),
		Route:        cloneGatewayHops(r.route),
		GatewayScope: r.gatewayScope,
	}
}

func (r *connectionRuntime) transferSessionSpec() svctransfer.SessionSpec {
	var steps []profile.Endpoint
	for _, hop := range r.route {
		if hop.Kind == "ssh" && hop.SSH != nil {
			steps = append(steps, catalog.CloneEndpoint(*hop.SSH))
		}
	}
	return svctransfer.SessionSpec{
		ProfileID:       r.profileID,
		RestoreID:       r.sessionKey,
		GatewayScope:    r.gatewayScope,
		Endpoint:        catalog.CloneEndpoint(r.fileEndpoint),
		ConnectionID:    r.groupID,
		ConnectionSteps: steps,
	}
}

// Available reports whether the application is in PhaseReady and able to serve
// MCP requests. It checks app.BusinessReady() atomically without locking UI
// state, rejecting PhaseBooting, PhaseLocked, PhaseMigrating, and PhaseQuitting.
func (b *AppBackend) Available(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if b.app == nil {
		return ErrAppUnavailable
	}
	if err := b.app.Context().Err(); err != nil {
		return err
	}
	if !b.app.BusinessReady() {
		return ErrAppUnavailable
	}
	return nil
}

// Connections snapshots all catalog hosts as MCP connections, computing stable
// endpoint digests, capabilities, known host facts, and equivalent SSH/SFTP
// canonical groupings.
func (b *AppBackend) Connections(ctx context.Context) ([]Connection, error) {
	if err := b.Available(ctx); err != nil {
		return nil, err
	}
	conns, err := b.captureConnections(ctx)
	if err != nil {
		return nil, err
	}
	if b.ctrl != nil {
		b.ctrl.setCachedConnections(conns)
	}
	return conns, nil
}

type endpointIdentity struct {
	Mesh                                                        *profile.MeshConfig `json:",omitempty"`
	MeshKind                                                    string              `json:",omitempty"`
	Protocol, Host, User, Auth, KeyID, Revision, KeyFingerprint string
	Port                                                        int
	LegacyAlgorithms                                            bool `json:",omitempty"`
	Files                                                       *profile.FileOptions
	SOCKS                                                       *profile.SOCKSGateway    `json:",omitempty"`
	WireGuard                                                   *profile.WireGuardConfig `json:",omitempty"`
}

func (b *AppBackend) captureConnections(ctx context.Context) ([]Connection, error) {
	if err := b.Available(ctx); err != nil {
		return nil, err
	}
	cat := b.app.Catalog()
	snap := cat.Snapshot()
	keyFingerprints := make(map[string]string, len(snap.Keys))
	for _, k := range snap.Keys {
		keyFingerprints[k.ID] = k.Fingerprint
	}

	makeIdentity := func(ep profile.Endpoint) endpointIdentity {
		var options *profile.FileOptions
		if ep.Files != nil {
			cp := *ep.Files
			cp.LocalDir, cp.RemoteDir = "", ""
			options = &cp
		}
		return endpointIdentity{
			Protocol:         ep.Protocol,
			Host:             ep.Host,
			User:             ep.User,
			Auth:             ep.Auth,
			KeyID:            ep.KeyID,
			Revision:         ep.PasswordRevision,
			Port:             ep.Port,
			LegacyAlgorithms: ep.LegacyAlgorithms,
			Files:            options,
			KeyFingerprint:   keyFingerprints[ep.KeyID],
		}
	}

	connections := make([]Connection, 0, len(snap.Hosts))
	for _, rec := range snap.Hosts {
		ep := catalog.CloneEndpoint(rec.Endpoint)
		if !profile.SupportsFiles(ep.Protocol) {
			continue
		}
		protocol := ep.Protocol
		if protocol == "" {
			protocol = "ssh"
		}
		route, err := cat.CaptureGatewayRoute(ep)
		if err != nil {
			return nil, err
		}
		chain := make([]endpointIdentity, 0, len(route)+1)
		for _, hop := range route {
			switch {
			case hop.Mesh != nil:
				chain = append(chain, endpointIdentity{Mesh: hop.Mesh, MeshKind: hop.Kind})
			case hop.WG != nil:
				chain = append(chain, endpointIdentity{WireGuard: hop.WG})
			case hop.Kind == "socks5":
				chain = append(chain, endpointIdentity{SOCKS: hop.SOCKS})
			default:
				if hop.SSH == nil {
					return nil, errcode.New("messageInvalidSshGatewaySnapshot")
				}
				chain = append(chain, makeIdentity(*hop.SSH))
			}
		}
		chain = append(chain, makeIdentity(ep))
		data, err := json.Marshal(chain)
		if err != nil {
			return nil, err
		}
		digest := store.EndpointID(data)
		rt := buildConnectionRuntime(ep, route, protocol, digest)

		advertisedProtocol := protocol
		if advertisedProtocol == "ftp" && ep.Files != nil && ep.Files.FTPTLS != "" && ep.Files.FTPTLS != "none" {
			advertisedProtocol = "ftps"
		}

		// Leave CaseSensitive nil: remote filesystem case sensitivity is not
		// probed, so Service keeps its conservative OS-based matching default.
		c := Connection{runtime: rt, ConnectionInfo: ConnectionInfo{
			ID:             ep.ID,
			Name:           ep.Name,
			Protocol:       advertisedProtocol,
			Host:           ep.Host,
			Port:           ep.Port,
			User:           ep.User,
			Identity:       digest,
			CanonicalPaths: mcpCanonicalPaths(advertisedProtocol),
		}}
		if advertisedProtocol == "ssh" {
			facts := lookupHostFacts(snap.HostFacts, ep, route)
			platform := knownPlatform(ep, facts)
			c.OS = string(platform)
			if facts != nil && facts.Platform == platform {
				c.OSName, c.Arch, c.Shell = facts.OSName, facts.Arch, facts.Shell
			}
		}
		connections = append(connections, c)
	}

	b.groupConnections(ctx, connections)
	return connections, nil
}

func buildConnectionRuntime(ep profile.Endpoint, route []profile.GatewayHop, protocol, digest string) *connectionRuntime {
	capturedRoute := cloneGatewayHops(route)
	ep.GatewayRoute = &capturedRoute

	fileEndpoint := catalog.CloneEndpoint(ep)
	if protocol == "ssh" {
		fileEndpoint.Protocol = "sftp"
	}

	sessionKey := ep.ID + ":" + digest
	shortDigest := digest
	if len(shortDigest) > 16 {
		shortDigest = shortDigest[:16]
	}
	groupID := "mcp:" + ep.ID + ":" + shortDigest
	return &connectionRuntime{
		profileID:    ep.ID,
		sessionKey:   sessionKey,
		groupID:      groupID,
		gatewayScope: groupID,
		endpoint:     ep,
		fileEndpoint: fileEndpoint,
		route:        capturedRoute,
		digest:       digest,
	}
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

func lookupHostFacts(all map[string]hostinfo.Facts, ep profile.Endpoint, route []profile.GatewayHop) *hostinfo.Facts {
	if len(all) == 0 {
		return nil
	}
	if facts, ok := all[profile.HostFactsKey(route, ep)]; ok {
		cp := facts
		return &cp
	}
	return nil
}

func knownPlatform(ep profile.Endpoint, facts *hostinfo.Facts) hostinfo.Platform {
	if ep.SSH != nil && ep.SSH.Platform != "" {
		return hostinfo.Platform(ep.SSH.Platform)
	}
	if facts != nil {
		return facts.Platform
	}
	return ""
}

func (b *AppBackend) groupConnections(ctx context.Context, connections []Connection) {
	var sshIndices []int
	for i, c := range connections {
		if c.Protocol == "ssh" {
			sshIndices = append(sshIndices, i)
		}
	}
	slices.SortFunc(sshIndices, func(l, r int) int {
		return strings.Compare(connections[l].ID, connections[r].ID)
	})
	for i, c := range connections {
		if c.Protocol != "sftp" {
			continue
		}
		for _, index := range sshIndices {
			primary := connections[index]
			if b.sameMCPSSH(ctx, primary.runtime.endpoint, c.runtime.endpoint) {
				connections[i].CanonicalID = primary.ID
				break
			}
		}
	}
}

func (b *AppBackend) sameMCPSSH(ctx context.Context, left, right profile.Endpoint) bool {
	if left.Host != right.Host || left.Port != right.Port || left.User != right.User ||
		left.Auth != right.Auth || left.KeyID != right.KeyID || left.PasswordSaved != right.PasswordSaved ||
		!profile.SameRoute(left.GatewayRoute, right.GatewayRoute) {
		return false
	}
	if right.Files != nil && right.Files.Encoding != "" && !strings.EqualFold(right.Files.Encoding, "UTF-8") {
		return false
	}
	if !left.PasswordSaved {
		return true
	}
	if b.app == nil || b.app.Catalog() == nil {
		return false
	}
	if ctx == nil {
		ctx = b.app.Context()
	}
	first, firstErr := b.app.Catalog().SessionPassword(ctx, left.ID)
	second, secondErr := b.app.Catalog().SessionPassword(ctx, right.ID)
	if firstErr != nil || secondErr != nil {
		return false
	}
	fb, sb := []byte(first), []byte(second)
	defer clear(fb)
	defer clear(sb)
	return subtle.ConstantTimeCompare(fb, sb) == 1
}

// OpenFiles opens an SFTP/FTP fileclient.Client strictly within conn.ScopeMCP.
func (b *AppBackend) OpenFiles(ctx context.Context, c Connection) (fileclient.Client, error) {
	if err := b.Available(ctx); err != nil {
		return nil, err
	}
	rt, err := b.resolveRuntime(c)
	if err != nil {
		return nil, err
	}
	return b.app.Conn().OpenFiles(ctx, conn.ScopeMCP, rt.fileEndpointSpec())
}

// Exec runs one non-PTY command strictly within conn.ScopeMCP, reusing the
// ScopeMCP SSH transport shared with SFTP file tools for the same endpoint.
func (b *AppBackend) Exec(ctx context.Context, c Connection, command string, observe func(stderr bool, data []byte)) (sshclient.ExecResult, error) {
	if err := b.Available(ctx); err != nil {
		return sshclient.ExecResult{}, err
	}
	rt, err := b.resolveRuntime(c)
	if err != nil {
		return sshclient.ExecResult{}, err
	}
	return b.app.Conn().Exec(ctx, conn.ScopeMCP, rt.sshEndpointSpec(), command, observe)
}

// WriteText stages UTF-8 content locally and commits it atomically to remotePath
// via transfer.Service.ExecuteDirect so destination locks coordinate with queued
// transfers. Uncleaned remote temp files are persisted as CleanupOnly tasks.
func (b *AppBackend) WriteText(
	ctx context.Context,
	c Connection,
	remotePath, text, mode string,
	check func(context.Context, fileclient.Client, string) error,
) (result error) {
	if err := b.Available(ctx); err != nil {
		return err
	}
	rt, err := b.resolveRuntime(c)
	if err != nil {
		return err
	}
	name := path.Base(remotePath)
	if !svctransfer.SafeName(name) {
		return fs.ErrInvalid
	}
	stagingRoot := os.TempDir()
	if dataDir := b.app.Capabilities().DataDir; dataDir != "" {
		stagingRoot = filepath.Join(dataDir, "mcp-staging")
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

	batch := &svctransfer.Batch{}
	batch.Policy.Store(1)
	job := &svctransfer.Job{
		SourcePath:     file.Name(),
		TargetPath:     path.Dir(remotePath),
		Name:           name,
		Batch:          batch,
		Temporary:      make(map[string]struct{}),
		DestinationKey: fmt.Sprintf("%q/%q/%q/%d", rt.fileEndpoint.Protocol, c.User, strings.ToLower(c.Host), c.Port),
		MCPCheck: func(ctx context.Context, source, target fileclient.Client, node *svctransfer.Node, destination string) error {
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

	err = b.app.Transfer().ExecuteDirect(ctx, job, local, remote)
	if err != nil && len(job.Temporary) > 0 {
		err = errors.Join(err, remote.Close())
		remote = nil
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		cleanupClient, cleanupErr := b.OpenFiles(cleanupCtx, c)
		if cleanupErr == nil {
			cleanupErr = errors.Join(svctransfer.Cleanup(cleanupCtx, cleanupClient, job), cleanupClient.Close())
		}
		cancel()
		err = errors.Join(err, cleanupErr)
		if len(job.Temporary) > 0 {
			err = errors.Join(err, b.keepWriteCleanup(ctx, c, rt, job, dir, err))
		}
	}
	return err
}

func (b *AppBackend) keepWriteCleanup(
	ctx context.Context,
	c Connection,
	rt *connectionRuntime,
	job *svctransfer.Job,
	root string,
	cause error,
) error {
	saveCtx, cancel := context.WithTimeout(b.app.Context(), 30*time.Second)
	defer cancel()
	db := b.app.Store()
	if db == nil {
		return b.service.FailStorage(app.ErrNotBooted)
	}
	operationID, _ := OperationID(ctx)
	op, err := db.MCPOperation(saveCtx, operationID)
	if err != nil {
		return b.service.FailStorage(err)
	}
	_, err = b.app.Transfer().EnqueueCleanup(svctransfer.CleanupRequest{
		Context: saveCtx,
		Session: rt.transferSessionSpec(),
		Job:     job,
		MCP: svctransfer.MCPMeta{
			KeyID:              op.KeyID,
			OperationID:        op.ID,
			ConnectionID:       c.ID,
			PolicyConnectionID: c.CanonicalID,
			Identity:           c.Identity,
			LocalRoot:          root,
			Conflict:           "overwrite",
			CleanupOnly:        true,
			CreatedAt:          time.Now().UTC(),
		},
		Cause: cause,
	})
	if err != nil {
		return b.service.FailStorage(err)
	}
	return errcode.New("messageAnOwnedTemporaryFileStillNeedsCleanupACleanupTaskHasBeenSaved")
}

// Enqueue validates source policy and path safety before adding an OwnerMCP
// background transfer task to the shared app.Transfer() queue.
func (b *AppBackend) Enqueue(ctx context.Context, request TransferRequest) (store.MCPTask, error) {
	if !svctransfer.ValidPaths(request.LocalPath, request.RemotePath) {
		return store.MCPTask{}, errcode.New("messageTransferPathEncodingInvalid")
	}
	if err := b.Available(ctx); err != nil {
		return store.MCPTask{}, err
	}
	dirs := request.Key.UploadDirs
	if request.Download {
		dirs = request.Key.DownloadDirs
	}
	root := matchingLocalRoot(dirs, request.LocalPath)
	if root == "" {
		return store.MCPTask{}, fs.ErrPermission
	}

	checkSource := func(side, p string, client fileclient.Client, stat func() (fileclient.Entry, error)) (fileclient.Entry, error) {
		check := func(action string) error {
			return b.service.CheckFileForConnection(ctx, request.Key.ID, request.Connection, side, p, action, client, request.Connection.CanonicalID)
		}
		// Enforce browse policy before probing existence so protected missing
		// paths return intercepted instead of leaking ErrNotExist.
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
		entry, err = checkSource("remote", request.RemotePath, client, func() (fileclient.Entry, error) {
			return client.Stat(ctx, request.RemotePath)
		})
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
			return fileclient.Entry{
				Name:      info.Name(),
				Size:      info.Size(),
				Directory: info.IsDir(),
				Symlink:   info.Mode()&os.ModeSymlink != 0,
				Mode:      info.Mode(),
				ModeKnown: true,
				Modified:  info.ModTime(),
			}, nil
		})
		if err != nil {
			return store.MCPTask{}, err
		}
	}
	if entry.Symlink || (!entry.Directory && entry.ModeKnown && !entry.Mode.IsRegular()) {
		return store.MCPTask{}, fs.ErrInvalid
	}

	if b.app.SiteDeletionPending(request.Connection.ID) || !b.app.Catalog().HasHost(request.Connection.ID) {
		return store.MCPTask{}, errcode.New("sessionUnavailableForTransfer")
	}
	if !b.app.BusinessReady() || !b.service.Accepting() {
		return store.MCPTask{}, errcode.New("messageTheTransferQueueIsUnavailableOrAtCapacity")
	}
	rt, err := b.resolveRuntime(request.Connection)
	if err != nil {
		return store.MCPTask{}, err
	}

	source, target := request.LocalPath, request.RemotePath
	if request.Download {
		source, target = request.RemotePath, request.LocalPath
	}

	now := time.Now().UTC()
	acceptCtx, cancel := context.WithTimeout(b.app.Context(), 30*time.Second)
	defer cancel()

	meta := &svctransfer.MCPMeta{
		KeyID:              request.Key.ID,
		OperationID:        request.Operation.ID,
		ConnectionID:       request.Connection.ID,
		PolicyConnectionID: request.Connection.CanonicalID,
		Identity:           request.Connection.Identity,
		LocalRoot:          root,
		Conflict:           request.Conflict,
		CreatedAt:          now,
	}
	if err := ctx.Err(); err != nil {
		return store.MCPTask{}, err
	}
	if scope, _ := ctx.Value(fileApprovalKey{}).(*fileApprovalScope); scope != nil && len(scope.approved) != 0 {
		b.sourceApprovals.Store(meta.OperationID, scope.approved)
	}
	taskSnap, err := b.app.Transfer().Enqueue(svctransfer.EnqueueRequest{
		Context:        acceptCtx,
		Owner:          svctransfer.OwnerMCP,
		Session:        rt.transferSessionSpec(),
		SourceRemote:   request.Download,
		SourcePath:     source,
		TargetPath:     target,
		ConflictPolicy: request.Conflict,
		MCP:            meta,
		WaitDurable:    true,
		Entry: fileclient.Entry{
			Name:        svctransfer.Base(request.Download, source),
			Size:        entry.Size,
			Directory:   entry.Directory,
			Symlink:     entry.Symlink,
			Modified:    entry.Modified,
			Permissions: entry.Permissions,
			Owner:       entry.Owner,
		},
	})
	if err != nil {
		b.sourceApprovals.Delete(meta.OperationID)
		return store.MCPTask{}, err
	}

	return store.MCPTask{
		ID:           taskSnap.ID,
		KeyID:        meta.KeyID,
		OperationID:  meta.OperationID,
		ConnectionID: meta.ConnectionID,
		State:        "queued",
		Total:        max(entry.Size, 0),
		CreatedAt:    now,
		UpdatedAt:    now,
	}, nil
}

// ControlTask pauses, resumes, or cancels one OwnerMCP task in app.Transfer().
func (b *AppBackend) ControlTask(ctx context.Context, id int, action string) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if action == "resume" {
		if !b.service.Accepting() {
			return errcode.New("messageTheMcpServiceIsOffThisTaskCannotBeResumed")
		}
		if err := b.Available(ctx); err != nil {
			return err
		}
	}
	var err error
	switch action {
	case "cancel":
		err = b.app.Transfer().Remove(id, svctransfer.OwnerMCP)
	case "pause":
		err = b.app.Transfer().Pause(id, svctransfer.OwnerMCP)
	case "resume":
		err = b.app.Transfer().Resume(id, svctransfer.OwnerMCP)
	default:
		return errors.New("unknown task action")
	}
	if errors.Is(err, svctransfer.ErrTaskNotFound) {
		return nil
	}
	return err
}

// Quiesce pauses or cancels non-cleanup OwnerMCP transfer tasks, retaining
// still-authorized tasks when keyID is active and grants were only narrowed.
func (b *AppBackend) Quiesce(ctx context.Context, keyID string, pause bool) error {
	if ctx == nil {
		ctx = b.app.Context()
	}
	if keyID == "" {
		return b.app.Transfer().QuiesceByMCPKey("", pause)
	}
	db := b.app.Store()
	if db == nil {
		return app.ErrNotBooted
	}
	key, err := db.MCPKey(ctx, keyID)
	if err != nil {
		return err
	}
	return b.app.Transfer().QuiesceByMCPKeyFilter(keyID, pause, func(task svctransfer.TaskSnapshot) bool {
		return key.State == "active" && mcpTaskAllowed(key, task)
	})
}

func mcpTaskAllowed(key store.MCPKey, task svctransfer.TaskSnapshot) bool {
	for _, g := range key.Grants {
		if g.ConnectionID == task.MCPConnectionID && g.EndpointDigest == task.MCPIdentity &&
			((task.SourceRemote && g.Read) || (!task.SourceRemote && g.Write)) {
			local, dirs := task.SourcePath, key.UploadDirs
			if task.SourceRemote {
				local, dirs = task.TargetPath, key.DownloadDirs
			}
			if matchingLocalRoot(dirs, local) != "" {
				return true
			}
		}
	}
	return false
}

func matchingLocalRoot(dirs []string, localPath string) string {
	for _, dir := range dirs {
		if rel, err := filepath.Rel(dir, localPath); err == nil && filepath.IsLocal(rel) {
			return dir
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			if rel, err := filepath.Rel(resolved, localPath); err == nil && filepath.IsLocal(rel) {
				return resolved
			}
		}
	}
	return ""
}

// ---------- Transfer Policy Enforcement & Audit Hooks ----------

func (b *AppBackend) authorizeTransfer(ctx context.Context, task svctransfer.TaskSnapshot, identityErrCode errcode.Code) (store.MCPKey, Connection, error) {
	capability := "write"
	if task.SourceRemote {
		capability = "read"
	}
	key, connection, err := b.service.Authorize(ctx, task.MCPKeyID, task.MCPConnectionID, capability)
	if err != nil {
		return store.MCPKey{}, Connection{}, err
	}
	if connection.Identity != task.MCPIdentity {
		text := errcode.Key(identityErrCode)
		return store.MCPKey{}, Connection{}, &Failure{
			Code:    "permission_denied",
			Message: text.String(),
			Text:    text,
		}
	}
	return key, connection, nil
}

func (b *AppBackend) preflightTransfer(ctx context.Context, task svctransfer.TaskSnapshot) error {
	key, _, err := b.authorizeTransfer(ctx, task, errcode.Code("messageTheTaskSConnectionIdentityHasChanged"))
	if err != nil {
		return err
	}
	local := task.SourcePath
	if task.SourceRemote {
		local = task.TargetPath
	}
	_, err = AuthorizeLocal(key, local, task.SourceRemote)
	return err
}

func (b *AppBackend) checkTransfer(ctx context.Context, task svctransfer.TaskSnapshot, name, side, action string, client fileclient.Client) error {
	key, connection, err := b.authorizeTransfer(ctx, task, errcode.Code("messageTheTransferEndpointIdentityHasChangedAuthorizationIsRequiredAgain"))
	if err != nil {
		return err
	}
	if side == "local" {
		if _, err := AuthorizeLocal(key, name, task.SourceRemote); err != nil {
			return err
		}
	}
	return b.service.CheckFileForConnection(ctx, task.MCPKeyID, connection, side, name, action, client, task.MCPConnectionID, task.MCPPolicyConnectionID)
}

func (b *AppBackend) checkTransferNode(
	ctx context.Context,
	task svctransfer.TaskSnapshot,
	source, target fileclient.Client,
	node *svctransfer.Node,
	destination string,
) error {
	sourceSide, targetSide := "local", "remote"
	paths := transferPaths{local: node.Source, remote: destination}
	if task.SourceRemote {
		sourceSide, targetSide = "remote", "local"
		paths.local, paths.remote = destination, node.Source
	}
	ctx = context.WithValue(ctx, transferPathsKey{}, paths)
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
	// Non-overwriting transfers commit exclusively. A competing file that
	// appears after selection is resolved by the transfer engine at commit.
	if err == nil && (node.Approved != nil || svctransfer.ConflictAction(task.BatchPolicy) == svctransfer.ConflictOverwrite) {
		action = "write"
	}
	node.MCPPath, node.MCPSide, node.MCPAction = destination, targetSide, action
	if err := b.checkTransfer(ctx, task, destination, targetSide, action, target); err != nil {
		return err
	}
	db := b.app.Store()
	if db == nil {
		return b.service.FailStorage(app.ErrNotBooted)
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := db.MCPAddFile(auditCtx, store.MCPFileEvent{
		OperationID: task.MCPOperationID,
		Path:        destination,
		Side:        targetSide,
		Action:      action,
		Status:      "running",
		At:          time.Now().UTC(),
	}); err != nil {
		return b.service.FailStorage(err)
	}
	return nil
}

func (b *AppBackend) finishTransferNode(ctx context.Context, task svctransfer.TaskSnapshot, node *svctransfer.Node, result error) error {
	if err := b.app.RecordMCPTransferNode(ctx, task, node, result); err != nil {
		return b.service.FailStorage(err)
	}
	return nil
}

type mcpSourceClient struct {
	fileclient.Client
	b       *AppBackend
	task    svctransfer.TaskSnapshot
	side    string
	entries int
}

func (b *AppBackend) sourceClient(task svctransfer.TaskSnapshot, client fileclient.Client) fileclient.Client {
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
		err = errcode.New("messageMcpDirectoryLimitExceededEntriesPerDirectoryPerTask")
	}
	if auditErr := c.b.service.FileEvent(context.WithoutCancel(ctx), c.task.MCPOperationID, name, c.side, "browse", err, 0); auditErr != nil {
		err = errors.Join(err, auditErr)
	}
	if err == nil {
		db := c.b.app.Store()
		if db == nil {
			return nil, c.b.service.FailStorage(app.ErrNotBooted)
		}
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		events := make([]store.MCPFileEvent, 0, len(entries))
		now := time.Now().UTC()
		for _, entry := range entries {
			status := "pending"
			if entry.Symlink {
				status = "skipped"
			}
			events = append(events, store.MCPFileEvent{
				OperationID: c.task.MCPOperationID,
				Path:        svctransfer.Join(c.task.SourceRemote, name, entry.Name),
				Side:        c.side,
				Action:      "enumerated",
				Status:      status,
				At:          now,
			})
		}
		if addErr := db.MCPAddFiles(auditCtx, events); addErr != nil {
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
	return &mcpReadStream{
		ReadCloser: reader,
		done: func(size int64, result error) error {
			return c.b.service.FileEvent(context.WithoutCancel(ctx), c.task.MCPOperationID, name, c.side, "read", result, size)
		},
	}, nil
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

func (b *AppBackend) resolveRuntime(c Connection) (*connectionRuntime, error) {
	if c.runtime != nil {
		return c.runtime, nil
	}
	if b.app == nil || b.app.Catalog() == nil || c.ID == "" {
		return nil, errcode.New("sessionUnavailableForTransfer")
	}
	rec, ok := b.app.Catalog().HostByID(c.ID)
	if !ok {
		return nil, errcode.New("sessionUnavailableForTransfer")
	}
	ep := catalog.CloneEndpoint(rec.Endpoint)
	if !profile.SupportsFiles(ep.Protocol) {
		return nil, errcode.New("sessionUnavailableForTransfer")
	}
	protocol := ep.Protocol
	if protocol == "" {
		protocol = "ssh"
	}
	route, err := b.app.Catalog().CaptureGatewayRoute(ep)
	if err != nil {
		return nil, err
	}
	digest := c.Identity
	if digest == "" {
		digest = ep.ID
	}
	return buildConnectionRuntime(ep, route, protocol, digest), nil
}

func (b *AppBackend) enrichTransferContext(ctx context.Context, task svctransfer.TaskSnapshot) context.Context {
	details := ApprovalDetails{Tool: "files_upload", LocalPath: task.SourcePath, RemotePath: task.TargetPath}
	if task.SourceRemote {
		details = ApprovalDetails{Tool: "files_download", LocalPath: task.TargetPath, RemotePath: task.SourcePath}
	}
	details.Conflict = task.MCPConflict
	ctx = WithOperation(ctx, task.MCPOperationID, task.ID)
	scope := &fileApprovalScope{identity: task.MCPIdentity, details: details}
	if approved, ok := b.sourceApprovals.LoadAndDelete(task.MCPOperationID); ok {
		scope.approved = approved.(map[fileAccess]policyDecision)
	}
	return context.WithValue(ctx, fileApprovalKey{}, scope)
}

func classifyTransferOutcome(_ svctransfer.TaskSnapshot, doneBytes int64, err error) string {
	var failure *Failure
	if errors.As(err, &failure) && failure.Code == "intercepted" {
		if doneBytes > 0 {
			return "partial_intercepted"
		}
		return "intercepted"
	}
	return ""
}

func mcpTaskSnapshot(task svctransfer.TaskSnapshot, result error) store.MCPTask {
	state := map[svctransfer.State]string{
		svctransfer.Queued:  "queued",
		svctransfer.Running: "running",
		svctransfer.Paused:  "paused",
		svctransfer.Done:    "completed",
		svctransfer.Failed:  "failed",
	}[task.State]
	if task.State == svctransfer.Failed && task.MCPOutcome != "" {
		state = task.MCPOutcome
	}
	if task.RemoveRequested {
		state = "cancelled"
		if task.MCPFinalizedAt.IsZero() && (task.Active || task.CleanupPending) {
			state = "cancel_requested"
		}
	}
	if task.MCPCleanupOnly {
		state = "cleanup_pending"
		if task.Active {
			state = "cleaning"
		} else if !task.HasTemporary {
			state = "completed"
		}
	}
	message := task.ErrorText.String()
	if result != nil && task.State != svctransfer.Paused {
		message = result.Error()
	}
	if task.MCPCleanupOnly && state == "completed" {
		message = ""
	}
	done := max(task.Transferred, 0)
	total := max(task.Total, done)
	return store.MCPTask{
		ID:           task.ID,
		KeyID:        task.MCPKeyID,
		OperationID:  task.MCPOperationID,
		ConnectionID: task.MCPConnectionID,
		State:        state,
		Error:        message,
		Done:         done,
		Total:        total,
		CreatedAt:    task.MCPCreatedAt,
		UpdatedAt:    time.Now().UTC(),
	}
}

func cloneConnectionInfo(c ConnectionInfo) ConnectionInfo {
	if c.CaseSensitive != nil {
		v := *c.CaseSensitive
		c.CaseSensitive = &v
	}
	if c.CanonicalPaths != nil {
		v := *c.CanonicalPaths
		c.CanonicalPaths = &v
	}
	return c
}

func cloneGatewayHops(hops []profile.GatewayHop) []profile.GatewayHop {
	if hops == nil {
		return nil
	}
	out := make([]profile.GatewayHop, len(hops))
	for i, hop := range hops {
		out[i] = hop
		if hop.SSH != nil {
			ep := catalog.CloneEndpoint(*hop.SSH)
			out[i].SSH = &ep
		}
		if hop.SOCKS != nil {
			s := *hop.SOCKS
			out[i].SOCKS = &s
		}
		if hop.Mesh != nil {
			out[i].Mesh = hop.Mesh.Clone()
		}
		if hop.WG != nil {
			wg := *hop.WG
			wg.Addresses = slices.Clone(hop.WG.Addresses)
			wg.AllowedIPs = slices.Clone(hop.WG.AllowedIPs)
			wg.DNS = slices.Clone(hop.WG.DNS)
			out[i].WG = &wg
		}
	}
	return out
}
