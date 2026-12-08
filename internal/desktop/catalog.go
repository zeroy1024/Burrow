package desktop

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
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
	return group != nil && group.collapsed
}

func scopeFromSection(s section) svccatalog.Scope {
	if s == sectionFiles {
		return svccatalog.ScopeFiles
	}
	return svccatalog.ScopeSSH
}

func sectionFromScope(s svccatalog.Scope) section {
	if s == svccatalog.ScopeFiles {
		return sectionFiles
	}
	return sectionSSH
}

func hostFromEndpoint(ep profile.Endpoint) host {
	ep = svccatalog.CloneEndpoint(ep)
	return host{
		name:     ep.Name,
		user:     ep.User,
		address:  ep.Host,
		port:     ep.Port,
		latency:  -1,
		os:       ep.OS,
		system:   ep.System,
		protocol: ep.Protocol,
		session:  ep.Config,
	}
}

func endpointFromHost(h host) profile.Endpoint {
	h = cloneHostEndpoint(h)
	return profile.Endpoint{
		Config:   h.session,
		Protocol: h.protocol,
		Name:     h.name,
		Host:     h.address,
		Port:     h.port,
		User:     h.user,
		OS:       h.os,
		System:   h.system,
	}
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

func (a *app) groupByStableID(id string) *hostGroup {
	for _, g := range a.groups {
		if g.stableID == id {
			return g
		}
	}
	return nil
}

func (a *app) groupDeleteDestination(source *hostGroup) *hostGroup {
	if source == nil {
		return nil
	}
	if dest, ok := a.catalogSvc().GroupDeleteDestination(source.stableID); ok {
		if g := a.groupByStableID(dest.ID); g != nil {
			return g
		}
	}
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

type catalogConfigState struct{ loadErr error }

type storedSession = profile.Endpoint

func (a *app) beginCatalogMove(change func() error) (func(error), error) {
	cp := a.catalogSvc().Checkpoint()
	if err := change(); err != nil {
		a.catalogSvc().Restore(cp)
		a.syncCatalogView()
		return nil, err
	}
	a.syncCatalogView()
	return func(err error) {
		if err != nil {
			a.catalogSvc().Restore(cp)
			a.syncCatalogView()
		}
	}, nil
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

func (a *app) queueCatalogMoveAsync(change func() error, done func(error)) {
	a.whenCatalogIdle(func() {
		a.commitCatalogMoveAsync(change, done)
	})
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

func (a *app) findGroupByName(scope section, name string) *hostGroup {
	for _, g := range a.groups {
		if g.scope == scope && g.name == name {
			return g
		}
	}
	return nil
}

func (a *app) hostGroupOf(id hostID) *hostGroup {
	for _, g := range a.groups {
		if slices.Contains(g.hosts, id) {
			return g
		}
	}
	return nil
}
