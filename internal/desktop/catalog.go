package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/persistence"
	"github.com/zeroy1024/Burrow/internal/profile"
	"github.com/zeroy1024/Burrow/internal/store"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"golang.org/x/crypto/ssh"
)

type hostGroup struct {
	id        int
	stableID  string
	scope     section
	name      string
	hosts     []hostID
	collapsed bool
}

func (a *app) groupCollapsed(group *hostGroup) bool {
	return group.collapsed
}

func (a *app) setGroupCollapsed(group *hostGroup, collapsed bool) {
	group.collapsed = collapsed
}

type hostDrag struct {
	id    hostID
	group *hostGroup
}

func (a *app) rebuildHostIndex() {
	if len(a.hosts) == 0 {
		a.hostIndex = nil
		return
	}
	if a.hostIndex == nil {
		a.hostIndex = make(map[hostID]int, len(a.hosts))
	} else {
		clear(a.hostIndex)
	}
	for i, h := range a.hosts {
		if h.session.ID != "" {
			a.hostIndex[hostID(h.session.ID)] = i
		}
	}
}

func (a *app) hostIndexByID(id hostID) (int, bool) {
	if id == "" {
		return -1, false
	}
	if a.hostIndex == nil && len(a.hosts) > 0 {
		a.rebuildHostIndex()
	}
	idx, ok := a.hostIndex[id]
	if !ok || idx < 0 || idx >= len(a.hosts) || hostID(a.hosts[idx].session.ID) != id {
		return -1, false
	}
	return idx, true
}

func (a *app) hostByID(id hostID) (host, bool) {
	idx, ok := a.hostIndexByID(id)
	if !ok {
		return host{}, false
	}
	return a.hosts[idx], true
}

func (a *app) hasHost(id hostID) bool {
	_, ok := a.hostIndexByID(id)
	return ok
}

func (a *app) setHost(h host) hostID {
	if a.hostIndex == nil && len(a.hosts) > 0 {
		a.rebuildHostIndex()
	}
	id := hostID(h.session.ID)
	if idx, ok := a.hostIndexByID(id); ok {
		a.hosts[idx] = h
		return id
	}
	if a.hostIndex == nil {
		a.hostIndex = make(map[hostID]int, len(a.hosts)+1)
	}
	if id != "" {
		a.hostIndex[id] = len(a.hosts)
	}
	a.hosts = append(a.hosts, h)
	return id
}

func (a *app) removeHost(id hostID) (host, bool) {
	idx, ok := a.hostIndexByID(id)
	if !ok {
		return host{}, false
	}
	removed := a.hosts[idx]
	a.hosts = slices.Delete(a.hosts, idx, idx+1)
	a.rebuildHostIndex()
	return removed, true
}

func demoGroups(hosts []host) []*hostGroup {
	ids := func(from, to int) []hostID {
		out := make([]hostID, 0, to-from)
		for _, h := range hosts[from:to] {
			out = append(out, hostID(h.session.ID))
		}
		return out
	}
	return []*hostGroup{
		{id: 0, stableID: newSessionID(), scope: sectionSSH, name: "生产环境", hosts: ids(0, 4)},
		{id: 1, stableID: newSessionID(), scope: sectionSSH, name: "测试环境", hosts: ids(4, 7)},
		{id: 2, stableID: newSessionID(), scope: sectionSSH, name: "个人", hosts: ids(7, 9)},
		{id: 3, stableID: newSessionID(), scope: sectionFiles, name: "生产环境", hosts: []hostID{}},
		{id: 4, stableID: newSessionID(), scope: sectionFiles, name: "测试环境", hosts: []hostID{}},
		{id: 5, stableID: newSessionID(), scope: sectionFiles, name: "个人", hosts: []hostID{}},
	}
}

func (a *app) catalogGroups() []*hostGroup {
	var groups []*hostGroup
	for _, group := range a.groups {
		if group.scope == a.section {
			groups = append(groups, group)
		}
	}
	return groups
}

func (a *app) newCatalogGroup(name string) *hostGroup {
	id := a.nextCatalogGroupID
	for _, group := range a.groups {
		id = max(id, group.id+1)
	}
	a.nextCatalogGroupID = id + 1
	return &hostGroup{id: id, stableID: newSessionID(), scope: a.section, name: name}
}

func (a *app) groupDeleteDestination(source *hostGroup) *hostGroup {
	var destination *hostGroup
	for _, group := range a.groups {
		if group == source || group.scope != source.scope {
			continue
		}
		if group.name == "个人" {
			return group
		}
		if destination == nil {
			destination = group
		}
	}
	return destination
}

func (a *app) groupNames() []string {
	groups := a.catalogGroups()
	names := make([]string, len(groups))
	for i, group := range groups {
		names[i] = group.name
	}
	return names
}

func (a *app) catalogModeMatches(h host) bool {
	if a.section == sectionFiles {
		return h.protocol == "sftp" || h.protocol == "ftp"
	}
	return a.section == sectionSSH && h.protocol == ""
}

func (a *app) catalogModeCount(ids []hostID) int {
	count := 0
	for _, id := range ids {
		if h, ok := a.hostByID(id); ok && a.catalogModeMatches(h) {
			count++
		}
	}
	return count
}

func (a *app) moveGroup(source *hostGroup, position int) {
	if source == nil {
		return
	}
	groups := a.catalogGroups()
	from := slices.Index(groups, source)
	if from < 0 {
		return
	}
	groups = slices.Delete(groups, from, from+1)
	position = min(max(position, 0), len(groups))
	groups = slices.Insert(groups, position, source)
	visible := 0
	for i, group := range a.groups {
		if group.scope == a.section && visible < len(groups) {
			a.groups[i] = groups[visible]
			visible++
		}
	}
}

// position is the destination index after removing the source from its group.
func moveHost(drag hostDrag, destination *hostGroup, position int) {
	if drag.group == nil || destination == nil {
		return
	}
	from := slices.Index(drag.group.hosts, drag.id)
	if from < 0 {
		return
	}
	drag.group.hosts = slices.Delete(drag.group.hosts, from, from+1)
	position = min(max(position, 0), len(destination.hosts))
	destination.hosts = slices.Insert(destination.hosts, position, drag.id)
}

type catalogConfigState struct{ loadErr error }

type storedSession = profile.Endpoint

type catalogSnapshot struct {
	gateways       []gatewayConfig
	defaultGateway string
	hosts          []host
	groups         []*hostGroup
	groupValues    []hostGroup
}

func (a *app) snapshotCatalog() catalogSnapshot {
	snapshot := catalogSnapshot{
		gateways: slices.Clone(a.gateways), defaultGateway: a.defaultGateway,
		hosts: slices.Clone(a.hosts), groups: slices.Clone(a.groups),
		groupValues: make([]hostGroup, len(a.groups)),
	}
	for i, group := range a.groups {
		snapshot.groupValues[i] = *group
		snapshot.groupValues[i].hosts = slices.Clone(group.hosts)
	}
	return snapshot
}

func (a *app) restoreCatalog(snapshot catalogSnapshot) {
	a.gateways, a.defaultGateway = snapshot.gateways, snapshot.defaultGateway
	a.hosts, a.groups = slices.Clone(snapshot.hosts), slices.Clone(snapshot.groups)
	for i, group := range a.groups {
		*group = snapshot.groupValues[i]
		group.hosts = slices.Clone(snapshot.groupValues[i].hosts)
	}
	a.rebuildHostIndex()
}

func (a *app) beginCatalogMove(change func()) func(error) {
	snapshot := a.snapshotCatalog()
	change()
	return func(err error) {
		if err != nil {
			a.restoreCatalog(snapshot)
		}
	}
}

func (a *app) whenCatalogIdle(fn func()) {
	if !a.catalogSaving {
		fn()
		return
	}
	a.catalogReady = append(a.catalogReady, func() {
		a.whenCatalogIdle(fn)
	})
}

func (a *app) queueCatalogMoveAsync(change func(), done func(error)) {
	a.whenCatalogIdle(func() {
		a.commitCatalogMoveAsync(change, done)
	})
}

func (a *app) loadCatalog() error {
	a.emptyCatalog()
	err := a.readCatalog()
	if err != nil {
		a.emptyCatalog()
	}
	a.catalogConfig.loadErr = err
	return err
}

func (a *app) emptyCatalog() {
	a.gateways, a.defaultGateway = nil, ""
	a.hosts, a.hostIndex, a.keys = []host{}, nil, []managedKey{}
	a.groups = []*hostGroup{}
	a.savedWorkspace = nil
}

func (a *app) readCatalog() error {
	c, err := a.store.ReadCatalog(a.ctx)
	if err != nil {
		return err
	}
	groupIndex := map[string]int{}
	for _, g := range c.Groups {
		scope := sectionSSH
		if g.Scope == "files" {
			scope = sectionFiles
		}
		index := len(a.groups)
		groupIndex[g.ID] = index
		a.groups = append(a.groups, &hostGroup{id: index, stableID: g.ID, scope: scope, name: g.Name, collapsed: g.Collapsed})
	}
	for _, p := range c.Profiles {
		var s storedSession
		if err := json.Unmarshal(p.Value, &s); err != nil {
			return err
		}
		if s.ID != p.ID || s.KeyID != p.KeyID {
			return errors.New("profile identity does not match database references")
		}
		if gatewayReference(s.Gateway) != p.GatewayID {
			return errors.New("profile gateway reference does not match database")
		}
		group, exists := groupIndex[p.GroupID]
		if !exists {
			return errors.New("profile group does not exist")
		}
		h := transferStoredHost(s)
		if h.protocol == "ssh" {
			h.protocol = ""
		}
		if strings.TrimSpace(h.name) == "" || !profile.ValidHost(h.address) ||
			strings.ContainsAny(h.address+h.user, "\r\n\x00") || h.port < 1 || h.port > 65535 || h.os < 0 || h.os >= len(systems) {
			return errors.New("invalid profile endpoint")
		}
		scope := sectionSSH
		if h.protocol == "sftp" || h.protocol == "ftp" {
			scope = sectionFiles
		} else if h.protocol != "" {
			return errors.New("invalid profile protocol")
		}
		g := a.groups[group]
		if g.scope != scope || p.Position != len(g.hosts) {
			return errors.New("invalid profile group or order")
		}
		g.hosts = append(g.hosts, hostID(h.session.ID))
		a.hosts = append(a.hosts, h)
	}
	for _, k := range c.Keys {
		public, _, _, _, err := ssh.ParseAuthorizedKey(k.PublicKey)
		if err != nil {
			return fmt.Errorf("parse managed public key: %w", err)
		}
		if ssh.FingerprintSHA256(public) != k.Fingerprint {
			return errors.New("managed public key fingerprint mismatch")
		}
		created, err := time.Parse(time.RFC3339Nano, k.CreatedAt)
		if err != nil {
			return err
		}
		if k.SecretID != privateCredentialKey(k.ID) {
			return errors.New("managed key credential reference mismatch")
		}
		a.keys = append(a.keys, managedKey{PublicKey: k.PublicKey, ID: k.ID, Name: k.Name, Type: k.Kind, Fingerprint: k.Fingerprint, SecretID: k.SecretID, Comment: k.Comment, Bits: k.Bits, CreatedAt: created})
	}
	if err := validateSessionCatalog(a.hosts, a.keys); err != nil {
		return err
	}
	a.rebuildHostIndex()
	a.defaultGateway = c.DefaultGatewayID
	for _, record := range c.Gateways {
		var g gatewayConfig
		if err := json.Unmarshal(record.Value, &g); err != nil {
			return err
		}
		if g.ID != record.ID || g.SSHProfileID != record.SSHProfileID || g.UpstreamID != record.UpstreamID {
			return errors.New("gateway references do not match database")
		}
		a.gateways = append(a.gateways, g)
	}
	if err := a.validateGateways(); err != nil {
		return err
	}
	if c.Workspace != nil {
		saved, err := persistence.DecodeWorkspace(*c.Workspace)
		if err != nil {
			return err
		}
		if err := validateStoredWorkspace(saved, a.keys); err != nil {
			return err
		}
		a.savedWorkspace = saved
	}
	return nil
}

func (a *app) catalogSnapshotData() (store.Catalog, error) {
	if a.catalogConfig.loadErr != nil {
		return store.Catalog{}, fmt.Errorf("catalog was not loaded: %w", a.catalogConfig.loadErr)
	}
	if err := validateSessionCatalog(a.hosts, a.keys); err != nil {
		return store.Catalog{}, err
	}
	c := store.Catalog{}
	if err := a.gatewayCatalogValues(&c); err != nil {
		return c, err
	}
	for _, k := range a.keys {
		c.Keys = append(c.Keys, store.Key{PublicKey: k.PublicKey, ID: k.ID, Name: k.Name, Kind: k.Type, Fingerprint: k.Fingerprint, SecretID: k.SecretID, Comment: k.Comment, Bits: k.Bits, CreatedAt: k.CreatedAt.Format(time.RFC3339Nano)})
	}
	for order, g := range a.groups {
		if g.stableID == "" {
			g.stableID = newSessionID()
		}
		scope := "ssh"
		if g.scope == sectionFiles {
			scope = "files"
		}
		c.Groups = append(c.Groups, store.Group{ID: g.stableID, Scope: scope, Name: g.name, Position: order, Collapsed: g.collapsed})
		for position, id := range g.hosts {
			idx, ok := a.hostIndexByID(id)
			if !ok {
				return c, errors.New("group references missing profile")
			}
			h := &a.hosts[idx]
			initializeSession(h)
			if h.session.UpdatedAt.IsZero() {
				h.session.UpdatedAt = time.Now().UTC()
			}
			endpoint := snapshotWorkspaceSession(*h, h.session, false, 0).Endpoint
			data, err := json.Marshal(endpoint)
			if err != nil {
				return c, err
			}
			c.Profiles = append(c.Profiles, store.Profile{ID: h.session.ID, GroupID: g.stableID, Position: position, KeyID: h.session.KeyID, GatewayID: gatewayReference(h.session.Gateway), Value: data})
		}
	}
	if len(c.Profiles) != len(a.hosts) {
		return c, errors.New("every profile must belong to exactly one group")
	}
	saved := a.workspaceSnapshot()
	if err := validateStoredWorkspace(saved, a.keys); err != nil {
		return c, err
	}
	w, err := persistence.EncodeWorkspace(saved)
	if err != nil {
		return c, err
	}
	c.Workspace = &w
	return c, nil
}

func (a *app) showCatalogError(c *ui.Context) {
	if a.catalogError == nil {
		return
	}
	uikit.Toast(
		c,
		uikit.ToastProps{ID: "catalog-load-error", Title: locales.Key("messageUnableToLoadHostConfiguration"), Detail: locales.ErrorText(
			a.catalogError,
		), Tone: uikit.ToneDanger},
	)
	a.catalogError = nil
}
