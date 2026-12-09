package shellcmd

import (
	"encoding/base64"
	"path"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

// launcher describes a command that runs another command given in its
// arguments: sudo rm, timeout 10 rm, ssh host rm.
type launcher struct {
	values  []string // options consuming the next argument (or =value / attached)
	flags   []string // options known to take no value
	scripts []string // options whose value is a shell command string
	skip    []string // bare words that are options, such as env's "-"
	noRun   []string // options under which nothing is executed (command -v)
	// operands counts the arguments between the options and the command, such
	// as timeout's DURATION or ssh's destination.
	operands             int
	stopOptionsOnOperand bool
	assigns              bool // NAME=value words precede the command
	join                 bool // the remaining words also form one command string
	stdin                bool // without a command, a shell reads the script from stdin
	noStart              bool // remaining words are files, not a command
}

var launchers = map[string]*launcher{
	"sudo": {
		values: []string{"-u", "-g", "-h", "-p", "-C", "-D", "-r", "-t", "-T", "-U", "-R",
			"--user", "--group", "--host", "--prompt", "--close-from", "--chdir", "--role", "--type",
			"--command-timeout", "--other-user", "--chroot"},
		flags: []string{"-A", "-b", "-B", "-E", "-e", "-H", "-i", "-K", "-k", "-l", "-N", "-n", "-P", "-S", "-s", "-V", "-v",
			"--askpass", "--background", "--bell", "--preserve-env", "--edit", "--set-home", "--login",
			"--remove-timestamp", "--reset-timestamp", "--list", "--non-interactive", "--no-update",
			"--preserve-groups", "--stdin", "--shell", "--version", "--validate"},
		assigns: true, stdin: true,
	},
	"doas":   {values: []string{"-u", "-C"}, flags: []string{"-L", "-n", "-s"}, stdin: true},
	"pkexec": {values: []string{"--user"}, flags: []string{"--disable-internal-agent", "--keep-cwd"}},
	"env": {
		values:  []string{"-u", "--unset", "-C", "--chdir", "-P"},
		scripts: []string{"-S", "--split-string"},
		flags:   []string{"-0", "-i", "-v", "--debug", "--ignore-environment", "--null"},
		skip:    []string{"-"}, assigns: true,
	},
	"nice":   {values: []string{"-n", "--adjustment"}},
	"ionice": {values: []string{"-c", "--class", "-n", "--classdata", "-p", "--pid", "-P", "--pgid", "-u", "--uid"}, flags: []string{"-t", "--ignore"}},
	"nohup":  {},
	"time": {
		values: []string{"-f", "--format", "-o", "--output"},
		flags:  []string{"-a", "-p", "-q", "-v", "--append", "--portability", "--quiet", "--verbose"},
	},
	"timeout": {
		values:   []string{"-s", "--signal", "-k", "--kill-after"},
		flags:    []string{"-v", "--foreground", "--preserve-status", "--verbose"},
		operands: 1,
	},
	"stdbuf":  {values: []string{"-i", "-o", "-e", "--input", "--output", "--error"}},
	"chrt":    {values: []string{"-T", "-P", "-D"}, flags: []string{"-a", "-b", "-d", "-e", "-f", "-i", "-m", "-o", "-R", "-r", "-v"}, operands: 1},
	"taskset": {flags: []string{"-a", "-c", "--all-tasks", "--cpu-list"}, operands: 1},
	"setsid":  {flags: []string{"-c", "-f", "-w", "--ctty", "--fork", "--wait"}},
	"flock": {
		values:  []string{"-w", "--timeout", "-E", "--conflict-exit-code"},
		scripts: []string{"-c", "--command"},
		flags: []string{"-e", "-F", "-n", "-o", "-s", "-u", "-x", "--close", "--exclusive", "--no-fork",
			"--nonblock", "--shared", "--unlock", "--verbose"},
		operands: 1,
	},
	"xargs": {
		values: []string{"-a", "-d", "-E", "-I", "-L", "-n", "-P", "-s", "--arg-file", "--delimiter",
			"--max-args", "--max-chars", "--max-lines", "--max-procs", "--process-slot-var"},
		flags: []string{"-0", "-e", "-i", "-l", "-o", "-p", "-r", "-t", "-x", "--exit", "--interactive",
			"--no-run-if-empty", "--null", "--open-tty", "--verbose"},
	},
	"exec":    {values: []string{"-a"}, flags: []string{"-c", "-l"}},
	"command": {flags: []string{"-p"}, noRun: []string{"-v", "-V"}},
	"builtin": {},
	"chroot":  {values: []string{"--userspec", "--groups"}, flags: []string{"--skip-chdir"}, operands: 1},
	"nsenter": {
		values: []string{"-t", "--target", "-S", "--setuid", "-G", "--setgid"},
		flags: []string{"-a", "-C", "-F", "-i", "-m", "-n", "-p", "-T", "-U", "-u", "--all", "--no-fork",
			"--preserve-credentials"},
	},
	"unshare": {
		values: []string{"-S", "--setuid", "-G", "--setgid", "-R", "--root", "-w", "--wd", "--map-user", "--map-group"},
		flags: []string{"-C", "-c", "-f", "-i", "-m", "-n", "-p", "-r", "-T", "-U", "-u", "--fork",
			"--map-current-user", "--map-root-user", "--mount-proc"},
	},
	"runuser": {
		values:  []string{"-u", "--user", "-g", "--group", "-G", "--supp-group", "-s", "--shell", "-w", "--whitelist-environment"},
		scripts: []string{"-c", "--command", "--session-command"},
		flags:   []string{"-l", "-m", "-P", "-p", "--login", "--preserve-environment", "--pty"},
		skip:    []string{"-"},
	},
	"su": {
		values:  []string{"-g", "--group", "-G", "--supp-group", "-s", "--shell", "-w", "--whitelist-environment"},
		scripts: []string{"-c", "--command", "--session-command"},
		flags:   []string{"-f", "-l", "-m", "-P", "-p", "--fast", "--login", "--preserve-environment", "--pty"},
		skip:    []string{"-"}, operands: 1, stdin: true, noStart: true,
	},
	"systemd-run": {
		values: []string{"-p", "--property", "-u", "--unit", "--description", "-E", "--setenv", "--uid", "--gid",
			"-M", "--machine", "-H", "--host", "--working-directory", "--slice", "--nice", "--on-active", "--on-calendar"},
		flags: []string{"-d", "-G", "-P", "-q", "-r", "-S", "-t", "--collect", "--no-block", "--pipe", "--pty", "--quiet",
			"--remain-after-exit", "--same-dir", "--scope", "--shell", "--system", "--user", "--wait"},
	},
	"script": {
		values:  []string{"-T", "--log-timing", "-I", "--log-in", "-O", "--log-out", "-B", "--log-io", "-E", "--echo", "-m", "--logging-format"},
		scripts: []string{"-c", "--command"},
		flags:   []string{"-a", "-e", "-f", "-q", "--append", "--flush", "--quiet", "--return"},
		noStart: true,
	},
	"caffeinate": {values: []string{"-t", "-w"}, flags: []string{"-d", "-i", "-m", "-s", "-u"}},
	"strace": {
		values: []string{"-a", "-b", "-E", "-e", "-I", "-O", "-o", "-P", "-p", "-S", "-s", "-u", "-X"},
		flags: []string{"-C", "-c", "-D", "-d", "-F", "-f", "-h", "-i", "-k", "-q", "-r", "-T", "-t",
			"-V", "-v", "-w", "-x", "-y", "-Z", "-z"},
	},
	"watch": {
		values: []string{"-n", "--interval", "-q", "--equexit"},
		flags: []string{"-b", "-c", "-d", "-e", "-g", "-p", "-r", "-t", "-w", "-x", "--beep", "--chgexit", "--color",
			"--differences", "--errexit", "--exec", "--no-linewrap", "--no-rerun", "--no-title", "--precise"},
		join: true,
	},
	"ssh": {
		values: []string{"-B", "-b", "-c", "-D", "-E", "-e", "-F", "-I", "-i", "-J", "-L", "-l", "-m", "-O",
			"-o", "-P", "-p", "-Q", "-R", "-S", "-W", "-w"},
		flags: []string{"-4", "-6", "-A", "-a", "-C", "-f", "-G", "-g", "-K", "-k", "-M", "-N", "-n", "-q",
			"-s", "-T", "-t", "-V", "-v", "-X", "-x", "-Y", "-y"},
		operands: 1, join: true, stdin: true,
	},
	"busybox": {}, "toybox": {}, "noglob": {}, "nocorrect": {},
}

func init() {
	launchers["gtimeout"], launchers["ltrace"] = launchers["timeout"], launchers["strace"]
}

// Container exec/run take a container or image operand, then the command.
var containerRun = &launcher{
	values: []string{"-a", "--attach", "--add-host", "--cap-add", "--cap-drop", "--cgroupns", "--cidfile", "--cpus",
		"--detach-keys", "--device", "--dns", "-e", "--env", "--env-file", "--entrypoint", "--gpus", "-h",
		"--hostname", "--ipc", "-l", "--label", "--label-file", "--log-driver", "--log-opt", "-m", "--memory",
		"--mount", "--name", "--network", "--net", "-p", "--publish", "--pid", "--platform", "--pull",
		"--restart", "--runtime", "--security-opt", "--shm-size", "--stop-signal", "--stop-timeout", "--tmpfs",
		"-u", "--user", "--ulimit", "-v", "--volume", "--volumes-from", "-w", "--workdir"},
	flags: []string{"-d", "-i", "-P", "-q", "-t", "--detach", "--init", "--interactive", "--no-healthcheck",
		"--privileged", "--publish-all", "--quiet", "--read-only", "--rm", "--tty"},
	operands: 1, stopOptionsOnOperand: true,
}

// kubectl exec accepts flags before or after the pod operand unless -- stops
// flag parsing, then the command to run inside the container.
var kubectlExec = &launcher{
	values: []string{"-c", "--container", "-n", "--namespace", "--context", "--kubeconfig",
		"-f", "--filename", "--pod-running-timeout", "--as", "--as-group", "--as-uid",
		"--token", "--server", "-s", "--user", "--cluster", "--certificate-authority",
		"--client-certificate", "--client-key", "--request-timeout", "--tls-server-name",
		"-v", "--v", "--vmodule", "--log-flush-frequency", "--cache-dir"},
	flags:    []string{"-i", "--stdin", "-t", "--tty", "-q", "--quiet", "--insecure-skip-tls-verify"},
	operands: 1,
}

var shells = []string{"sh", "bash", "zsh", "dash", "ksh", "ash", "mksh", "fish"}

func (a *analyzer) launch(name string, args []Arg, f frame) {
	switch {
	case slices.Contains(shells, name):
		a.shell(name, args, f)
	case name == "eval":
		rest := args[1:]
		if len(rest) > 0 && !rest[0].Dynamic && rest[0].Value == "--" {
			rest = rest[1:]
		}
		joined, ok := joinArgs(rest)
		a.nested(Arg{Value: joined, Dynamic: !ok}, errcode.Key("messageEvalArgumentsContainDynamicContent"), f.through("eval"))
	case name == "source" || name == ".":
		a.source(name, args, f)
	case name == "alias":
		a.alias(args, f)
	case name == "exec":
		a.execBuiltin(args, f)
	case name == "xargs":
		a.xargs(args, f)
	case name == "trap":
		a.trap(args, f)
	case name == "su":
		a.su(args, f)
	case name == "find":
		a.find(args, f)
	case name == "cmd":
		a.cmd(args, f)
	case name == "powershell" || name == "pwsh":
		a.powershell(name, args, f)
	case name == "docker" || name == "podman" || name == "nerdctl":
		a.container(name, args, f)
	case name == "kubectl" || name == "oc":
		a.kubectl(name, args, f)
	case name == "awk" || name == "gawk" || name == "mawk" || name == "nawk":
		a.awk(name, args, f)
	default:
		if r := matchInlineRunner(name); r != nil {
			a.inlineScript(name, r, args, f)
		} else if l := launchers[name]; l != nil {
			a.wrap(l, name, args, 1, f)
		}
	}
}

func (a *analyzer) wrap(l *launcher, label string, args []Arg, from int, f frame) {
	var starts []int
	var scripts []Arg
	if !l.resolve(args, from, &starts, &scripts) {
		return
	}
	if l == launchers["sudo"] && hasSudoShellFlag(args[from:]) {
		f = f.through(label)
		for _, s := range scripts {
			a.nested(s, errcode.Concat("", errcode.RawText(label), errcode.Key("messageCommandStringContainsDynamicContent")), f)
		}
		for _, start := range starts {
			a.invoke(args[start:], f)
			joined, ok := joinArgs(args[start:])
			a.nested(Arg{Value: joined, Dynamic: !ok}, errcode.Concat("", errcode.RawText(label), errcode.Key("messageCommandContainsDynamicContent")), f)
		}
		if l.stdin && len(starts) == 0 && len(scripts) == 0 {
			a.stdinScripts(f)
		}
		return
	}
	f = f.through(label)
	for _, s := range scripts {
		a.nested(s, errcode.Concat("", errcode.RawText(label), errcode.Key("messageCommandStringContainsDynamicContent")), f)
	}
	for _, start := range starts {
		a.invoke(args[start:], f)
		if l.join {
			joined, ok := joinArgs(args[start:])
			a.nested(Arg{Value: joined, Dynamic: !ok}, errcode.Concat("", errcode.RawText(label), errcode.Key("messageCommandContainsDynamicContent")), f)
		}
	}
	if l.stdin && len(starts) == 0 && len(scripts) == 0 {
		a.stdinScripts(f)
	}
}

func (a *analyzer) source(name string, args []Arg, f frame) {
	rest := args[1:]
	if len(rest) > 0 && !rest[0].Dynamic && rest[0].Value == "--" {
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return
	}
	if rest[0].Dynamic {
		a.uncertain(f.script, errcode.Concat("", errcode.RawText(name), errcode.Key("messageArgumentsContainDynamicContent")), f.via)
		return
	}
	if isStdinProgramPath(rest[0].Value) {
		a.stdinScripts(f.through(name))
	}
}

func (a *analyzer) alias(args []Arg, f frame) {
	for _, arg := range args[1:] {
		if arg.Dynamic || strings.ContainsRune(arg.Value, '=') {
			a.uncertain(f.script, errcode.Concat("", errcode.RawText("alias"), errcode.Key("messageCommandStringContainsDynamicContent")), f.through("alias").via)
			return
		}
	}
}

func (a *analyzer) execBuiltin(args []Arg, f frame) {
	l := launchers["exec"]
	var starts []int
	var scripts []Arg
	if !l.resolve(args, 1, &starts, &scripts) {
		return
	}
	if len(starts) == 0 && len(scripts) == 0 {
		if f.hasStdin {
			a.uncertain(f.script, errcode.Key("messageStandardInputContainsDynamicContent"), f.through("exec").via)
		}
		return
	}
	a.wrap(l, "exec", args, 1, f)
}

func (a *analyzer) xargs(args []Arg, f frame) {
	l := launchers["xargs"]
	var starts []int
	var scripts []Arg
	if !l.resolve(args, 1, &starts, &scripts) {
		return
	}
	// Detect -I/-i/--replace placeholder token so replaced args are marked dynamic.
	placeholder := ""
	hasPlaceholder := false
	for i := 1; i < len(args); i++ {
		if len(starts) > 0 && i >= starts[0] {
			break
		}
		arg := args[i]
		if arg.Dynamic {
			continue
		}
		v := arg.Value
		if v == "--" {
			break
		}
		switch {
		case v == "-I" && i+1 < len(args):
			i++
			hasPlaceholder = true
			if !args[i].Dynamic {
				placeholder = args[i].Value
			}
		case strings.HasPrefix(v, "-I") && len(v) > 2:
			hasPlaceholder = true
			placeholder = v[2:]
		case v == "-i" || v == "--replace":
			hasPlaceholder = true
			placeholder = "{}"
		case strings.HasPrefix(v, "-i") && len(v) > 2:
			hasPlaceholder = true
			placeholder = v[2:]
		case strings.HasPrefix(v, "--replace="):
			hasPlaceholder = true
			placeholder = v[len("--replace="):]
			if placeholder == "" {
				placeholder = "{}"
			}
		}
	}

	subFrame := f.through("xargs")
	for _, s := range scripts {
		a.nested(s, errcode.Concat("", errcode.RawText("xargs"), errcode.Key("messageCommandStringContainsDynamicContent")), subFrame)
	}
	for _, start := range starts {
		cmdArgs := slices.Clone(args[start:])
		marked := false
		if hasPlaceholder && placeholder != "" {
			for k := range cmdArgs {
				if !cmdArgs[k].Dynamic && strings.Contains(cmdArgs[k].Value, placeholder) {
					cmdArgs[k].Dynamic = true
					marked = true
				}
			}
		}
		if !marked {
			cmdArgs = append(cmdArgs, Arg{Dynamic: true})
		}
		a.invoke(cmdArgs, subFrame)
	}
}

func (a *analyzer) trap(args []Arg, f frame) {
	optionsDone := false
	var positional []Arg
	for _, arg := range args[1:] {
		if !arg.Dynamic && !optionsDone && len(arg.Value) > 1 && arg.Value[0] == '-' {
			if arg.Value == "--" {
				optionsDone = true
				continue
			}
			if strings.ContainsAny(arg.Value[1:], "lp") {
				return
			}
			continue
		}
		positional = append(positional, arg)
	}
	if len(positional) < 2 {
		return
	}
	action := positional[0]
	if !action.Dynamic && (action.Value == "" || action.Value == "-") {
		return
	}
	a.nested(action, errcode.Concat("", errcode.RawText("trap"), errcode.Key("messageCommandStringContainsDynamicContent")), f.through("trap"))
}

func (a *analyzer) su(args []Arg, f frame) {
	l := launchers["su"]
	ddash := slices.IndexFunc(args[1:], func(arg Arg) bool { return !arg.Dynamic && arg.Value == "--" })
	if ddash < 0 {
		a.wrap(l, "su", args, 1, f)
		return
	}
	ddash++ // index in args
	var starts []int
	var scripts []Arg
	if !l.resolve(args[:ddash], 1, &starts, &scripts) {
		return
	}
	suFrame := f.through("su")
	for _, s := range scripts {
		a.nested(s, errcode.Concat("", errcode.RawText("su"), errcode.Key("messageCommandStringContainsDynamicContent")), suFrame)
	}
	after := args[ddash+1:]
	// If no user operand was consumed before --, skip at most one non-option user
	// operand before checking shell flags/commands such as -c.
	hasUserBefore := len(starts) > 0 || func() bool {
		// Check if operands reached 0 before ddash.
		var s2 []int
		var sc2 []Arg
		lCopy := *l
		lCopy.noStart = false
		lCopy.resolve(args[:ddash], 1, &s2, &sc2)
		return len(s2) > 0
	}()
	if !hasUserBefore && len(after) > 0 && !after[0].Dynamic && !strings.HasPrefix(after[0].Value, "-") {
		after = after[1:]
	}
	if len(after) == 0 {
		if len(scripts) == 0 {
			a.stdinScripts(suFrame)
		}
		return
	}
	shellArgs := append([]Arg{{Value: "sh"}}, after...)
	a.shell("sh", shellArgs, suFrame)
}

type scanState struct {
	i, operands int
	optionsDone bool
}

// resolve finds every index where the wrapped command may begin. An unknown
// option might consume the next argument, so both readings are explored;
// matching either one only broadens a denial. It reports false when an option
// such as command -v means nothing runs.
func (l *launcher) resolve(args []Arg, from int, starts *[]int, scripts *[]Arg) bool {
	visited := map[scanState]bool{}
	runs := true
	var scan func(scanState)
	scan = func(s scanState) {
		for ; s.i < len(args); s.i++ {
			if visited[s] {
				return
			}
			visited[s] = true
			arg := args[s.i]
			v := arg.Value
			if !arg.Dynamic && !s.optionsDone && slices.Contains(l.skip, v) {
				continue
			}
			if !arg.Dynamic && !s.optionsDone && len(v) > 1 && v[0] == '-' {
				if v == "--" {
					s.optionsDone = true
					continue
				}
				if slices.Contains(l.noRun, v) {
					runs = false
					return
				}
				next, known := l.option(v, args, s.i, scripts)
				if !known {
					alternative := s
					alternative.i += 2
					scan(alternative)
					continue
				}
				if next {
					s.i++
				}
				continue
			}
			if l.assigns && (arg.assign || (!arg.Dynamic && isAssignment(v))) {
				continue
			}
			if s.operands > 0 {
				s.operands--
				if s.operands == 0 && l.stopOptionsOnOperand {
					s.optionsDone = true
				}
				continue
			}
			if !l.noStart && !slices.Contains(*starts, s.i) {
				*starts = append(*starts, s.i)
			}
			return
		}
	}
	scan(scanState{i: from, operands: l.operands})
	return runs
}

// option classifies one option word, recording any command string it carries.
// next reports that the following argument is the option's value.
func (l *launcher) option(v string, args []Arg, i int, scripts *[]Arg) (next, known bool) {
	value := func(text string) {
		*scripts = append(*scripts, Arg{Value: text, raw: text})
	}
	following := func() {
		if i+1 < len(args) {
			*scripts = append(*scripts, args[i+1])
		}
	}
	if strings.HasPrefix(v, "--") {
		name, attached, hasValue := strings.Cut(v, "=")
		switch {
		case slices.Contains(l.scripts, name):
			if hasValue {
				value(attached)
				return false, true
			}
			following()
			return true, true
		case slices.Contains(l.values, name):
			return !hasValue, true
		case slices.Contains(l.flags, name), hasValue:
			return false, true
		}
		return false, false
	}
	// Short options cluster (-it) or carry an attached value (-uroot).
	for j := 1; j < len(v); j++ {
		opt, rest := "-"+v[j:j+1], v[j+1:]
		switch {
		case slices.Contains(l.scripts, opt):
			if rest != "" {
				value(rest)
				return false, true
			}
			following()
			return true, true
		case slices.Contains(l.values, opt):
			return rest == "", true
		case !slices.Contains(l.flags, opt):
			return false, false
		}
	}
	return false, true
}

func isAssignment(v string) bool {
	name, _, ok := strings.Cut(v, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func joinArgs(args []Arg) (string, bool) {
	values := make([]string, len(args))
	for i, arg := range args {
		if arg.Dynamic {
			return "", false
		}
		values[i] = arg.Value
	}
	return strings.Join(values, " "), true
}

// shell handles sh -c STRING, a script file operand (not inspected), and a
// script read from stdin.
func (a *analyzer) shell(name string, args []Arg, f frame) {
	command, readsStdin, optionsDone := false, false, false
	var operands []Arg
	var initCommands []Arg
	for i := 1; i < len(args); i++ {
		arg := args[i]
		v := arg.Value
		if arg.Dynamic && !optionsDone && len(operands) == 0 && !command {
			a.uncertain(f.script, errcode.Concat("", errcode.RawText(name), errcode.Key("messageArgumentsContainDynamicContent")), f.via)
			return
		}
		if arg.Dynamic || optionsDone || len(operands) > 0 || v == "" || v[0] != '-' && v[0] != '+' {
			operands = append(operands, arg)
			continue
		}
		if v == "-" || v == "--" {
			optionsDone = true
			continue
		}
		if len(v) < 2 {
			operands = append(operands, arg)
			continue
		}
		switch {
		case v == "--rcfile" || v == "--init-file":
			if i+1 < len(args) {
				i++
				rc := args[i]
				if rc.Dynamic {
					a.uncertain(f.script, errcode.Concat("", errcode.RawText(name), errcode.Key("messageArgumentsContainDynamicContent")), f.through(name).via)
				} else if isStdinProgramPath(rc.Value) {
					a.stdinScripts(f.through(name))
				}
			}
		case strings.HasPrefix(v, "--rcfile=") || strings.HasPrefix(v, "--init-file="):
			_, val, _ := strings.Cut(v, "=")
			if isStdinProgramPath(val) {
				a.stdinScripts(f.through(name))
			}
		case name == "fish" && (v == "-C" || v == "--init-command"):
			if i+1 < len(args) {
				i++
				initCommands = append(initCommands, args[i])
			}
		case name == "fish" && strings.HasPrefix(v, "--init-command="):
			initCommands = append(initCommands, Arg{Value: v[len("--init-command="):]})
		case v == "--command":
			command = true
		case strings.HasPrefix(v, "--command="):
			enclosing := ""
			if i+1 < len(args) {
				enclosing = f.script
			}
			a.nestedWithContext(Arg{Value: v[len("--command="):]}, errcode.Concat("", errcode.RawText(name), errcode.Key("messageCCommandStringContainsDynamicContent")), f.through(name+" -c"), enclosing)
			return
		case strings.HasPrefix(v, "--"):
		case v[0] == '-' || v[0] == '+':
			if v[0] == '-' {
				command = command || strings.ContainsRune(v[1:], 'c')
				readsStdin = readsStdin || strings.ContainsRune(v[1:], 's')
				if name == "fish" && strings.ContainsRune(v[1:], 'C') && i+1 < len(args) {
					i++
					initCommands = append(initCommands, args[i])
				}
			}
			for _, r := range v[1:] {
				if r == 'o' || r == 'O' {
					i++
				}
			}
		}
	}
	for _, initCmd := range initCommands {
		a.nestedWithContext(initCmd, errcode.Concat("", errcode.RawText(name), errcode.Key("messageCCommandStringContainsDynamicContent")), f.through(name+" -C"), f.script)
	}
	switch {
	case command && len(operands) > 0:
		enclosing := ""
		if len(operands) > 1 {
			enclosing = f.script
		}
		a.nestedWithContext(operands[0], errcode.Concat("", errcode.RawText(name), errcode.Key("messageCCommandStringContainsDynamicContent")), f.through(name+" -c"), enclosing)
	case len(operands) == 0 || readsStdin || (!operands[0].Dynamic && isStdinProgramPath(operands[0].Value)):
		a.stdinScripts(f.through(name))
	case operands[0].Dynamic:
		a.uncertain(f.script, errcode.Concat("", errcode.RawText(name), errcode.Key("messageArgumentsContainDynamicContent")), f.through(name).via)
	}
}

func hasSudoShellFlag(args []Arg) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg.Dynamic {
			continue
		}
		v := arg.Value
		if v == "--" {
			return false
		}
		if len(v) < 2 || v[0] != '-' {
			if isAssignment(v) {
				continue
			}
			return false
		}
		if v == "--shell" || v == "--login" {
			return true
		}
		if strings.HasPrefix(v, "--") {
			if slices.Contains(launchers["sudo"].values, v) {
				i++
			}
			continue
		}
		for j := 1; j < len(v); j++ {
			opt, rest := "-"+v[j:j+1], v[j+1:]
			if opt == "-s" || opt == "-i" {
				return true
			}
			if slices.Contains(launchers["sudo"].values, opt) {
				if rest == "" {
					i++
				}
				break
			}
		}
	}
	return false
}

func (a *analyzer) find(args []Arg, f frame) {
	for i := 1; i < len(args); i++ {
		v := args[i].Value
		if args[i].Dynamic || v != "-exec" && v != "-execdir" && v != "-ok" && v != "-okdir" {
			continue
		}
		end := i + 1
		for end < len(args) && (args[end].Dynamic || args[end].Value != ";" && args[end].Value != "+") {
			end++
		}
		cmdArgs := slices.Clone(args[i+1 : end])
		for k := range cmdArgs {
			if !cmdArgs[k].Dynamic && strings.Contains(cmdArgs[k].Value, "{}") {
				cmdArgs[k].Dynamic = true
			}
		}
		a.invoke(cmdArgs, f.through("find "+v))
		i = end
	}
}

func (a *analyzer) kubectl(name string, args []Arg, f frame) {
	exec := -1
	hasDynamicBeforeExec := false
	for i := 1; i < len(args); i++ {
		if args[i].Dynamic {
			hasDynamicBeforeExec = true
			continue
		}
		if args[i].Value == "exec" {
			exec = i
			break
		}
	}
	if exec < 0 {
		if hasDynamicBeforeExec {
			a.uncertain(f.script, errcode.Concat("", errcode.RawText(name), errcode.Key("messageArgumentsContainDynamicContent")), f.via)
		}
		return
	}
	var starts []int
	var scripts []Arg
	if !kubectlExec.resolve(args, exec+1, &starts, &scripts) {
		return
	}
	subFrame := f.through(name + " exec")
	limit := len(args)
	if len(starts) > 0 {
		limit = starts[0]
	}
	for _, arg := range args[exec+1 : limit] {
		if arg.Dynamic {
			a.uncertain(f.script, errcode.Concat("", errcode.RawText(name), errcode.Key("messageArgumentsContainDynamicContent")), subFrame.via)
			break
		}
	}
	for _, start := range starts {
		a.invoke(args[start:], subFrame)
	}
}

// cmd handles cmd.exe /c and /k, whose remaining words form one command line.
func (a *analyzer) cmd(args []Arg, f frame) {
	for i := 1; i < len(args); i++ {
		if args[i].Dynamic {
			a.uncertain(f.script, errcode.Concat("", errcode.RawText("cmd"), errcode.Key("messageArgumentsContainDynamicContent")), f.through("cmd").via)
			return
		}
		v := strings.ToLower(args[i].Value)
		if !strings.HasPrefix(v, "/c") && !strings.HasPrefix(v, "/k") {
			continue
		}
		rest := args[i+1:]
		if len(v) > 2 {
			rest = append([]Arg{{Value: args[i].Value[2:]}}, rest...)
		}
		joined, ok := joinArgs(rest)
		a.nested(Arg{Value: joined, Dynamic: !ok}, errcode.Key("messageCmdCCommandContainsDynamicContent"), f.through("cmd /c"))
		return
	}
}

// powershell handles -Command, -EncodedCommand and the implicit command of
// trailing words. PowerShell accepts any unambiguous parameter prefix, '/'
// prefixes, and ':' inline parameter values.
func (a *analyzer) powershell(name string, args []Arg, f frame) {
	f = f.through(name)
	for i := 1; i < len(args); i++ {
		if args[i].Dynamic {
			a.uncertain(f.script, errcode.Concat("", errcode.RawText(name), errcode.Key("messageArgumentsContainDynamicContent")), f.via)
			return
		}
		rawArg := args[i].Value
		rawParam, rawVal, hasColon := strings.Cut(rawArg, ":")
		param := strings.ToLower(rawParam)
		if strings.HasPrefix(param, "/") && !strings.Contains(param[1:], "/") {
			param = "-" + param[1:]
		}
		var inlineArg *Arg
		if hasColon {
			inlineArg = &Arg{Value: rawVal, raw: rawVal}
		}
		switch {
		case !strings.HasPrefix(param, "-"):
			a.psCommand(args[i:], f)
			return
		case param == "-c" || len(param) >= 4 && strings.HasPrefix("-command", param):
			cmdArgs := args[i+1:]
			if inlineArg != nil {
				cmdArgs = append([]Arg{*inlineArg}, cmdArgs...)
			}
			a.psCommand(cmdArgs, f)
			return
		case param == "-e" || param == "-ec" || len(param) >= 3 && strings.HasPrefix("-encodedcommand", param):
			decoded, ok := "", false
			if inlineArg != nil {
				decoded, ok = decodeUTF16(inlineArg.Value)
			} else if i+1 < len(args) && !args[i+1].Dynamic {
				decoded, ok = decodeUTF16(args[i+1].Value)
			}
			a.nested(Arg{Value: decoded, Dynamic: !ok}, errcode.Concat("", errcode.RawText(name), errcode.Key("messageEncodedCommandCannotBeDecoded")), f)
			return
		case param == "-f" || len(param) >= 3 && strings.HasPrefix("-file", param):
			return
		case psValueOption(param):
			if !hasColon {
				i++
			}
		}
	}
}

func psValueOption(param string) bool {
	switch param {
	case "-ep", "-w", "-of", "-if", "-wd", "-v":
		return true
	}
	for _, opt := range []struct {
		full   string
		minLen int
	}{
		{"-executionpolicy", 3},
		{"-windowstyle", 2},
		{"-outputformat", 2},
		{"-inputformat", 2},
		{"-workingdirectory", 3},
		{"-configurationname", 5},
		{"-version", 2},
		{"-psconsolefile", 3},
		{"-settingsfile", 3},
		{"-custompipename", 3},
		{"-encodedarguments", 9},
	} {
		if len(param) >= opt.minLen && strings.HasPrefix(opt.full, param) {
			return true
		}
	}
	return false
}

func (a *analyzer) psCommand(args []Arg, f frame) {
	if len(args) == 1 && !args[0].Dynamic && args[0].Value == "-" {
		a.stdinScripts(f)
		return
	}
	joined, ok := joinArgs(args)
	a.nested(Arg{Value: joined, Dynamic: !ok}, errcode.Key("messagePowershellCommandContainsDynamicContent"), f)
}

func decodeUTF16(text string) (string, bool) {
	data, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(data)%2 != 0 {
		return "", false
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = uint16(data[2*i]) | uint16(data[2*i+1])<<8
	}
	return string(utf16.Decode(units)), true
}

// container handles docker/podman exec and run, including compose and the
// container management group; other subcommands (docker rm) run nothing.
func (a *analyzer) container(name string, args []Arg, f frame) {
	globals := []string{"-H", "--host", "-c", "--context", "--config", "-l", "--log-level", "--url", "--connection"}
	composeValues := []string{"-f", "--file", "-p", "--project-name", "--env-file", "--profile", "--project-directory"}
	label := name
	for i := 1; i < len(args); i++ {
		if args[i].Dynamic {
			a.uncertain(f.script, errcode.Concat("", errcode.RawText(name), errcode.Key("messageArgumentsContainDynamicContent")), f.via)
			return
		}
		v := args[i].Value
		switch {
		case slices.Contains(globals, v) || label == name+" compose" && slices.Contains(composeValues, v):
			i++
		case strings.HasPrefix(v, "-"):
		case label == name && (v == "compose" || v == "container"):
			label += " " + v
		case v == "exec" || v == "run":
			a.wrapContainer(label+" "+v, args, i+1, v == "run", f)
			return
		default:
			return
		}
	}
}

func (a *analyzer) wrapContainer(label string, args []Arg, from int, allowEntrypoint bool, f frame) {
	var starts []int
	var scripts []Arg
	if !containerRun.resolve(args, from, &starts, &scripts) {
		return
	}
	subFrame := f.through(label)
	var entrypoint *Arg
	if allowEntrypoint {
		entrypoint = containerEntrypoint(args[from:])
	}
	for _, arg := range args[from:] {
		if arg.Dynamic {
			// Check if dynamic arg is unconsumed before the first start index
			// (or no start found): mark uncertain conservatively.
			if len(starts) == 0 {
				a.uncertain(f.script, errcode.Concat("", errcode.RawText(label), errcode.Key("messageArgumentsContainDynamicContent")), subFrame.via)
				break
			}
		}
	}
	if len(starts) > 0 {
		for _, arg := range args[from:starts[0]] {
			if arg.Dynamic {
				a.uncertain(f.script, errcode.Concat("", errcode.RawText(label), errcode.Key("messageArgumentsContainDynamicContent")), subFrame.via)
				break
			}
		}
	}
	if entrypoint != nil && (entrypoint.Dynamic || entrypoint.Value != "") {
		if len(starts) == 0 {
			a.invoke([]Arg{*entrypoint}, subFrame)
		} else {
			for _, start := range starts {
				a.invoke(append([]Arg{*entrypoint}, args[start:]...), subFrame)
			}
		}
		return
	}
	for _, start := range starts {
		a.invoke(args[start:], subFrame)
	}
}

func containerEntrypoint(args []Arg) *Arg {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg.Dynamic {
			return nil
		}
		v := arg.Value
		if v == "--" {
			return nil
		}
		if v == "--entrypoint" {
			if i+1 < len(args) {
				ep := args[i+1]
				return &ep
			}
			return nil
		}
		if strings.HasPrefix(v, "--entrypoint=") {
			val := strings.TrimPrefix(v, "--entrypoint=")
			return &Arg{Value: val, raw: val}
		}
		if strings.HasPrefix(v, "--") {
			if !strings.Contains(v, "=") && slices.Contains(containerRun.values, v) {
				i++
			}
			continue
		}
		if len(v) > 1 && v[0] == '-' {
			next, known := containerRun.option(v, args, i, new([]Arg))
			if known && next {
				i++
			}
			continue
		}
		// Stop at the positional IMAGE operand; later words belong to the container command.
		return nil
	}
	return nil
}

type inlineRunner struct {
	codeShort      []byte
	codeLong       []string
	printEval      bool // node -p / --print: evaluates positional or pairs with -e/--eval
	valShort       []byte
	valLong        []string
	optValShort    []byte
	octalOptShort  []byte
	perlDebugShort bool // perl -d[:mod] consumes rest only when followed by ':'
	rubyWarnShort  bool // ruby -W[0|1|2|:] / -K[code]
	noRunShort     []byte
	noRunLong      []string
	targetShort    []byte
	targetLong     []string
	stopTargetOnly bool
	oneCode        bool
}

var (
	pythonRunner = &inlineRunner{
		codeShort:      []byte{'c'},
		valShort:       []byte{'W', 'X'},
		valLong:        []string{"--check-hash-based-pycs"},
		noRunShort:     []byte{'V', 'h'},
		noRunLong:      []string{"--version", "--help", "--help-env", "--help-xoptions", "--help-all"},
		targetShort:    []byte{'m'},
		stopTargetOnly: true,
		oneCode:        true,
	}
	perlRunner = &inlineRunner{
		codeShort:      []byte{'e', 'E'},
		valShort:       []byte{'I', 'F', 'M', 'm'},
		optValShort:    []byte{'i', 'C', 'D', 'x'},
		octalOptShort:  []byte{'0', 'l'},
		perlDebugShort: true,
		noRunShort:     []byte{'v', 'V', 'h'},
		noRunLong:      []string{"--version", "--help"},
	}
	rubyRunner = &inlineRunner{
		codeShort:     []byte{'e'},
		valShort:      []byte{'I', 'r', 'C', 'F', 'E'},
		valLong:       []string{"--encoding", "--external-encoding", "--internal-encoding", "--disable", "--enable", "--parser", "--backtrace-limit"},
		optValShort:   []byte{'i'},
		octalOptShort: []byte{'0'},
		rubyWarnShort: true,
		noRunShort:    []byte{'v', 'h'},
		noRunLong:     []string{"--version", "--help", "--copyright"},
	}
	nodeRunner = &inlineRunner{
		codeShort: []byte{'e'},
		codeLong:  []string{"--eval"},
		printEval: true,
		valShort:  []byte{'r', 'C'},
		valLong: []string{
			"--require", "--import", "--conditions", "--env-file", "--env-file-if-exists",
			"--input-type", "--loader", "--experimental-loader", "--redirect-warnings",
			"--diagnostic-dir", "--report-dir", "--report-directory", "--report-filename",
			"--report-signal", "--cpu-prof-dir", "--cpu-prof-name", "--cpu-prof-interval",
			"--heap-prof-dir", "--heap-prof-name", "--heap-prof-interval", "--icu-data-dir",
			"--openssl-config", "--tls-cipher-list", "--heapsnapshot-signal", "--title",
			"--watch-path", "--test-name-pattern", "--test-reporter", "--test-reporter-destination",
			"--test-shard", "--allow-fs-read", "--allow-fs-write",
		},
		noRunShort: []byte{'v', 'h'},
		noRunLong:  []string{"--version", "--help"},
	}
	phpRunner = &inlineRunner{
		codeShort:   []byte{'r', 'R', 'B', 'E', 'e'},
		codeLong:    []string{"--run", "--process-code", "--process-begin", "--process-end"},
		valShort:    []byte{'c', 'd', 'z', 'S', 't'},
		valLong:     []string{"--php-ini", "--define", "--zend-extension"},
		noRunShort:  []byte{'v', 'h', 'm', 'i'},
		noRunLong:   []string{"--version", "--help", "--modules", "--info"},
		targetShort: []byte{'f', 'F'},
		targetLong:  []string{"--file", "--process-file"},
	}
	luaRunner = &inlineRunner{
		codeShort:   []byte{'e'},
		valShort:    []byte{'l', 'j'},
		optValShort: []byte{'O'},
		noRunShort:  []byte{'v'},
	}
)

func matchInlineRunner(name string) *inlineRunner {
	switch {
	case isVersionedProgram(name, "python"):
		return pythonRunner
	case isVersionedProgram(name, "perl"):
		return perlRunner
	case isVersionedProgram(name, "ruby"):
		return rubyRunner
	case name == "node" || name == "nodejs":
		return nodeRunner
	case isVersionedProgram(name, "php"):
		return phpRunner
	case name == "luajit" || isVersionedProgram(name, "lua"):
		return luaRunner
	default:
		return nil
	}
}

func isVersionedProgram(name, base string) bool {
	if name == base {
		return true
	}
	rest, ok := strings.CutPrefix(name, base)
	if !ok || len(rest) == 0 || rest[0] < '0' || rest[0] > '9' {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if (rest[i] < '0' || rest[i] > '9') && rest[i] != '.' {
			return false
		}
	}
	return true
}

func argsHaveDynamic(args []Arg) bool {
	for _, arg := range args {
		if arg.Dynamic {
			return true
		}
	}
	return false
}

// inlineScript marks inline interpreter execution (python -c, perl/ruby/node/lua -e,
// php -r/-e, or piped stdin scripts) as uncertain so keyword fallback and approval
// gates inspect them without statically parsing every host language.
func (a *analyzer) inlineScript(name string, r *inlineRunner, args []Arg, f frame) {
	var codes []Arg
	hasCodeFlag := false
	printEval := false
	hasTarget := false
	noRun := false
	optionsDone := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg.Dynamic {
			if len(codes) == 0 && !optionsDone && !hasTarget {
				a.uncertain(f.script, errcode.Concat("", errcode.RawText(name), errcode.Key("messageArgumentsContainDynamicContent")), f.through(name).via)
				return
			}
			if printEval && len(codes) == 0 {
				codes = append(codes, arg)
			} else {
				hasTarget = true
			}
			break
		}
		v := arg.Value
		if optionsDone || len(v) < 2 || v[0] != '-' {
			if printEval && len(codes) == 0 {
				codes = append(codes, arg)
			} else if !isStdinProgramPath(v) {
				hasTarget = true
			}
			break
		}
		if v == "--" {
			optionsDone = true
			continue
		}
		if strings.HasPrefix(v, "--") {
			opt, attached, hasEq := strings.Cut(v, "=")
			switch {
			case r.printEval && opt == "--print":
				hasCodeFlag = true
				printEval = true
				if hasEq {
					codes = append(codes, Arg{Value: attached, raw: attached})
				}
			case slices.Contains(r.codeLong, opt):
				hasCodeFlag = true
				if hasEq {
					codes = append(codes, Arg{Value: attached, raw: attached})
				} else if i+1 < len(args) {
					i++
					codes = append(codes, args[i])
				}
				if r.oneCode {
					i = len(args)
				}
			case slices.Contains(r.targetLong, opt):
				hasTarget = true
				if !hasEq {
					i++
				}
			case slices.Contains(r.valLong, opt):
				if !hasEq {
					i++
				}
			case slices.Contains(r.noRunLong, opt):
				noRun = true
			}
			continue
		}
		stopLoop := false
		for j := 1; j < len(v); j++ {
			ch := v[j]
			rest := v[j+1:]
			switch {
			case r.printEval && ch == 'p':
				hasCodeFlag = true
				printEval = true
			case slices.Contains(r.codeShort, ch):
				hasCodeFlag = true
				if rest != "" {
					codes = append(codes, Arg{Value: rest, raw: rest})
				} else if i+1 < len(args) {
					i++
					codes = append(codes, args[i])
				}
				if r.oneCode {
					stopLoop = true
				}
				j = len(v)
			case slices.Contains(r.targetShort, ch):
				hasTarget = true
				if rest == "" {
					i++
				}
				if r.stopTargetOnly {
					stopLoop = true
				}
				j = len(v)
			case slices.Contains(r.valShort, ch):
				if rest == "" {
					i++
				}
				j = len(v)
			case slices.Contains(r.octalOptShort, ch):
				for j+1 < len(v) && v[j+1] >= '0' && v[j+1] <= '7' {
					j++
				}
			case r.perlDebugShort && ch == 'd':
				if strings.HasPrefix(rest, ":") {
					j = len(v)
				}
			case r.rubyWarnShort && ch == 'W':
				if strings.HasPrefix(rest, ":") {
					j = len(v)
				} else if len(rest) > 0 && (rest[0] == '0' || rest[0] == '1' || rest[0] == '2') {
					j++
				}
			case r.rubyWarnShort && ch == 'K':
				if len(rest) > 0 {
					j++
				}
			case slices.Contains(r.optValShort, ch):
				j = len(v)
			case slices.Contains(r.noRunShort, ch):
				noRun = true
			}
		}
		if stopLoop {
			break
		}
	}
	if len(codes) > 0 || hasCodeFlag {
		a.markInlineUncertain(name, codes, args[1:], f)
		return
	}
	if !hasTarget && !noRun && f.hasStdin {
		a.markStdinUncertain(f.through(name))
	}
}

func (a *analyzer) markInlineUncertain(name string, codes, allArgs []Arg, f frame) {
	subFrame := f.through(name)
	reason := errcode.Concat("", errcode.RawText(name), errcode.Key("messageCommandStringContainsDynamicContent"))
	var staticParts []string
	for _, c := range codes {
		if !c.Dynamic {
			staticParts = append(staticParts, c.Value)
		}
	}
	text := f.text
	if argsHaveDynamic(allArgs) {
		text = f.script
	}
	if joined := strings.Join(staticParts, "\n"); joined != "" && !strings.Contains(text, joined) {
		text += "\n" + joined
	}
	for _, in := range f.stdin {
		part := f.script
		if in.parse {
			part = in.text
		}
		if part != "" && !strings.Contains(text, part) {
			text += "\n" + part
		}
	}
	a.uncertain(text, reason, subFrame.via)
}

func (a *analyzer) markStdinUncertain(f frame) {
	f = f.throughText(errcode.Key("messageStandardInput"))
	if len(f.stdin) == 0 {
		a.uncertain(f.script, errcode.Key("messageStandardInputContainsDynamicContent"), f.via)
		return
	}
	for _, in := range f.stdin {
		if in.parse {
			a.uncertain(in.text, errcode.Key("messageStandardInputContainsDynamicContent"), f.via)
		} else {
			a.uncertain(f.script, errcode.Key("messageStandardInputContainsDynamicContent"), f.via)
		}
	}
}

func isStdinProgramPath(v string) bool {
	if v == "-" {
		return true
	}
	cleaned := path.Clean(v)
	return cleaned == "/dev/stdin" || cleaned == "/dev/fd/0" || cleaned == "/proc/self/fd/0" || cleaned == "/proc/thread-self/fd/0"
}

func (a *analyzer) awk(name string, args []Arg, f frame) {
	var programs []Arg
	hasProgramFile := false
	hasInlineOpt := false
	readsStdinProgram := false
	optionsDone := false
	recordProgramFile := func(fileArg Arg) {
		hasProgramFile = true
		if fileArg.Dynamic {
			programs = append(programs, fileArg)
		} else if isStdinProgramPath(fileArg.Value) {
			readsStdinProgram = true
		}
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg.Dynamic {
			if !hasProgramFile && !hasInlineOpt && len(programs) == 0 {
				programs = append(programs, arg)
				break
			}
			continue
		}
		v := arg.Value
		if !optionsDone && len(v) > 1 && v[0] == '-' {
			if v == "--" {
				optionsDone = true
				continue
			}
			if strings.HasPrefix(v, "--") {
				opt, attached, hasEq := strings.Cut(v, "=")
				switch opt {
				case "--source":
					hasInlineOpt = true
					if hasEq {
						programs = append(programs, Arg{Value: attached, raw: attached})
					} else if i+1 < len(args) {
						i++
						programs = append(programs, args[i])
					}
				case "--file", "--exec":
					if hasEq {
						recordProgramFile(Arg{Value: attached, raw: attached})
					} else if i+1 < len(args) {
						i++
						recordProgramFile(args[i])
					} else {
						hasProgramFile = true
					}
					if opt == "--exec" {
						i = len(args)
					}
				case "--field-separator", "--assign", "--include", "--load":
					if !hasEq {
						i++
					}
				}
				continue
			}
			stopLoop := false
			for j := 1; j < len(v); j++ {
				ch := v[j]
				rest := v[j+1:]
				switch ch {
				case 'e':
					hasInlineOpt = true
					if rest != "" {
						programs = append(programs, Arg{Value: rest, raw: rest})
					} else if i+1 < len(args) {
						i++
						programs = append(programs, args[i])
					}
					j = len(v)
				case 'f', 'E':
					if rest != "" {
						recordProgramFile(Arg{Value: rest, raw: rest})
					} else if i+1 < len(args) {
						i++
						recordProgramFile(args[i])
					} else {
						hasProgramFile = true
					}
					if ch == 'E' {
						stopLoop = true
					}
					j = len(v)
				case 'F', 'v', 'i', 'l', 'W':
					if rest == "" {
						i++
					}
					j = len(v)
				case 'o', 'p', 'd', 'D':
					// gawk short flags with optional attached filenames (e.g. -o/tmp/foo).
					j = len(v)
				}
			}
			if stopLoop {
				break
			}
			continue
		}
		if !hasProgramFile && !hasInlineOpt {
			programs = append(programs, arg)
		}
		break
	}
	if readsStdinProgram {
		a.markStdinUncertain(f.through(name))
	}
	if len(programs) == 0 {
		return
	}
	var flagged []Arg
	var combined strings.Builder
	for _, p := range programs {
		if p.Dynamic {
			flagged = append(flagged, p)
			continue
		}
		if combined.Len() > 0 {
			combined.WriteByte('\n')
		}
		combined.WriteString(p.Value)
	}
	if combined.Len() > 0 && hasAwkDangerousOp(combined.String()) {
		flagged = append(flagged, programs...)
	}
	if len(flagged) == 0 {
		return
	}
	a.markInlineUncertain(name, flagged, args[1:], f)
}

// hasAwkDangerousOp scans an awk program (ignoring comments, double-quoted
// strings, and /.../ regex literals) for external command execution or file
// redirection: system(...), pipe/coprocess operators (|, |&), append (>>), or
// output redirection (>) inside print/printf statements.
func hasAwkDangerousOp(program string) bool {
	inPrint := false
	parenDepth := 0
	regexAllowed := true
	n := len(program)
	skipLineCont := func(i int) int {
		for i < n && program[i] == '\\' {
			if i+1 < n && program[i+1] == '\n' {
				i += 2
				continue
			}
			if i+2 < n && program[i+1] == '\r' && program[i+2] == '\n' {
				i += 3
				continue
			}
			break
		}
		return i
	}
	for i := 0; i < n; {
		i = skipLineCont(i)
		if i >= n {
			break
		}
		ch := program[i]
		switch {
		case ch == '#':
			for i < n && program[i] != '\n' {
				i++
			}
		case ch == '"':
			i++
			for i < n && program[i] != '"' {
				if program[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				i++
			}
			if i < n {
				i++
			}
			regexAllowed = false
		case ch == '/' && regexAllowed:
			i++
			inClass := false
			for i < n {
				c := program[i]
				if c == '\\' && i+1 < n {
					i += 2
					continue
				}
				if c == '[' {
					inClass = true
				} else if c == ']' {
					inClass = false
				} else if c == '/' && !inClass {
					i++
					break
				} else if c == '\n' {
					break
				}
				i++
			}
			regexAllowed = false
		case ch == '|':
			if i+1 < n && program[i+1] == '|' {
				i += 2
				regexAllowed = true
				continue
			}
			return true
		case ch == '>':
			if i+1 < n && program[i+1] == '>' {
				return true
			}
			if inPrint && parenDepth == 0 {
				return true
			}
			if i+1 < n && program[i+1] == '=' {
				i += 2
			} else {
				i++
			}
			regexAllowed = true
		case ch == '(':
			parenDepth++
			i++
			regexAllowed = true
		case ch == ')':
			if parenDepth > 0 {
				parenDepth--
			}
			i++
			regexAllowed = false
		case ch == ';' || ch == '\n' || ch == '{' || ch == '}':
			if parenDepth == 0 {
				inPrint = false
			}
			i++
			regexAllowed = true
		case ch == ' ' || ch == '\t' || ch == '\r':
			i++
		case isIdentStart(ch):
			start := i
			i++
			for i < n && isIdentChar(program[i]) {
				i++
			}
			ident := program[start:i]
			switch ident {
			case "system":
				j := i
				for j < n {
					j = skipLineCont(j)
					if j < n && (program[j] == ' ' || program[j] == '\t' || program[j] == '\r' || program[j] == '\n') {
						j++
						continue
					}
					break
				}
				if j < n && program[j] == '(' {
					return true
				}
				regexAllowed = false
			case "print", "printf":
				if parenDepth == 0 {
					inPrint = true
				}
				regexAllowed = true
			case "return", "in", "delete", "do", "else":
				regexAllowed = true
			default:
				regexAllowed = false
			}
		case ch >= '0' && ch <= '9':
			for i < n && ((program[i] >= '0' && program[i] <= '9') || program[i] == '.') {
				i++
			}
			regexAllowed = false
		case ch == ']':
			i++
			regexAllowed = false
		case (ch == '+' && i+1 < n && program[i+1] == '+') || (ch == '-' && i+1 < n && program[i+1] == '-'):
			i += 2
		default:
			i++
			regexAllowed = true
		}
	}
	return false
}

func isIdentStart(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isIdentChar(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}
