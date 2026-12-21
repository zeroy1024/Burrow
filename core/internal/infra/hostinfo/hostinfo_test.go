package hostinfo

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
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
		"monitorDetailCommand": monitorDetailCommand,
		"monitorBaseCommand":   monitorBaseCommand,
		"hostFactsCommand":     hostFactsCommand,
		"darwinFactsCommand":   darwinFactsCommand,
	} {
		if strings.ContainsAny(cmd, "\r\n") {
			t.Fatalf("%s contains raw newline: %q", name, cmd)
		}
	}
	if runtime.GOOS != "windows" {
		// Verify /bin/sh parses the inner command without syntax errors.
		for name, script := range map[string]string{
			"monitorDetailScript": monitorDetailScript,
			"monitorBaseScript":   monitorBaseScript,
			"hostFactsScript":     hostFactsScript,
			"darwinFactsScript":   darwinFactsScript,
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

func TestLinuxCollectorPreservesFileBudgetAndFraming(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	payload := strings.Repeat("line with whitespace \t and %s\n", 500) + "final line"
	path := filepath.Join(t.TempDir(), "mountinfo")
	if err := os.WriteFile(path, []byte(payload), 0600); err != nil {
		t.Fatal(err)
	}
	script := linuxCollectorShell + `
emit_file at_limit "$1" "$2"
emit_file over_limit "$1" "$3"
emit_file missing "$1.missing" "$2"
`
	out, err := exec.CommandContext(t.Context(), "/bin/sh", "-c", script, "collector",
		path, fmt.Sprint(len(payload)+1), fmt.Sprint(len(payload))).Output()
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Split(string(out), "\x00")
	if len(fields) != 7 || fields[0] != "at_limit" || fields[1] != payload+"\n" ||
		fields[2] != "over_limit" || fields[3] != "" || fields[4] != "missing" || fields[5] != "" || fields[6] != "" {
		t.Fatalf("unexpected collector output of %d bytes in %d fields", len(out), len(fields))
	}
}

func TestLinuxCompactCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	dir := t.TempDir()
	write := func(path, data string) {
		t.Helper()
		path = filepath.Join(dir, "proc", path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("sys/kernel/ostype", "Linux\n")
	write("stat", "cpu 20 0 10 70 5 0 0 0 9 2\ncpu0 20 0 10 70\nintr 0"+strings.Repeat(" 0", 40000)+"\n")
	write("meminfo", "MemTotal: 1000 kB\nMemFree: 123 kB\nMemAvailable: 500 kB\n")
	write("uptime", "321.0 1.0\n")
	write("loadavg", "1 2 3 1/4 5\n")
	write("net/route", "eth0\t00000000\t12345678\t0003\t0\t0\t10\t00000000\n")
	write("net/dev", "eth0: 123 0 0 0 0 0 0 0 456 0 0 0 0 0 0 0\n")
	write("self/mountinfo", "1 0 8:1 / / rw - ext4 /dev/root rw\n")
	write("7/stat", "7 (job )\n* (x)) S "+strings.Repeat("0 ", 10)+"42 7 "+strings.Repeat("0 ", 6)+"123456789012345 0 0\n")
	write("8/stat", "8 (vanished) X\n")
	run := func(command string, builtins bool) linuxSample {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", strings.ReplaceAll(command, "/proc/", "./proc/"))
		cmd.Dir = dir
		if builtins {
			cmd.Env = []string{"PATH=/nonexistent"}
		}
		out, err := cmd.CombinedOutput()
		if err != nil || len(out) > 512 {
			t.Fatalf("compact command: %v, %d bytes: %.250q", err, len(out), out)
		}
		sample, err := parseMonitorSample(string(out))
		if err != nil {
			t.Fatalf("invalid frame %q: %v", out, err)
		}
		return sample
	}
	base := run(monitorBaseCommand, true)
	if !base.hasCPU || base.cpuTotal != 105 || base.cpuIdle != 75 || base.metrics.cores != 1 ||
		!base.hasNetwork || base.bytesIn != 123 || base.bytesOut != 456 || base.metrics.memoryUsed != 500*1024 {
		t.Fatalf("incorrect base counters: %+v", base)
	}
	for _, builtins := range []bool{false, true} {
		detail := run(monitorDetailCommand, builtins)
		p := detail.processes[monitorProcessID{pid: 7, start: 123456789012345}]
		if p.name != "job ) * (x)" || p.ticks != 49 || len(detail.processes) != 1 || detail.metrics.processes != 2 || detail.metrics.root.identity == "" {
			t.Fatalf("builtins=%v, unexpected detail: %+v", builtins, detail)
		}
	}
}

func TestLinuxBaseSampleKeepsDetailAndSeparateRateBaselines(t *testing.T) {
	runner := &mockExecCommandRunner{}
	sampler := &linuxSampler{r: runner}
	read := func(full bool, used, idle, ticks int) Metrics {
		t.Helper()
		payload := fmt.Sprintf("__SSH_DESK_MONITOR_V3__\x00cpu\x00cpu %d 0 0 %d\x00cores\x001\x00",
			used, idle)
		sample := sampler.SampleBase
		if full {
			payload += "mounts\x001 0 8:1 / / rw - ext4 /dev/root rw\n\x00processes\x001\x00top\x00" +
				fmt.Sprintf("7 %d 0 1 fixture\nok\x00", ticks)
			sample = sampler.Sample
		}
		runner.result.Stdout = []byte(payload)
		metrics, err := sample(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return metrics
	}

	first := read(true, 100, 900, 10)
	if first.DiskKey == "" || first.Processes == nil || len(first.Top) != 0 {
		t.Fatalf("unexpected first detail sample: %+v", first)
	}
	base := read(false, 200, 1100, 0)
	if base.CPU == nil || base.DiskKey != first.DiskKey || base.Processes == nil || *base.Processes != 1 {
		t.Fatalf("base sample lost detail or CPU rate: %+v", base)
	}
	second := read(true, 300, 1200, 110)
	if second.CPU == nil || *second.CPU != 50 || len(second.Top) != 1 || second.Top[0].CPU != 20 {
		t.Fatalf("CPU and process rates did not use their own baselines: %+v", second)
	}
	base = read(false, 400, 1300, 0)
	if len(base.Top) != 1 || base.Top[0] != second.Top[0] || slices.Contains(base.Unavailable, MetricMount) {
		t.Fatalf("base sample lost the last detailed reading: %+v", base)
	}
}

func TestMonitorTopTenRanksByIntervalAndBreaksTiesByPID(t *testing.T) {
	previous := linuxSample{hasCPU: true, cpuTotal: 100, processes: make(map[monitorProcessID]monitorProcess)}
	current := linuxSample{hasCPU: true, cpuTotal: 200, processes: make(map[monitorProcessID]monitorProcess)}
	previous.metrics.cores, current.metrics.cores = 1, 1
	for pid := 1; pid <= 12; pid++ {
		id := monitorProcessID{pid: pid, start: 1}
		before := uint64(1000 - 20*pid)
		previous.processes[id] = monitorProcess{ticks: before}
		current.processes[id] = monitorProcess{name: fmt.Sprint(pid), ticks: before + uint64(max(3, pid))}
	}
	completeMonitorTop(&current, &previous)
	var got []string
	for _, p := range current.metrics.top {
		got = append(got, p.name)
	}
	want := []string{"12", "11", "10", "9", "8", "7", "6", "5", "4", "1"}
	if !slices.Equal(got, want) {
		t.Fatalf("ranked PIDs = %v, want %v", got, want)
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
	completeMonitorTop(&curr, &prevTiny)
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
	completeMonitorTop(&idleBack, prev)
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
	samplePayload := "__SSH_DESK_MONITOR_V3__\x00" +
		"cpu\x00cpu  100 0 50 850 0 0 0 0\x00cores\x001\x00" +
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
