// Package monitor provides headless, UI-independent remote host monitoring
// with versioned immutable snapshots, bounded sparkline history, and
// service-owned polling/freshness lifecycles.
package monitor

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	sshsession "github.com/zeroy1024/Burrow/core/internal/infra/session"
)

const (
	// DefaultPollInterval is the default delay between completed metric samples.
	DefaultPollInterval = 2 * time.Second
	// DefaultSampleTimeout is the default deadline for a single metric sample.
	DefaultSampleTimeout = 5 * time.Second
	// DefaultGap matches session.MonitorGap (PollInterval + SampleTimeout).
	DefaultGap = sshsession.MonitorGap
	// DefaultHistoryWindow is the default retention time span for sparkline series.
	DefaultHistoryWindow = 2 * time.Minute
	// DefaultMaxHistoryPoints is the default point budget per sparkline series.
	DefaultMaxHistoryPoints = 120
	// DefaultLowMemoryHistoryPoints is the default cap applied by TrimMemory.
	DefaultLowMemoryHistoryPoints = 20
	// DefaultDiskInterval is the minimum delay between automatic root-disk probes.
	DefaultDiskInterval = 30 * time.Second
	// DefaultDetailInterval is the delay between automatic Linux process and mount samples.
	DefaultDetailInterval = 10 * time.Second
	// DefaultDiskTimeout is the default deadline for a single root-disk probe.
	DefaultDiskTimeout = 3 * time.Second

	// MetricDisk is the canonical unavailable-metric ID appended when root disk
	// capacity collection fails.
	MetricDisk = "disk"
)

var (
	// ErrClosed reports operations invoked after Service.Close.
	ErrClosed = errors.New("monitor service closed")
	// ErrTargetNotFound reports operations on a target key that is not attached.
	ErrTargetNotFound = errors.New("monitor target not found")
	// ErrTargetDetached reports an in-flight operation interrupted by Detach or Close.
	ErrTargetDetached = errors.New("monitor target detached")
	// ErrPlatformUnknown reports RefreshNow before the target's platform is known.
	ErrPlatformUnknown = errors.New("monitor target platform unknown")
	// ErrDiskKeyUnknown reports RefreshDisk before a metric sample identifies the root disk.
	ErrDiskKeyUnknown = errors.New("monitor target disk key unknown")
)

// SamplePoint is a single timestamped reading in a sparkline series.
// A nil Value marks a gap where a reading was unavailable or failed.
type SamplePoint struct {
	At    time.Time `json:"at"`
	Value *float64  `json:"value,omitempty"`
}

// History holds bounded, time-windowed metric series for one monitored target.
// NetIn corresponds to hostinfo.Metrics.Down (bytes/sec received); NetOut
// corresponds to hostinfo.Metrics.Up (bytes/sec sent).
type History struct {
	CPU    []SamplePoint `json:"cpu,omitempty"`
	Memory []SamplePoint `json:"memory,omitempty"`
	Load   []SamplePoint `json:"load,omitempty"`
	NetIn  []SamplePoint `json:"netIn,omitempty"`
	NetOut []SamplePoint `json:"netOut,omitempty"`
}

// Window returns a deep-copied History retaining only points within [now-window, +inf).
// If window <= 0, all points are deep-copied without time filtering.
func (h History) Window(now time.Time, window time.Duration) History {
	return History{
		CPU:    cloneWindowSamples(h.CPU, now, window),
		Memory: cloneWindowSamples(h.Memory, now, window),
		Load:   cloneWindowSamples(h.Load, now, window),
		NetIn:  cloneWindowSamples(h.NetIn, now, window),
		NetOut: cloneWindowSamples(h.NetOut, now, window),
	}
}

// TargetSnapshot is a deep-copied, immutable, JSON/FFI-friendly view of one
// monitored target at a specific monotonic Rev.
type TargetSnapshot struct {
	Key             string            `json:"key"`
	Rev             uint64            `json:"rev"`
	Platform        hostinfo.Platform `json:"platform,omitempty"`
	Supported       bool              `json:"supported"`
	Unsupported     bool              `json:"unsupported"`
	Visible         bool              `json:"visible"`
	Polling         bool              `json:"polling"`
	Fresh           bool              `json:"fresh"`
	FreshUntil      time.Time         `json:"freshUntil,omitempty"`
	CollectingDisk  bool              `json:"collectingDisk"`
	LastError       error             `json:"-"`
	ErrorText       errcode.Text      `json:"errorText,omitempty"`
	Metrics         *hostinfo.Metrics `json:"metrics,omitempty"`
	History         History           `json:"history"`
	UpdatedAt       time.Time         `json:"updatedAt,omitempty"`
	DiskKey         string            `json:"diskKey,omitempty"`
	Disk            *hostinfo.Usage   `json:"disk,omitempty"`
	DiskPercent     *float64          `json:"diskPercent,omitempty"`
	DiskUsed        uint64            `json:"diskUsed,omitempty"`
	DiskTotal       uint64            `json:"diskTotal,omitempty"`
	DiskError       error             `json:"-"`
	DiskErrorText   errcode.Text      `json:"diskErrorText,omitempty"`
	DiskUnsupported bool              `json:"diskUnsupported"`
	DiskUpdatedAt   time.Time         `json:"diskUpdatedAt,omitempty"`
}

// IsFreshAt reports whether the snapshot's latest sample is valid and within
// its freshness window at now.
func (s TargetSnapshot) IsFreshAt(now time.Time) bool {
	if s.Metrics == nil || s.LastError != nil || !s.ErrorText.Empty() {
		return false
	}
	if s.UpdatedAt.IsZero() || s.FreshUntil.IsZero() {
		return false
	}
	at := now.Round(0)
	return !at.Before(s.UpdatedAt) && at.Before(s.FreshUntil)
}

// UnavailableMetrics returns canonical metric identifiers unavailable in this
// snapshot, appending MetricDisk when disk capacity collection failed.
func (s TargetSnapshot) UnavailableMetrics() []string {
	if s.Metrics == nil {
		return nil
	}
	out := make([]string, 0, len(s.Metrics.Unavailable)+1)
	for _, id := range s.Metrics.Unavailable {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	if (s.DiskError != nil || !s.DiskErrorText.Empty()) && !slices.Contains(out, MetricDisk) {
		out = append(out, MetricDisk)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Peak returns the maximum non-nil value across samples.
func Peak(samples []SamplePoint) (peak float64, ok bool) {
	for _, sample := range samples {
		if sample.Value == nil {
			continue
		}
		v := *sample.Value
		if !ok || v > peak {
			peak = v
			ok = true
		}
	}
	return peak, ok
}

// CPUScale chooses a chart ceiling above peak so lightly loaded hosts still
// display meaningful variation.
func CPUScale(peak float64) float64 {
	for _, step := range []float64{5, 10, 25, 50} {
		if peak*1.25 <= step {
			return step
		}
	}
	return 100
}

// DiskUsagePercent validates filesystem usage counters and computes used bytes
// and percentage without NaN or uint64 underflow.
func DiskUsagePercent(usage *hostinfo.Usage) (percent float64, used, total uint64, ok bool) {
	if usage == nil || usage.Free > usage.Total || usage.Reserved > usage.Free || usage.Reserved == usage.Total {
		return 0, 0, 0, false
	}
	total = usage.Total
	used = usage.Total - usage.Free
	// Like df, exclude blocks reserved for privileged users from the denominator.
	percent = float64(used) * 100 / float64(total-usage.Reserved)
	return percent, used, total, true
}

// SplitUptime decomposes an uptime reading in seconds into days, hours, and
// minutes, rejecting nil, negative, NaN, infinite, and overflow-prone (>1e15) values.
func SplitUptime(seconds *float64) (days, hours, minutes int64, ok bool) {
	if seconds == nil || math.IsNaN(*seconds) || math.IsInf(*seconds, 0) || *seconds < 0 || *seconds > 1e15 {
		return 0, 0, 0, false
	}
	totalMinutes := int64(*seconds) / 60
	days = totalMinutes / 1440
	hours = (totalMinutes / 60) % 24
	minutes = totalMinutes % 60
	return days, hours, minutes, true
}

// FormatByteRate splits a non-negative byte-per-second rate into its formatted
// numeric string and SI unit ("B/s", "KB/s", "MB/s", "GB/s"). Invalid inputs
// (negative, NaN, or Inf) return ("—", "").
func FormatByteRate(bytesPerSec float64) (number, unit string) {
	if math.IsNaN(bytesPerSec) || math.IsInf(bytesPerSec, 0) || bytesPerSec < 0 {
		return "—", ""
	}
	for _, step := range []struct {
		size float64
		name string
	}{{1e9, "GB/s"}, {1e6, "MB/s"}, {1e3, "KB/s"}} {
		if bytesPerSec >= step.size {
			return fmt.Sprintf("%.1f", bytesPerSec/step.size), step.name
		}
	}
	return fmt.Sprintf("%.0f", bytesPerSec), "B/s"
}

// ParseLoad splits 1/5/15-minute load averages, extracts the 1-minute load as
// a float64 when valid, and reports whether 1-minute load exceeds core count.
func ParseLoad(load string, cores int) (fields []string, load1m *float64, high bool) {
	fields = strings.Fields(strings.ReplaceAll(load, "/", " "))
	if len(fields) == 0 {
		return nil, nil, false
	}
	if v, err := strconv.ParseFloat(fields[0], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 {
		val := v
		load1m = &val
		if cores > 0 {
			high = v > float64(cores)
		}
	}
	return fields, load1m, high
}

// FilesystemLabel formats the root device and filesystem type without repeating
// identical names (such as overlay roots).
func FilesystemLabel(device, filesystem string) string {
	switch {
	case device == "" || device == filesystem:
		return filesystem
	case filesystem == "":
		return device
	default:
		return device + " · " + filesystem
	}
}

func (h *History) add(at time.Time, metrics hostinfo.Metrics, window time.Duration, maxPoints int) {
	_, load1m, _ := ParseLoad(metrics.Load, metrics.Cores)
	h.CPU = appendSample(h.CPU, at, metrics.CPU, window, maxPoints)
	h.Memory = appendSample(h.Memory, at, metrics.Memory, window, maxPoints)
	h.Load = appendSample(h.Load, at, load1m, window, maxPoints)
	h.NetIn = appendSample(h.NetIn, at, metrics.Down, window, maxPoints)
	h.NetOut = appendSample(h.NetOut, at, metrics.Up, window, maxPoints)
}

func (h *History) trim(maxPoints int) bool {
	if maxPoints < 0 {
		maxPoints = 0
	}
	changed := false
	h.CPU, changed = trimSeries(h.CPU, maxPoints, changed)
	h.Memory, changed = trimSeries(h.Memory, maxPoints, changed)
	h.Load, changed = trimSeries(h.Load, maxPoints, changed)
	h.NetIn, changed = trimSeries(h.NetIn, maxPoints, changed)
	h.NetOut, changed = trimSeries(h.NetOut, maxPoints, changed)
	return changed
}

func appendSample(samples []SamplePoint, at time.Time, value *float64, window time.Duration, maxPoints int) []SamplePoint {
	if len(samples) > 0 && at.Before(samples[len(samples)-1].At) {
		samples = nil
	}
	samples = dropExpiredSamples(samples, at, window)
	samples = append(samples, SamplePoint{At: at, Value: cloneFloat64(value)})
	if maxPoints > 0 && len(samples) > maxPoints {
		samples = compactSlice(samples[len(samples)-maxPoints:])
	}
	return samples
}

func dropExpiredSamples(samples []SamplePoint, now time.Time, window time.Duration) []SamplePoint {
	if len(samples) == 0 || window <= 0 {
		return samples
	}
	start := now.Add(-window)
	drop := 0
	for drop < len(samples) && samples[drop].At.Before(start) {
		drop++
	}
	if drop == 0 {
		return samples
	}
	if drop == len(samples) {
		return nil
	}
	// Compact once the dropped prefix grows so old backing arrays are released.
	remaining := samples[drop:]
	if drop >= len(remaining) {
		return compactSlice(remaining)
	}
	return remaining
}

func trimSeries(samples []SamplePoint, maxPoints int, changed bool) ([]SamplePoint, bool) {
	if len(samples) > maxPoints {
		changed = true
		if maxPoints == 0 {
			return nil, true
		}
		return compactSlice(samples[len(samples)-maxPoints:]), true
	}
	if len(samples) == 0 {
		return nil, changed
	}
	if cap(samples) > len(samples) {
		return compactSlice(samples), changed
	}
	return samples, changed
}

func compactSlice(samples []SamplePoint) []SamplePoint {
	if len(samples) == 0 {
		return nil
	}
	out := make([]SamplePoint, len(samples))
	copy(out, samples)
	return out
}

func cloneWindowSamples(samples []SamplePoint, now time.Time, window time.Duration) []SamplePoint {
	if len(samples) == 0 {
		return nil
	}
	startIdx := 0
	if window > 0 {
		cutoff := now.Add(-window)
		for startIdx < len(samples) && samples[startIdx].At.Before(cutoff) {
			startIdx++
		}
	}
	if startIdx >= len(samples) {
		return nil
	}
	src := samples[startIdx:]
	out := make([]SamplePoint, len(src))
	for i, pt := range src {
		out[i] = SamplePoint{
			At:    pt.At,
			Value: cloneFloat64(pt.Value),
		}
	}
	return out
}

func cloneFloat64(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneInt(v *int) *int {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneUsage(u *hostinfo.Usage) *hostinfo.Usage {
	if u == nil {
		return nil
	}
	c := *u
	return &c
}

func cloneMetrics(m *hostinfo.Metrics) *hostinfo.Metrics {
	if m == nil {
		return nil
	}
	out := *m
	out.CPU = cloneFloat64(m.CPU)
	out.Memory = cloneFloat64(m.Memory)
	out.Uptime = cloneFloat64(m.Uptime)
	out.Down = cloneFloat64(m.Down)
	out.Up = cloneFloat64(m.Up)
	out.Processes = cloneInt(m.Processes)
	out.Top = slices.Clone(m.Top)
	out.Unavailable = slices.Clone(m.Unavailable)
	return &out
}

func cloneErrText(t errcode.Text) errcode.Text {
	out := t
	if len(t.Args) > 0 {
		out.Args = make(map[string]any, len(t.Args))
		for k, v := range t.Args {
			out.Args[k] = v
		}
	}
	if len(t.Parts) > 0 {
		out.Parts = make([]errcode.Text, len(t.Parts))
		for i, part := range t.Parts {
			out.Parts[i] = cloneErrText(part)
		}
	}
	return out
}
