package app

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/remote"
	"github.com/zeroy1024/Burrow/core/internal/infra/desktoptls"
	"github.com/zeroy1024/Burrow/core/internal/infra/netstats"
	"github.com/zeroy1024/Burrow/core/internal/infra/rdp"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	"github.com/zeroy1024/Burrow/core/internal/infra/vnc"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/remotedesktop"
)

// Desktop sessions never enter the SSH connection pool. Track pending opens
// as well as active sessions so a window close or vault lock cancels both.
type desktopAttempt struct {
	profileID string
	cancel    context.CancelFunc
}
type desktopSessions struct {
	mu     sync.Mutex
	active map[context.Context]desktopAttempt
}

func (a *App) desktopContext(parent context.Context, profileID string) (context.Context, func(), error) {
	a.desktops.mu.Lock()
	defer a.desktops.mu.Unlock()
	if err := a.checkBusinessReady(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(a.ctx, cancel)
	if a.desktops.active == nil {
		a.desktops.active = map[context.Context]desktopAttempt{}
	}
	a.desktops.active[ctx] = desktopAttempt{profileID, cancel}
	return ctx, func() {
		stop()
		cancel()
		a.desktops.mu.Lock()
		delete(a.desktops.active, ctx)
		a.desktops.mu.Unlock()
	}, nil
}
func (a *App) closeDesktops() { a.closeDesktopsFor("") }
func (a *App) closeDesktopsFor(profileID string) {
	a.desktops.mu.Lock()
	for _, d := range a.desktops.active {
		if profileID == "" || d.profileID == profileID {
			d.cancel()
		}
	}
	a.desktops.mu.Unlock()
}

func (a *App) FreezeDesktop(ep profile.Endpoint) (profile.Endpoint, error) {
	if !profile.IsDesktop(ep.Protocol) {
		return profile.Endpoint{}, errcode.New("remoteUnsupported")
	}
	return a.catalog.FreezeGatewayRoute(ep)
}

type DesktopSession = remotedesktop.Session
type DesktopOptions struct {
	Endpoint      profile.Endpoint
	Password      string
	Width, Height int
	Notify        func()
}

func (a *App) OpenDesktop(parent context.Context, options DesktopOptions) (*DesktopSession, error) {
	return a.openDesktop(parent, options, nil)
}

func (a *App) openDesktop(parent context.Context, options DesktopOptions, draftPin *string) (*DesktopSession, error) {
	ctx, finish, err := a.desktopContext(parent, options.Endpoint.ID)
	if err != nil {
		return nil, err
	}
	ep, err := a.FreezeDesktop(options.Endpoint)
	if err != nil {
		finish()
		return nil, err
	}
	if !ep.ValidDesktopUser() || !profile.ValidHost(ep.Host) || ep.Port < 1 || ep.Port > 65535 || ep.Config.Validate(ep.Protocol, nil) != nil {
		finish()
		return nil, errcode.New("remoteInvalidOptions")
	}
	if err = a.checkExtensionsEnabled("", *ep.GatewayRoute); err != nil {
		finish()
		return nil, err
	}
	if ep.Protocol == "rdp" {
		if err = rdp.Available(); err != nil {
			finish()
			return nil, err
		}
	}
	address := net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port))
	setup, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	dial, release, err := a.remoteDialer(setup, *ep.GatewayRoute)
	if err != nil {
		finish()
		return nil, err
	}
	raw, err := dial(setup, "tcp", address)
	if err != nil {
		release()
		finish()
		return nil, err
	}
	conn, meter := netstats.Wrap(raw, len(*ep.GatewayRoute) == 0)
	password := func(ctx context.Context) (string, error) {
		if options.Password != "" {
			return options.Password, nil
		}
		if ep.PasswordSaved {
			secret, err := a.catalog.EndpointPassword(ctx, ep)
			if err == nil || !errors.Is(err, vault.ErrNotFound) {
				return secret, err
			}
		}
		return a.conn.DesktopPassword(ctx, ep.ID, address)
	}
	policy := remote.NewPolicy(options.Notify)
	display := ep.Display()
	policy.SetGrants(remote.Grants{Copy: display.Clipboard == "both" || display.Clipboard == "copy", Paste: display.Clipboard == "both" || display.Clipboard == "paste"})
	policy.EnableClipboard(display.Clipboard != "" && display.Clipboard != "off")
	verify := func(ctx context.Context, fingerprint string) error {
		return a.verifyDesktopCertificate(ctx, ep, address, fingerprint, draftPin)
	}
	var driver remotedesktop.Driver
	switch ep.Protocol {
	case "rdp":
		if display.Mode == "fixed" {
			options.Width, options.Height = display.Width, display.Height
		}
		if options.Width == 0 && options.Height == 0 {
			options.Width, options.Height = 1280, 720
		}
		driver, err = rdp.Open(setup, conn, rdp.Options{
			Host:     ep.Host,
			User:     ep.User,
			Width:    options.Width,
			Height:   options.Height,
			Settings: *ep.RDP,
			Policy:   policy,
			Verify:   verify,
			Password: password,
		})
	case "vnc":
		trust := desktoptls.Options{
			Host:              ep.Host,
			CertificateSHA256: display.CertificateSHA256,
			Verify:            verify,
		}
		verifyChain := func(vctx context.Context, der []byte) error {
			if len(der) == 0 || len(der) > 128<<10 {
				return errcode.New("desktopCertificate")
			}
			chain, err := x509.ParseCertificates(der)
			if err != nil {
				return errcode.New("desktopCertificate")
			}
			return desktoptls.VerifyPeer(vctx, trust, chain)
		}
		driver, err = vnc.Open(setup, conn, vnc.Options{
			Host:        ep.Host,
			User:        ep.User,
			Settings:    *ep.VNC,
			Policy:      policy,
			Notify:      options.Notify,
			VerifyChain: verifyChain,
			Password:    password,
		})
	default:
		err = errcode.New("remoteUnsupported")
	}
	if err != nil || ctx.Err() != nil {
		if err == nil {
			_ = driver.Close()
			err = ctx.Err()
		} else {
			_ = conn.Close()
		}
		release()
		finish()
		return nil, err
	}
	s := remotedesktop.StartMetered(ctx, driver, policy, display.ReadOnly, options.Notify, meter)
	go func() { <-s.Done(); release(); finish() }()
	return s, nil
}

func sameDesktop(target, saved profile.Endpoint) bool {
	return target.ID != "" && target.ID == saved.ID && target.Protocol == saved.Protocol &&
		target.Host == saved.Host && target.Port == saved.Port && target.Gateway == saved.Gateway &&
		(target.Protocol == "rdp" && saved.RDP != nil || target.Protocol == "vnc" && saved.VNC != nil &&
			target.VNC != nil && saved.VNC.Security == target.VNC.Security)
}

func (a *App) verifyDesktopCertificate(ctx context.Context, ep profile.Endpoint, address, fingerprint string, draftPin *string) error {
	if fingerprint == "" || !profile.ValidFingerprint(fingerprint) {
		return errcode.New("desktopCertificate")
	}
	var save func() error
	if draftPin != nil {
		save = func() error { *draftPin = fingerprint; return nil }
	} else if rec, ok := a.Host(ep.ID); ok && sameDesktop(ep, rec.Endpoint) {
		// A second pane may still hold the snapshot from before the first pin.
		if pin := rec.Endpoint.Display().CertificateSHA256; pin != "" {
			if !strings.EqualFold(strings.ReplaceAll(pin, ":", ""), fingerprint) {
				return errcode.New("desktopCertificateChanged")
			}
			return nil
		}
		save = func() error {
			return a.editCatalog(ctx, func(cat *catalog.Service) (*store.VaultChanges, error) {
				current, ok := cat.HostByID(ep.ID)
				if !ok || !sameDesktop(ep, current.Endpoint) {
					return nil, errcode.New("desktopPinTargetChanged")
				}
				if pin := current.Endpoint.Display().CertificateSHA256; pin != "" && !strings.EqualFold(strings.ReplaceAll(pin, ":", ""), fingerprint) {
					return nil, errcode.New("desktopCertificateChanged")
				}
				if ep.Protocol == "rdp" {
					current.Endpoint.RDP.CertificateSHA256 = fingerprint
				} else {
					current.Endpoint.VNC.CertificateSHA256 = fingerprint
				}
				_, err := cat.UpsertHost(current, "")
				return nil, err
			})
		}
	}
	return a.conn.VerifyDesktopCertificate(ctx, ep.ID, address, fingerprint, draftPin != nil, save)
}

func (a *App) testDesktop(ctx context.Context, ep profile.Endpoint, password *string, temporary bool) ConnectionTestResult {
	start := time.Now()
	opts := DesktopOptions{Endpoint: ep, Width: 1280, Height: 720}
	if password != nil {
		opts.Password = *password
	}
	var result ConnectionTestResult
	var pin *string
	if !temporary {
		pin = &result.DesktopPin
	}
	stream, err := a.openDesktop(ctx, opts, pin)
	result.Elapsed, result.Err = time.Since(start), err
	if err != nil {
		result.Summary = errcode.FromError(err)
		if errcode.IsCode(err, "rdpLegacyTLSRequired") {
			result.Summary = errcode.Key("rdpTLSMismatch")
			result.Detail = errcode.FromError(errors.Unwrap(err))
		} else if errcode.IsCode(err, "rdpTLSReset") {
			result.Summary = errcode.Key("rdpTLSResetTitle")
			result.Detail = errcode.FromError(errors.Unwrap(err))
		}
		return result
	}
	_ = stream.Close()
	_ = stream.Wait()
	result.Summary = errcode.FromError(errcode.Errorf("messageConnectedMs", result.Elapsed.Milliseconds()))
	return result
}
