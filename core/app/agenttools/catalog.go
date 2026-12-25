package agenttools

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
)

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

func endpointDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Connections snapshots all catalog hosts that support SSH or file operations,
// computing stable endpoint digests and merging equivalent SSH/SFTP entries.
func (r *Runtime) Connections(ctx context.Context) ([]Connection, error) {
	if err := r.Available(ctx); err != nil {
		return nil, err
	}
	cat := r.app.Catalog()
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
		digest := endpointDigest(data)
		rt := buildConnectionRuntime(ep, route, protocol, digest)

		advertisedProtocol := protocol
		if advertisedProtocol == "ftp" && ep.Files != nil && ep.Files.FTPTLS != "" && ep.Files.FTPTLS != "none" {
			advertisedProtocol = "ftps"
		}

		c := Connection{
			ID:       ep.ID,
			Name:     ep.Name,
			Protocol: advertisedProtocol,
			Host:     ep.Host,
			Port:     ep.Port,
			User:     ep.User,
			Identity: digest,
			runtime:  rt,
		}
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

	r.groupConnections(ctx, connections)
	return connections, nil
}

func buildConnectionRuntime(ep profile.Endpoint, route []profile.GatewayHop, protocol, digest string) *connectionRuntime {
	capturedRoute := cloneGatewayHops(route)
	ep.GatewayRoute = &capturedRoute

	fileEndpoint := catalog.CloneEndpoint(ep)
	if protocol == "ssh" {
		fileEndpoint.Protocol = "sftp"
	}

	shortDigest := digest
	if len(shortDigest) > 16 {
		shortDigest = shortDigest[:16]
	}
	groupID := "agent:" + ep.ID + ":" + shortDigest
	return &connectionRuntime{
		profileID:    ep.ID,
		groupID:      groupID,
		gatewayScope: groupID,
		endpoint:     ep,
		fileEndpoint: fileEndpoint,
		route:        capturedRoute,
		digest:       digest,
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

func (r *Runtime) groupConnections(ctx context.Context, connections []Connection) {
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
			if r.sameSSH(ctx, primary.runtime.endpoint, c.runtime.endpoint) {
				connections[i].CanonicalID = primary.ID
				break
			}
		}
	}
}

func (r *Runtime) sameSSH(ctx context.Context, left, right profile.Endpoint) bool {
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
	if r.app == nil || r.app.Catalog() == nil {
		return false
	}
	if ctx == nil {
		ctx = r.app.Context()
	}
	first, firstErr := r.app.Catalog().SessionPassword(ctx, left.ID)
	second, secondErr := r.app.Catalog().SessionPassword(ctx, right.ID)
	if firstErr != nil || secondErr != nil {
		return false
	}
	fb, sb := []byte(first), []byte(second)
	defer clear(fb)
	defer clear(sb)
	return subtle.ConstantTimeCompare(fb, sb) == 1
}

func (r *Runtime) resolveRuntime(c Connection) (*connectionRuntime, error) {
	if c.runtime != nil {
		return c.runtime, nil
	}
	if r.app == nil || r.app.Catalog() == nil || c.ID == "" {
		return nil, fail("unavailable", errcode.New("sessionUnavailableForTransfer"))
	}
	rec, ok := r.app.Catalog().HostByID(c.ID)
	if !ok {
		return nil, fail("not_found", errcode.New("sessionUnavailableForTransfer"))
	}
	ep := catalog.CloneEndpoint(rec.Endpoint)
	if !profile.SupportsFiles(ep.Protocol) {
		return nil, fail("invalid_argument", errcode.New("sessionUnavailableForTransfer"))
	}
	protocol := ep.Protocol
	if protocol == "" {
		protocol = "ssh"
	}
	route, err := r.app.Catalog().CaptureGatewayRoute(ep)
	if err != nil {
		return nil, err
	}
	digest := c.Identity
	if digest == "" {
		digest = ep.ID
	}
	return buildConnectionRuntime(ep, route, protocol, digest), nil
}

// ListConnectionsInput configures connection discovery.
type ListConnectionsInput struct {
	Query    string
	Protocol string
	Offset   int
	Limit    int
}

// VisibleConnection is one agent-visible connection entry with capability flags.
type VisibleConnection struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Protocol   string `json:"protocol"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	OS         string `json:"os,omitempty"`
	OSName     string `json:"os_name,omitempty"`
	Arch       string `json:"arch,omitempty"`
	Shell      string `json:"shell,omitempty"`
	FilesRead  bool   `json:"files_read"`
	FilesWrite bool   `json:"files_write"`
	SSHExec    bool   `json:"ssh_exec"`
}

// ListConnectionsOutput is returned by ListConnections.
type ListConnectionsOutput struct {
	Connections []VisibleConnection `json:"connections"`
	Total       int                 `json:"total"`
}

// ListConnections lists connections authorized by scope with optional protocol
// and keyword filtering. Equivalent SSH/SFTP entries are merged unless an
// explicit protocol filter is set.
func (r *Runtime) ListConnections(ctx context.Context, scope Scope, in ListConnectionsInput) (ListConnectionsOutput, error) {
	if in.Offset < 0 || in.Limit < 0 || in.Limit > MaxListLimit {
		return ListConnectionsOutput{}, fail("invalid_argument", errcode.New("messageArgumentsExceedServerLimits"))
	}
	if in.Limit == 0 {
		in.Limit = DefaultListLimit
	}
	connections, err := r.Connections(ctx)
	if err != nil {
		return ListConnectionsOutput{}, err
	}
	visible := filterVisibleConnections(scope, connections, in.Protocol, in.Query)
	from := min(in.Offset, len(visible))
	to := min(from+in.Limit, len(visible))
	return ListConnectionsOutput{
		Connections: visible[from:to],
		Total:       len(visible),
	}, nil
}

func matchGrant(grants []Grant, c Connection) (Grant, bool) {
	for _, g := range grants {
		if g.ConnectionID != c.ID {
			continue
		}
		if g.EndpointDigest != "" && g.EndpointDigest != c.Identity {
			continue
		}
		return g, true
	}
	return Grant{}, false
}

func grantAllows(g Grant, c Connection, cap Capability) bool {
	if !c.Supports(cap) {
		return false
	}
	switch cap {
	case CapabilityRead:
		return g.Read
	case CapabilityWrite:
		return g.Write
	case CapabilityExec:
		return g.Exec
	default:
		return false
	}
}

func filterVisibleConnections(scope Scope, connections []Connection, protocolFilter, query string) []VisibleConnection {
	if scope == nil {
		return []VisibleConnection{}
	}
	grants := scope.Grants()
	proto := strings.ToLower(strings.TrimSpace(protocolFilter))
	q := strings.ToLower(strings.TrimSpace(query))

	byID := make(map[string]Connection, len(connections))
	for _, c := range connections {
		byID[c.ID] = c
	}

	merged := make(map[string]*VisibleConnection)
	var order []string
	add := func(id string, base Connection, read, write, exec bool) {
		if !read && !write && !exec {
			return
		}
		item, ok := merged[id]
		if !ok {
			item = &VisibleConnection{
				ID:       id,
				Name:     base.Name,
				Protocol: base.Protocol,
				Host:     base.Host,
				Port:     base.Port,
				User:     base.User,
				OS:       base.OS,
				OSName:   base.OSName,
				Arch:     base.Arch,
				Shell:    base.Shell,
			}
			merged[id] = item
			order = append(order, id)
		}
		item.FilesRead = item.FilesRead || read
		item.FilesWrite = item.FilesWrite || write
		item.SSHExec = item.SSHExec || exec
	}

	for _, c := range connections {
		g, ok := matchGrant(grants, c)
		if !ok {
			continue
		}
		read := grantAllows(g, c, CapabilityRead)
		write := grantAllows(g, c, CapabilityWrite)
		exec := grantAllows(g, c, CapabilityExec)
		if !read && !write && !exec {
			continue
		}
		if proto != "" {
			if strings.EqualFold(c.Protocol, proto) {
				add(c.ID, c, read, write, exec)
			}
			continue
		}
		displayID := c.DisplayID()
		base := c
		if displayID != c.ID {
			if primary, exists := byID[displayID]; exists {
				base = primary
			}
		}
		add(displayID, base, read, write, exec)
	}

	out := make([]VisibleConnection, 0, len(order))
	for _, id := range order {
		item := *merged[id]
		if q != "" && !matchesQuery(item, q) {
			continue
		}
		out = append(out, item)
	}
	return out
}

func matchesQuery(c VisibleConnection, q string) bool {
	return strings.Contains(strings.ToLower(c.Name), q) ||
		strings.Contains(strings.ToLower(c.Host), q) ||
		strings.Contains(strings.ToLower(c.User), q) ||
		strings.Contains(strings.ToLower(c.ID), q) ||
		strings.Contains(strings.ToLower(c.Protocol), q)
}

// Resolve verifies that scope permits cap on connectionID and returns the
// matching live Connection snapshot (including merged SSH/SFTP fallback).
func (r *Runtime) Resolve(ctx context.Context, scope Scope, connectionID string, cap Capability) (Connection, error) {
	if scope == nil || strings.TrimSpace(connectionID) == "" {
		return Connection{}, fail("permission_denied", errcode.New("messageTheConnectionIsUnauthorizedPermissionsAreInsufficientOrTheEndpointIdentityHasChanged"))
	}
	connections, err := r.Connections(ctx)
	if err != nil {
		return Connection{}, err
	}
	return resolveConnection(scope.Grants(), connections, connectionID, cap)
}

func resolveConnection(grants []Grant, connections []Connection, connectionID string, cap Capability) (Connection, error) {
	// Prefer exact ID match first.
	for _, c := range connections {
		if c.ID != connectionID {
			continue
		}
		if g, ok := matchGrant(grants, c); ok && grantAllows(g, c, cap) {
			return c, nil
		}
	}
	// Fall back to an equivalent merged profile whose CanonicalID equals connectionID.
	for _, c := range connections {
		if c.CanonicalID != connectionID {
			continue
		}
		if g, ok := matchGrant(grants, c); ok && grantAllows(g, c, cap) {
			return c, nil
		}
	}
	return Connection{}, fail("permission_denied", errcode.New("messageTheConnectionIsUnauthorizedPermissionsAreInsufficientOrTheEndpointIdentityHasChanged"))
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
