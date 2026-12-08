package desktop

import (
	"fmt"
	"strings"

	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	sshsession "github.com/zeroy1024/Burrow/internal/infra/session"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svcmonitor "github.com/zeroy1024/Burrow/internal/service/monitor"
)

// monitorHandle binds an SSH connection group's active ShellServices generation
// to a target entry inside core.Monitor().
type monitorHandle struct {
	key      string
	services *sshsession.ShellServices
	service  *svcmonitor.Service
}

func (m *monitorHandle) detach() {
	if m != nil && m.service != nil && m.key != "" {
		m.service.Detach(m.key)
	}
}

func (a *app) monitorService() *svcmonitor.Service {
	if a.core != nil {
		return a.core.Monitor()
	}
	return nil
}

// sessionMonitorSnapshot returns the latest immutable monitor snapshot for the
// session's active SSH transport.
func (a *app) sessionMonitorSnapshot(session *remoteSession) (svcmonitor.TargetSnapshot, bool) {
	run := session.ssh
	if run == nil {
		return svcmonitor.TargetSnapshot{}, false
	}
	m := run.monitor
	if m == nil || m.service == nil || m.services == nil || m.services.Context().Err() != nil {
		return svcmonitor.TargetSnapshot{}, false
	}
	if session.connection == nil || a.core == nil {
		return svcmonitor.TargetSnapshot{}, false
	}
	services, ok := a.core.Conn().ShellServices(svcconn.ScopeTerminal, session.connection.id)
	if !ok || services != m.services {
		return svcmonitor.TargetSnapshot{}, false
	}
	return m.service.Snapshot(m.key)
}

func (a *app) attachMonitor(group *sshConnectionGroup, services *sshsession.ShellServices, runner hostinfo.Runner) *monitorHandle {
	if group == nil || services == nil {
		return nil
	}
	m := group.monitor
	if m == nil || m.services != services {
		m.detach()
		svc := a.monitorService()
		key := "ssh-group:" + group.id
		platform, known := a.groupPlatform(group)
		if svc != nil {
			svc.AttachShellServices(key, services, runner, platform)
			if !known && a.core != nil {
				if snap, ok := a.core.Conn().GroupSnapshot(svcconn.ScopeTerminal, group.id); ok && !snap.FactsPending && !snap.FactsError.Empty() {
					svc.SetError(key, fmt.Errorf("%s: %s", locales.T("messageUnableToRetrieveHostInformation2"), locales.FromText(snap.FactsError).String()))
				}
			}
		}
		m = &monitorHandle{
			key:      key,
			services: services,
			service:  svc,
		}
		group.monitor = m
		return m
	}
	a.startMonitor(group)
	return m
}

func (a *app) startMonitor(group *sshConnectionGroup) {
	if group == nil || a.core == nil {
		return
	}
	m := group.monitor
	if m == nil || m.service == nil || m.services == nil {
		return
	}
	services, ok := a.core.Conn().ShellServices(svcconn.ScopeTerminal, group.id)
	if !ok || services != m.services || m.services.Context().Err() != nil {
		return
	}
	platform, known := a.groupPlatform(group)
	if !known {
		if snap, ok := a.core.Conn().GroupSnapshot(svcconn.ScopeTerminal, group.id); ok && !snap.FactsPending && !snap.FactsError.Empty() {
			m.service.SetError(m.key, fmt.Errorf("%s: %s", locales.T("messageUnableToRetrieveHostInformation2"), locales.FromText(snap.FactsError).String()))
		}
		return
	}
	m.service.SetPlatform(m.key, platform)
}

func (a *app) syncConnectedMonitors() {
	seen := map[*sshConnectionGroup]bool{}
	for _, tab := range a.tabs.Items {
		for _, session := range tab.Root.Sessions() {
			if group := session.connection; group != nil && !seen[group] {
				seen[group] = true
				a.startMonitor(group)
			}
		}
	}
}

// monitorNotice explains failed or missing metrics. Collection progress and
// unsupported platforms show in the panel header instead.
func monitorNotice(snap *svcmonitor.TargetSnapshot) string {
	if snap == nil {
		return ""
	}
	if !snap.ErrorText.Empty() {
		return locales.T("messageMonitoringCollectionFailed") + locales.FromText(snap.ErrorText).String()
	}
	if snap.LastError != nil {
		return locales.T("messageMonitoringCollectionFailed") + locales.ErrorText(snap.LastError).String()
	}
	if snap.Metrics == nil {
		return ""
	}
	ids := snap.UnavailableMetrics()
	if len(ids) == 0 {
		return ""
	}
	unavailable := make([]string, 0, len(ids))
	for _, id := range ids {
		unavailable = append(unavailable, monitorUnavailableLabel(id))
	}
	return locales.T("messageUnavailable") + strings.Join(unavailable, locales.T("commonListSeparator"))
}

func platformDisplayName(p hostinfo.Platform) string {
	switch p {
	case hostinfo.Linux, hostinfo.Darwin, hostinfo.Windows:
		return p.DisplayName()
	default:
		return locales.T("messageOtherSystem")
	}
}

func monitorUnavailableLabel(id string) string {
	switch id {
	case hostinfo.MetricCPU:
		return "CPU"
	case hostinfo.MetricMemory:
		return locales.T("messageMemory")
	case hostinfo.MetricNetwork:
		return locales.T("messageNetwork")
	case hostinfo.MetricLoad:
		return locales.T("messageLoad2")
	case hostinfo.MetricUptime:
		return locales.T("messageUptime2")
	case hostinfo.MetricProcesses:
		return locales.T("messageProcessCount")
	case hostinfo.MetricTopProcesses:
		return locales.T("messageTopProcesses")
	case hostinfo.MetricMount:
		return locales.T("messageMountInformation")
	case svcmonitor.MetricDisk:
		return locales.T("messageDiskCapacity")
	default:
		return id
	}
}

func monitorText(value string) string {
	if value == "" {
		return "—"
	}
	return value
}

// monitorUptime drops the minutes when brief and the host has been up a day.
func monitorUptime(value *float64, brief bool) string {
	days, hours, minutes, ok := svcmonitor.SplitUptime(value)
	if !ok {
		return "—"
	}
	if brief && days > 0 {
		return fmt.Sprintf(locales.T("messageDH"), days, hours)
	}
	if brief {
		return fmt.Sprintf(locales.T("messageHMin"), hours, minutes)
	}
	return fmt.Sprintf(locales.T("messageDHMin"), days, hours, minutes)
}
