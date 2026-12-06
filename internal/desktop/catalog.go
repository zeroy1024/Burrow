package desktop

import "slices"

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

func demoGroups() []*hostGroup {
	return []*hostGroup{
		{id: 0, scope: sectionSSH, name: "生产环境", hosts: []hostID{0, 1, 2, 3}},
		{id: 1, scope: sectionSSH, name: "测试环境", hosts: []hostID{4, 5, 6}},
		{id: 2, scope: sectionSSH, name: "个人", hosts: []hostID{7, 8}},
		{id: 3, scope: sectionFiles, name: "生产环境", hosts: []hostID{}},
		{id: 4, scope: sectionFiles, name: "测试环境", hosts: []hostID{}},
		{id: 5, scope: sectionFiles, name: "个人", hosts: []hostID{}},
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
		if int(id) >= 0 && int(id) < len(a.hosts) && a.catalogModeMatches(a.hosts[id]) {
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
