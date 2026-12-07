package desktop

import (
	"slices"

	"github.com/zeroy1024/Burrow/internal/infra/store"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/mcpserver"
)

func (a *app) mcpAccepting() bool {
	return a.mcpCtrl != nil && a.mcpCtrl.StatusSnapshot().Accepting
}

func (a *app) mcpConnections() []mcpserver.Connection {
	if a.mcpCtrl == nil {
		return nil
	}
	return a.mcpCtrl.ConnectionsSnapshot()
}

func (a *app) mcpConnectionFilterIDs(id string) []string {
	if a.mcpCtrl == nil {
		if id == "" || id == "all" {
			return nil
		}
		return []string{id}
	}
	return a.mcpCtrl.ConnectionFilterIDs(id)
}

func (a *app) mcpGrants() []mcpKeyGrant {
	if a.mcpCtrl == nil {
		return nil
	}
	templates := a.mcpCtrl.GrantTemplates()
	grants := make([]mcpKeyGrant, 0, len(templates))
	for _, tpl := range templates {
		grants = append(grants, mcpKeyGrant{
			ConnectionID:   tpl.ConnectionID,
			EndpointDigest: tpl.EndpointDigest,
			Name:           tpl.Name,
			Protocol:       tpl.Protocol,
			Endpoint:       tpl.Endpoint,
			SupportsFiles:  tpl.SupportsFiles,
			SupportsSSH:    tpl.SupportsSSH,
			Sources:        slices.Clone(tpl.Sources),
		})
	}
	return grants
}

func cloneMCPGrants(grants []mcpKeyGrant) []mcpKeyGrant {
	cloned := slices.Clone(grants)
	for i := range cloned {
		cloned[i].Sources = slices.Clone(cloned[i].Sources)
	}
	return cloned
}

func (g *mcpKeyGrant) updatePermissions() {
	g.AllowRead, g.AllowWrite, g.AllowExec = false, false, false
	for _, s := range g.Sources {
		g.AllowRead, g.AllowWrite, g.AllowExec = g.AllowRead || s.Read, g.AllowWrite || s.Write, g.AllowExec || s.Exec
	}
}

func (g *mcpKeyGrant) setPermission(capability string, enabled bool) {
	for i := range g.Sources {
		if enabled && i != 0 {
			continue
		}
		switch capability {
		case "read":
			g.Sources[i].Read = enabled
		case "write":
			g.Sources[i].Write = enabled
		case "exec":
			g.Sources[i].Exec = enabled
		}
	}
	g.updatePermissions()
}

func (g *mcpKeyGrant) loadPermissions(grants []store.MCPGrant) {
	legacyFiles := false
	for i := range g.Sources {
		source := &g.Sources[i]
		for _, grant := range grants {
			if grant.ConnectionID != source.ConnectionID {
				continue
			}
			if grant.EndpointDigest != source.EndpointDigest {
				g.Warning = locales.Key("messageConnectionDetailsChangedAndThePreviousGrantIsInvalidSelectPermissionsAgainAnd")
				continue
			}
			source.Read, source.Write, source.Exec = grant.Read, grant.Write, grant.Exec
			legacyFiles = legacyFiles || i > 0 && (grant.Read || grant.Write)
		}
	}
	if legacyFiles && g.Warning.Empty() {
		g.Warning = locales.Key("messageShownAsOneConnectionExistingFileGrantsRetainTheOriginalSftpSettingsNew")
	}
	g.updatePermissions()
}
