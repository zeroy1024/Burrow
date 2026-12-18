package conn

import (
	"context"
	"errors"
	"net"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	sshsession "github.com/zeroy1024/Burrow/internal/infra/session"
	"github.com/zeroy1024/Burrow/internal/infra/sshclient"
)

func openSFTPManaged(
	clientCtx context.Context,
	cancelClient context.CancelFunc,
	connection *sshclient.Connection,
	opts fileclient.SFTPOptions,
) (fileclient.Client, error) {
	setupCtx, cancelSetup := context.WithTimeout(clientCtx, defaultSFTPSetupBudget)
	defer cancelSetup()

	stopSetup := context.AfterFunc(setupCtx, cancelClient)
	var client fileclient.Client
	var err error
	for {
		if err = connection.WaitChannelReady(setupCtx); err != nil {
			break
		}
		if err = fileclient.WaitSFTPReady(setupCtx, connection); err != nil {
			break
		}
		client, err = fileclient.NewSFTP(clientCtx, connection, opts)
		if !errors.Is(err, sshclient.ErrChannelPending) && !errors.Is(err, fileclient.ErrSFTPInitPending) {
			break
		}
	}
	// The setup budget bounds waits and initialization while the established
	// SFTP subsystem keeps its lifetime bound to clientCtx until Close.
	stopSetup()
	setupErr := setupCtx.Err()
	if setupErr != nil {
		err = setupErr
	}
	if err != nil {
		cancelClient()
		if client != nil {
			err = errors.Join(err, client.Close())
			client = nil
		}
		return nil, err
	}
	return client, nil
}

func defaultOpenSFTP(ctx context.Context, connection *sshclient.Connection, opts fileclient.SFTPOptions) (fileclient.Client, error) {
	setupCtx, cancelSetup := context.WithTimeout(ctx, defaultSFTPSetupBudget)
	defer cancelSetup()

	var client fileclient.Client
	var err error
	for {
		if err = connection.WaitChannelReady(setupCtx); err != nil {
			break
		}
		if err = fileclient.WaitSFTPReady(setupCtx, connection); err != nil {
			break
		}
		client, err = fileclient.NewSFTP(ctx, connection, opts)
		if !errors.Is(err, sshclient.ErrChannelPending) && !errors.Is(err, fileclient.ErrSFTPInitPending) {
			break
		}
	}
	if setupErr := setupCtx.Err(); setupErr != nil {
		err = setupErr
	}
	if err != nil {
		if client != nil {
			err = errors.Join(err, client.Close())
			client = nil
		}
		return nil, err
	}
	return client, nil
}

// OpenFiles opens an independent SFTP subsystem (sharing the scope's SSH
// connection group transport) or FTP/FTPS control connection (using the shared
// gatewayPool and Service's internal ftpSecret cache).
//
// The returned fileclient.Client is never wrapped so all optional fileclient
// capability interfaces remain directly assertable. Canceling ctx, calling
// client.Close(), or closing the target scope/profile terminates the client.
func (s *Service) OpenFiles(ctx context.Context, scope Scope, spec EndpointSpec) (fileclient.Client, error) {
	scope = normalizeScope(scope)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	spec = cloneSpec(spec)
	protocol := strings.ToLower(spec.Endpoint.Protocol)
	if protocol == "ftp" || protocol == "ftps" {
		return s.openFTP(ctx, scope, spec)
	}
	if !profile.SupportsFiles(protocol) {
		return nil, errcode.New("messageInvalidTransferSessionProtocol")
	}
	return s.openSFTPFile(ctx, scope, spec)
}

// HasCachedFTPPassword reports whether an in-memory FTP password is already
// cached for (scope, spec) without performing any I/O.
func (s *Service) HasCachedFTPPassword(scope Scope, spec EndpointSpec) bool {
	scope = normalizeScope(scope)
	ep := spec.Endpoint
	host := strings.Trim(ep.Host, "[]")
	updatedUnix := ep.UpdatedAt.UnixNano()

	s.mu.Lock()
	defer s.mu.Unlock()
	for k, secret := range s.ftpSecrets {
		if secret == "" {
			continue
		}
		if k.scope == scope &&
			k.groupID == spec.GroupID &&
			k.profileID == spec.ProfileID &&
			k.host == host &&
			k.port == ep.Port &&
			k.user == ep.User &&
			k.auth == ep.Auth &&
			k.passwordSaved == ep.PasswordSaved &&
			k.passwordRevision == ep.PasswordRevision &&
			k.updatedAtUnix == updatedUnix {
			return true
		}
	}
	return false
}

func makeFTPSecretKey(scope Scope, spec EndpointSpec, plan sshDialPlan) ftpSecretKey {
	ep := spec.Endpoint
	return ftpSecretKey{
		scope:            scope,
		groupID:          spec.GroupID,
		profileID:        spec.ProfileID,
		host:             strings.Trim(ep.Host, "[]"),
		port:             ep.Port,
		user:             ep.User,
		auth:             ep.Auth,
		passwordSaved:    ep.PasswordSaved,
		passwordRevision: ep.PasswordRevision,
		updatedAtUnix:    ep.UpdatedAt.UnixNano(),
		routeIdentity:    gatewayRuntimeKey(plan.route, plan.steps, plan.gatewayScope),
	}
}

func (s *Service) openFTP(ctx context.Context, scope Scope, spec EndpointSpec) (fileclient.Client, error) {
	if err := profile.ValidateRoute(spec.Route); err != nil {
		return nil, err
	}

	clientCtx, cancelClient := context.WithCancel(ctx)
	tf := &trackedFile{scope: scope, profileID: spec.ProfileID, groupID: spec.GroupID, cancel: cancelClient}
	for _, hop := range spec.Route {
		tf.gatewayIDs = append(tf.gatewayIDs, hop.ID)
		if hop.SSH != nil {
			if hop.SSH.ID != "" {
				tf.profileRef = append(tf.profileRef, hop.SSH.ID)
			}
			if hop.SSH.KeyID != "" {
				tf.keyIDs = append(tf.keyIDs, hop.SSH.KeyID)
			}
		}
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancelClient()
		return nil, ErrServiceClosed
	}
	epoch := s.credentialEpoch
	s.activeFiles[tf] = struct{}{}
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()

	stopServiceCancel := context.AfterFunc(s.ctx, cancelClient)
	var releaseGateway func()
	var client fileclient.Client
	handedOff := false
	defer func() {
		if handedOff {
			return
		}
		stopServiceCancel()
		cancelClient()
		if client != nil {
			client.Close()
		}
		if releaseGateway != nil {
			releaseGateway()
		}
		s.runSerialized(func() { delete(s.activeFiles, tf) })
	}()

	gatewayScope := spec.GatewayScope
	if gatewayScope == "" && scope == ScopeMCP {
		gatewayScope = "mcp:" + spec.ProfileID
	}
	plan, err := s.captureRoutePlan(clientCtx, spec.Route, gatewayScope)
	if err != nil {
		return nil, err
	}
	options := profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "none"}
	if spec.Endpoint.Files != nil {
		options = *spec.Endpoint.Files
		if options.Encoding == "" {
			options.Encoding = "UTF-8"
		}
		if options.FTPMode == "" {
			options.FTPMode = "passive"
		}
		if options.FTPTLS == "" {
			options.FTPTLS = "none"
		}
	}
	if len(plan.route) > 0 && options.FTPMode == "active" {
		return nil, errcode.New("messageActiveFtpDoesNotSupportGatewaysSelectPassiveMode")
	}

	secretKey := makeFTPSecretKey(scope, spec, plan)
	s.mu.Lock()
	for _, step := range plan.steps {
		if step.key.ID != "" {
			tf.keyIDs = append(tf.keyIDs, step.key.ID)
		}
	}
	cachedSecret := s.ftpSecrets[secretKey]
	s.mu.Unlock()

	dial, releaseGateway, err := s.dialGatewayChain(clientCtx, scope, plan)
	if err != nil {
		return nil, err
	}

	userName := spec.Endpoint.User
	secret := ""
	if spec.Endpoint.Auth == "anonymous" {
		userName, secret = "anonymous", "anonymous@"
	} else {
		switch {
		case spec.TempPassword != nil:
			secret = *spec.TempPassword
		case cachedSecret != "":
			secret = cachedSecret
		case spec.Endpoint.PasswordSaved && s.secrets != nil:
			secret, err = s.secrets.SessionPassword(clientCtx, spec.ProfileID, spec.Endpoint.PasswordRevision)
			if isSecretNotFound(err) {
				err = nil
				secret = ""
			}
		}
		if err == nil && secret == "" {
			addr := userName + "@" + net.JoinHostPort(strings.Trim(spec.Endpoint.Host, "[]"), strconv.Itoa(spec.Endpoint.Port))
			reply, promptErr := s.promptAuth(clientCtx, AuthPromptRequest{
				Kind:      AuthPromptFTPPassword,
				Scope:     scope,
				ProfileID: spec.ProfileID,
				Address:   addr,
				Title:     errcode.Key("messageEnterFtpPassword"),
			})
			if promptErr != nil {
				err = promptErr
			} else if !reply.Accepted {
				err = ErrCanceled
			} else {
				secret = reply.Secret
			}
		}
	}
	if err != nil {
		return nil, err
	}

	dialCtx := dial
	if dialCtx == nil && s.customBaseDial {
		dialCtx = s.baseDial
	}
	client, err = s.dialFTP(clientCtx, fileclient.FTPConfig{
		DialContext: dialCtx,
		Host:        strings.Trim(spec.Endpoint.Host, "[]"),
		Port:        spec.Endpoint.Port,
		User:        userName,
		Password:    secret,
		TLSMode:     options.FTPTLS,
		Mode:        options.FTPMode,
		Encoding:    options.Encoding,
	})
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if _, tracked := s.activeFiles[tf]; !tracked || clientCtx.Err() != nil {
		s.mu.Unlock()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrServiceClosed
	}
	tf.client = client

	// Cache the verified FTP password in memory only if no credential clear or
	// scope/profile eviction raced with this dial.
	if spec.Endpoint.Auth != "anonymous" && secret != "" && s.credentialEpoch == epoch {
		s.ftpSecrets[secretKey] = secret
	}
	secret = ""
	s.rev++
	_ = s.goWorkerLocked(func() {
		defer stopServiceCancel()
		defer cancelClient()
		defer releaseGateway()
		select {
		case <-clientCtx.Done():
			client.Close()
		case <-client.Done():
		}
		s.runSerialized(func() {
			delete(s.activeFiles, tf)
		})
	})
	handedOff = true
	s.mu.Unlock()
	s.notifyDirty()
	return client, nil
}

func (s *Service) openSFTPFile(ctx context.Context, scope Scope, spec EndpointSpec) (fileclient.Client, error) {
	plan, planKey, err := s.captureEndpointPlan(ctx, scope, spec)
	if err != nil {
		return nil, err
	}
	override := sshSecretsOverride{password: spec.TempPassword, passphrase: spec.TempPassphrase}
	encoding := "UTF-8"
	if spec.Endpoint.Files != nil && spec.Endpoint.Files.Encoding != "" {
		encoding = spec.Endpoint.Files.Encoding
	}

	type fileOutcome struct {
		client fileclient.Client
		err    error
	}
	readyCh := make(chan fileOutcome, 1)
	var resolveOnce sync.Once
	resolve := func(out fileOutcome) {
		resolveOnce.Do(func() { readyCh <- out })
	}

	clientCtx, cancelClient := context.WithCancel(ctx)

	var (
		group       *connGroup
		req         *sshsession.Request
		dispatched  bool
		decremented bool
	)

	finishFileAccountingLocked := func() {
		if !decremented {
			decremented = true
			group.activeFiles--
			s.pruneGroupIfIdleLocked(group)
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancelClient()
		return nil, ErrServiceClosed
	}
	group = s.resolveOrCreateGroupLocked(scope, spec, plan, planKey)
	group.activeFiles++
	stopGroupCancel := context.AfterFunc(group.ctx, cancelClient)

	req = &sshsession.Request{Context: clientCtx}
	req.Failed = func(err error) {
		// Runs under Service.mu. Resolve before pruning cancels group.ctx so
		// callers always observe the real dial failure.
		group.lastErr = err
		resolve(fileOutcome{err: err})
		finishFileAccountingLocked()
	}
	req.Ready = func(connection *sshclient.Connection) {
		// Runs under Service.mu.
		dispatched = true
		group.serverVer = connection.ServerVersion()
		group.lastErr = nil
		if !s.goWorkerLocked(func() {
			var client fileclient.Client
			var openErr error
			if s.customOpenSFTP {
				client, openErr = s.openSFTP(clientCtx, connection, fileclient.SFTPOptions{Encoding: encoding})
			} else {
				client, openErr = openSFTPManaged(clientCtx, cancelClient, connection, fileclient.SFTPOptions{Encoding: encoding})
			}
			s.mu.Lock()
			if openErr != nil || s.closed || group.closed || clientCtx.Err() != nil {
				if openErr == nil {
					openErr = ctx.Err()
					if openErr == nil {
						openErr = ErrServiceClosed
					}
				}
				resolve(fileOutcome{err: openErr})
				req.Complete()
				finishFileAccountingLocked()
				s.rev++
				s.mu.Unlock()
				if client != nil {
					client.Close()
				}
				stopGroupCancel()
				cancelClient()
				s.notifyDirty()
				return
			}
			req.Complete()
			tf := &trackedFile{
				scope:          scope,
				profileID:      spec.ProfileID,
				groupID:        group.id,
				sharesSSHGroup: true,
				client:         client,
				cancel:         cancelClient,
			}
			s.activeFiles[tf] = struct{}{}
			s.rev++
			watched := s.goWorkerLocked(func() {
				defer stopGroupCancel()
				defer cancelClient()
				select {
				case <-clientCtx.Done():
					client.Close()
				case <-client.Done():
				}
				s.runSerialized(func() {
					delete(s.activeFiles, tf)
					finishFileAccountingLocked()
				})
			})
			if !watched {
				delete(s.activeFiles, tf)
				finishFileAccountingLocked()
				s.mu.Unlock()
				stopGroupCancel()
				cancelClient()
				client.Close()
				resolve(fileOutcome{err: ErrServiceClosed})
				return
			}
			s.mu.Unlock()
			resolve(fileOutcome{client: client})
			s.notifyDirty()
		}) {
			req.Complete()
			finishFileAccountingLocked()
			resolve(fileOutcome{err: ErrServiceClosed})
		}
	}

	dial := group.transport.Acquire(group.ctx, req)
	if dial != nil {
		if !s.goWorkerLocked(func() { s.runGroupDial(group, dial, override) }) {
			req.Cancel()
			finishFileAccountingLocked()
			s.mu.Unlock()
			stopGroupCancel()
			cancelClient()
			return nil, ErrServiceClosed
		}
	}
	s.rev++
	s.mu.Unlock()
	s.notifyDirty()

	stopCancel := context.AfterFunc(clientCtx, func() {
		s.runSerialized(func() {
			req.Cancel()
			if !dispatched {
				finishFileAccountingLocked()
			}
		})
	})
	defer stopCancel()

	var out fileOutcome
	select {
	case out = <-readyCh:
	case <-ctx.Done():
		out.err = ctx.Err()
	case <-group.ctx.Done():
		select {
		case out = <-readyCh:
		default:
			out.err = ErrServiceClosed
		}
	}
	if out.err != nil {
		stopGroupCancel()
		cancelClient()
		s.runSerialized(func() {
			req.Cancel()
			if !dispatched {
				finishFileAccountingLocked()
			}
		})
	}
	return out.client, out.err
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
