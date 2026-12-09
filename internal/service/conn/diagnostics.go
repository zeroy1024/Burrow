package conn

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/internal/infra/wggateway"
	"golang.org/x/crypto/ssh/knownhosts"
	"golang.org/x/net/proxy"
)

// TestConnection performs a one-shot end-to-end connection probe (SSH + host
// facts, SFTP directory read, or FTP/FTPS directory read) using the exact same
// gateway dialer, secret provider, host-key verification, and Ch3 Prompter as
// live sessions, without touching pooled terminal/MCP transports.
func (s *Service) TestConnection(ctx context.Context, spec EndpointSpec) ConnectionTestResult {
	startedAt := time.Now()
	result := ConnectionTestResult{}

	if err := s.checkOpen(); err != nil {
		result.Elapsed = time.Since(startedAt)
		result.Err = err
		result.Summary = errcode.Key(ClassifyConnectionError(err))
		result.Detail = errcode.RawText(fmt.Sprintf("%s\n%dms", err.Error(), result.Elapsed.Milliseconds()))
		return result
	}

	spec = cloneSpec(spec)
	protocol := strings.ToLower(spec.Endpoint.Protocol)
	var password, passphrase string
	if spec.TempPassword != nil {
		password = *spec.TempPassword
	}
	if spec.TempPassphrase != nil {
		passphrase = *spec.TempPassphrase
	}

	ephemeralScope := s.nextEphemeralID("conn-test:")
	spec.GatewayScope = ephemeralScope
	plan, _, planErr := s.captureEndpointPlan(ctx, ScopeTerminal, spec)

	timeout := 10 * time.Second
	interactive := protocol != "ftp" && protocol != "ftps" || (spec.Endpoint.Auth == "password" && password == "")
	if interactive || len(plan.route) > 0 {
		timeout = s.setupTimeout
	}
	testCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	stopService := context.AfterFunc(s.ctx, cancel)
	defer stopService()

	err := planErr
	if err == nil {
		if protocol == "ftp" || protocol == "ftps" {
			err = s.testFTPConnection(testCtx, spec, plan, &password, startedAt, &result)
		} else {
			err = s.testSSHConnection(testCtx, spec, plan, password, passphrase, &result)
		}
	}

	if err != nil || result.Elapsed == 0 {
		result.Elapsed = time.Since(startedAt)
	}
	if testCtx.Err() != nil {
		err = testCtx.Err()
	}
	result.Err = err
	if err == nil {
		result.Summary = errcode.FromError(errcode.Errorf("messageConnectedMs", result.Elapsed.Milliseconds()))
		if result.NewHost {
			result.Summary = errcode.Concat("", result.Summary, errcode.Key("messageHostFingerprintVerified"))
			result.Detail = errcode.RawText(result.Fingerprint)
		}
		if facts := result.HostFacts; facts != nil {
			var lines []errcode.Text
			if !result.Detail.Empty() {
				lines = append(lines, result.Detail)
			}
			for _, item := range []struct {
				code  errcode.Code
				value string
			}{
				{code: "messageHostname", value: facts.Hostname},
				{code: "messageOperatingSystem", value: facts.OSName},
				{code: "messageKernel", value: facts.Kernel},
				{code: "messageArchitecture", value: facts.Arch},
				{code: "messageDefaultShell", value: facts.Shell},
			} {
				if item.value != "" {
					lines = append(lines, errcode.Concat("", errcode.Key(item.code), errcode.RawText(": "+item.value)))
				}
			}
			if len(lines) > 0 {
				result.Detail = errcode.Concat("\n", lines...)
			}
		}
		if result.HostFactsErr != nil {
			result.Summary = errcode.Concat("", result.Summary, errcode.Key("messageUnableToRetrieveHostInformation"))
			detail := SanitizeConnectionError(result.HostFactsErr.Error(), password, passphrase)
			if result.Detail.Empty() {
				result.Detail = errcode.RawText(detail)
			} else {
				result.Detail = errcode.Concat("\n", result.Detail, errcode.RawText(detail))
			}
		}
	} else {
		result.Summary = errcode.Key(ClassifyConnectionError(err))
		result.Detail = errcode.RawText(fmt.Sprintf("%s\n%dms",
			SanitizeConnectionError(err.Error(), password, passphrase),
			result.Elapsed.Milliseconds(),
		))
	}
	return result
}

func (s *Service) testFTPConnection(
	ctx context.Context,
	spec EndpointSpec,
	plan sshDialPlan,
	password *string,
	startedAt time.Time,
	result *ConnectionTestResult,
) error {
	options := spec.Endpoint.Files
	if options == nil {
		return errcode.New("messageMissingFtpSettings")
	}
	if len(plan.route) > 0 && options.FTPMode == "active" {
		return errcode.New("messageActiveFtpDoesNotSupportGatewaysSelectPassiveMode")
	}
	dial, release, err := s.dialGatewayChain(ctx, ScopeTerminal, plan)
	if err != nil {
		return err
	}
	defer release()

	userName := spec.Endpoint.User
	if spec.Endpoint.Auth == "anonymous" {
		userName = "anonymous"
		*password = "anonymous@"
	} else {
		if *password == "" && spec.Endpoint.PasswordSaved && s.secrets != nil {
			secret, secErr := s.secrets.SessionPassword(ctx, spec.ProfileID, spec.Endpoint.PasswordRevision)
			if secErr == nil {
				*password = secret
			} else if !isSecretNotFound(secErr) {
				return errcode.Errorf("messageReadSessionPassword", secErr)
			}
		}
		if *password == "" {
			reply, promptErr := s.promptAuth(ctx, AuthPromptRequest{
				Kind:      AuthPromptFTPPassword,
				Scope:     ScopeTerminal,
				ProfileID: spec.ProfileID,
				Address:   userName + "@" + strings.Trim(spec.Endpoint.Host, "[]"),
				Title:     errcode.Key("messageEnterFtpPassword"),
			})
			if promptErr != nil {
				return promptErr
			}
			if !reply.Accepted {
				return ErrCanceled
			}
			*password = reply.Secret
		}
	}

	dialCtx := dial
	if dialCtx == nil && s.customBaseDial {
		dialCtx = s.baseDial
	}
	client, err := s.dialFTP(ctx, fileclient.FTPConfig{
		DialContext: dialCtx,
		Host:        strings.Trim(spec.Endpoint.Host, "[]"),
		Port:        spec.Endpoint.Port,
		User:        userName,
		Password:    *password,
		TLSMode:     options.FTPTLS,
		Mode:        options.FTPMode,
		Encoding:    options.Encoding,
	})
	if err != nil {
		return err
	}
	defer client.Close()

	if err := testFileDirectory(ctx, client, spec.Endpoint); err != nil {
		return err
	}
	result.Elapsed = time.Since(startedAt)
	return nil
}

func (s *Service) testSSHConnection(
	ctx context.Context,
	spec EndpointSpec,
	plan sshDialPlan,
	password, passphrase string,
	result *ConnectionTestResult,
) error {
	override := sshSecretsOverride{}
	if spec.TempPassword != nil {
		override.password = &password
	}
	if spec.TempPassphrase != nil {
		override.passphrase = &passphrase
	}
	connection, releaseGateway, err := s.dialSSHPlan(ctx, ScopeTerminal, plan, override, result)
	if err != nil {
		return err
	}
	defer func() {
		connection.Close()
		connection.Wait()
		releaseGateway()
	}()

	protocol := strings.ToLower(spec.Endpoint.Protocol)
	if protocol == "sftp" {
		encoding := "UTF-8"
		if spec.Endpoint.Files != nil && spec.Endpoint.Files.Encoding != "" {
			encoding = spec.Endpoint.Files.Encoding
		}
		client, sftpErr := s.openSFTP(ctx, connection, fileclient.SFTPOptions{Encoding: encoding})
		if sftpErr != nil {
			return sftpErr
		}
		dirErr := testFileDirectory(ctx, client, spec.Endpoint)
		closeErr := client.Close()
		if dirErr != nil {
			return dirErr
		}
		return closeErr
	}

	// Keep the test transport alive until hostinfo.Collect finishes; releasing
	// its final command lease allows clean close.
	var platform hostinfo.Platform
	if spec.Endpoint.SSH != nil {
		platform = hostinfo.Platform(spec.Endpoint.SSH.Platform)
	}
	releaseLease, factsErr := connection.Retain()
	if factsErr == nil {
		var facts hostinfo.Facts
		facts, factsErr = hostinfo.Collect(ctx, NewHostRunner(connection), connection.ServerVersion(), platform)
		releaseLease()
		if factsErr == nil {
			result.HostFacts = &facts
			result.HostFactsKey = hostFactsKeyParts(plan.route, spec.Endpoint)
		}
	}
	result.HostFactsErr = factsErr
	return nil
}

func testFileDirectory(ctx context.Context, client fileclient.Client, ep profile.Endpoint) error {
	initial, err := client.InitialPath(ctx)
	if err != nil {
		return err
	}
	location := initial
	if ep.Files != nil && ep.Files.RemoteDir != "" {
		location = remoteFileLocation(initial, ep.Files.RemoteDir)
	}
	_, err = client.ReadDir(ctx, location)
	return err
}

// TestGatewayChain probes a full gateway route hop by hop (WireGuard, SSH,
// SOCKS5) in an isolated ephemeral gateway scope and reports live progress via
// onProgress without channel polling.
func (s *Service) TestGatewayChain(
	ctx context.Context,
	route []profile.GatewayHop,
	onProgress func(GatewayTestProgress),
) GatewayTestResult {
	startedAt := time.Now()
	route = cloneRoute(route)
	result := GatewayTestResult{TotalHops: len(route)}

	if err := s.checkOpen(); err != nil {
		return finishGatewayTestResult(result, startedAt, err)
	}
	if len(route) == 0 {
		return finishGatewayTestResult(result, startedAt, errcode.New("messageInvalidGatewaySnapshotIdOrRoutingLoop"))
	}
	if err := profile.ValidateRoute(route); err != nil {
		return finishGatewayTestResult(result, startedAt, err)
	}

	ephemeralScope := s.nextEphemeralID("gateway-test:")
	plan, err := s.captureRoutePlan(ctx, route, ephemeralScope)
	if err != nil {
		return finishGatewayTestResult(result, startedAt, err)
	}

	target := route[len(route)-1]
	upstreamPlan := plan
	upstreamPlan.route = route[:len(route)-1]

	var proven, current atomic.Int32
	report := func() {
		if onProgress != nil {
			onProgress(GatewayTestProgress{
				TotalHops:  len(route),
				ProvenHops: int(proven.Load()),
				CurrentHop: int(current.Load()),
			})
		}
	}
	upstreamPlan.hopProgress = func(index int, ready bool) {
		if ready {
			proven.Store(int32(index + 1))
			current.Store(int32(index + 1))
		} else {
			current.Store(int32(index))
		}
		report()
	}

	testCtx, cancel := context.WithTimeout(ctx, s.setupTimeout)
	defer cancel()
	stopService := context.AfterFunc(s.ctx, cancel)
	defer stopService()

	untrack, ok := s.trackStandaloneRoute(ScopeTerminal, route, plan.steps)
	if !ok {
		return finishGatewayTestResult(result, startedAt, ErrServiceClosed)
	}
	defer untrack()
	defer s.gatewayPool.retainRoute(route[len(route)-1:])()

	dial, releaseUpstream, err := s.dialGatewayChain(testCtx, ScopeTerminal, upstreamPlan)
	if err == nil {
		defer releaseUpstream()
		current.Store(int32(len(route) - 1))
		report()
		switch target.Kind {
		case "ssh":
			step := plan.steps[len(plan.steps)-1]
			var connTest ConnectionTestResult
			connection, connectErr := s.openSSHStep(testCtx, ScopeTerminal, step, dial, sshSecretsOverride{}, &connTest)
			err = connectErr
			result.NewHost = connTest.NewHost
			result.Fingerprint = connTest.Fingerprint
			if err == nil {
				result.Detail = errcode.Key("messageSshHandshakeAndAuthenticationSucceeded")
				err = errors.Join(connection.Close(), connection.Wait())
			}

		case "wireguard":
			tunnel, stop, openErr := s.gatewayPool.acquireWG(testCtx, target, func(lifetime context.Context, cfg wggateway.Config) (WGTunnel, error) {
				return s.openWGHop(lifetime, target, cfg)
			})
			err = openErr
			if err == nil {
				err = tunnel.Probe(testCtx)
				result.Detail = errcode.Key("wgHandshakeOK")
			}
			if stop != nil {
				stop()
			}

		default: // "socks5"
			var auth *proxy.Auth
			auth, err = s.socksGatewayAuth(testCtx, ScopeTerminal, target)
			if err == nil {
				if dial == nil {
					dial = s.baseDial
				}
				addr := net.JoinHostPort(strings.Trim(target.SOCKS.Address, "[]"), strconv.Itoa(target.SOCKS.Port))
				rawConn, connectErr := dial(testCtx, "tcp", addr)
				if connectErr != nil {
					err = connectErr
				} else {
					stop := context.AfterFunc(testCtx, func() { rawConn.Close() })
					result.Detail, err = probeSOCKS5(rawConn, auth)
					stop()
					err = errors.Join(err, rawConn.Close())
				}
			}
		}
	}

	if testCtx.Err() != nil {
		err = testCtx.Err()
	}
	if err == nil {
		proven.Store(int32(len(route)))
		current.Store(int32(len(route)))
		report()
	}
	result.ProvenHops = int(proven.Load())
	return finishGatewayTestResult(result, startedAt, err)
}

func finishGatewayTestResult(result GatewayTestResult, startedAt time.Time, err error) GatewayTestResult {
	result.Elapsed = time.Since(startedAt)
	result.Err = err
	if err == nil {
		result.Summary = errcode.FromError(errcode.Errorf("messageConnectedMs", result.Elapsed.Milliseconds()))
		return result
	}
	result.Summary = errcode.Key("messageGatewayConnectionFailed")
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrCanceled) {
		result.Summary = errcode.Key("messageTestCancelled")
	} else if errors.Is(err, context.DeadlineExceeded) {
		result.Summary = errcode.Key("messageConnectionTimedOut")
	}
	result.Detail = errcode.FromError(err)
	return result
}

// SanitizeConnectionError replaces any known secret substrings with the
// localizable hidden placeholder before displaying diagnostic error text.
func SanitizeConnectionError(detail string, secrets ...string) string {
	placeholder := errcode.Key("messageHidden").String()
	for _, secret := range secrets {
		if secret != "" {
			detail = strings.ReplaceAll(detail, secret, placeholder)
		}
	}
	return detail
}

// ClassifyConnectionError maps a transport/authentication error to its
// canonical errcode.Code summary key.
func ClassifyConnectionError(err error) errcode.Code {
	if err == nil {
		return ""
	}
	var changed *HostKeyChangedError
	var revoked *knownhosts.RevokedError
	var cert *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var op *net.OpError
	switch {
	case errors.As(err, &changed):
		return errcode.Code("messageHostKeyChanged")
	case errors.As(err, &revoked):
		return errcode.Code("messageRevoked")
	case errors.Is(err, context.DeadlineExceeded):
		return errcode.Code("messageConnectionTimedOut")
	case errors.Is(err, context.Canceled), errors.Is(err, ErrCanceled):
		return errcode.Code("messageTestCancelled")
	case errors.As(err, &cert), errors.As(err, &unknown):
		return errcode.Code("messageUntrustedCertificate")
	case strings.Contains(err.Error(), "unable to authenticate"),
		strings.Contains(err.Error(), "530"),
		strings.Contains(err.Error(), "no supported methods"):
		return errcode.Code("messageAuthenticationFailed")
	case strings.Contains(err.Error(), "connection refused"):
		return errcode.Code("messageConnectionRefused")
	case errors.As(err, &op):
		if op.Timeout() {
			return errcode.Code("messageConnectionTimedOut")
		}
		return errcode.Code("messageHostUnreachable")
	default:
		return errcode.Code("messageProtocolError")
	}
}
