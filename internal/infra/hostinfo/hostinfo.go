// Package hostinfo collects basic facts and live metrics from a remote host
// over its existing SSH transport, with one implementation per platform.
//
// Platform files are named *_host.go on purpose: a *_linux.go or *_windows.go
// suffix would make Go compile them only when building for that local OS,
// while every build must be able to read every kind of remote host.
package hostinfo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/sshclient"
)

type Platform = profile.Platform

const (
	Linux   = profile.PlatformLinux
	Darwin  = profile.PlatformDarwin
	Windows = profile.PlatformWindows
	// Other is a recognized but unsupported system, such as FreeBSD.
	Other = profile.PlatformOther
)

// Overrides lists the platforms a user can pin for a connection.
var Overrides = profile.PlatformOverrides

// Canonical metric identifiers reported in Metrics.Unavailable.
const (
	MetricCPU          = "cpu"
	MetricMemory       = "memory"
	MetricNetwork      = "network"
	MetricLoad         = "load"
	MetricUptime       = "uptime"
	MetricProcesses    = "processes"
	MetricTopProcesses = "top_processes"
	MetricMount        = "mount"
)

// ErrUnsupported reports a platform without monitoring support.
var ErrUnsupported = errcode.New("messageMonitoringIsNotSupportedOnThisSystemYet")

// ErrSamplingDeferred means a user operation took precedence over monitoring.
var ErrSamplingDeferred = errors.New("monitor sample deferred")

// Runner is the access a collector needs to one remote host.
type Runner interface {
	Exec(ctx context.Context, command string) ([]byte, error)
	// Files opens a short-lived view of the remote file system (SFTP).
	Files(ctx context.Context) (Files, error)
}

type Files interface {
	StatFilesystem(ctx context.Context, name string) (Usage, error)
	// ReadFile closes the file after the callback consumes its stream.
	ReadFile(ctx context.Context, name string, read func(io.Reader) error) error
	Close() error
}

// Reserved is the part of Free unavailable to unprivileged users.
type Usage struct{ Total, Free, Reserved uint64 }

// Facts are the slowly changing host details shown with a connection. The JSON
// names are persisted; records saved before Platform existed are Linux.
type Facts struct {
	Platform  Platform `json:"platform,omitempty"`
	Hostname  string   `json:"hostname"`
	OSID      string   `json:"osId"`
	OSVersion string   `json:"osVersion"`
	OSName    string   `json:"osName"`
	Kernel    string   `json:"kernel"`
	Arch      string   `json:"arch,omitempty"`
	// Shell is the default shell of a Windows OpenSSH server: cmd, powershell,
	// pwsh or another program's base name.
	Shell       string    `json:"shell,omitempty"`
	CollectedAt time.Time `json:"collectedAt"`
}

// Valid requires what each collector always reports. Other systems only have
// what uname happened to print.
func (f Facts) Valid() bool {
	if f.OSName == "" || f.CollectedAt.IsZero() || !f.Platform.Known() {
		return false
	}
	return f.Platform == Other || f.Hostname != "" && f.Kernel != ""
}

// Detection is what identifying the platform revealed. System, Hostname and
// Release come from uname when it ran.
type Detection struct {
	Platform                  Platform
	System, Hostname, Release string
}

type Collector interface {
	Facts(ctx context.Context, r Runner, d Detection) (Facts, error)
	// NewSampler starts monitoring one transport. The sampler keeps whatever
	// state its platform needs to turn counters into rates.
	NewSampler(r Runner) Sampler
}

type Sampler interface {
	// Sample takes one reading. Calls must not overlap.
	Sample(ctx context.Context) (Metrics, error)
	// Reset drops the rate baseline between readings after an interruption.
	Reset()
	// Disk reads root file-system usage for the root a sample identified by
	// Metrics.DiskKey. It keeps no sampler state and may run alongside Sample.
	Disk(ctx context.Context, key string) (Usage, error)
}

// BaseSampler can refresh the fast metrics while retaining the last details.
type BaseSampler interface {
	SampleBase(context.Context) (Metrics, error)
	// SampleDetail enriches the most recent successful base sample. A failed
	// detail request must leave the base counters intact.
	SampleDetail(context.Context) (Metrics, error)
	ResetDetailRates()
}

// Metrics is one normalized reading. Nil values were not measured; their
// names are listed in Unavailable.
type Metrics struct {
	CPU, Memory, Uptime, Down, Up *float64
	Cores                         int
	Load                          string
	MemoryUsed, MemoryTotal       uint64
	Processes                     *int
	Top                           []Process
	// DiskKey identifies the root file system; Disk results apply only to a
	// sample with the same key. Empty means disk usage cannot be attributed.
	DiskKey, DiskDevice, Filesystem string
	Unavailable                     []string
}

const TopProcessLimit = 10

type Process struct {
	Name string
	CPU  float64
}

func For(p Platform) Collector {
	switch p {
	case Linux:
		return linuxCollector{}
	case Darwin:
		return darwinCollector{}
	case Windows:
		return windowsCollector{}
	}
	return unsupported{}
}

// windowsBanner marks Win32-OpenSSH. A server may advertise any version
// string, so it is a hint that avoids running uname under cmd.exe.
const windowsBanner = "OpenSSH_for_Windows"

// Detect identifies the remote platform from the SSH banner and uname. A
// Windows default shell of WSL or Cygwin reports that environment; users pin
// the platform for such hosts.
func Detect(ctx context.Context, r Runner, banner string) (Detection, error) {
	if strings.Contains(banner, windowsBanner) {
		return Detection{Platform: Windows, System: "Windows"}, nil
	}
	var fields []string
	err := execFramed(ctx, r, "uname -snr", func(output string) error {
		fields = strings.Fields(output)
		if len(fields) == 0 {
			return errcode.New("messageUnableToDetectTheRemoteSystemSetItManuallyInSessionSettingsUname")
		}
		return nil
	})
	if err != nil {
		return Detection{}, errcode.Wrap("messageUnableToDetectTheRemoteSystemSetItManuallyInSessionSettings", err)
	}
	d := Detection{System: fields[0], Platform: Other}
	if len(fields) > 1 {
		d.Hostname = fields[1]
	}
	if len(fields) > 2 {
		d.Release = fields[2]
	}
	switch upper := strings.ToUpper(fields[0]); {
	case fields[0] == "Linux":
		d.Platform = Linux
	case fields[0] == "Darwin":
		d.Platform = Darwin
	case strings.HasPrefix(upper, "MINGW"), strings.HasPrefix(upper, "MSYS"), strings.HasPrefix(upper, "CYGWIN"):
		// Git for Windows or Cygwin on PATH answered for a Windows host.
		d.Platform, d.Hostname, d.Release = Windows, "", ""
	}
	return d, nil
}

// Collect identifies the platform, unless override pins one, and gathers its
// facts.
func Collect(ctx context.Context, r Runner, banner string, override Platform) (Facts, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	d := Detection{Platform: override}
	if override == "" {
		var err error
		if d, err = Detect(ctx, r, banner); err != nil {
			// Without uname, a Windows host behind a rewritten banner still
			// answers PowerShell.
			if facts, windowsErr := (windowsCollector{}).Facts(ctx, r, Detection{Platform: Windows}); windowsErr == nil {
				return facts, nil
			}
			return Facts{}, err
		}
	}
	return For(d.Platform).Facts(ctx, r, d)
}

type execCommander interface {
	ExecCommand(ctx context.Context, command string) (sshclient.ExecResult, error)
}

func execFramed(ctx context.Context, r Runner, command string, parse func(string) error) error {
	if commander, ok := r.(execCommander); ok {
		result, err := commander.ExecCommand(ctx, command)
		if err != nil {
			diagnostics := strings.ToValidUTF8(strings.TrimSpace(string(result.Stderr)), "\uFFFD")
			if diagnostics != "" {
				return fmt.Errorf("%w; stderr: %s", err, diagnostics)
			}
			return err
		}
		if result.ExitCode != nil && *result.ExitCode != 0 {
			return fmt.Errorf("SSH command exited with status %d", *result.ExitCode)
		}
		if parseErr := parse(string(result.Stdout)); parseErr != nil {
			if diagnostics := strings.ToValidUTF8(strings.TrimSpace(string(result.Stderr)), "\uFFFD"); diagnostics != "" {
				return fmt.Errorf("%w; stderr: %s", parseErr, diagnostics)
			}
			return parseErr
		}
		return nil
	}
	output, err := r.Exec(ctx, command)
	if err != nil && !errors.Is(err, sshclient.ErrCommandDiagnostics) {
		return err
	}
	if parseErr := parse(string(output)); parseErr != nil {
		if err != nil {
			return err
		}
		return parseErr
	}
	return nil
}

// unsupported records what detection found for another system so its name is
// shown, and reports ErrUnsupported for monitoring.
type unsupported struct{}

func (unsupported) Facts(_ context.Context, _ Runner, d Detection) (Facts, error) {
	name := d.Platform.DisplayName()
	if d.Platform == Other && d.System != "" {
		name = d.System
	}
	return sanitizeFacts(Facts{Platform: d.Platform, Hostname: d.Hostname, Kernel: d.Release, OSID: strings.ToLower(name),
		OSName: name, CollectedAt: time.Now().UTC()}), nil
}

const (
	maxRemoteFactFieldBytes = 256
	maxRemoteErrorBytes     = 1024
)

func sanitizeRemoteText(s string, maxBytes int) string {
	if s == "" {
		return ""
	}
	s = strings.ToValidUTF8(s, "\uFFFD")
	var b strings.Builder
	b.Grow(min(len(s), maxBytes))
	for _, r := range s {
		if unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
			if r == '\t' || r == '\n' || r == '\r' {
				r = ' '
			} else {
				continue
			}
		}
		if maxBytes > 0 && b.Len()+utf8.RuneLen(r) > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func sanitizeFacts(f Facts) Facts {
	f.Hostname = sanitizeRemoteText(f.Hostname, maxRemoteFactFieldBytes)
	f.Kernel = sanitizeRemoteText(f.Kernel, maxRemoteFactFieldBytes)
	f.OSID = sanitizeRemoteText(f.OSID, maxRemoteFactFieldBytes)
	f.OSName = sanitizeRemoteText(f.OSName, maxRemoteFactFieldBytes)
	f.OSVersion = sanitizeRemoteText(f.OSVersion, maxRemoteFactFieldBytes)
	f.Arch = sanitizeRemoteText(f.Arch, maxRemoteFactFieldBytes)
	f.Shell = sanitizeRemoteText(f.Shell, maxRemoteFactFieldBytes)
	return f
}

func (unsupported) NewSampler(Runner) Sampler { return unsupportedSampler{} }

// unsupportedSampler stands in until a platform has monitoring.

type unsupportedSampler struct{}

func (unsupportedSampler) Sample(context.Context) (Metrics, error) { return Metrics{}, ErrUnsupported }
func (unsupportedSampler) Reset()                                  {}
func (unsupportedSampler) Disk(context.Context, string) (Usage, error) {
	return Usage{}, ErrUnsupported
}
