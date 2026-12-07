package shellcmd

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"mvdan.cc/sh/v3/expand"
)

func FuzzAnalyze(f *testing.F) {
	encodePS := func(script string) string {
		var data []byte
		for _, unit := range utf16.Encode([]rune(script)) {
			data = append(data, byte(unit), byte(unit>>8))
		}
		return base64.StdEncoding.EncodeToString(data)
	}

	seeds := []string{
		"",
		"   ",
		"\x00",
		"\xff\xfe",
		"rm -rf /tmp/x",
		`r\m -\rf \/`,
		"r''m x",
		`$'\x72m' x`,
		"{rm,-rf,/tmp/x}",
		"{,}",
		"{,} rm -rf /",
		"{,} | sh",
		"echo {1..100000}; rm -rf /",
		"echo" + strings.Repeat(" {1..16384}", 4),
		"echo {a,b}{a,b}{a,b}{a,b}{a,b}{a,b}{a,b}{a,b}{a,b}{a,b}",
		`echo "unterminated; rm x`,
		`[0-\*]`,
		`[0-'*']`,
		`"$HOME/bin/rm" x`,
		"/bin/r? x",
		"for f in *.log; do rm \"$f\"; done",
		"x=$(rm -rf /tmp/a)",
		"diff <(rm a) b",
		"f() { rm \"$1\"; }; f a",
		"sudo -E -n -u root VAR=1 --unknown-opt val rm -rf /",
		"sudo -s 'rm -rf /'",
		"sudo -i 'cd /tmp && rm -rf /'",
		"su -- -c 'rm x'",
		"su root -- -c 'rm x'",
		"env -S 'rm -rf /'",
		"timeout -s KILL 10 nice -n 5 rm x",
		"ls | xargs -I{} rm -f {}",
		`find /tmp -exec echo {} \; -execdir rm -rf {} +`,
		"docker --context prod compose exec web rm x",
		"docker run --entrypoint=/bin/sh alpine -c 'rm -rf /'",
		"docker run alpine rm -rf / --entrypoint echo",
		"kubectl exec -n prod mypod -c app -- rm -rf /",
		"kubectl $SUB pod -- rm -rf /",
		"ssh -p 22 web1 'rm -rf /var/log/app'",
		"eval -- rm -rf /",
		"trap -- 'rm -rf /tmp/x' EXIT",
		"source /dev/stdin <<'EOF'\nrm x\nEOF",
		". <(echo 'rm -rf /')",
		`cmd /c "del /s /q C:\tmp"`,
		`powershell /ExecutionPolicy:Bypass /Command:"Remove-Item -Recurse x"`,
		"pwsh /en:" + encodePS(`Remove-Item -Recurse C:\x`),
		"bash -co errexit 'rm -rf /'",
		`bash -c "bash -c \"bash -c 'bash -c \\\"bash -c \\\\\\\"bash -c rm\\\\\\\"\\\"'\""`,
		"echo 'rm -rf /' | cat | cat | sh",
		"echo 'rm -rf /' | (sh)",
		"echo 'rm -rf /' | if true; then sh; fi",
		`echo -e 'r\x6d -rf /\cignored' | sh`,
		`echo -e '\0162\u006d\U00000020-rf\t/\x\u\U\a\b\e\f\n\r\v\\' | sh`,
		`printf '%s %s %s\n' rm -rf / | sh`,
		`printf '%999999999s rm -rf /' a | sh`,
		`printf '\%999999999s' a | sh`,
		`printf -- '%b\n' 'rm\x20-rf\x20/' | sh`,
		"bash <<'EOF'\nrm -rf /tmp/x\nEOF",
		"bash <<< 'rm x'",
		`python3 -c 'import os; os.system("rm -rf /")'`,
		`node -e 'require("child_process").execSync("rm -rf /")'`,
		`awk 'BEGIN{system("rm -rf /")}'`,
		`echo cm0gLXJmIC8= | base64 -d | sh`,
		`base64 -d <<< 'bHMgLWxh' < /tmp/rm.b64 | sh`,
		`echo 'cm0gLXJmIC8=' | base64 -d 3<<< 'bHMgLWxh' | sh`,
		`echo cm0gLXJmIC8= | openssl base64 -d | sh`,
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, command string) {
		analysis := Analyze(command)
		if len(analysis.Calls) > maxCalls {
			t.Fatalf("Analyze exceeded maxCalls: got %d > %d", len(analysis.Calls), maxCalls)
		}
		for i, call := range analysis.Calls {
			if len(call.Args) == 0 {
				t.Fatalf("call[%d] has empty Args", i)
			}
			if len(call.Args) > maxArgs {
				t.Fatalf("call[%d] exceeded maxArgs: got %d > %d", i, len(call.Args), maxArgs)
			}
			if len(call.names) == 0 {
				t.Fatalf("call[%d] has empty normalized program names", i)
			}
		}
	})
}

func FuzzFormatPrintf(f *testing.F) {
	f.Add("%s %s\n", "rm", "-rf")
	f.Add("%999999999s", "a", "")
	f.Add("%.999999999s", "a", "")
	f.Add("\\%999999999s", "a", "")
	f.Add("\\\\%999999999s", "a", "")
	f.Add("%b", `\x72\x6d`, "")
	f.Add("%% %d %i %u %o %x %c", "42", "65")
	f.Add("%", "a", "")
	f.Add(strings.Repeat("%s", 100), strings.Repeat("x", 1024), strings.Repeat("y", 1024))

	f.Fuzz(func(t *testing.T, format, arg1, arg2 string) {
		a := analyzer{cfg: &expand.Config{}}
		args := []string{arg1, arg2}
		out, ok := a.formatPrintf(format, args)
		if ok && len(out) > maxOutput {
			t.Fatalf("formatPrintf exceeded maxOutput: len=%d > %d for format=%q", len(out), maxOutput, format)
		}
	})
}

func FuzzParseRule(f *testing.F) {
	seeds := []struct {
		pattern    string
		ignoreCase bool
	}{
		{"rm", false},
		{"rm -rf /", false},
		{"git push --force", false},
		{"mkfs.*", false},
		{"del /s", true},
		{"rm -- -rf /etc/*", false},
		{"/usr/bin/rm.exe -f ?", false},
		{`rm \* \?`, false},
		{"", false},
		{"{,}", false},
		{"{1..300}", false},
		{"rm; ls", false},
		{"rm | sh", false},
		{"X=1 rm", false},
		{"$CMD -rf /", false},
		{"rm $(ls)", false},
		{"rm > /tmp/out", false},
		{`echo "unterminated`, false},
		{"/", false},
		{".exe", false},
		{"\x00", true},
		{"\xff\xfe", true},
	}
	for _, s := range seeds {
		f.Add(s.pattern, s.ignoreCase)
	}

	f.Fuzz(func(t *testing.T, pattern string, ignoreCase bool) {
		rule, err := ParseRule(pattern, ignoreCase)
		if err != nil {
			return
		}
		if rule.program == "" {
			t.Fatalf("ParseRule(%q, %v) returned empty program", pattern, ignoreCase)
		}
		if len(rule.keywords) == 0 {
			t.Fatalf("ParseRule(%q, %v) returned no keywords", pattern, ignoreCase)
		}
		for i, kw := range rule.keywords {
			if kw == nil {
				t.Fatalf("ParseRule(%q, %v) returned nil keyword[%d]", pattern, ignoreCase, i)
			}
		}
		if total := 1 + len(rule.positional) + len(rule.long) + len(rule.short); total > 256 {
			t.Fatalf("ParseRule(%q, %v) exceeded token limit: %d > 256", pattern, ignoreCase, total)
		}
	})
}

func FuzzRuleMatch(f *testing.F) {
	seeds := []struct {
		pattern    string
		ignoreCase bool
		command    string
	}{
		{"rm -rf /", false, "sudo r\\m -rf /"},
		{"rm -rf /", false, `TARGET=/; rm -rf "$TARGET"`},
		{"rm", false, "/bin/r? x"},
		{"rm", false, `[0-\*]`},
		{"rm", false, `[0-'*']`},
		{"rm", false, "echo 'rm -rf /' | cat | sh"},
		{"rm", false, `echo "unterminated; rm x`},
		{"del /s", true, `cmd /c "DEL /S C:\tmp"`},
		{"git push --force", false, `git push --\force`},
		{"mkfs.*", false, "mkfs.ext4 /dev/sdb1"},
		{"remove-item", true, `powershell -Command:"Remove-Item -Recurse x"`},
	}
	for _, s := range seeds {
		f.Add(s.pattern, s.ignoreCase, s.command)
	}

	f.Fuzz(func(t *testing.T, pattern string, ignoreCase bool, command string) {
		rule, err := ParseRule(pattern, ignoreCase)
		if err != nil {
			return
		}
		analysis := Analyze(command)
		if len(analysis.Calls) > maxCalls {
			t.Fatalf("Analyze exceeded maxCalls: %d > %d", len(analysis.Calls), maxCalls)
		}
		ev1, ok1 := rule.Match(analysis)
		if ok1 != (ev1.Count > 0) {
			t.Fatalf("inconsistent match result: ok=%v, Count=%d", ok1, ev1.Count)
		}
		ev2, ok2 := rule.Match(analysis)
		if ok1 != ok2 || ev1.Count != ev2.Count || ev1.Text != ev2.Text || !equalText(ev1.Fallback, ev2.Fallback) || !slices.EqualFunc(ev1.Via, ev2.Via, equalText) {
			t.Fatalf("non-deterministic Rule.Match: (%v, %+v) != (%v, %+v)", ok1, ev1, ok2, ev2)
		}
	})
}
