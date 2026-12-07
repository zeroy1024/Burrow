package hostinfo

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/infra/sshclient"
)

type mockExecCommandRunner struct {
	result sshclient.ExecResult
	err    error
}

func (m mockExecCommandRunner) Exec(context.Context, string) ([]byte, error) {
	return nil, errors.New("Exec should not be called when ExecCommand is implemented")
}

func (m mockExecCommandRunner) ExecCommand(context.Context, string) (sshclient.ExecResult, error) {
	return m.result, m.err
}

func (m mockExecCommandRunner) Files(context.Context) (Files, error) {
	return nil, errors.ErrUnsupported
}

type mockDiagnosticsRunner struct {
	output []byte
	err    error
}

func (m mockDiagnosticsRunner) Exec(context.Context, string) ([]byte, error) {
	return m.output, m.err
}

func (m mockDiagnosticsRunner) Files(context.Context) (Files, error) {
	return nil, errors.ErrUnsupported
}

func TestShellCommandHasNoNewlinesAndPassesShellSyntax(t *testing.T) {
	for name, cmd := range map[string]string{
		"monitorCommand":     monitorCommand,
		"hostFactsCommand":   hostFactsCommand,
		"darwinFactsCommand": darwinFactsCommand,
	} {
		if strings.ContainsAny(cmd, "\r\n") {
			t.Fatalf("%s contains raw newline: %q", name, cmd)
		}
	}
	if runtime.GOOS != "windows" {
		// Verify /bin/sh parses the inner command without syntax errors.
		for name, script := range map[string]string{
			"monitorScript":     monitorScript,
			"hostFactsScript":   hostFactsScript,
			"darwinFactsScript": darwinFactsScript,
		} {
			cmd := shellCommand(script)
			inner := strings.TrimPrefix(cmd, "exec /bin/sh -c '")
			inner = strings.TrimSuffix(inner, "'")
			inner = strings.ReplaceAll(inner, "'\\''", "'")
			if out, err := exec.Command("/bin/sh", "-n", "-c", inner).CombinedOutput(); err != nil {
				t.Fatalf("/bin/sh -n failed for %s: %v\n%s", name, err, out)
			}
		}
		if tcsh, err := exec.LookPath("tcsh"); err == nil {
			out, err := exec.Command(tcsh, "-c", darwinFactsCommand).CombinedOutput()
			if err != nil {
				t.Fatalf("tcsh failed running darwinFactsCommand: %v\n%s", err, out)
			}
		}
	}
}

func TestMonitorRateClampingAndFiniteGuards(t *testing.T) {
	prev := &linuxSample{
		hasCPU:     true,
		cpuTotal:   1000,
		cpuIdle:    500,
		hasNetwork: true,
		bytesIn:    1000,
		bytesOut:   2000,
		metrics: linuxMetrics{
			cores:            2,
			networkInterface: "eth0",
			uptime:           ptrFloat(100.0),
		},
		processes: map[monitorProcessID]monitorProcess{
			{pid: 1, start: 10}: {name: "burst", ticks: 100},
		},
	}

	// Process ticks jumped by 500 while total jiffies jumped by only 10 (500/10*200 = 10000% > 200%).
	// Uptime delta is 1e-320 so byte delta / seconds overflows to +Inf.
	curr := linuxSample{
		hasCPU:     true,
		cpuTotal:   1010,
		cpuIdle:    502,
		hasNetwork: true,
		bytesIn:    1 << 50,
		bytesOut:   1 << 50,
		metrics: linuxMetrics{
			cores:            2,
			networkInterface: "eth0",
			uptime:           ptrFloat(1e-320),
		},
		processes: map[monitorProcessID]monitorProcess{
			{pid: 1, start: 10}: {name: "burst", ticks: 600},
		},
	}
	prevTiny := *prev
	prevTiny.metrics.uptime = ptrFloat(0)

	completeMonitorRates(&curr, &prevTiny)
	if curr.metrics.cpu == nil || math.IsNaN(*curr.metrics.cpu) || math.IsInf(*curr.metrics.cpu, 0) {
		t.Fatalf("unexpected CPU metric: %v", curr.metrics.cpu)
	}
	if len(curr.metrics.top) != 1 || curr.metrics.top[0].cpu != 200 {
		t.Fatalf("expected process CPU clamped to 200%% (2 cores * 100), got %+v", curr.metrics.top)
	}
	if curr.metrics.down != nil || curr.metrics.up != nil {
		t.Fatalf("expected +Inf network rates to be dropped, got down=%v up=%v", curr.metrics.down, curr.metrics.up)
	}

	// L11: A backwards iowait/idle tick skips overall CPU% but keeps top process CPU%.
	idleBack := linuxSample{
		hasCPU:   true,
		cpuTotal: 1100,
		cpuIdle:  499,
		metrics:  linuxMetrics{cores: 2},
		processes: map[monitorProcessID]monitorProcess{
			{pid: 1, start: 10}: {name: "burst", ticks: 120},
		},
	}
	completeMonitorRates(&idleBack, prev)
	if idleBack.metrics.cpu != nil {
		t.Fatalf("expected nil overall CPU when idle decreased, got %v", *idleBack.metrics.cpu)
	}
	if len(idleBack.metrics.top) != 1 || idleBack.metrics.top[0].name != "burst" {
		t.Fatalf("expected top process list to survive idle wobble, got %+v", idleBack.metrics.top)
	}
}

func TestHostinfoToleratesBenignLoginStderrWhenFramedOutputValid(t *testing.T) {
	factsPayload := "__BURROW_HOST_FACTS_V1__\x00" +
		"hostname\x00web01\x00" +
		"kernel\x006.8.0\x00" +
		"system\x00ID=ubuntu\nVERSION_ID=\"24.04\"\nPRETTY_NAME=\"Ubuntu 24.04 LTS\"\n\x00" +
		"arch\x00x86_64\x00"

	zero := 0
	runner := mockExecCommandRunner{
		result: sshclient.ExecResult{
			Stdout:   []byte(factsPayload),
			Stderr:   []byte("mesg: ttyname failed: Inappropriate ioctl for device\n"),
			ExitCode: &zero,
		},
	}
	facts, err := (linuxCollector{}).Facts(t.Context(), runner, Detection{Platform: Linux})
	if err != nil {
		t.Fatalf("expected benign login stderr to be tolerated via ExecCommand, got %v", err)
	}
	if facts.Hostname != "web01" || facts.Kernel != "6.8.0" || facts.OSID != "ubuntu" {
		t.Fatalf("unexpected facts: %+v", facts)
	}

	// Non-zero exit code must fail even if stdout had framed marker.
	one := 1
	badExit := mockExecCommandRunner{
		result: sshclient.ExecResult{
			Stdout:   []byte(factsPayload),
			Stderr:   []byte("permission denied\n"),
			ExitCode: &one,
		},
	}
	if _, err := (linuxCollector{}).Facts(t.Context(), badExit, Detection{Platform: Linux}); err == nil {
		t.Fatal("expected non-zero exit code to fail")
	}

	// Unframed/corrupted stdout must fail and surface stderr diagnostics.
	badFrame := mockExecCommandRunner{
		result: sshclient.ExecResult{
			Stdout:   []byte("corrupted"),
			Stderr:   []byte("shell init failed\n"),
			ExitCode: &zero,
		},
	}
	if _, err := (linuxCollector{}).Facts(t.Context(), badFrame, Detection{Platform: Linux}); err == nil || !strings.Contains(err.Error(), "shell init failed") {
		t.Fatalf("expected stderr diagnostics in failure error, got %v", err)
	}

	// Runner returning ErrCommandDiagnostics from Exec also succeeds when framed output is valid.
	diagRunner := mockDiagnosticsRunner{
		output: []byte(factsPayload),
		err:    fmt.Errorf("%w: mesg: ttyname failed", sshclient.ErrCommandDiagnostics),
	}
	if f, err := (linuxCollector{}).Facts(t.Context(), diagRunner, Detection{Platform: Linux}); err != nil || f.Hostname != "web01" {
		t.Fatalf("expected ErrCommandDiagnostics to be tolerated for valid framed output, got facts=%+v err=%v", f, err)
	}
	// Detect must also tolerate benign login-shell stderr diagnostics on uname.
	detectDiag := mockDiagnosticsRunner{
		output: []byte("Linux web01 6.8.0\n"),
		err:    fmt.Errorf("%w: mesg: ttyname failed", sshclient.ErrCommandDiagnostics),
	}
	if d, err := Detect(t.Context(), detectDiag, ""); err != nil || d.Platform != Linux || d.Hostname != "web01" {
		t.Fatalf("Detect failed on benign stderr diagnostics: det=%+v err=%v", d, err)
	}

	// Linux sampler also tolerates benign stderr when framed monitor output parses cleanly.
	samplePayload := "__SSH_DESK_MONITOR_V2__\x00" +
		"cpu\x00cpu  100 0 50 850 0 0 0 0\ncpu0 100 0 50 850 0 0 0 0\n\x00" +
		"memory\x00MemTotal: 1000 kB\nMemAvailable: 500 kB\n\x00" +
		"network\x00\x00route\x00\x00route6\x00\x00" +
		"uptime\x00123.45 0.00\n\x00" +
		"load\x000.10 0.20 0.30 1/100 1\n\x00" +
		"mounts\x00\x00processes\x0010\x00top\x00ok\x00"
	sampler := (linuxCollector{}).NewSampler(mockExecCommandRunner{
		result: sshclient.ExecResult{
			Stdout:   []byte(samplePayload),
			Stderr:   []byte("stty: standard input: Inappropriate ioctl for device\n"),
			ExitCode: &zero,
		},
	})
	m, err := sampler.Sample(t.Context())
	if err != nil {
		t.Fatalf("sampler failed on benign stderr: %v", err)
	}
	if m.Memory == nil || *m.Memory != 50 || m.Cores != 1 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
	wantUnavailable := []string{MetricNetwork, MetricTopProcesses, MetricMount}
	if !slices.Equal(m.Unavailable, wantUnavailable) {
		t.Fatalf("Unavailable = %v, want %v", m.Unavailable, wantUnavailable)
	}
	if !errors.Is(ErrUnsupported, ErrUnsupported) || !errcode.IsCode(ErrUnsupported, "messageMonitoringIsNotSupportedOnThisSystemYet") {
		t.Fatalf("ErrUnsupported lost sentinel/code identity: %v", ErrUnsupported)
	}
	_ = time.Second
}

func ptrFloat(v float64) *float64 { return &v }
