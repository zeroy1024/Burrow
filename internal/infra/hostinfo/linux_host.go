package hostinfo

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

// Linux needs no procps. Use one awk for process batches when available.

const (
	linuxMountInfoPath  = "/proc/self/mountinfo"
	linuxRootMountLimit = 128 * 1024
)

type linuxCollector struct{}

func (linuxCollector) Facts(ctx context.Context, r Runner, _ Detection) (Facts, error) {
	return collectLinuxFacts(ctx, r)
}

func (linuxCollector) NewSampler(r Runner) Sampler { return &linuxSampler{r: r} }

// linuxSampler turns cumulative /proc counters into rates against the previous
// successful reading of the same transport.
type linuxSampler struct {
	r              Runner
	previous       *linuxSample
	previousDetail *linuxSample
}

func (s *linuxSampler) Reset() {
	s.previous = nil
	s.previousDetail = nil
}

func (s *linuxSampler) ResetDetailRates() {
	s.previousDetail = nil
}

func (s *linuxSampler) Sample(ctx context.Context) (Metrics, error) {
	if _, err := s.SampleBase(ctx); err != nil {
		return Metrics{}, err
	}
	return s.SampleDetail(ctx)
}

func (s *linuxSampler) SampleBase(ctx context.Context) (Metrics, error) {
	sample, err := s.read(ctx, monitorBaseCommand)
	if err != nil {
		if !errors.Is(err, ErrSamplingDeferred) {
			s.Reset()
		}
		return Metrics{}, err
	}
	completeMonitorRates(&sample, s.previous)
	s.previous = &sample
	return s.current(), nil
}

func (s *linuxSampler) SampleDetail(ctx context.Context) (Metrics, error) {
	sample, err := s.read(ctx, monitorDetailCommand)
	if err != nil {
		if !errors.Is(err, ErrSamplingDeferred) {
			s.ResetDetailRates()
		}
		return Metrics{}, err
	}
	completeMonitorTop(&sample, s.previousDetail)
	s.previousDetail = &sample
	return s.current(), nil
}

func (s *linuxSampler) read(ctx context.Context, command string) (linuxSample, error) {
	var sample linuxSample
	err := execFramed(ctx, s.r, command, func(output string) error {
		var parseErr error
		sample, parseErr = parseMonitorSample(output)
		return parseErr
	})
	return sample, err
}

func (s *linuxSampler) current() Metrics {
	sample := *s.previous
	if detail := s.previousDetail; detail != nil {
		m, old := &sample.metrics, detail.metrics
		m.root, m.diskDevice, m.filesystem = old.root, old.diskDevice, old.filesystem
		m.processes, m.hasProcesses, m.top = old.processes, old.hasProcesses, old.top
	}
	sample.refreshAvailability(s.previousDetail)
	return sample.metrics.export()
}

// Disk uses a separate short-lived SFTP channel. An SFTP server can be
// chrooted independently of the command channel, so its root mount must match
// the sample's before its statistics are labeled as the SSH root disk.
func (s *linuxSampler) Disk(ctx context.Context, key string) (Usage, error) {
	files, err := s.r.Files(ctx)
	if err != nil {
		return Usage{}, err
	}
	defer files.Close()
	usage, err := files.StatFilesystem(ctx, "/")
	if err != nil {
		return Usage{}, err
	}
	var actual monitorRoot
	err = files.ReadFile(ctx, linuxMountInfoPath, func(source io.Reader) error {
		mounts, err := readRootMounts(source)
		if err != nil {
			return err
		}
		actual = parseMonitorRoot(mounts)
		return nil
	})
	if err != nil {
		return Usage{}, err
	}
	if actual.identity == "" || actual.identity != key {
		return Usage{}, errcode.New("messageTheSftpRootMountDoesNotMatchTheCurrentSshSession")
	}
	return usage, nil
}

type processMetric struct {
	name string
	cpu  float64
}

type linuxMetrics struct {
	cores, processes        int
	hasProcesses            bool
	load                    string
	uptime                  *float64
	cpu, memory             *float64
	memoryUsed, memoryTotal uint64
	diskDevice, filesystem  string
	root                    monitorRoot
	networkInterface        string
	down, up                *float64
	top                     []processMetric
	unavailable             []string
}

func (m linuxMetrics) export() Metrics {
	out := Metrics{CPU: m.cpu, Memory: m.memory, Uptime: m.uptime, Down: m.down, Up: m.up, Cores: m.cores,
		Load: m.load, MemoryUsed: m.memoryUsed, MemoryTotal: m.memoryTotal, DiskKey: m.root.identity,
		DiskDevice: m.diskDevice, Filesystem: m.filesystem, Unavailable: m.unavailable}
	if m.hasProcesses {
		processes := m.processes
		out.Processes = &processes
	}
	for _, p := range m.top {
		out.Top = append(out.Top, Process{Name: p.name, CPU: p.cpu})
	}
	return out
}

type linuxSample struct {
	metrics           linuxMetrics
	cpuTotal, cpuIdle uint64
	hasCPU            bool
	bytesIn, bytesOut uint64
	hasNetwork        bool
	processes         map[monitorProcessID]monitorProcess
}

func monitorNumber(text string) (float64, bool) {
	value, err := strconv.ParseFloat(text, 64)
	return value, err == nil && value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

// The login shell only launches /bin/sh. The collector uses POSIX shell builtins
// for file reads, emits NUL-delimited records, and never evaluates file contents.
// Per-file and process budgets keep an oversized optional section below Exec's
// output limit without discarding the other metrics.
// Chunking limits how often the shell recopies the accumulated file.
const linuxCollectorShell = `LC_ALL=C
export LC_ALL
monitor_nl=$(printf '\n.')
monitor_nl=${monitor_nl%.}
read_file() {
  monitor_body=
  monitor_chunk=
  monitor_file_size=0
  monitor_ok=1
  if ! {
    while IFS= read -r monitor_line || [ -n "$monitor_line" ]; do
      monitor_file_size=$((monitor_file_size + ${#monitor_line} + 1))
      if [ "$monitor_file_size" -gt "$2" ]; then monitor_ok=0; break; fi
      monitor_chunk="$monitor_chunk$monitor_line$monitor_nl"
      if [ "${#monitor_chunk}" -ge 4096 ]; then
        monitor_body="$monitor_body$monitor_chunk"
        monitor_chunk=
      fi
    done < "$1"
  } 2>/dev/null; then monitor_ok=0; fi
  if [ "$monitor_ok" -eq 1 ]; then
    monitor_body="$monitor_body$monitor_chunk"
  else
    monitor_body=
  fi
}
emit_file() {
  read_file "$2" "$3"
  printf '%s\000%s\000' "$1" "$monitor_body"
}
`

const linuxProcCheck = `
if ! { IFS= read -r monitor_os < /proc/sys/kernel/ostype; } 2>/dev/null || [ "$monitor_os" != Linux ]; then
  printf 'error\000linux_proc_unavailable\000'
  exit 0
fi
`

const monitorPrelude = `LC_ALL=C
export LC_ALL
printf '__SSH_DESK_MONITOR_V3__\000'
monitor_nl=$(printf '\n.')
monitor_nl=${monitor_nl%.}
` + linuxProcCheck + `
cpu=
cores=0
{
  while read -r key rest; do
    case "$key" in cpu) cpu="cpu $rest" ;; cpu[0-9]*) cores=$((cores+1)) ;; *) break ;; esac
  done < /proc/stat
} 2>/dev/null
printf 'cpu\000%s\000cores\000%s\000' "$cpu" "$cores"
`

const monitorBaseScript = monitorPrelude + `
emit_rows() {
  rows=
  {
    while IFS= read -r line; do
      case "$line" in $3|$4) ;; *) continue ;; esac
      if [ $((${#rows} + ${#line} + 1)) -gt 65536 ]; then rows=; break; fi
      rows="$rows$line$monitor_nl"
      if [ "$1" = memory ] && [ "${line%%:*}" = MemAvailable ]; then break; fi
    done < "$2"
  } 2>/dev/null
  printf '%s\000%s\000' "$1" "$rows"
}
emit_rows memory /proc/meminfo 'MemTotal:*' 'MemAvailable:*'
emit_rows network /proc/net/dev '*:*'
emit_rows route /proc/net/route '*[[:space:]]00000000[[:space:]]*'
emit_rows route6 /proc/net/ipv6_route '00000000000000000000000000000000 00 *'
{ IFS= read -r uptime < /proc/uptime; } 2>/dev/null || uptime=
{ IFS= read -r load < /proc/loadavg; } 2>/dev/null || load=
printf 'uptime\000%.1024s\000load\000%.1024s\000' "$uptime" "$load"
`

const linuxRootMountShell = `
emit_root_mounts() {
  monitor_mounts=
  if ! {
    while IFS=' ' read -r monitor_mount_id monitor_parent_id monitor_dev monitor_root monitor_point monitor_rest || [ -n "$monitor_rest" ]; do
      [ "$monitor_point" = / ] || continue
      monitor_mount_line="$monitor_mount_id $monitor_parent_id $monitor_dev $monitor_root $monitor_point $monitor_rest$monitor_nl"
      if [ "$((${#monitor_mounts} + ${#monitor_mount_line}))" -gt "$2" ]; then monitor_mounts=; break; fi
      monitor_mounts="$monitor_mounts$monitor_mount_line"
    done < "$1"
  } 2>/dev/null; then monitor_mounts=; fi
  printf 'mounts\000%s\000' "$monitor_mounts"
}
`

// comm may contain spaces, newlines and closing parentheses. Strip through
// the last ") " before splitting the numeric tail, with globbing disabled.
var monitorDetailScript = monitorPrelude + linuxRootMountShell + `
emit_root_mounts ` + linuxMountInfoPath + ` ` + strconv.Itoa(linuxRootMountLimit) + `
set -- /proc/[0-9]*
if [ "$#" = 1 ] && [ ! -d "$1" ]; then set --; fi
printf 'processes\000%s\000top\000' "$#"
if command -v awk >/dev/null 2>&1; then
  printf '%s\n' "$@" | awk '/\/[0-9]+$/ {
    file=$0 "/stat"
    body=""
    while ((getline line < file) > 0) {
      if (length(body)+length(line)>4096) {body=""; break}
      body=body (body=="" ? "" : " ") line
    }
    close(file)
    if (body !~ /^[0-9]+ \(.*\) /) next
    pid=$0
    sub(/^.*\//, "", pid)
    if (index(body, pid " (")!=1) next
    tail=body
    sub(/^.*\) /, "", tail)
    if (split(tail, f, " ")<20) next
    sub(/^[0-9]+ \(/, "", body)
    sub(/\)[^)]*$/, "", body)
    record=pid " " f[12] " " f[13] " " f[20] " " body
    bytes+=length(record)+1
    if (bytes>524288) exit
    records[++n]=record
  } END {
    if (bytes>524288) {printf "limit"; exit}
    for (i=1; i<=n; i++) print records[i]
    printf "ok"
  }' || exit 1
else
  set -f
  bytes=0
  state=ok
  for dir in "$@"; do
    body=
    {
      while IFS= read -r line; do
        if [ $((${#body} + ${#line})) -gt 4096 ]; then body=; break; fi
        body="$body${body:+ }$line"
      done < "$dir/stat"
    } 2>/dev/null
    pid=${dir##*/}
    case "$body" in "$pid ("*") "*) ;; *) continue ;; esac
    fields=${body##*\) }
    name=${body%\)*}
    name=${name#*\(}
    set -- $fields
    [ "$#" -ge 20 ] || continue
    row="$pid ${12} ${13} ${20} $name"
    bytes=$((bytes + ${#row} + 1))
    if [ "$bytes" -gt 524288 ]; then state=limit; break; fi
    printf '%s\n' "$row"
  done
  printf '%s' "$state"
fi
printf '\000'
`

func shellCommand(script string) string {
	var b strings.Builder
	prevSep := ""
	for _, raw := range strings.Split(script, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if prevSep != "" {
			b.WriteString(prevSep)
		}
		b.WriteString(line)
		prevSep = "; "
		for _, suffix := range []string{"{", "(", "&&", "||", "|", ";"} {
			if strings.HasSuffix(line, suffix) {
				prevSep = " "
				break
			}
		}
		if prevSep == "; " {
			for _, kw := range []string{"then", "do", "else"} {
				if line == kw || strings.HasSuffix(line, " "+kw) || strings.HasSuffix(line, ";"+kw) {
					prevSep = " "
					break
				}
			}
		}
	}
	return "exec /bin/sh -c '" + strings.ReplaceAll(b.String(), "'", "'\\''") + "'"
}

var (
	monitorDetailCommand = shellCommand(monitorDetailScript)
	monitorBaseCommand   = shellCommand(monitorBaseScript)
)

type monitorRoot struct {
	identity, device, filesystem string
}

type monitorProcessID struct {
	pid   int
	start uint64
}

type monitorProcess struct {
	name  string
	ticks uint64
}

func parseMonitorSample(output string) (linuxSample, error) {
	sections, err := parseRecords(output, "__SSH_DESK_MONITOR_V3__")
	if err != nil {
		return linuxSample{}, err
	}
	return parseMonitorSections(sections), nil
}

func parseRecords(output, marker string) (map[string]string, error) {
	parts := strings.Split(output, "\x00")
	if len(parts) < 2 || parts[0] != marker || parts[len(parts)-1] != "" || len(parts)%2 != 0 {
		return nil, errcode.New("messageTheServerReturnedUnrecognizedMonitoringData")
	}
	sections := make(map[string]string, len(parts)/2)
	for i := 1; i < len(parts)-1; i += 2 {
		if _, exists := sections[parts[i]]; exists {
			return nil, errcode.New("messageTheServerReturnedDuplicateMonitoringRecords")
		}
		sections[parts[i]] = parts[i+1]
	}
	if message := sections["error"]; message != "" {
		switch message {
		case "unsupported_macos":
			return nil, errcode.New("hostUnsupportedMacos")
		case "linux_proc_unavailable":
			return nil, errcode.New("hostLinuxProcUnavailable")
		default:
			return nil, errors.New(sanitizeRemoteText(message, maxRemoteErrorBytes))
		}
	}
	return sections, nil
}

func parseMonitorSections(sections map[string]string) linuxSample {
	var sample linuxSample
	metrics := &sample.metrics
	metrics.root = parseMonitorRoot(sections["mounts"])
	metrics.diskDevice, metrics.filesystem = metrics.root.device, metrics.root.filesystem
	parseMonitorCPU(&sample, sections["cpu"], sections["cores"])
	parseMonitorMemory(metrics, sections["memory"])
	metrics.networkInterface = monitorRouteInterface(sections["route"], sections["route6"])
	for _, line := range strings.Split(sections["network"], "\n") {
		separator := strings.LastIndexByte(line, ':')
		if separator < 0 || strings.TrimSpace(line[:separator]) != metrics.networkInterface || metrics.networkInterface == "" {
			continue
		}
		fields := strings.Fields(line[separator+1:])
		if len(fields) != 16 {
			continue
		}
		var inErr, outErr error
		sample.bytesIn, inErr = strconv.ParseUint(fields[0], 10, 64)
		sample.bytesOut, outErr = strconv.ParseUint(fields[8], 10, 64)
		sample.hasNetwork = inErr == nil && outErr == nil
	}
	if fields := strings.Fields(sections["uptime"]); len(fields) > 0 {
		if value, ok := monitorNumber(fields[0]); ok {
			metrics.uptime = &value
		}
	}
	if fields := strings.Fields(sections["load"]); len(fields) >= 3 {
		valid := true
		for _, field := range fields[:3] {
			if _, ok := monitorNumber(field); !ok {
				valid = false
			}
		}
		if valid {
			metrics.load = strings.Join(fields[:3], " / ")
		}
	}
	if count, err := strconv.Atoi(sections["processes"]); err == nil && count >= 0 {
		metrics.processes, metrics.hasProcesses = count, true
	}
	if rows, ok := strings.CutSuffix(sections["top"], "ok"); ok {
		sample.processes = make(map[monitorProcessID]monitorProcess, strings.Count(rows, "\n"))
		for row := range strings.SplitSeq(rows, "\n") {
			pid, text, ok := strings.Cut(row, " ")
			if !ok {
				continue
			}
			if id, process, ok := parseMonitorProcess(pid, text); ok {
				sample.processes[id] = process
			}
		}
	}
	return sample
}

func (sample *linuxSample) refreshAvailability(detail *linuxSample) {
	metrics := &sample.metrics
	metrics.unavailable = metrics.unavailable[:0]
	for _, item := range []struct {
		id string
		ok bool
	}{
		{MetricCPU, sample.hasCPU}, {MetricMemory, metrics.memory != nil},
		{MetricNetwork, sample.hasNetwork && metrics.uptime != nil}, {MetricLoad, metrics.load != ""},
		{MetricUptime, metrics.uptime != nil},
		{MetricProcesses, detail == nil || metrics.hasProcesses},
		{MetricTopProcesses, detail == nil || len(detail.processes) > 0 && detail.hasCPU && detail.metrics.cores > 0},
		{MetricMount, detail == nil || metrics.root.identity != ""},
	} {
		if !item.ok {
			metrics.unavailable = append(metrics.unavailable, item.id)
		}
	}
}

func parseMonitorCPU(sample *linuxSample, text, cores string) {
	if n, err := strconv.ParseUint(cores, 10, 31); err == nil {
		sample.metrics.cores = int(n)
	}
	fields := strings.Fields(text)
	if len(fields) < 5 || fields[0] != "cpu" {
		return
	}
	var total, idle uint64
	// guest and guest_nice already contribute to user and nice.
	for index, field := range fields[1:min(len(fields), 9)] {
		value, err := strconv.ParseUint(field, 10, 64)
		if err != nil || value > ^uint64(0)-total {
			return
		}
		total += value
		if index == 3 || index == 4 {
			idle += value
		}
	}
	sample.cpuTotal, sample.cpuIdle, sample.hasCPU = total, idle, true
}

func parseMonitorMemory(metrics *linuxMetrics, text string) {
	memory := map[string]uint64{}
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[2] == "kB" {
			if value, err := strconv.ParseUint(fields[1], 10, 64); err == nil && value <= ^uint64(0)/1024 {
				memory[strings.TrimSuffix(fields[0], ":")] = value * 1024
			}
		}
	}
	if available, ok := memory["MemAvailable"]; ok && memory["MemTotal"] > 0 && available <= memory["MemTotal"] {
		metrics.memoryTotal, metrics.memoryUsed = memory["MemTotal"], memory["MemTotal"]-available
		percent := float64(metrics.memoryUsed) / float64(metrics.memoryTotal) * 100
		metrics.memory = &percent
	}
}

func parseMonitorProcess(pidText, text string) (monitorProcessID, monitorProcess, bool) {
	pid, err := strconv.Atoi(pidText)
	userText, rest, _ := strings.Cut(text, " ")
	systemText, rest, _ := strings.Cut(rest, " ")
	birthText, name, ok := strings.Cut(rest, " ")
	if err != nil || pid <= 0 || !ok {
		return monitorProcessID{}, monitorProcess{}, false
	}
	user, userErr := strconv.ParseUint(userText, 10, 64)
	system, systemErr := strconv.ParseUint(systemText, 10, 64)
	birth, birthErr := strconv.ParseUint(birthText, 10, 64)
	if userErr != nil || systemErr != nil || birthErr != nil || system > ^uint64(0)-user {
		return monitorProcessID{}, monitorProcess{}, false
	}
	name = sanitizeRemoteText(name, maxRemoteFactFieldBytes)
	return monitorProcessID{pid: pid, start: birth}, monitorProcess{name: name, ticks: user + system}, name != ""
}

func completeMonitorRates(sample, previous *linuxSample) {
	if previous == nil {
		return
	}
	if sample.hasCPU && previous.hasCPU && sample.metrics.cores == previous.metrics.cores &&
		sample.cpuTotal > previous.cpuTotal {
		total := sample.cpuTotal - previous.cpuTotal
		if sample.cpuIdle >= previous.cpuIdle {
			idle := sample.cpuIdle - previous.cpuIdle
			if idle <= total {
				percent := float64(total-idle) / float64(total) * 100
				if !math.IsNaN(percent) && !math.IsInf(percent, 0) {
					percent = max(0, min(100, percent))
					sample.metrics.cpu = &percent
				}
			}
		}

	}
	if sample.hasNetwork && previous.hasNetwork && sample.metrics.networkInterface == previous.metrics.networkInterface &&
		sample.metrics.uptime != nil && previous.metrics.uptime != nil &&
		sample.bytesIn >= previous.bytesIn && sample.bytesOut >= previous.bytesOut {
		seconds := *sample.metrics.uptime - *previous.metrics.uptime
		if seconds > 0 {
			down, up := float64(sample.bytesIn-previous.bytesIn)/seconds, float64(sample.bytesOut-previous.bytesOut)/seconds
			if !math.IsNaN(down) && !math.IsInf(down, 0) && down >= 0 {
				sample.metrics.down = &down
			}
			if !math.IsNaN(up) && !math.IsInf(up, 0) && up >= 0 {
				sample.metrics.up = &up
			}
		}
	}
}

func completeMonitorTop(sample, previous *linuxSample) {
	if previous == nil || !sample.hasCPU || !previous.hasCPU || sample.metrics.cores <= 0 ||
		sample.metrics.cores != previous.metrics.cores || sample.cpuTotal <= previous.cpuTotal {
		return
	}
	total := sample.cpuTotal - previous.cpuTotal
	type ranked struct {
		processMetric
		pid int
	}
	maxCPU := float64(sample.metrics.cores) * 100
	top := make([]ranked, 0, TopProcessLimit+1)
	for id, process := range sample.processes {
		before, exists := previous.processes[id]
		if !exists || process.ticks < before.ticks {
			continue
		}
		percent := float64(process.ticks-before.ticks) / float64(total) * maxCPU
		if math.IsNaN(percent) || math.IsInf(percent, 0) {
			continue
		}
		percent = max(0, min(maxCPU, percent))
		pos := 0
		for pos < len(top) && (top[pos].cpu > percent || top[pos].cpu == percent && top[pos].pid < id.pid) {
			pos++
		}
		if pos < TopProcessLimit {
			top = slices.Insert(top, pos, ranked{processMetric{process.name, percent}, id.pid})
			top = top[:min(TopProcessLimit, len(top))]
		}
	}
	for _, process := range top {
		sample.metrics.top = append(sample.metrics.top, process.processMetric)
	}
}

func osReleaseValue(text, key string) string {
	for _, line := range strings.Split(text, "\n") {
		value, ok := strings.CutPrefix(line, key+"=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, "'") {
			if len(value) >= 2 && value[len(value)-1] == '\'' {
				return value[1 : len(value)-1]
			}
			return ""
		}
		quoted := strings.HasPrefix(value, "\"")
		if quoted {
			if len(value) < 2 || value[len(value)-1] != '"' {
				return ""
			}
			value = value[1 : len(value)-1]
		}
		var decoded strings.Builder
		for i := 0; i < len(value); i++ {
			if value[i] == '\\' {
				if i+1 == len(value) {
					return ""
				}
				if !quoted || strings.ContainsRune("\\\"$`", rune(value[i+1])) {
					i++
				}
			} else if value[i] == '"' || !quoted && strings.ContainsRune(" \t'", rune(value[i])) {
				return ""
			}
			decoded.WriteByte(value[i])
		}
		return decoded.String()
	}
	return ""
}

type mountInfoLimitError struct{}

func (mountInfoLimitError) Error() string {
	return errcode.Concat("", errcode.Key("messageSftpReadOf"), errcode.RawText(linuxMountInfoPath),
		errcode.Key("messageExceededTheCollectionLimit")).String()
}

func mountInfoSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\n' }

func mountInfoPoint(line []byte) []byte {
	column := 1
	for field := range bytes.FieldsFuncSeq(line, mountInfoSpace) {
		if column == 5 {
			return field
		}
		column++
	}
	return nil
}

func readRootMounts(source io.Reader) (string, error) {
	reader := bufio.NewReaderSize(source, 32*1024)
	var roots strings.Builder
	for {
		line, err := reader.ReadSlice('\n')
		point := mountInfoPoint(line)
		isRoot := bytes.Equal(point, []byte("/"))
		if err == bufio.ErrBufferFull && point == nil {
			return "", mountInfoLimitError{}
		}
		for {
			if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
				return "", err
			}
			if isRoot {
				if roots.Len()+len(line) > linuxRootMountLimit {
					return "", mountInfoLimitError{}
				}
				roots.Write(line)
			}
			if err == io.EOF {
				return roots.String(), nil
			}
			if err == nil {
				break
			}
			// Discard subsequent fragments of unrelated mounts.
			line, err = reader.ReadSlice('\n')
		}
	}
}

func parseMonitorRoot(text string) monitorRoot {
	type mount struct {
		id   string
		root monitorRoot
	}
	var mounts []mount
	parents := map[string]bool{}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for line := range strings.SplitSeq(text, "\n") {
		fields := strings.FieldsFunc(line, mountInfoSpace)
		if len(fields) < 10 || fields[4] != "/" {
			continue
		}
		separator := -1
		for index := 6; index < len(fields); index++ {
			if fields[index] == "-" {
				separator = index
				break
			}
		}
		if separator < 0 || len(fields) < separator+4 {
			continue
		}
		filesystem, device := fields[separator+1], unescape.Replace(fields[separator+2])
		identity := strings.Join([]string{fields[0], fields[2], unescape.Replace(fields[3]), filesystem, device}, "\x00")
		mounts = append(mounts, mount{fields[0], monitorRoot{identity, device, filesystem}})
		if fields[1] != fields[0] {
			parents[fields[1]] = true
		}
	}
	var result monitorRoot
	for _, mount := range mounts {
		if parents[mount.id] {
			continue
		}
		if result.identity != "" {
			return monitorRoot{}
		}
		result = mount.root
	}
	return result
}

func monitorRouteInterface(ipv4, ipv6 string) string {
	type route struct {
		name   string
		metric uint64
	}
	choose := func(routes []route) string {
		best, name, ambiguous := ^uint64(0), "", false
		for _, candidate := range routes {
			if candidate.metric < best || name == "" {
				best, name, ambiguous = candidate.metric, candidate.name, false
			} else if candidate.metric == best && name != candidate.name {
				ambiguous = true
			}
		}
		if ambiguous {
			return ""
		}
		return name
	}
	var routes []route
	for _, line := range strings.Split(ipv4, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 8 || fields[1] != "00000000" || fields[7] != "00000000" || fields[0] == "lo" {
			continue
		}
		flags, flagErr := strconv.ParseUint(fields[3], 16, 64)
		metric, metricErr := strconv.ParseUint(fields[6], 10, 64)
		if flagErr == nil && metricErr == nil && flags&1 != 0 && flags&0x200 == 0 {
			routes = append(routes, route{fields[0], metric})
		}
	}
	if len(routes) > 0 {
		return choose(routes)
	}
	for _, line := range strings.Split(ipv6, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 || fields[0] != strings.Repeat("0", 32) || fields[1] != "00" ||
			fields[2] != strings.Repeat("0", 32) || fields[3] != "00" || fields[9] == "lo" {
			continue
		}
		flags, flagErr := strconv.ParseUint(fields[8], 16, 64)
		metric, metricErr := strconv.ParseUint(fields[5], 16, 64)
		if flagErr == nil && metricErr == nil && flags&1 != 0 && flags&0x200 == 0 {
			routes = append(routes, route{fields[9], metric})
		}
	}
	return choose(routes)
}

const hostFactsScript = "printf '__BURROW_HOST_FACTS_V1__\\000'\n" + linuxCollectorShell + linuxProcCheck + `
emit_file hostname /proc/sys/kernel/hostname 4096
emit_file kernel /proc/sys/kernel/osrelease 4096
emit_file system /etc/os-release 16384
printf 'arch\000%s\000' "$(uname -m 2>/dev/null)"
`

var hostFactsCommand = shellCommand(hostFactsScript)

func collectLinuxFacts(ctx context.Context, r Runner) (Facts, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	collectedAt := time.Now().UTC()
	var sections map[string]string
	err := execFramed(ctx, r, hostFactsCommand, func(output string) error {
		var parseErr error
		sections, parseErr = parseRecords(output, "__BURROW_HOST_FACTS_V1__")
		return parseErr
	})
	if err != nil {
		return Facts{}, err
	}
	facts := sanitizeFacts(Facts{Platform: Linux,
		Hostname: strings.TrimSpace(sections["hostname"]), Kernel: strings.TrimSpace(sections["kernel"]),
		OSID: osReleaseValue(sections["system"], "ID"), OSVersion: osReleaseValue(sections["system"], "VERSION_ID"),
		OSName: osReleaseValue(sections["system"], "PRETTY_NAME"), Arch: strings.TrimSpace(sections["arch"]),
		CollectedAt: collectedAt,
	})
	if facts.OSName == "" {
		facts.OSName = "Linux"
	}
	if !facts.Valid() {
		return Facts{}, errcode.New("messageUnableToReadLinuxHostnameOrKernelVersion")
	}
	return facts, nil
}
