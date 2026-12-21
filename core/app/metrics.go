package app

import (
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/service/monitor"
)

type (
	MonitorSnapshot = monitor.TargetSnapshot
	MonitorCache    = monitor.SnapshotCache
	MonitorReadings = monitor.Readings
	Metrics         = hostinfo.Metrics
	SamplePoint     = monitor.SamplePoint
	History         = monitor.History
)

const (
	DefaultHistoryWindow = monitor.DefaultHistoryWindow
	TopProcessLimit      = hostinfo.TopProcessLimit
	MetricDisk           = monitor.MetricDisk
	MetricCPU            = hostinfo.MetricCPU
	MetricLoad           = hostinfo.MetricLoad
	MetricMemory         = hostinfo.MetricMemory
	MetricMount          = hostinfo.MetricMount
	MetricNetwork        = hostinfo.MetricNetwork
	MetricProcesses      = hostinfo.MetricProcesses
	MetricTopProcesses   = hostinfo.MetricTopProcesses
	MetricUptime         = hostinfo.MetricUptime
)

func Peak(samples []SamplePoint) (peak float64, ok bool) { return monitor.Peak(samples) }
func CPUScale(peak float64) float64                      { return monitor.CPUScale(peak) }

func DiskUsagePercent(usage *hostinfo.Usage) (percent float64, used, total uint64, ok bool) {
	return monitor.DiskUsagePercent(usage)
}

func SplitUptime(seconds *float64) (days, hours, minutes int64, ok bool) {
	return monitor.SplitUptime(seconds)
}

func FormatByteRate(bytesPerSec float64) (number, unit string) {
	return monitor.FormatByteRate(bytesPerSec)
}

func ParseLoad(load string, cores int) (fields []string, load1m *float64, high bool) {
	return monitor.ParseLoad(load, cores)
}

func FilesystemLabel(device, filesystem string) string {
	return monitor.FilesystemLabel(device, filesystem)
}

// SetTerminalMonitorView uses one demand per connection even when its panes
// appear in several tabs. The focused panel wins over visible footers.
func (a *App) SetTerminalMonitorView(hidden, active bool, footers []*TerminalGroup, panel *TerminalGroup) {
	switch {
	case hidden:
		a.monitor.SetDemand(monitor.Hidden, nil)
	case !active:
		a.monitor.SetDemand(monitor.OtherPage, nil)
	default:
		visible := make(map[string]monitor.Demand, len(footers))
		for _, group := range footers {
			visible[group.monitorKey()] = monitor.Footer
		}
		if panel != nil {
			visible[panel.monitorKey()] = monitor.Panel
		}
		a.monitor.SetDemand(monitor.BackgroundTab, visible)
	}
}
