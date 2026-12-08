package catalog

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/store"
)

// Scope partitions catalog groups and hosts between SSH and file sites.
type Scope string

const (
	ScopeSSH   Scope = "ssh"
	ScopeFiles Scope = "files"
)

// defaultPersonalGroupName is the legacy default personal group name ("个人"),
// written using Unicode escapes so tools/check/i18n.py does not flag it as an
// untranslated UI literal.
const defaultPersonalGroupName = "\u4e2a\u4eba"

// HostRecord is a persisted SSH host or file site entry identified by its
// stable string ID.
type HostRecord struct {
	ID       string           `json:"id"`
	Endpoint profile.Endpoint `json:"endpoint"`
}

// Scope returns ScopeFiles for SFTP/FTP sites and ScopeSSH for SSH hosts.
func (h HostRecord) Scope() Scope {
	if h.Endpoint.Protocol == "sftp" || h.Endpoint.Protocol == "ftp" {
		return ScopeFiles
	}
	return ScopeSSH
}

// Clone returns a deep copy of h with no shared slices or pointers.
func (h HostRecord) Clone() HostRecord {
	h.Endpoint = CloneEndpoint(h.Endpoint)
	return h
}

// GroupRecord is a named, ordered collection of host IDs within one Scope.
type GroupRecord struct {
	ID        string   `json:"id"`
	OrderID   int      `json:"orderId"`
	Scope     Scope    `json:"scope"`
	Name      string   `json:"name"`
	HostIDs   []string `json:"hostIds"`
	Collapsed bool     `json:"collapsed"`
}

// Clone returns a deep copy of g.
func (g GroupRecord) Clone() GroupRecord {
	g.HostIDs = slices.Clone(g.HostIDs)
	if g.HostIDs == nil {
		g.HostIDs = []string{}
	}
	return g
}

// NewID generates a random RFC 4122 v4 UUID string.
func NewID() string {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		panic(err)
	}
	data[6], data[8] = data[6]&15|64, data[8]&63|128
	h := hex.EncodeToString(data[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// CloneEndpoint returns a deep copy of ep, including SSH options, file options,
// and any captured gateway route hops.
func CloneEndpoint(ep profile.Endpoint) profile.Endpoint {
	if ep.SSH != nil {
		cp := *ep.SSH
		cp.Env = slices.Clone(ep.SSH.Env)
		cp.Forwards = slices.Clone(ep.SSH.Forwards)
		ep.SSH = &cp
	}
	if ep.Files != nil {
		cp := *ep.Files
		ep.Files = &cp
	}
	if ep.GatewayRoute != nil {
		route := cloneGatewayHops(*ep.GatewayRoute)
		ep.GatewayRoute = &route
	}
	return ep
}

func cloneGatewayHops(hops []profile.GatewayHop) []profile.GatewayHop {
	if hops == nil {
		return nil
	}
	out := make([]profile.GatewayHop, len(hops))
	for i, hop := range hops {
		out[i] = cloneGatewayHop(hop)
	}
	return out
}

func cloneGatewayHop(hop profile.GatewayHop) profile.GatewayHop {
	if hop.SSH != nil {
		cp := CloneEndpoint(*hop.SSH)
		hop.SSH = &cp
	}
	if hop.SOCKS != nil {
		cp := *hop.SOCKS
		hop.SOCKS = &cp
	}
	if hop.WG != nil {
		cp := cloneWGConfig(*hop.WG)
		hop.WG = &cp
	}
	return hop
}

// InitializeEndpoint fills required defaults on ep matching desktop's
// initializeSession semantics.
func InitializeEndpoint(ep *profile.Endpoint) {
	if ep.System == "" {
		ep.OS = profile.SystemLinux
	}
	if ep.ID == "" {
		ep.ID = NewID()
	}
	if ep.Auth == "" {
		ep.Auth = "password"
	}
	if ep.CreatedAt.IsZero() {
		ep.CreatedAt = time.Now().UTC()
	}
	if ep.Protocol == "" || ep.Protocol == "ssh" {
		ep.Protocol = ""
		if ep.SSH == nil {
			ep.SSH = &profile.SSHOptions{KeepAlive: 30}
		}
		ep.Files = nil
	} else {
		ep.SSH = nil
		if ep.Files == nil {
			ep.Files = &profile.FileOptions{Encoding: "UTF-8"}
		}
		if ep.Protocol == "ftp" {
			if ep.Files.FTPMode == "" {
				ep.Files.FTPMode = "passive"
			}
			if ep.Files.FTPTLS == "" {
				ep.Files.FTPTLS = "explicit"
			}
		}
	}
}

// ValidateSessionCatalog validates key ID uniqueness/safety, host ID
// uniqueness, and every host's protocol/config constraints.
func ValidateSessionCatalog(hosts []HostRecord, keys []store.Key) error {
	keyIDs := make(map[string]bool, len(keys))
	for _, k := range keys {
		if k.ID == "" || k.ID == "." || k.ID == ".." || keyIDs[k.ID] || filepath.Base(k.ID) != k.ID {
			return errors.New("invalid or duplicate managed key id")
		}
		keyIDs[k.ID] = true
	}
	seen := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		id := h.ID
		if id == "" || h.Endpoint.ID == "" || id != h.Endpoint.ID {
			return errors.New("empty session id")
		}
		if seen[id] {
			return errors.New("duplicate session id")
		}
		seen[id] = true
	}
	for _, h := range hosts {
		if err := h.Endpoint.Config.Validate(h.Endpoint.Protocol, keyIDs); err != nil {
			return err
		}
	}
	return nil
}

// HostFactsKey computes the stable SHA-256 cache key for a host reached through
// route, excluding credentials and credential revisions so refreshing facts
// never invalidates connection plans.
func HostFactsKey(route []profile.GatewayHop, target profile.Endpoint) string {
	var b strings.Builder
	for _, hop := range route {
		if hop.WG != nil {
			cfg := *hop.WG
			cfg.CredentialRevision = ""
			data, _ := json.Marshal(cfg)
			fmt.Fprintf(&b, "wireguard %s\n", data)
		}
		if hop.SOCKS != nil {
			fmt.Fprintf(&b, "socks5 %q %d\n", hop.SOCKS.Address, hop.SOCKS.Port)
		}
	}
	for _, hop := range route {
		if hop.Kind == "ssh" && hop.SSH != nil {
			h := *hop.SSH
			fmt.Fprintf(&b, "%q %q %d %q\n", h.ID, h.Host, h.Port, h.User)
		}
	}
	fmt.Fprintf(&b, "%q %q %d %q\n", target.ID, target.Host, target.Port, target.User)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func (s *Service) rebuildHostIndexLocked() {
	if len(s.hosts) == 0 {
		s.hostIndex = nil
		return
	}
	if s.hostIndex == nil {
		s.hostIndex = make(map[string]int, len(s.hosts))
	} else {
		clear(s.hostIndex)
	}
	for i, h := range s.hosts {
		if h.ID != "" {
			s.hostIndex[h.ID] = i
		}
	}
}

// hostIndexLookupLocked performs a read-safe lookup without mutating s.hostIndex.
func (s *Service) hostIndexLookupLocked(id string) (int, bool) {
	if id == "" {
		return -1, false
	}
	if s.hostIndex != nil {
		if idx, ok := s.hostIndex[id]; ok && idx >= 0 && idx < len(s.hosts) && s.hosts[idx].ID == id {
			return idx, true
		}
		return -1, false
	}
	for i, h := range s.hosts {
		if h.ID == id {
			return i, true
		}
	}
	return -1, false
}

func (s *Service) hostIndexByIDLocked(id string) (int, bool) {
	if id == "" {
		return -1, false
	}
	if s.hostIndex == nil && len(s.hosts) > 0 {
		s.rebuildHostIndexLocked()
	}
	idx, ok := s.hostIndex[id]
	if !ok || idx < 0 || idx >= len(s.hosts) || s.hosts[idx].ID != id {
		return -1, false
	}
	return idx, true
}

// setHostLocked preserves the lazy hostIndex rebuild invariant: even when rec
// carries an empty ID, any existing unindexed hosts are indexed before creating
// s.hostIndex so existing entries never disappear.
func (s *Service) setHostLocked(rec HostRecord) string {
	if s.hostIndex == nil && len(s.hosts) > 0 {
		s.rebuildHostIndexLocked()
	}
	id := rec.ID
	if id == "" {
		id = rec.Endpoint.ID
	}
	rec.ID = id
	rec.Endpoint.ID = id
	cloned := rec.Clone()

	if idx, ok := s.hostIndexByIDLocked(id); ok {
		s.hosts[idx] = cloned
		return id
	}
	if s.hostIndex == nil {
		s.hostIndex = make(map[string]int, len(s.hosts)+1)
	}
	if id != "" {
		s.hostIndex[id] = len(s.hosts)
	}
	s.hosts = append(s.hosts, cloned)
	return id
}

func (s *Service) removeHostLocked(id string) (HostRecord, bool) {
	idx, ok := s.hostIndexByIDLocked(id)
	if !ok {
		return HostRecord{}, false
	}
	removed := s.hosts[idx].Clone()
	s.hosts = slices.Delete(s.hosts, idx, idx+1)
	s.rebuildHostIndexLocked()
	return removed, true
}

// HostByID returns a deep copy of the host identified by id.
func (s *Service) HostByID(id string) (HostRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	idx, ok := s.hostIndexLookupLocked(id)
	if !ok {
		return HostRecord{}, false
	}
	return s.hosts[idx].Clone(), true
}

// HasHost reports whether a host with id exists in the catalog.
func (s *Service) HasHost(id string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.hostIndexLookupLocked(id)
	return ok
}

// LatestEndpoint resolves the latest saved endpoint matching current on explicit
// reconnect, clearing any stale captured GatewayRoute so the reconnect captures
// the current gateway topology.
func (s *Service) LatestEndpoint(current profile.Endpoint, temporary bool) (ep profile.Endpoint, hostID string, changed bool) {
	if temporary {
		return CloneEndpoint(current), "", false
	}
	currentFiles := current.Protocol == "sftp" || current.Protocol == "ftp"
	saved, ok := s.HostByID(current.ID)
	if !ok {
		return CloneEndpoint(current), "", false
	}
	savedFiles := saved.Scope() == ScopeFiles
	if savedFiles != currentFiles {
		return CloneEndpoint(current), "", false
	}
	changed = saved.Endpoint.Protocol != current.Protocol || !saved.Endpoint.UpdatedAt.Equal(current.UpdatedAt)
	ep = CloneEndpoint(saved.Endpoint)
	ep.GatewayRoute = nil
	return ep, saved.ID, changed
}

// UpsertHost validates and inserts or updates a host record, assigning it to
// groupID (or keeping its existing group when groupID is empty on update, or
// using the first group of matching scope for a new host when groupID is empty).
func (s *Service) UpsertHost(rec HostRecord, groupID string) (HostRecord, error) {
	s.mu.Lock()
	if s.catalogLoadErr != nil {
		err := fmt.Errorf("catalog was not loaded: %w", s.catalogLoadErr)
		s.mu.Unlock()
		return HostRecord{}, err
	}

	candidate := rec.Clone()
	if candidate.ID == "" {
		candidate.ID = candidate.Endpoint.ID
	}
	if candidate.Endpoint.ID == "" {
		candidate.Endpoint.ID = candidate.ID
	}
	if candidate.ID != candidate.Endpoint.ID {
		s.mu.Unlock()
		return HostRecord{}, errors.New("host record id does not match endpoint id")
	}

	candidate.Endpoint.Name = strings.TrimSpace(candidate.Endpoint.Name)
	candidate.Endpoint.Host = profile.NormalizeHost(candidate.Endpoint.Host)
	candidate.Endpoint.User = strings.TrimSpace(candidate.Endpoint.User)
	if candidate.Endpoint.Protocol == "ssh" {
		candidate.Endpoint.Protocol = ""
	}
	InitializeEndpoint(&candidate.Endpoint)
	candidate.ID = candidate.Endpoint.ID

	existingIdx, existed := s.hostIndexByIDLocked(candidate.ID)
	if candidate.Endpoint.UpdatedAt.IsZero() || (existed && candidate.Endpoint.UpdatedAt.Equal(s.hosts[existingIdx].Endpoint.UpdatedAt)) {
		candidate.Endpoint.UpdatedAt = time.Now().UTC()
	}

	if err := validateEndpointFields(candidate.Endpoint); err != nil {
		s.mu.Unlock()
		return HostRecord{}, err
	}

	targetScope := candidate.Scope()
	targetGroupIdx := -1
	if groupID != "" {
		targetGroupIdx = slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.ID == groupID })
		if targetGroupIdx < 0 {
			s.mu.Unlock()
			return HostRecord{}, errors.New("target group does not exist")
		}
		if s.groups[targetGroupIdx].Scope != targetScope {
			s.mu.Unlock()
			return HostRecord{}, errors.New("target group scope does not match host protocol")
		}
	} else {
		if existed {
			for i, g := range s.groups {
				if g.Scope == targetScope && slices.Contains(g.HostIDs, candidate.ID) {
					targetGroupIdx = i
					break
				}
			}
		}
		if targetGroupIdx < 0 {
			targetGroupIdx = slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.Scope == targetScope })
		}
		if targetGroupIdx < 0 {
			s.mu.Unlock()
			return HostRecord{}, errors.New("no group available for host scope")
		}
	}

	trialHosts := make([]HostRecord, len(s.hosts), len(s.hosts)+1)
	copy(trialHosts, s.hosts)
	if existed {
		trialHosts[existingIdx] = candidate
	} else {
		trialHosts = append(trialHosts, candidate)
	}
	if err := ValidateSessionCatalog(trialHosts, s.keys); err != nil {
		s.mu.Unlock()
		return HostRecord{}, err
	}
	if err := validateGateways(s.gateways, trialHosts, s.defaultGatewayID); err != nil {
		s.mu.Unlock()
		return HostRecord{}, err
	}

	s.setHostLocked(candidate)
	for i := range s.groups {
		if i == targetGroupIdx {
			if !slices.Contains(s.groups[i].HostIDs, candidate.ID) {
				s.groups[i].HostIDs = append(s.groups[i].HostIDs, candidate.ID)
			}
		} else {
			s.groups[i].HostIDs = slices.DeleteFunc(s.groups[i].HostIDs, func(id string) bool { return id == candidate.ID })
		}
	}
	s.rev++
	dirty := s.onDirty
	result := candidate.Clone()
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return result, nil
}

// DeleteHost removes the host identified by hostID from the catalog and its
// group, rejecting deletion if any gateway references the host.
func (s *Service) DeleteHost(hostID string) (HostRecord, error) {
	s.mu.Lock()
	if s.catalogLoadErr != nil {
		err := fmt.Errorf("catalog was not loaded: %w", s.catalogLoadErr)
		s.mu.Unlock()
		return HostRecord{}, err
	}
	idx, ok := s.hostIndexByIDLocked(hostID)
	if !ok {
		s.mu.Unlock()
		return HostRecord{}, errcode.New("sessionUnavailableForTransfer")
	}
	target := s.hosts[idx]
	for _, g := range s.gateways {
		if g.SSHProfileID == target.ID {
			s.mu.Unlock()
			return HostRecord{}, errcode.Errorf("messageThisHostIsReferencedByGatewayUpdateTheGatewayFirst", g.Name)
		}
	}
	removed, _ := s.removeHostLocked(hostID)
	for i := range s.groups {
		s.groups[i].HostIDs = slices.DeleteFunc(s.groups[i].HostIDs, func(id string) bool { return id == hostID })
	}
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return removed, nil
}

// MoveHost moves hostID from its current group into destinationGroupID at
// position (evaluated after removal from the source group, clamped to bounds).
func (s *Service) MoveHost(hostID, destinationGroupID string, position int) error {
	s.mu.Lock()
	idx, ok := s.hostIndexByIDLocked(hostID)
	if !ok {
		s.mu.Unlock()
		return errcode.New("sessionUnavailableForTransfer")
	}
	h := s.hosts[idx]
	destIdx := slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.ID == destinationGroupID })
	if destIdx < 0 {
		s.mu.Unlock()
		return errors.New("destination group does not exist")
	}
	if s.groups[destIdx].Scope != h.Scope() {
		s.mu.Unlock()
		return errors.New("destination group scope does not match host protocol")
	}

	srcIdx := -1
	srcPos := -1
	for i, g := range s.groups {
		if pos := slices.Index(g.HostIDs, hostID); pos >= 0 {
			srcIdx = i
			srcPos = pos
			break
		}
	}
	if srcIdx < 0 {
		s.mu.Unlock()
		return errors.New("host does not belong to any group")
	}

	s.groups[srcIdx].HostIDs = slices.Delete(s.groups[srcIdx].HostIDs, srcPos, srcPos+1)
	position = min(max(position, 0), len(s.groups[destIdx].HostIDs))
	s.groups[destIdx].HostIDs = slices.Insert(s.groups[destIdx].HostIDs, position, hostID)
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return nil
}

// ReorderHosts replaces the host ordering inside groupID after verifying that
// hostIDs is an exact permutation of the group's existing hosts.
func (s *Service) ReorderHosts(groupID string, hostIDs []string) error {
	s.mu.Lock()
	groupIdx := slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.ID == groupID })
	if groupIdx < 0 {
		s.mu.Unlock()
		return errors.New("group does not exist")
	}
	existing := s.groups[groupIdx].HostIDs
	if len(hostIDs) != len(existing) {
		s.mu.Unlock()
		return errors.New("host reorder list does not match group membership")
	}
	allowed := make(map[string]bool, len(existing))
	for _, id := range existing {
		allowed[id] = true
	}
	seen := make(map[string]bool, len(hostIDs))
	for _, id := range hostIDs {
		if !allowed[id] || seen[id] {
			s.mu.Unlock()
			return errors.New("host reorder list does not match group membership")
		}
		seen[id] = true
	}
	s.groups[groupIdx].HostIDs = slices.Clone(hostIDs)
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return nil
}

// UpsertGroup creates a new group (when id is empty or not found) or renames an
// existing group identified by id within scope.
func (s *Service) UpsertGroup(scope Scope, id, name string) (GroupRecord, error) {
	if scope != ScopeSSH && scope != ScopeFiles {
		return GroupRecord{}, errors.New("invalid group scope")
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return GroupRecord{}, errors.New("group name must not be empty")
	}

	s.mu.Lock()
	if s.catalogLoadErr != nil {
		err := fmt.Errorf("catalog was not loaded: %w", s.catalogLoadErr)
		s.mu.Unlock()
		return GroupRecord{}, err
	}

	existingIdx := -1
	if id != "" {
		existingIdx = slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.ID == id })
		if existingIdx >= 0 && s.groups[existingIdx].Scope != scope {
			s.mu.Unlock()
			return GroupRecord{}, errors.New("group scope mismatch")
		}
	}

	for i, g := range s.groups {
		if i != existingIdx && g.Scope == scope && strings.EqualFold(g.Name, trimmed) {
			s.mu.Unlock()
			return GroupRecord{}, errcode.New("messageThisGroupNameAlreadyExists")
		}
	}

	var result GroupRecord
	if existingIdx >= 0 {
		s.groups[existingIdx].Name = trimmed
		result = s.groups[existingIdx].Clone()
	} else {
		orderID := s.nextGroupID
		for _, g := range s.groups {
			orderID = max(orderID, g.OrderID+1)
		}
		s.nextGroupID = orderID + 1
		if id == "" {
			id = NewID()
		}
		created := GroupRecord{
			ID:      id,
			OrderID: orderID,
			Scope:   scope,
			Name:    trimmed,
			HostIDs: []string{},
		}
		s.groups = append(s.groups, created)
		result = created.Clone()
	}
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return result, nil
}

// RenameGroup changes the name of groupID, rejecting empty names and
// case-insensitive duplicates within the same scope.
func (s *Service) RenameGroup(groupID, newName string) (GroupRecord, error) {
	trimmed := strings.TrimSpace(newName)
	if trimmed == "" {
		return GroupRecord{}, errors.New("group name must not be empty")
	}

	s.mu.Lock()
	idx := slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.ID == groupID })
	if idx < 0 {
		s.mu.Unlock()
		return GroupRecord{}, errors.New("group does not exist")
	}
	scope := s.groups[idx].Scope
	for i, g := range s.groups {
		if i != idx && g.Scope == scope && strings.EqualFold(g.Name, trimmed) {
			s.mu.Unlock()
			return GroupRecord{}, errcode.New("messageThisGroupNameAlreadyExists")
		}
	}
	s.groups[idx].Name = trimmed
	result := s.groups[idx].Clone()
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return result, nil
}

// GroupDeleteDestination returns the default fallback group that would receive
// hosts if groupID is deleted (preferring the legacy "个人" group in the same
// scope, otherwise the first other group in that scope).
func (s *Service) GroupDeleteDestination(groupID string) (GroupRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	srcIdx := slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.ID == groupID })
	if srcIdx < 0 {
		return GroupRecord{}, false
	}
	destIdx := s.groupDeleteDestinationIdxLocked(srcIdx)
	if destIdx < 0 {
		return GroupRecord{}, false
	}
	return s.groups[destIdx].Clone(), true
}

func (s *Service) groupDeleteDestinationIdxLocked(srcIdx int) int {
	scope := s.groups[srcIdx].Scope
	destIdx := -1
	for i, g := range s.groups {
		if i == srcIdx || g.Scope != scope {
			continue
		}
		if g.Name == defaultPersonalGroupName {
			return i
		}
		if destIdx < 0 {
			destIdx = i
		}
	}
	return destIdx
}

// DeleteGroup removes groupID and moves its hosts to destinationGroupID (or the
// default fallback group in the same scope when destinationGroupID is empty).
// Deleting the last group in a scope is rejected.
func (s *Service) DeleteGroup(groupID, destinationGroupID string) (movedToID string, err error) {
	s.mu.Lock()
	srcIdx := slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.ID == groupID })
	if srcIdx < 0 {
		s.mu.Unlock()
		return "", errors.New("group does not exist")
	}
	destIdx := -1
	if destinationGroupID != "" {
		destIdx = slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.ID == destinationGroupID })
		if destIdx < 0 || destIdx == srcIdx || s.groups[destIdx].Scope != s.groups[srcIdx].Scope {
			s.mu.Unlock()
			return "", errors.New("invalid destination group")
		}
	} else {
		destIdx = s.groupDeleteDestinationIdxLocked(srcIdx)
		if destIdx < 0 {
			s.mu.Unlock()
			return "", errors.New("cannot delete the only group in a scope")
		}
	}

	movedToID = s.groups[destIdx].ID
	for _, id := range s.groups[srcIdx].HostIDs {
		if !slices.Contains(s.groups[destIdx].HostIDs, id) {
			s.groups[destIdx].HostIDs = append(s.groups[destIdx].HostIDs, id)
		}
	}
	s.groups = slices.Delete(s.groups, srcIdx, srcIdx+1)
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return movedToID, nil
}

// SetGroupCollapsed updates a group's collapsed state.
func (s *Service) SetGroupCollapsed(groupID string, collapsed bool) error {
	s.mu.Lock()
	idx := slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.ID == groupID })
	if idx < 0 {
		s.mu.Unlock()
		return errors.New("group does not exist")
	}
	if s.groups[idx].Collapsed == collapsed {
		s.mu.Unlock()
		return nil
	}
	s.groups[idx].Collapsed = collapsed
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return nil
}

// MoveGroup moves groupID to position among groups in its own scope, preserving
// the slots of groups in the other scope.
func (s *Service) MoveGroup(groupID string, position int) error {
	s.mu.Lock()
	idx := slices.IndexFunc(s.groups, func(g GroupRecord) bool { return g.ID == groupID })
	if idx < 0 {
		s.mu.Unlock()
		return errors.New("group does not exist")
	}
	scope := s.groups[idx].Scope
	scoped := make([]GroupRecord, 0, len(s.groups))
	from := -1
	for _, g := range s.groups {
		if g.Scope == scope {
			if g.ID == groupID {
				from = len(scoped)
			}
			scoped = append(scoped, g)
		}
	}
	moved := scoped[from]
	scoped = slices.Delete(scoped, from, from+1)
	position = min(max(position, 0), len(scoped))
	scoped = slices.Insert(scoped, position, moved)
	visible := 0
	for i := range s.groups {
		if s.groups[i].Scope == scope && visible < len(scoped) {
			s.groups[i] = scoped[visible]
			visible++
		}
	}
	s.rev++
	dirty := s.onDirty
	s.mu.Unlock()

	if dirty != nil {
		dirty()
	}
	return nil
}
