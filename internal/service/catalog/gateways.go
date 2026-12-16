package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
)

// DirectGateway explicitly bypasses any default application gateway.
const DirectGateway = "direct"

// GatewayRecord is a persisted gateway definition without its secrets.
type GatewayRecord struct {
	Mesh         *profile.MeshConfig      `json:"mesh,omitempty"`
	ID           string                   `json:"id"`
	Name         string                   `json:"name"`
	Kind         string                   `json:"kind"`
	UpstreamID   string                   `json:"upstreamId,omitempty"` // SOCKS5 only; SSH follows its source host
	SSHProfileID string                   `json:"sshProfileId,omitempty"`
	SOCKS        *profile.SOCKSGateway    `json:"socks,omitempty"`
	WG           *profile.WireGuardConfig `json:"wireguard,omitempty"`
}

// Clone returns a deep copy of g with no shared pointers or slices.
func (g GatewayRecord) Clone() GatewayRecord {
	if g.SOCKS != nil {
		cp := *g.SOCKS
		g.SOCKS = &cp
	}
	if g.Mesh != nil {
		g.Mesh = g.Mesh.Clone()
	}
	if g.WG != nil {
		cp := g.WG.Clone()
		g.WG = &cp
	}
	return g
}

// WireGuardCredential is the JSON payload stored encrypted in the vault for a
// WireGuard gateway.
type WireGuardCredential struct {
	Revision     string `json:"revision"`
	PrivateKey   string `json:"privateKey"`
	PresharedKey string `json:"presharedKey,omitempty"`
}

// GatewayRefKind classifies static catalog references to a gateway.
type GatewayRefKind string

const (
	GatewayRefDefault GatewayRefKind = "default"
	GatewayRefHost    GatewayRefKind = "host"
	GatewayRefGateway GatewayRefKind = "gateway"
)

// GatewayRef describes one static catalog reference blocking gateway deletion.
type GatewayRef struct {
	Kind      GatewayRefKind `json:"kind"`
	HostID    string         `json:"hostId,omitempty"`
	GatewayID string         `json:"gatewayId,omitempty"`
	Name      string         `json:"name,omitempty"`
	Followers int            `json:"followers,omitempty"`
}

// GatewayLoopError names the host or gateway at which a resolved route cycled
// back to itself.
type GatewayLoopError struct {
	Key string
	Err error
}

func (e *GatewayLoopError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *GatewayLoopError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// GatewayReference maps a host's Gateway selection to its database foreign key
// (returning empty string for both "" and DirectGateway).
func GatewayReference(selection string) string {
	if selection == DirectGateway {
		return ""
	}
	return selection
}

func splitWGList(value string) []string {
	return strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
}

type gatewayResolver struct {
	gateways []GatewayRecord
	hosts    []HostRecord
	fallback string
}

func (r gatewayResolver) withGateway(g GatewayRecord) gatewayResolver {
	r.gateways = slices.Clone(r.gateways)
	if i := slices.IndexFunc(r.gateways, func(v GatewayRecord) bool { return v.ID == g.ID }); i < 0 {
		r.gateways = append(r.gateways, g)
	} else {
		r.gateways[i] = g
	}
	return r
}

func (r gatewayResolver) gateway(id string) (GatewayRecord, bool) {
	if i := slices.IndexFunc(r.gateways, func(g GatewayRecord) bool { return g.ID == id }); i >= 0 {
		return r.gateways[i], true
	}
	return GatewayRecord{}, false
}

func (r gatewayResolver) sshHost(id string) (HostRecord, bool) {
	if i := slices.IndexFunc(r.hosts, func(h HostRecord) bool { return h.ID == id && h.Endpoint.Protocol == "" }); i >= 0 {
		return r.hosts[i], true
	}
	return HostRecord{}, false
}

// hostRoute returns the ordered gateway IDs (first hop first) that reach the
// host with this ID and gateway selection. A host following the default gateway
// connects directly when the default route itself passes through it; an explicit
// selection leading back to the host is a cycle error.
func (r gatewayResolver) hostRoute(id, selection string, visiting []string) ([]string, error) {
	if id != "" {
		key := "host:" + id
		if slices.Contains(visiting, key) {
			name := id
			if i := slices.IndexFunc(r.hosts, func(h HostRecord) bool { return h.ID == id }); i >= 0 {
				name = r.hosts[i].Endpoint.Name
			}
			return nil, &GatewayLoopError{
				Key: key,
				Err: errcode.Errorf("messageTheRouteForHostPassesThroughItself", name),
			}
		}
		visiting = append(visiting[:len(visiting):len(visiting)], key)
	}
	switch selection {
	case DirectGateway:
		return []string{}, nil
	case "":
		if r.fallback == "" {
			return []string{}, nil
		}
		route, err := r.gatewayRoute(r.fallback, visiting)
		var loop *GatewayLoopError
		if id != "" && errors.As(err, &loop) && slices.Contains(visiting, loop.Key) {
			return []string{}, nil
		}
		return route, err
	}
	return r.gatewayRoute(selection, visiting)
}

func (r gatewayResolver) gatewayRoute(id string, visiting []string) ([]string, error) {
	g, ok := r.gateway(id)
	if !ok {
		return nil, errcode.Errorf("messageGatewayDoesNotExist", id)
	}
	key := "gateway:" + id
	if slices.Contains(visiting, key) {
		return nil, &GatewayLoopError{
			Key: key,
			Err: errcode.Errorf("messageGatewayCreatesARoutingLoop", g.Name),
		}
	}
	visiting = append(visiting[:len(visiting):len(visiting)], key)
	var upstream []string
	var err error
	switch g.Kind {
	case "ssh":
		source, ok := r.sshHost(g.SSHProfileID)
		if !ok {
			return nil, errcode.Errorf("messageTheSshHostReferencedByGatewayDoesNotExist", g.Name)
		}
		upstream, err = r.hostRoute(source.ID, source.Endpoint.Gateway, visiting)
	case "socks5":
		if g.SOCKS == nil {
			return nil, errcode.New("messageMissingSocks5GatewayConfiguration")
		}
		if g.UpstreamID != "" {
			upstream, err = r.gatewayRoute(g.UpstreamID, visiting)
		}
	case "easytier", "zerotier", "tailscale":
		if g.Mesh == nil || g.UpstreamID != "" {
			return nil, errcode.New("meshRouteFirst")
		}
	case "wireguard":
		if g.WG == nil || g.UpstreamID != "" {
			return nil, errcode.New("wgRouteFirst")
		}
	default:
		return nil, errcode.New("messageUnknownGatewayType")
	}
	if err != nil {
		return nil, err
	}
	return append(upstream, g.ID), nil
}

func (r gatewayResolver) captureEndpointRoute(ep profile.Endpoint) ([]profile.GatewayHop, error) {
	if ep.GatewayRoute != nil {
		hops := profile.CloneGatewayHops(*ep.GatewayRoute)
		return hops, profile.ValidateRoute(hops)
	}
	ids, err := r.hostRoute(ep.ID, ep.Gateway, nil)
	if err != nil {
		return nil, err
	}
	route := make([]profile.GatewayHop, 0, len(ids))
	for _, id := range ids {
		g, _ := r.gateway(id)
		hop := profile.GatewayHop{ID: g.ID, Name: g.Name, Kind: g.Kind}
		switch g.Kind {
		case "ssh":
			source, _ := r.sshHost(g.SSHProfileID)
			epCopy := CloneEndpoint(source.Endpoint)
			epCopy.Gateway, epCopy.GatewayRoute, epCopy.Files = DirectGateway, nil, nil
			if epCopy.SSH != nil {
				epCopy.SSH = &profile.SSHOptions{
					KeepAlive:   epCopy.SSH.KeepAlive,
					HealthCheck: epCopy.SSH.HealthCheck,
				}
			}
			hop.SSH = &epCopy
		case "socks5":
			opts := *g.SOCKS
			hop.SOCKS = &opts
		case "easytier", "zerotier", "tailscale":
			hop.Mesh = g.Mesh.Clone()
		case "wireguard":
			opts := g.WG.Clone()
			hop.WG = &opts
		}
		route = append(route, hop)
	}
	return route, profile.ValidateRoute(route)
}

func validateGateways(gateways []GatewayRecord, hosts []HostRecord, defaultGatewayID string) error {
	ids := make(map[string]bool, len(gateways))
	for _, g := range gateways {
		if g.ID == "" || g.ID == DirectGateway || ids[g.ID] || strings.TrimSpace(g.Name) == "" {
			return errcode.New("messageInvalidGatewayNameOrId")
		}
		ids[g.ID] = true
		if profile.IsMesh(g.Kind) != (g.Mesh != nil) {
			return errcode.New("meshInvalidConfig")
		}
		switch g.Kind {
		case "easytier", "zerotier", "tailscale":
			if g.WG != nil || g.SSHProfileID != "" || g.SOCKS != nil || g.UpstreamID != "" {
				return errcode.New("meshRouteFirst")
			}
			if err := g.Mesh.Validate(g.Kind); err != nil {
				return err
			}
		case "ssh":
			if g.WG != nil || g.SOCKS != nil || !slices.ContainsFunc(hosts, func(h HostRecord) bool {
				return h.ID == g.SSHProfileID && h.Endpoint.Protocol == ""
			}) {
				return errcode.Errorf("messageTheSshHostReferencedByGatewayDoesNotExist", g.Name)
			}
			if g.UpstreamID != "" {
				return errcode.Errorf("messageTheUpstreamRouteForSshGatewayIsDeterminedByItsSourceHostS", g.Name)
			}
		case "socks5":
			if g.WG != nil || g.SSHProfileID != "" || g.SOCKS == nil {
				return errcode.New("messageInvalidSocks5GatewayConfiguration")
			}
			if err := profile.ValidateSOCKS(*g.SOCKS); err != nil {
				return err
			}
		case "wireguard":
			if g.WG == nil || g.SSHProfileID != "" || g.SOCKS != nil || g.UpstreamID != "" {
				return errcode.New("wgRouteFirst")
			}
			if err := profile.ValidateWireGuard(*g.WG); err != nil {
				return err
			}
		default:
			return errcode.New("messageUnknownGatewayType")
		}
	}
	if defaultGatewayID != "" && !ids[defaultGatewayID] {
		return errcode.New("messageTheDefaultGatewayDoesNotExist")
	}
	resolver := gatewayResolver{gateways: gateways, hosts: hosts, fallback: defaultGatewayID}
	for _, g := range gateways {
		if _, err := resolver.captureEndpointRoute(profile.Endpoint{Config: profile.Config{Gateway: g.ID}}); err != nil {
			return err
		}
	}
	for _, h := range hosts {
		if id := GatewayReference(h.Endpoint.Gateway); id != "" && !ids[id] {
			return errcode.New("messageTheGatewayReferencedByThisSessionDoesNotExist")
		}
		if _, err := resolver.hostRoute(h.ID, h.Endpoint.Gateway, nil); err != nil {
			return err
		}
	}
	return nil
}

// GatewayByID returns a deep copy of the gateway identified by id.
func (s *Service) GatewayByID(id string) (GatewayRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if i := slices.IndexFunc(s.gateways, func(g GatewayRecord) bool { return g.ID == id }); i >= 0 {
		return s.gateways[i].Clone(), true
	}
	return GatewayRecord{}, false
}

// UpsertGateway validates and inserts or updates a gateway record, checking for
// invalid configs, missing SSH hosts, WireGuard placement, and routing cycles.
func (s *Service) UpsertGateway(g GatewayRecord) (GatewayRecord, error) {
	s.mu.Lock()
	if s.catalogLoadErr != nil {
		err := fmt.Errorf("catalog was not loaded: %w", s.catalogLoadErr)
		s.mu.Unlock()
		return GatewayRecord{}, err
	}

	candidate := g.Clone()
	if candidate.ID == "" {
		candidate.ID = NewID()
	}
	candidate.Name = strings.TrimSpace(candidate.Name)
	if candidate.SOCKS != nil {
		candidate.SOCKS.Address = strings.TrimSpace(candidate.SOCKS.Address)
		candidate.SOCKS.Username = strings.TrimSpace(candidate.SOCKS.Username)
	}

	index := slices.IndexFunc(s.gateways, func(v GatewayRecord) bool { return v.ID == candidate.ID })
	trial := slices.Clone(s.gateways)
	if index < 0 {
		trial = append(trial, candidate)
	} else {
		trial[index] = candidate
	}
	if err := validateGateways(trial, s.hosts, s.defaultGatewayID); err != nil {
		s.mu.Unlock()
		return GatewayRecord{}, err
	}

	s.gateways = trial
	s.rev++
	dirty := s.onDirty
	result := candidate.Clone()
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return result, nil
}

// DeleteGateway removes gateway id if no default setting, host, or downstream
// gateway references it. Runtime active connection references must be checked
// by the coordinator (e.g. via service/conn.RefCount) before calling DeleteGateway.
func (s *Service) DeleteGateway(id string) (GatewayRecord, error) {
	s.mu.Lock()
	if s.catalogLoadErr != nil {
		err := fmt.Errorf("catalog was not loaded: %w", s.catalogLoadErr)
		s.mu.Unlock()
		return GatewayRecord{}, err
	}
	index := slices.IndexFunc(s.gateways, func(g GatewayRecord) bool { return g.ID == id })
	if index < 0 {
		s.mu.Unlock()
		return GatewayRecord{}, errcode.Errorf("messageGatewayDoesNotExist", id)
	}
	if len(s.gatewayReferencesLocked(id)) > 0 {
		s.mu.Unlock()
		return GatewayRecord{}, errcode.New("messageTheGatewayIsStillReferenced")
	}
	removed := s.gateways[index].Clone()
	s.gateways = slices.Delete(s.gateways, index, index+1)
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return removed, nil
}

// SetDefaultGateway sets or clears (when id == "") the application default gateway.
func (s *Service) SetDefaultGateway(id string) error {
	s.mu.Lock()
	if s.catalogLoadErr != nil {
		err := fmt.Errorf("catalog was not loaded: %w", s.catalogLoadErr)
		s.mu.Unlock()
		return err
	}
	if err := validateGateways(s.gateways, s.hosts, id); err != nil {
		s.mu.Unlock()
		return err
	}
	if s.defaultGatewayID == id {
		s.mu.Unlock()
		return nil
	}
	s.defaultGatewayID = id
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return nil
}

// ResolveGatewayRoute resolves the complete captured hop chain for gatewayID
// (first hop first, ending with gatewayID).
func (s *Service) ResolveGatewayRoute(gatewayID string) ([]profile.GatewayHop, error) {
	s.mu.RLock()
	resolver := gatewayResolver{gateways: s.gateways, hosts: s.hosts, fallback: s.defaultGatewayID}
	hops, err := resolver.captureEndpointRoute(profile.Endpoint{Config: profile.Config{Gateway: gatewayID}})
	s.mu.RUnlock()
	return hops, err
}

// ResolveHostGatewayRoute resolves the complete captured hop chain for saved
// host hostID.
func (s *Service) ResolveHostGatewayRoute(hostID string) ([]profile.GatewayHop, error) {
	s.mu.RLock()
	idx, ok := s.hostIndexLookupLocked(hostID)
	if !ok {
		s.mu.RUnlock()
		return nil, errcode.New("sessionUnavailableForTransfer")
	}
	ep := s.hosts[idx].Endpoint
	resolver := gatewayResolver{gateways: s.gateways, hosts: s.hosts, fallback: s.defaultGatewayID}
	hops, err := resolver.captureEndpointRoute(ep)
	s.mu.RUnlock()
	return hops, err
}

// CaptureGatewayRoute captures the gateway hop chain for ep (or validates and
// clones ep.GatewayRoute if already frozen).
func (s *Service) CaptureGatewayRoute(ep profile.Endpoint) ([]profile.GatewayHop, error) {
	s.mu.RLock()
	resolver := gatewayResolver{gateways: s.gateways, hosts: s.hosts, fallback: s.defaultGatewayID}
	hops, err := resolver.captureEndpointRoute(ep)
	s.mu.RUnlock()
	return hops, err
}

// FreezeGatewayRoute captures the current gateway route onto ep and returns
// the frozen copy.
func (s *Service) FreezeGatewayRoute(ep profile.Endpoint) (profile.Endpoint, error) {
	route, err := s.CaptureGatewayRoute(ep)
	if err != nil {
		return CloneEndpoint(ep), err
	}
	out := CloneEndpoint(ep)
	out.GatewayRoute = &route
	return out, nil
}

// CheckHostGatewaySelection validates whether assigning gateway selection to
// hostID would form a valid route without routing cycles.
func (s *Service) CheckHostGatewaySelection(hostID, selection string) error {
	s.mu.RLock()
	resolver := gatewayResolver{gateways: s.gateways, hosts: s.hosts, fallback: s.defaultGatewayID}
	_, err := resolver.hostRoute(hostID, selection, nil)
	s.mu.RUnlock()
	return err
}

// GatewayChain returns the ordered gateway definitions leading to gatewayID.
// When preview is non-nil, it overlays preview into the resolver without
// mutating service state (for live form validation and route preview).
func (s *Service) GatewayChain(gatewayID string, preview *GatewayRecord) ([]GatewayRecord, error) {
	s.mu.RLock()
	resolver := gatewayResolver{gateways: s.gateways, hosts: s.hosts, fallback: s.defaultGatewayID}
	if preview != nil {
		resolver = resolver.withGateway(preview.Clone())
	}
	ids, err := resolver.gatewayRoute(gatewayID, nil)
	if err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	chain := make([]GatewayRecord, 0, len(ids))
	for _, id := range ids {
		g, _ := resolver.gateway(id)
		chain = append(chain, g.Clone())
	}
	s.mu.RUnlock()
	return chain, nil
}

// GatewayFollowers returns the count of saved hosts following the default gateway.
func (s *Service) GatewayFollowers() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gatewayFollowersLocked()
}

func (s *Service) gatewayFollowersLocked() int {
	count := 0
	for _, h := range s.hosts {
		if h.Endpoint.Gateway == "" {
			count++
		}
	}
	return count
}

// GatewayReferences returns all static catalog references to gateway id.
func (s *Service) GatewayReferences(id string) []GatewayRef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gatewayReferencesLocked(id)
}

func (s *Service) gatewayReferencesLocked(id string) []GatewayRef {
	var refs []GatewayRef
	if s.defaultGatewayID == id {
		refs = append(refs, GatewayRef{
			Kind:      GatewayRefDefault,
			Followers: s.gatewayFollowersLocked(),
		})
	}
	for _, h := range s.hosts {
		if h.Endpoint.Gateway == id {
			refs = append(refs, GatewayRef{
				Kind:   GatewayRefHost,
				HostID: h.ID,
				Name:   h.Endpoint.Name,
			})
		}
	}
	for _, g := range s.gateways {
		if g.UpstreamID == id {
			refs = append(refs, GatewayRef{
				Kind:      GatewayRefGateway,
				GatewayID: g.ID,
				Name:      g.Name,
			})
		}
	}
	return refs
}

// WireGuardSaveInput holds normalized or raw string inputs for preparing a
// WireGuard gateway record and its encrypted vault credential payload.
type WireGuardSaveInput struct {
	ID                 string
	Name               string
	Endpoint           string
	PublicKey          string
	ClientPublicKey    string
	CredentialRevision string
	Addresses          string
	AllowedIPs         string
	DNS                string
	MTU                string
	Keepalive          string
	ListenPort         string
	PrivateKey         string
	PresharedKey       string
	RemovePresharedKey bool
}

func parseOptionalInt(text string, invalidErr error) (int, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, invalidErr
	}
	return n, nil
}

// PrepareWireGuardGateway parses and validates WireGuard fields, deriving the
// client public key and preparing any updated vault secret payload. Blank
// optional fields (Keepalive, ListenPort) default to 0.
func (s *Service) PrepareWireGuardGateway(ctx context.Context, input WireGuardSaveInput) (GatewayRecord, []vault.PlainItem, error) {
	id := input.ID
	if id == "" {
		id = NewID()
	}
	cfg := profile.WireGuardConfig{
		Endpoint:           strings.TrimSpace(input.Endpoint),
		PublicKey:          strings.TrimSpace(input.PublicKey),
		ClientPublicKey:    input.ClientPublicKey,
		Addresses:          splitWGList(input.Addresses),
		AllowedIPs:         splitWGList(input.AllowedIPs),
		DNS:                splitWGList(input.DNS),
		CredentialRevision: input.CredentialRevision,
	}
	var err error
	if cfg.MTU, err = strconv.Atoi(strings.TrimSpace(input.MTU)); err != nil {
		return GatewayRecord{}, nil, errcode.New("wgInvalidMTU")
	}
	if cfg.Keepalive, err = parseOptionalInt(input.Keepalive, errcode.New("wgInvalidKeepalive")); err != nil {
		return GatewayRecord{}, nil, err
	}
	if cfg.ListenPort, err = parseOptionalInt(input.ListenPort, errcode.New("wgInvalidListenPort")); err != nil {
		return GatewayRecord{}, nil, err
	}

	var items []vault.PlainItem
	if cfg.CredentialRevision == "" || input.PrivateKey != "" || input.PresharedKey != "" || input.RemovePresharedKey {
		var credential WireGuardCredential
		if cfg.CredentialRevision != "" {
			if credential, err = s.WireGuardCredentialForHop(ctx, id, cfg.CredentialRevision); err != nil {
				return GatewayRecord{}, nil, err
			}
		}
		if input.PrivateKey != "" {
			credential.PrivateKey = strings.TrimSpace(input.PrivateKey)
		}
		if credential.PrivateKey == "" {
			return GatewayRecord{}, nil, errcode.New("wgMissingPrivateKey")
		}
		if input.RemovePresharedKey {
			credential.PresharedKey = ""
		}
		if input.PresharedKey != "" {
			credential.PresharedKey = strings.TrimSpace(input.PresharedKey)
		}
		if cfg.ClientPublicKey, err = profile.WireGuardPublicKey(credential.PrivateKey); err != nil {
			credential.PrivateKey, credential.PresharedKey = "", ""
			return GatewayRecord{}, nil, err
		}
		if credential.PresharedKey != "" {
			key, err := profile.DecodeWireGuardKey(credential.PresharedKey)
			if err != nil {
				credential.PrivateKey, credential.PresharedKey = "", ""
				return GatewayRecord{}, nil, err
			}
			clear(key)
		}
		cfg.CredentialRevision = NewID()
		credential.Revision = cfg.CredentialRevision
		data, err := json.Marshal(credential)
		credential.PrivateKey, credential.PresharedKey = "", ""
		if err != nil {
			return GatewayRecord{}, nil, err
		}
		items = append(items, vault.PlainItem{
			ID:       WireGuardCredentialKey(id),
			Kind:     "gateway_password",
			Revision: cfg.CredentialRevision,
			Data:     data,
		})
	}

	g := GatewayRecord{
		ID:   id,
		Name: strings.TrimSpace(input.Name),
		Kind: "wireguard",
		WG:   &cfg,
	}
	return g, items, nil
}

// SOCKSSaveInput holds inputs for preparing a SOCKS5 gateway record and its
// vault credential additions/deletions.
type SOCKSSaveInput struct {
	ID              string
	Name            string
	UpstreamID      string
	Address         string
	Port            int
	Username        string
	Password        string
	PasswordSaved   bool
	PasswordRev     string
	PasswordChanged bool
	ClearPassword   bool
}

// PrepareSOCKSGateway validates SOCKS5 gateway fields and builds the vault
// plain items and deleted secret IDs needed for atomic persistence.
func PrepareSOCKSGateway(input SOCKSSaveInput) (GatewayRecord, []vault.PlainItem, []string, error) {
	id := input.ID
	if id == "" {
		id = NewID()
	}
	opts := profile.SOCKSGateway{
		Address:          strings.TrimSpace(input.Address),
		Port:             input.Port,
		Username:         strings.TrimSpace(input.Username),
		PasswordSaved:    input.PasswordSaved,
		PasswordRevision: input.PasswordRev,
	}
	var items []vault.PlainItem
	var deleted []string
	if input.ClearPassword || opts.Username == "" {
		opts.PasswordSaved = false
		opts.PasswordRevision = ""
		deleted = append(deleted, GatewayCredentialKey(id))
	}
	if input.PasswordChanged && input.Password != "" && opts.Username != "" {
		if len(input.Password) > 255 {
			return GatewayRecord{}, nil, nil, errcode.New("messageTheSocks5PasswordCannotExceedBytes")
		}
		opts.PasswordSaved = true
		opts.PasswordRevision = NewID()
		data, err := json.Marshal(sessionCredential{Revision: opts.PasswordRevision, Secret: input.Password})
		if err != nil {
			return GatewayRecord{}, nil, nil, err
		}
		items = append(items, vault.PlainItem{
			ID:       GatewayCredentialKey(id),
			Kind:     "gateway_password",
			Revision: opts.PasswordRevision,
			Data:     data,
		})
		deleted = nil
	}
	deleted = append(deleted, WireGuardCredentialKey(id))
	g := GatewayRecord{
		ID:         id,
		Name:       strings.TrimSpace(input.Name),
		Kind:       "socks5",
		UpstreamID: input.UpstreamID,
		SOCKS:      &opts,
	}
	return g, items, deleted, nil
}
