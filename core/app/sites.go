package app

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
)

type ConnectionTestResult = conn.ConnectionTestResult

// SiteInput holds editable fields only. Saved credentials, timestamps and
// forward rules are resolved against the current catalog at commit time.
type SiteInput struct {
	VNC                                                       profile.VNCOptions
	RDP                                                       profile.RDPOptions
	ID, Name, Host, Port, User                                string
	Protocol, Auth, KeyID, Gateway                            string
	PortEdited, LegacyAlgorithms                              bool
	KeepAlive, HealthCheck, InitCommand, TermScheme, Platform string
	Env                                                       []string
	Files                                                     profile.FileOptions
	Group, GroupID                                            string
	CreateGroup, Temporary                                    bool
	CredentialSource                                          *profile.Endpoint
	Password, Passphrase                                      string
	PasswordChanged, PassphraseChanged                        bool
}

func NewSiteInput(scope Scope) SiteInput {
	in := SiteInput{
		Auth: "password", KeepAlive: "30", HealthCheck: "0",
		Files: profile.FileOptions{Encoding: "UTF-8", FTPMode: "passive", FTPTLS: "explicit"},
	}
	if scope == ScopeFiles {
		in.Protocol = "sftp"
	}
	in.Port = strconv.Itoa(in.DefaultPort())
	return in
}

func (in SiteInput) DefaultPort() int {
	if in.Protocol == "vnc" {
		return 5900
	}
	if in.Protocol == "rdp" {
		return 3389
	}
	if in.Protocol != "ftp" {
		return 22
	}
	if in.Files.FTPTLS == "implicit" {
		return 990
	}
	return 21
}

// ChangeProtocol keeps a manually chosen port and resets incompatible authentication.
func (in *SiteInput) ChangeProtocol(protocol string) {
	next := strings.ToLower(protocol)
	if next == "ssh" {
		next = ""
	}
	if next != in.Protocol && (profile.IsDesktop(in.Protocol) || profile.IsDesktop(next)) {
		in.Password, in.Passphrase, in.KeyID = "", "", ""
		in.PasswordChanged, in.PassphraseChanged = false, false
		in.Auth, in.CredentialSource = "password", nil
	}
	in.Protocol = next
	if !in.PortEdited {
		in.Port = strconv.Itoa(in.DefaultPort())
	}
	if in.Protocol == "ftp" && (in.Auth == "key" || in.Auth == "agent") || in.Protocol != "ftp" && in.Auth == "anonymous" {
		in.Auth = "password"
	}
}

func (in SiteInput) matchesGroup(g GroupRecord) bool {
	if g.Scope != in.Scope() {
		return false
	}
	if in.GroupID != "" {
		return g.ID == in.GroupID
	}
	return g.ParentID == "" && g.Name == in.Group
}

func EditSiteInput(rec HostRecord, groups []GroupRecord) SiteInput {
	in := siteInputFromHost(rec, rec.Scope(), groups)
	in.ID = rec.ID
	return in
}

// CopySiteInput captures a credential reference. No password is read until the
// copy is tested or saved, and changing scope copies only shared options.
func CopySiteInput(rec HostRecord, target Scope, groups []GroupRecord) SiteInput {
	in := siteInputFromHost(rec, target, groups)
	// A new host needs its own explicit opt-in to obsolete TLS versions.
	in.RDP.LegacyTLS = false
	if in.Auth == "password" && rec.Endpoint.PasswordSaved && (!profile.IsDesktop(rec.Endpoint.Protocol) || rec.Endpoint.Protocol == in.Protocol) {
		source := profile.CloneEndpoint(rec.Endpoint)
		in.CredentialSource = &source
	}
	return in
}

func siteInputFromHost(rec HostRecord, target Scope, groups []GroupRecord) SiteInput {
	ep := rec.Endpoint
	in := NewSiteInput(target)
	in.Name, in.Host, in.User, in.Port = ep.Name, ep.Host, ep.User, strconv.Itoa(ep.Port)
	in.Auth, in.KeyID, in.Gateway = cmp.Or(ep.Auth, in.Auth), ep.KeyID, ep.Gateway
	in.LegacyAlgorithms = ep.LegacyAlgorithms
	if target == rec.Scope() {
		for _, group := range groups {
			if group.Scope == target && slices.Contains(group.HostIDs, rec.ID) {
				in.Group, in.GroupID = group.Name, group.ID
				break
			}
		}
		if profile.IsDesktop(ep.Protocol) {
			in.Protocol = ep.Protocol
			if ep.VNC != nil {
				in.VNC = *ep.VNC
			}
			if ep.RDP != nil {
				in.RDP = *ep.RDP
			}
		} else if target == ScopeFiles {
			in.Protocol = ep.Protocol
			if p := ep.Files; p != nil {
				in.Files.RemoteDir, in.Files.LocalDir = p.RemoteDir, p.LocalDir
				in.Files.Encoding = cmp.Or(p.Encoding, in.Files.Encoding)
				in.Files.FTPMode = cmp.Or(p.FTPMode, in.Files.FTPMode)
				in.Files.FTPTLS = cmp.Or(p.FTPTLS, in.Files.FTPTLS)
			}
		} else if p := ep.SSH; p != nil {
			in.KeepAlive, in.HealthCheck = strconv.Itoa(p.KeepAlive), strconv.Itoa(p.HealthCheck)
			in.InitCommand, in.TermScheme, in.Platform = p.InitCommand, p.TermScheme, p.Platform
			in.Env = slices.Clone(p.Env)
		}
	}
	in.PortEdited = ep.PortEdited || ep.Port != in.DefaultPort()
	return in
}

func (in SiteInput) Scope() Scope {
	if in.Protocol == "sftp" || in.Protocol == "ftp" {
		return ScopeFiles
	}
	return ScopeSSH
}

type SiteIssue struct {
	Field string
	Code  errcode.Code
}

// Issues preserves field order so clients can focus the first invalid control.
func (in SiteInput) Issues(snap CatalogSnapshot) []SiteIssue {
	var issues []SiteIssue
	for _, field := range []string{"protocol", "name", "host", "port", "user", "domain", "password", "key", "group", "certificate", "resolution", "security", "keepalive", "healthCheck", "env"} {
		if code := in.FieldError(snap, field); code != "" {
			issues = append(issues, SiteIssue{Field: field, Code: code})
		}
	}
	return issues
}

func (in SiteInput) FieldError(snap CatalogSnapshot, field string) errcode.Code {
	switch field {
	case "protocol":
		if !profile.IsRemote(in.Protocol) && in.Protocol != "ftp" && in.Protocol != "sftp" {
			return errcode.Code("remoteUnsupported")
		}
		if profile.IsDesktop(in.Protocol) && in.Auth != "password" {
			return errcode.Code("remoteInvalidOptions")
		}
	case "domain":
		if in.Protocol == "rdp" && (len(in.RDP.Domain) > 255 || strings.ContainsAny(in.RDP.Domain, "\r\n\x00")) {
			return errcode.Code("remoteInvalidOptions")
		}
	case "certificate":
		if in.Protocol == "rdp" && !profile.ValidFingerprint(in.RDP.CertificateSHA256) || in.Protocol == "vnc" && !profile.ValidFingerprint(in.VNC.CertificateSHA256) {
			return errcode.Code("desktopInvalidFingerprint")
		}
	case "resolution":
		if in.Protocol == "rdp" && !in.RDP.DisplayOptions.Valid() || in.Protocol == "vnc" && !in.VNC.DisplayOptions.Valid() {
			return errcode.Code("remoteInvalidOptions")
		}
	case "security":
		if in.Protocol == "rdp" && !in.RDP.Valid() || in.Protocol == "vnc" && !in.VNC.Valid() {
			return errcode.Code("remoteInvalidOptions")
		}
	case "password":
		if in.Protocol == "vnc" && in.VNC.Security != "x509-plain" && in.VNC.Security != "none" && len(in.Password) > 8 {
			return errcode.Code("vncPasswordLength")
		}
	case "host":
		host := strings.TrimSpace(in.Host)
		if host == "" {
			return errcode.Code("messageEnterAHost")
		}
		if !profile.ValidHost(host) {
			return errcode.Code("messageInvalidHostFormat")
		}
	case "port":
		if port, err := strconv.Atoi(in.Port); err != nil || port < 1 || port > 65535 {
			return errcode.Code("messagePortMustBeBetweenAnd")
		}
	case "user":
		if (in.Protocol == "rdp" || in.Protocol == "vnc" && in.VNC.Security == "x509-plain") && !profile.ValidDesktopUser(in.Protocol, in.VNC.Security, strings.TrimSpace(in.User)) {
			return errcode.Code("messageEnterAUsername")
		}
		if strings.ContainsAny(in.User, "\r\n\x00") || in.Protocol == "ftp" && in.Auth != "anonymous" && strings.TrimSpace(in.User) == "" {
			return errcode.Code("messageEnterAUsername")
		}
	case "key":
		if in.Auth == "key" && !slices.ContainsFunc(snap.Keys, func(k ManagedKey) bool { return k.ID == in.KeyID }) {
			return errcode.Code("messageSelectAPrivateKey")
		}
	case "keepalive", "healthCheck", "env":
		if in.Scope() == ScopeFiles || profile.IsDesktop(in.Protocol) {
			return ""
		}
		switch field {
		case "keepalive":
			if n, err := strconv.Atoi(in.KeepAlive); err != nil || n < 0 || n > 3600 {
				return errcode.Code("messageSeconds")
			}
		case "healthCheck":
			if n, err := strconv.Atoi(in.HealthCheck); err != nil || n < 0 || n > 3600 {
				return errcode.Code("sshHealthCheckInvalid")
			}
		case "env":
			for _, entry := range in.Env {
				if !profile.ValidEnvironmentEntry(entry) {
					return errcode.Code("messageUseTheFormatKeyValue")
				}
			}
		}
	case "name":
		if in.Temporary || in.CreateGroup {
			return ""
		}
		name := strings.TrimSpace(in.Name)
		if name == "" {
			name = profile.NormalizeHost(in.Host)
		}
		for _, group := range snap.Groups {
			if !in.matchesGroup(group) {
				continue
			}
			for _, rec := range snap.Hosts {
				if rec.ID != in.ID && strings.EqualFold(name, rec.Endpoint.Name) && slices.Contains(group.HostIDs, rec.ID) {
					return errcode.Code("messageASessionWithThisNameAlreadyExistsInThisGroup")
				}
			}
		}
	case "group":
		if in.Temporary || !in.CreateGroup {
			return ""
		}
		name := strings.TrimSpace(in.Group)
		if name == "" {
			return errcode.Code("messageEnterAGroupName")
		}
		for _, group := range snap.Groups {
			if group.Scope == in.Scope() && group.ParentID == "" && strings.EqualFold(name, group.Name) {
				return errcode.Code("messageThisGroupNameAlreadyExists")
			}
		}
	}
	return ""
}

func (in SiteInput) endpoint(cat *catalog.Service) profile.Endpoint {
	ep := profile.Endpoint{OS: profile.SystemLinux}
	if in.ID != "" {
		if existing, ok := cat.HostByID(in.ID); ok {
			ep = existing.Endpoint
		}
	}
	ep.Name = strings.TrimSpace(in.Name)
	ep.Host = profile.NormalizeHost(in.Host)
	ep.User = strings.TrimSpace(in.User)
	if ep.Name == "" {
		ep.Name = ep.Host
	}
	ep.Port, _ = strconv.Atoi(in.Port)
	ep.Protocol = in.Protocol
	ep.Auth = in.Auth
	ep.KeyID = in.KeyID
	ep.PortEdited = in.PortEdited
	ep.Gateway = in.Gateway
	ep.GatewayRoute = nil
	ep.LegacyAlgorithms = in.LegacyAlgorithms && in.Protocol != "ftp"
	if ep.Auth != "key" {
		ep.KeyID = ""
	}
	if ep.Auth == "anonymous" {
		ep.User = "anonymous"
	}
	previousSSH := ep.SSH
	ep.SSH, ep.Files, ep.RDP, ep.VNC = nil, nil, nil, nil
	if profile.IsDesktop(in.Protocol) {
		ep.LegacyAlgorithms = false
		if in.Protocol == "vnc" {
			cfg := in.VNC
			ep.VNC = &cfg
			if cfg.Security != "x509-plain" {
				ep.User = ""
			}
		} else {
			cfg := in.RDP
			ep.RDP = &cfg
			ep.OS = profile.SystemWindows
		}
	} else if in.Scope() == ScopeFiles {
		files := in.Files
		if in.Protocol != "ftp" {
			files.FTPMode, files.FTPTLS = "", ""
		}
		ep.Files = &files
	} else {
		keepalive, _ := strconv.Atoi(in.KeepAlive)
		healthCheck, _ := strconv.Atoi(in.HealthCheck)
		ep.SSH = &profile.SSHOptions{
			KeepAlive: keepalive, HealthCheck: healthCheck,
			InitCommand: in.InitCommand, TermScheme: in.TermScheme,
			Env: slices.Clone(in.Env), Platform: in.Platform,
		}
		if previousSSH != nil {
			ep.SSH.Forwards = previousSSH.Forwards
		}
	}
	return ep
}

func (a *App) SiteEndpoint(in SiteInput) profile.Endpoint {
	return in.endpoint(a.catalog)
}

// QuickSite creates a temporary endpoint without changing the catalog or vault.
func (a *App) QuickSite(in SiteInput) (profile.Endpoint, string, error) {
	in.Temporary = true
	in.ID = ""
	if issues := in.Issues(a.catalog.Snapshot()); len(issues) > 0 {
		return profile.Endpoint{}, "", errcode.New(issues[0].Code)
	}
	ep := in.endpoint(a.catalog)
	profile.InitializeEndpoint(&ep)
	if ep.Auth == "password" && !(in.Protocol == "vnc" && in.VNC.Security == "none") {
		return ep, in.Password, nil
	}
	return ep, "", nil
}

func (in SiteInput) password(ctx context.Context, cat *catalog.Service) (string, bool, error) {
	if in.Protocol == "vnc" && in.VNC.Security == "none" {
		return "", true, nil
	}
	if in.Auth == "password" && !in.PasswordChanged && in.CredentialSource != nil {
		source := in.CredentialSource.Protocol
		if (profile.IsDesktop(source) || profile.IsDesktop(in.Protocol)) && in.Protocol != source {
			return "", false, errcode.New("remoteProtocolLocked")
		}
		pw, err := cat.EndpointPassword(ctx, *in.CredentialSource)
		return pw, true, err
	}
	return in.Password, in.PasswordChanged, nil
}

func (a *App) TestSite(ctx context.Context, in SiteInput) ConnectionTestResult {
	if err := a.checkBusinessReady(); err != nil {
		return ConnectionTestResult{Summary: errcode.FromError(err), Err: err}
	}
	if issues := in.Issues(a.catalog.Snapshot()); len(issues) > 0 {
		code := issues[0].Code
		return ConnectionTestResult{Summary: errcode.Key(code), Err: errcode.New(code)}
	}
	if in.ID != "" {
		if old, ok := a.Host(in.ID); ok && old.Endpoint.Protocol != in.Protocol && (profile.IsDesktop(old.Endpoint.Protocol) || profile.IsDesktop(in.Protocol)) {
			err := errcode.New("remoteProtocolLocked")
			return ConnectionTestResult{Summary: errcode.FromError(err), Err: err}
		}
	}
	ep := in.endpoint(a.catalog)
	route, err := a.catalog.CaptureGatewayRoute(ep)
	if err != nil {
		return ConnectionTestResult{Summary: errcode.Key("messageUnableToTestGateway"), Detail: errcode.FromError(err), Err: err}
	}
	spec := conn.EndpointSpec{ProfileID: ep.ID, Endpoint: ep, Route: route, Temporary: in.Temporary}
	if ep.Auth == "password" {
		pw, changed, err := in.password(ctx, a.catalog)
		if err != nil {
			return ConnectionTestResult{Summary: errcode.Key("messageUnableToReadSavedPassword"), Detail: errcode.FromError(err), Err: err}
		}
		if changed || !ep.PasswordSaved {
			spec.TempPassword = &pw
		}
	}
	if ep.Auth == "key" && in.PassphraseChanged {
		spec.TempPassphrase = &in.Passphrase
	}
	if profile.IsDesktop(ep.Protocol) {
		if spec.TempPassword != nil {
			ep.PasswordSaved, ep.PasswordRevision = false, ""
		}
		profile.InitializeEndpoint(&ep)
		ep.GatewayRoute = &route
		return a.testDesktop(ctx, ep, spec.TempPassword, in.Temporary)
	}
	return a.conn.TestConnection(ctx, spec)
}

type SavedSite struct {
	HostRecord
	FactsError error
}

// SaveSite commits the site, new group and encrypted credentials together.
// Optional collected facts are a separate cache and never undo a saved site.
func (a *App) SaveSite(ctx context.Context, in SiteInput, tested *ConnectionTestResult) (SavedSite, error) {
	var result SavedSite
	var factsKey string
	in.Temporary = false
	err := a.editCatalog(ctx, func(cat *catalog.Service) (*store.VaultChanges, error) {
		if in.ID != "" {
			if prev, ok := cat.HostByID(in.ID); ok && prev.Endpoint.Protocol != in.Protocol && (profile.IsDesktop(prev.Endpoint.Protocol) || profile.IsDesktop(in.Protocol)) {
				return nil, errcode.New("remoteProtocolLocked")
			}
		}
		if in.ID != "" && !cat.HasHost(in.ID) {
			return nil, errcode.New("sessionUnavailableForTransfer")
		}
		snap := cat.Snapshot()
		if issues := in.Issues(snap); len(issues) > 0 {
			return nil, errcode.New(issues[0].Code)
		}
		ep := in.endpoint(cat)
		// A new site was tested before it received its permanent ID.
		draft := ep
		profile.InitializeEndpoint(&ep)
		if tested != nil && tested.Err == nil && tested.HostFacts != nil && in.Scope() == ScopeSSH && !profile.IsDesktop(in.Protocol) {
			route, err := cat.CaptureGatewayRoute(ep)
			if err != nil {
				return nil, errcode.Wrap("messageUnableToSaveHostInformation", err)
			}
			if profile.HostFactsKey(route, draft) == tested.HostFactsKey {
				factsKey = profile.HostFactsKey(route, ep)
			}
		}
		password, changed, err := in.password(ctx, cat)
		if err != nil {
			return nil, errcode.Wrap("messageUnableToReadTheSourceSessionPassword", err)
		}
		secrets, err := cat.PrepareSessionSecrets(&ep, password, changed, in.Passphrase, in.PassphraseChanged)
		if err != nil {
			return nil, errcode.Wrap("messageUnableToSaveCredentials", err)
		}
		var groupID string
		if in.CreateGroup {
			group, err := cat.UpsertGroup(in.Scope(), "", in.Group)
			if err != nil {
				return nil, err
			}
			groupID = group.ID
		} else {
			for _, g := range snap.Groups {
				if in.matchesGroup(g) {
					groupID = g.ID
					break
				}
			}
			if groupID == "" {
				return nil, errcode.New("messageEnterAGroupName")
			}
		}
		result.HostRecord, err = cat.UpsertHost(HostRecord{ID: ep.ID, Endpoint: ep}, groupID)
		if err != nil {
			return nil, err
		}
		for groupID != "" {
			if err := cat.SetGroupCollapsed(groupID, false); err != nil {
				return nil, err
			}
			parent := ""
			for _, g := range snap.Groups {
				if g.ID == groupID {
					parent = g.ParentID
					break
				}
			}
			groupID = parent
		}
		return secrets, nil
	})
	if err != nil {
		return SavedSite{}, err
	}
	if factsKey != "" {
		result.FactsError = <-a.saveHostFacts(ctx, factsKey, *tested.HostFacts)
	}
	return result, nil
}

func ProbeSSHAgent(ctx context.Context) (int, error) {
	return catalog.ProbeSSHAgent(ctx)
}
