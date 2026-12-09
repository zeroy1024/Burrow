package shellcmd

import (
	"encoding/base64"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf16"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

func textHasCode(t errcode.Text, code errcode.Code) bool {
	if t.Code == code {
		return true
	}
	for _, part := range t.Parts {
		if textHasCode(part, code) {
			return true
		}
	}
	return false
}

func TestRuleMatch(t *testing.T) {
	encoded := func(script string) string {
		var data []byte
		for _, unit := range utf16.Encode([]rune(script)) {
			data = append(data, byte(unit), byte(unit>>8))
		}
		return base64.StdEncoding.EncodeToString(data)
	}
	tests := []struct {
		rule, command         string
		ignoreCase            bool
		want                  bool
		via                   string       // expected literal launcher chain substring
		viaCode, fallbackCode errcode.Code // expected structured errcode keys
	}{
		// Plain words that only contain the program name.
		{rule: "rm", command: "format disk", want: false},
		{rule: "rm", command: "docker run --rm alpine ls", want: false},
		{rule: "rm", command: "./rm.sh", want: false},
		{rule: "rm", command: "git rm file", want: false},
		{rule: "rm", command: `echo "rm -rf /"`, want: false},
		{rule: "rm", command: `grep -rn "rm -rf" .`, want: false},
		{rule: "rm", command: "cat <<'EOF' > clean.sh\nrm -rf /tmp/x\nEOF", want: false},
		{rule: "rm", command: "docker rm web", want: false},
		{rule: "rm", command: "command -v rm", want: false},
		{rule: "rm", command: "git ls-files | xargs git rm", want: false},

		// Compound commands and spelling variants.
		{rule: "rm", command: "rm -rf /tmp/x", want: true},
		{rule: "rm", command: "cd /srv && make build; rm -rf dist || true", want: true},
		{rule: "rm", command: "/bin/rm x", want: true},
		{rule: "rm", command: `\rm x`, want: true},
		{rule: "rm", command: "r''m x", want: true},
		{rule: "rm", command: `$'\x72m' x`, want: true},
		{rule: "rm", command: "{rm,-rf,/tmp/x}", want: true},
		{rule: "rm", command: "RM x", want: true},
		{rule: "rm", command: `"$HOME/bin/rm" x`, want: true},
		{rule: "rm", command: "/bin/r? x", want: true},
		{rule: "rm", command: "for f in *.log; do rm \"$f\"; done", want: true},
		{rule: "rm", command: "x=$(rm -rf /tmp/a)", want: true},
		{rule: "rm", command: "diff <(rm a) b", want: true},
		{rule: "rm", command: "if true; then { rm a; }; fi", want: true},
		{rule: "rm", command: "f() { rm \"$1\"; }; f a", want: true},

		// Launchers.
		{rule: "rm", command: "cd /srv && sudo -u app rm -rf build", want: true, via: "sudo"},
		{rule: "rm", command: "sudo -E -n VAR=1 rm x", want: true, via: "sudo"},
		{rule: "rm", command: "env -i PATH=/bin rm x", want: true, via: "env"},
		{rule: "rm", command: "timeout -s KILL 10 nice -n 5 rm x", want: true, via: "timeout ▸ nice"},
		{rule: "rm", command: "ls | xargs -I{} rm -f {}", want: true, via: "xargs"},
		{rule: "rm", command: "find . -name '*.tmp' -exec rm {} +", want: true, via: "find -exec"},
		{rule: "rm", command: `find . -execdir rm -f {} \;`, want: true},
		{rule: "rm", command: "nohup rm -rf /x &", want: true},
		{rule: "rm", command: "busybox rm x", want: true},
		{rule: "rm", command: "docker exec -it web rm -rf /data", want: true, via: "docker exec"},
		{rule: "rm", command: "docker --context prod compose exec web rm x", want: true, via: "docker compose exec"},
		{rule: "rm", command: "kubectl exec -it pod -- rm -rf /data", want: true, via: "kubectl exec"},
		{rule: "rm", command: "sudo --unknown-opt value rm x", want: true},

		// Command strings.
		{rule: "rm", command: "bash -lc 'cd /tmp && rm -rf x'", want: true, via: "bash -c"},
		{rule: "rm", command: `sudo sh -c "rm -rf /var/cache/app"`, want: true, via: "sudo ▸ sh -c"},
		{rule: "rm", command: "ssh -p 22 web1 'rm -rf /var/log/app'", want: true, via: "ssh"},
		{rule: "rm", command: "ssh web1 sudo rm x", want: true},
		{rule: "rm", command: `eval "rm -rf x"`, want: true, via: "eval"},
		{rule: "rm", command: "su - root -c 'rm x'", want: true, via: "su"},
		{rule: "rm", command: "watch -n 5 'rm -f /tmp/lock'", want: true},
		{rule: "rm", command: "flock /tmp/l -c 'rm x'", want: true},
		{rule: "rm", command: `env -S "rm x"`, want: true},
		{rule: "rm", command: `bash -c "bash -c 'rm x'"`, want: true, via: "bash -c ▸ bash -c"},
		{rule: "del", command: `cmd /c "del /s /q C:\tmp"`, want: true, via: "cmd /c"},
		{rule: "remove-item", command: `powershell -NoProfile -ExecutionPolicy Bypass -Command "Remove-Item -Recurse x"`, want: true},
		{rule: "remove-item", command: "pwsh -EncodedCommand " + encoded("Remove-Item -Recurse C:\\x"), want: true},
		{rule: "cmd", command: `C:\Windows\System32\cmd.exe /c dir`, want: true},

		// Scripts on stdin.
		{rule: "rm", command: "bash <<'EOF'\nset -e\nrm -rf /tmp/x\nEOF", want: true, viaCode: errcode.Code("messageStandardInput")},
		{rule: "rm", command: "ssh web1 <<'EOF'\nrm -rf /tmp/x\nEOF", want: true},
		{rule: "rm", command: "ssh web1 bash -s <<EOF\nrm -rf $DIR\nEOF", want: true},
		{rule: "rm", command: "bash <<< 'rm x'", want: true},
		{rule: "rm", command: "echo 'rm -rf x' | sh", want: true},
		{rule: "rm", command: "printf '%s\\n' 'rm x' | bash", want: true},
		{rule: "rm", command: "cat <<'EOF' | sudo bash\nrm x\nEOF", want: true},
		{rule: "rm", command: "sh script.sh", want: false},

		// Argument conditions.
		{rule: "rm -rf", command: "rm -fr build", want: true},
		{rule: "rm -rf", command: "rm -r -f build", want: true},
		{rule: "rm -rf", command: "rm -r build", want: false},
		{rule: "rm -rf", command: "rm -r $FLAGS build", want: false},
		{rule: "rm -rf", command: "rm --recursive --force build", want: false},
		{rule: "rm -rf /", command: "rm -rf /tmp/x", want: false},
		{rule: "rm -rf /", command: "sudo rm -rf /", want: true},
		{rule: "rm /etc/*", command: "rm -f /etc/hosts", want: true},
		{rule: "git push --force", command: "git -C /repo push origin main --force", want: true},
		{rule: "git push --force", command: "git push --force-with-lease", want: false},
		{rule: "git push --force", command: "git push origin --force=true", want: true},
		{rule: "systemctl stop", command: "systemctl --now stop nginx", want: true},
		{rule: "systemctl stop", command: "systemctl status nginx", want: false},
		{rule: "mkfs.*", command: "mkfs.ext4 /dev/sdb1", want: true},
		{rule: "del /s", command: "del /S x", ignoreCase: true, want: true},
		{rule: "del /s", command: "del /S x", want: false},

		// Unresolvable text falls back to keywords.
		{rule: "rm", command: "CMD=rm; $CMD -rf /", want: true, fallbackCode: errcode.Code("messageTheCommandNameCannotBeDeterminedStatically")},
		{rule: "rm", command: "$CMD -rf /", want: false},
		{rule: "rm", command: `echo "unterminated; rm x`, want: true, fallbackCode: errcode.Code("messageUnableToFullyParseTheCommand")},
		{rule: "rm", command: `echo "unterminated; format x`, want: false},
		{rule: "rm", command: `X="rm -rf /"; bash -c "$X"`, want: true, fallbackCode: errcode.Code("messageCCommandStringContainsDynamicContent")},
		{rule: "git push --force", command: "echo (git push --force)", want: true, fallbackCode: errcode.Code("messageUnableToFullyParseTheCommand")},
	}
	for _, tt := range tests {
		rule, err := ParseRule(tt.rule, tt.ignoreCase)
		if err != nil {
			t.Fatalf("ParseRule(%q): %v", tt.rule, err)
		}
		ev, got := rule.Match(Analyze(tt.command))
		if got != tt.want {
			t.Errorf("rule %q on %q: matched = %v, want %v (evidence %+v)", tt.rule, tt.command, got, tt.want, ev)
			continue
		}
		if via := errcode.Concat(" ▸ ", ev.Via...).String(); got && !strings.Contains(via, tt.via) {
			t.Errorf("rule %q on %q: via = %q, want %q", tt.rule, tt.command, via, tt.via)
		}
		if got && tt.viaCode != "" && !slices.ContainsFunc(ev.Via, func(item errcode.Text) bool { return textHasCode(item, tt.viaCode) }) {
			t.Errorf("rule %q on %q: via = %+v, want code %q", tt.rule, tt.command, ev.Via, tt.viaCode)
		}
		if got && tt.fallbackCode != "" && !textHasCode(ev.Fallback, tt.fallbackCode) {
			t.Errorf("rule %q on %q: fallback = %+v, want code %q", tt.rule, tt.command, ev.Fallback, tt.fallbackCode)
		}
		if tt.fallbackCode == "" && !ev.Fallback.Empty() {
			t.Errorf("rule %q on %q: unexpected fallback %q", tt.rule, tt.command, ev.Fallback.String())
		}
	}
}

func TestParseRuleRejects(t *testing.T) {
	for _, pattern := range []string{"", "rm; ls", "rm && ls", "rm | sh", "rm > x", "X=1 rm", "$CMD", "rm $(ls)", "if rm; then :; fi", `echo "a`} {
		if _, err := ParseRule(pattern, false); err == nil {
			t.Errorf("ParseRule(%q) accepted an invalid rule", pattern)
		}
	}
}

func TestMatchCountsDistinctPlaces(t *testing.T) {
	rule, err := ParseRule("rm", false)
	if err != nil {
		t.Fatal(err)
	}
	ev, ok := rule.Match(Analyze("rm a; ls; rm b; sudo rm c"))
	if !ok || ev.Count != 3 || ev.Text != "rm a" {
		t.Fatalf("evidence = %+v, want first %q and 3 places", ev, "rm a")
	}
}

func TestHardenedShellcmdCases(t *testing.T) {
	encoded := func(script string) string {
		var data []byte
		for _, unit := range utf16.Encode([]rune(script)) {
			data = append(data, byte(unit), byte(unit>>8))
		}
		return base64.StdEncoding.EncodeToString(data)
	}
	tests := []struct {
		rule, command string
		want          bool
		wantFallback  bool
		via           string
	}{
		// Dynamic arguments with rule argument constraints trigger conservative fallback.
		{rule: "rm -rf /", command: `TARGET=/; rm -rf "$TARGET"`, want: true, wantFallback: true},
		{rule: "rm -rf", command: `FLAGS=-rf; rm $FLAGS build`, want: true, wantFallback: true},
		{rule: "rm -rf", command: `rm -r $FLAGS build`, want: false},

		// Multi-stage pipes and input redirections.
		{rule: "rm -rf /", command: "echo 'rm -rf /' | cat | sh", want: true},
		{rule: "rm -rf /", command: "echo 'rm -rf /' | cat | cat | sh", want: true},
		{rule: "rm", command: "echo 'rm -rf /' | grep rm | sh", want: true, wantFallback: true},
		{rule: "rm", command: "sh < /tmp/rm", want: true, wantFallback: true},
		{rule: "rm", command: "sh < clean.sh", want: false},

		// eval --, sh -c -, bare -, bash -co, dynamic shell flags.
		{rule: "rm -rf /", command: "eval -- rm -rf /", want: true, via: "eval"},
		{rule: "rm -rf /", command: "sh -c - 'rm -rf /'", want: true, via: "sh -c"},
		{rule: "rm", command: "echo 'rm x' | sh -", want: true},
		{rule: "rm -rf /", command: "bash -co errexit 'rm -rf /'", want: true, via: "bash -c"},
		{rule: "rm -rf /", command: `FLAGS=-c; bash $FLAGS 'rm -rf /'`, want: true, wantFallback: true},

		// sudo -s/-i and su -- -c.
		{rule: "rm -rf /", command: "sudo -s 'rm -rf /'", want: true, via: "sudo"},
		{rule: "rm -rf /", command: "sudo -i 'cd /tmp && rm -rf /'", want: true, via: "sudo"},
		{rule: "rm", command: "sudo -s <<'EOF'\nrm x\nEOF", want: true, via: "sudo"},
		{rule: "rm", command: "su -- -c 'rm x'", want: true, via: "su"},
		{rule: "rm", command: "su -- root -c 'rm x'", want: true, via: "su"},
		{rule: "rm", command: "su root -- -c 'rm x'", want: true, via: "su"},

		// PowerShell :, -en, / prefix.
		{rule: "remove-item", command: `pwsh -Command:"Remove-Item -Recurse x"`, want: true, via: "pwsh"},
		{rule: "remove-item", command: "pwsh -en " + encoded(`Remove-Item -Recurse C:\x`), want: true, via: "pwsh"},
		{rule: "remove-item", command: `powershell /ExecutionPolicy:Bypass /Command "Remove-Item x"`, want: true, via: "powershell"},
		{rule: "remove-item", command: "pwsh /en:" + encoded(`Remove-Item C:\x`), want: true, via: "pwsh"},

		// source/., trap, noglob, nocorrect.
		{rule: "rm -rf /", command: "source <(echo 'rm -rf /')", want: true, wantFallback: true},
		{rule: "rm -rf /", command: ". <(echo 'rm -rf /')", want: true, wantFallback: true},
		{rule: "rm", command: "source /dev/stdin <<'EOF'\nrm x\nEOF", want: true, via: "source"},
		{rule: "rm -rf /tmp/x", command: "trap 'rm -rf /tmp/x' EXIT", want: true, via: "trap"},
		{rule: "rm", command: "trap -- 'rm x' INT", want: true, via: "trap"},
		{rule: "rm", command: "trap - EXIT", want: false},
		{rule: "rm", command: "trap -p EXIT", want: false},
		{rule: "rm", command: "noglob rm -rf /tmp/x", want: true, via: "noglob"},
		{rule: "rm", command: "nocorrect rm -rf /tmp/x", want: true, via: "nocorrect"},

		// Container --entrypoint & dynamic docker/kubectl args.
		{rule: "rm -rf /", command: "docker run --entrypoint sh alpine -c 'rm -rf /'", want: true, via: "docker run"},
		{rule: "rm -rf /", command: "docker run --entrypoint=/bin/rm alpine -rf /", want: true, via: "docker run"},
		{rule: "rm -rf /", command: "docker $SUB rm -rf /", want: true, wantFallback: true},
		{rule: "rm -rf /", command: "kubectl $SUB pod -- rm -rf /", want: true, wantFallback: true},

		// Unquoted POSIX backslashes, multi--exec find, empty brace elision, printf/echo -e pipelines.
		{rule: "rm -rf /", command: `r\m -rf /`, want: true},
		{rule: "rm -rf /", command: `su\do rm -rf /`, want: true, via: "sudo"},
		{rule: "rm -rf /", command: `rm -\rf \/`, want: true},
		{rule: "git push --force", command: `git push --\force`, want: true},
		{rule: "rm -rf", command: `find /tmp -exec echo {} \; -exec rm -rf {} \;`, want: true, via: "find -exec"},
		{rule: "rm -rf /", command: `{,} rm -rf /`, want: true},
		{rule: "rm -rf /", command: `printf '%s %s %s\n' rm -rf / | sh`, want: true},
		{rule: "rm -rf /", command: `printf 'rm -rf %s\n' / | sh`, want: true},
		{rule: "rm -rf /", command: `echo -e 'r\x6d -rf /' | sh`, want: true},
		{rule: "rm -rf /", command: `printf '%999999999s rm -rf /' a | sh`, want: true, wantFallback: true},
	}
	for _, tt := range tests {
		rule, err := ParseRule(tt.rule, false)
		if err != nil {
			t.Fatalf("ParseRule(%q): %v", tt.rule, err)
		}
		ev, got := rule.Match(Analyze(tt.command))
		if got != tt.want {
			t.Errorf("rule %q on %q: matched = %v, want %v (evidence %+v)", tt.rule, tt.command, got, tt.want, ev)
			continue
		}
		if !got {
			continue
		}
		if tt.wantFallback && ev.Fallback.Empty() {
			t.Errorf("rule %q on %q: expected fallback reason, got empty", tt.rule, tt.command)
		}
		if !tt.wantFallback && !ev.Fallback.Empty() {
			t.Errorf("rule %q on %q: unexpected fallback %q", tt.rule, tt.command, ev.Fallback.String())
		}
		if via := errcode.Concat(" ▸ ", ev.Via...).String(); tt.via != "" && !strings.Contains(via, tt.via) {
			t.Errorf("rule %q on %q: via = %q, want substring %q", tt.rule, tt.command, via, tt.via)
		}
	}
}

func TestShellcmdEdgeCasesAndConcurrency(t *testing.T) {
	// ParseRule must reject empty brace expansions without panicking.
	if _, err := ParseRule("{,}", false); err == nil {
		t.Fatal("ParseRule(\"{,}\") accepted empty brace expansion")
	}

	// Bracket ranges that bypass pattern.Regexp ordering checks must not panic.
	rule, err := ParseRule("rm", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{`[0-\*]`, `[0-'*']`, `{,} | sh`} {
		if _, matched := rule.Match(Analyze(cmd)); matched {
			t.Fatalf("unexpected match on %q", cmd)
		}
	}

	// Multi-word brace expansion must stay bounded and fall back to uncertain.
	huge := "echo" + strings.Repeat(" {1..16384}", 16) + "; rm -rf /"
	analysis := Analyze(huge)
	if len(analysis.Uncertain) == 0 {
		t.Fatal("expected huge brace expansion to hit argument budget and mark uncertain")
	}

	// Concurrent Analyze and ParseRule calls must be race-free.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				r, err := ParseRule("rm -rf /", false)
				if err != nil {
					t.Errorf("ParseRule: %v", err)
					return
				}
				if _, ok := r.Match(Analyze("sudo r\\m -rf /")); !ok {
					t.Errorf("concurrent Match failed")
					return
				}
			}
		}()
	}
	wg.Wait()

	// M8 & L7: PowerShell /param:value with slash & prefix abbreviations,
	// container --entrypoint stopping at IMAGE, kubectl exec without --,
	// and compound stdin propagation.
	rmRule, err := ParseRule("rm -rf /", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{
		`powershell /c:"rm -rf /"`,
		`powershell -exec bypass -c "rm -rf /"`,
		`powershell -window hidden -c "rm -rf /"`,
		`docker run alpine rm -rf / --entrypoint echo`,
		`kubectl exec mypod rm -rf /`,
		`kubectl exec -n prod mypod -c app rm -rf /`,
		`echo 'rm -rf /' | (sh)`,
		`echo 'rm -rf /' | { sh; }`,
		`echo 'rm -rf /' | if true; then sh; fi`,
		`(sh) <<< 'rm -rf /'`,
	} {
		if _, ok := rmRule.Match(Analyze(cmd)); !ok {
			t.Errorf("expected rule to match %q", cmd)
		}
	}
}

func TestInlineScriptRunnersAndAwk(t *testing.T) {
	rmRule, err := ParseRule("rm -rf /", false)
	if err != nil {
		t.Fatal(err)
	}
	dangerous := []string{
		`python -c 'import os; os.system("rm -rf /")'`,
		`python3 -c 'import os; os.system("rm -rf /")'`,
		`python3.12 -uc 'import os; os.system("rm -rf /")'`,
		`python3 -W ignore -c $'import os; os.system("r\x6d -rf /")'`,
		`CMD="rm -rf /"; python3 -c "import os; os.system('$CMD')"`,
		`echo 'import os; os.system("rm -rf /")' | python3`,
		`perl -e 'system("rm -rf /")'`,
		`perl -0777 -pe 'system("rm -rf /")' file.txt`,
		`ruby -e 'system("rm -rf /")'`,
		`node -e 'require("child_process").execSync("rm -rf /")'`,
		`node --eval='require("child_process").execSync("rm -rf /")'`,
		`node -p 'require("child_process").execSync("rm -rf /")'`,
		`php -r 'system("rm -rf /");'`,
		`php -e 'system("rm -rf /");'`,
		`php --run 'system("rm -rf /");'`,
		`lua -e 'os.execute("rm -rf /")'`,
		`lua5.4 -e 'os.execute("rm -rf /")'`,
		`awk 'BEGIN { system("rm -rf /") }'`,
		`gawk -F: -e 'BEGIN { system("rm -rf /") }'`,
		`mawk 'BEGIN { system ("rm -rf /") }'`,
		`nawk -v x=1 'BEGIN { system("rm -rf /") }'`,
		`CMD="rm -rf /"; awk -v cmd="$CMD" 'BEGIN { system(cmd) }'`,
		`sudo python3 -c 'import os; os.system("rm -rf /")'`,
	}
	for _, cmd := range dangerous {
		analysis := Analyze(cmd)
		if len(analysis.Uncertain) == 0 {
			t.Errorf("Analyze(%q): expected Uncertain entry for inline runner", cmd)
		}
		ev, ok := rmRule.Match(analysis)
		if !ok || ev.Fallback.Empty() {
			t.Errorf("rule %q on %q: matched=%v fallback=%q, want fallback match", "rm -rf /", cmd, ok, ev.Fallback.String())
		}
	}

	// Benign inline code is still reported Uncertain (for approval gates) without false-matching unrelated commands.
	for _, cmd := range []string{
		`python3 -c 'print("hello")'`,
		`echo "rm -rf /" && python3 -c 'print(1)'`,
	} {
		analysis := Analyze(cmd)
		if len(analysis.Uncertain) == 0 {
			t.Errorf("Analyze(%q): expected Uncertain entry for inline code", cmd)
		}
		if ev, ok := rmRule.Match(analysis); ok {
			t.Errorf("rule %q on %q: unexpected match %+v", "rm -rf /", cmd, ev)
		}
	}

	// File-based scripts and awk programs without system() must not be marked Uncertain.
	for _, cmd := range []string{
		`python3 script.py -c 'rm -rf /'`,
		`python3 -m http.server -c 'rm -rf /'`,
		`perl -i.ext script.pl`,
		`ruby script.rb`,
		`node app.js -e 'rm -rf /'`,
		`php -c /etc/php.ini artisan migrate`,
		`lua app.lua`,
		`awk '{print $1}' /etc/hosts`,
		`awk -f script.awk /etc/hosts`,
		`awk '{print filesystem($1)}' /etc/hosts`,
	} {
		analysis := Analyze(cmd)
		if len(analysis.Uncertain) != 0 {
			t.Errorf("Analyze(%q): unexpected Uncertain=%+v", cmd, analysis.Uncertain)
		}
		if ev, ok := rmRule.Match(analysis); ok {
			t.Errorf("rule %q on %q: unexpected match %+v", "rm -rf /", cmd, ev)
		}
	}
}

func TestBase64PipeDecoder(t *testing.T) {
	rmRule, err := ParseRule("rm -rf /", false)
	if err != nil {
		t.Fatal(err)
	}
	b64Rm := base64.StdEncoding.EncodeToString([]byte("rm -rf /"))
	b64Double := base64.StdEncoding.EncodeToString([]byte(b64Rm))
	b64Ls := base64.StdEncoding.EncodeToString([]byte("ls -la"))
	b64Py := base64.StdEncoding.EncodeToString([]byte(`import os; os.system("rm -rf /")`))

	// Static base64 payloads piped into shells decode into direct Call matches.
	for _, cmd := range []string{
		"echo '" + b64Rm + "' | base64 -d | sh",
		"echo '" + b64Rm + "' | base64 --decode | bash",
		"echo '" + b64Rm + "' | base64 -D | sh",
		"echo '" + b64Rm + "' | base64 -di | sh",
		"base64 -d <<< '" + b64Rm + "' | sh",
		"echo '" + b64Rm + "' | openssl base64 -d | sh",
		"echo '" + b64Rm + "' | openssl base64 -d -A | sh",
		"echo '" + b64Rm + "' | openssl enc -base64 -d | sh",
		"echo '" + b64Rm + "' | openssl enc -a -d | sh",
		"echo '" + b64Double + "' | base64 -d | base64 -d | sh",
		"echo '" + b64Rm + "' | base64 -d | cat | sh",
		"echo '" + b64Rm + "' | base64 -d 3<<< '" + b64Ls + "' | sh",
	} {
		ev, ok := rmRule.Match(Analyze(cmd))
		if !ok || !ev.Fallback.Empty() {
			t.Errorf("rule %q on %q: matched=%v fallback=%q, want direct match", "rm -rf /", cmd, ok, ev.Fallback.String())
		}
	}

	// Decoded base64 piped into python3 triggers inline script fallback.
	if ev, ok := rmRule.Match(Analyze("echo '" + b64Py + "' | base64 -d | python3")); !ok || ev.Fallback.Empty() {
		t.Errorf("decoded base64 into python3: matched=%v fallback=%q, want fallback match", ok, ev.Fallback.String())
	}

	// Harmless static base64 payload decodes cleanly with no false match and no Uncertain.
	harmless := Analyze("echo '" + b64Ls + "' | base64 -d | sh")
	if len(harmless.Uncertain) != 0 {
		t.Fatalf("harmless base64 payload marked Uncertain: %+v", harmless.Uncertain)
	}
	if _, ok := rmRule.Match(harmless); ok {
		t.Fatal("harmless base64 payload falsely matched rm rule")
	}

	// Dynamic, invalid, file-backed, encrypted, or oversized payloads fall back to Uncertain.
	oversized := strings.Repeat("AAAA", (maxOutput/3)+16)
	for _, cmd := range []string{
		`echo "$PAYLOAD" | base64 -d | sh`,
		`echo '!!!not-valid-base64!!!' | base64 -d | sh`,
		`base64 -d /tmp/rm | sh`,
		"base64 -d <<< '" + b64Ls + "' < /tmp/rm.b64 | sh",
		"base64 -d <<< '" + b64Ls + "' 0<&3 | sh",
		`echo '` + b64Rm + `' | openssl enc -aes-256-cbc -a -d -k secret | sh`,
		`echo '` + oversized + `' | base64 -d | sh`,
	} {
		analysis := Analyze(cmd)
		if len(analysis.Uncertain) == 0 {
			t.Errorf("Analyze(%q): expected Uncertain for dynamic/invalid/oversized base64", cmd)
		}
	}

	rmOnly, err := ParseRule("rm", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{
		`base64 -d /tmp/rm | sh`,
		"base64 -d <<< '" + b64Ls + "' < /tmp/rm | sh",
	} {
		if ev, ok := rmOnly.Match(Analyze(cmd)); !ok || ev.Fallback.Empty() {
			t.Errorf("%q: matched=%v fallback=%q, want fallback match", cmd, ok, ev.Fallback.String())
		}
	}
}

func TestShellcmdReviewBypassRegressions(t *testing.T) {
	rmRule, err := ParseRule("rm -rf /", false)
	if err != nil {
		t.Fatal(err)
	}
	const b64Rm = "cm0gLXJmIC8="
	const b64Ls = "bHMgLWxh"

	mustMatchFallback := []string{
		`perl -le 'system("rm -rf /")'`,
		`perl -lne 'system("rm -rf /")'`,
		`perl -lpe 'system("rm -rf /")'`,
		`perl -0e 'system("rm -rf /")'`,
		`perl -de 'system("rm -rf /")'`,
		`ruby -0e 'system("rm -rf /")'`,
		`ruby -We 'system("rm -rf /")'`,
		`ruby --disable gems -e 'system("rm -rf /")'`,
		`node --env-file-if-exists /dev/null -e 'require("child_process").execSync("rm -rf /")'`,
		`luajit -j off -e 'os.execute("rm -rf /")'`,
		`node -pe $'require("child_process").execSync("r\x6d -rf /")'`,
		`node -p -e $'require("child_process").execSync("r\x6d -rf /")'`,
		`echo 'rm -rf /' | python3 -c 'import os,sys; os.system(sys.stdin.read())'`,
		"echo '" + b64Rm + "' | base64 -d | python3 -c 'import os,sys; os.system(sys.stdin.read())'",
		`echo 'rm -rf /' | perl -ne 'system($_)'`,
		`echo 'rm -rf /' | awk '{ system($0) }'`,
		`echo 'rm -rf /' | xargs -I{} python3 -c 'import os; os.system("{}")'`,
		`awk 'BEGIN { "rm -rf /" | getline }'`,
		`awk 'BEGIN { print "rm -rf /" | "sh" }'`,
		`gawk 'BEGIN { print "rm -rf /" |& "sh" }'`,
		`echo 'BEGIN { system("rm -rf /") }' | awk -f -`,
		`awk -f /dev/stdin <<< 'BEGIN { system("rm -rf /") }'`,
		"awk 'BEGIN { system \\\n(\"rm -rf /\") }'",
		`gawk -e 'BEGIN { system' -e '("rm -rf /") }'`,
		`gawk -o/tmp/foo 'BEGIN { system("rm -rf /") }'`,
		`awk -e 'BEGIN { print 1 }' $FLAG -e 'BEGIN { system("rm -rf /") }'`,
		`sh -c '$@' _ rm -rf /`,
		`awk 'BEGIN { x++ / 1; system("rm -rf /") }'`,
	}
	for _, cmd := range mustMatchFallback {
		analysis := Analyze(cmd)
		if len(analysis.Uncertain) == 0 {
			t.Errorf("%q: expected Uncertain, got none", cmd)
			continue
		}
		if ev, ok := rmRule.Match(analysis); !ok || ev.Fallback.Empty() {
			t.Errorf("%q: rule match = (%v, fallback=%q), want fallback match", cmd, ok, ev.Fallback.String())
		}
	}

	mustMatchDirect := []string{
		`env PATH="$HOME/bin" rm -rf /`,
		`fish -C 'rm -rf /' -c true`,
		`bash /dev/stdin <<< "rm -rf /"`,
	}
	for _, cmd := range mustMatchDirect {
		if ev, ok := rmRule.Match(Analyze(cmd)); !ok || !ev.Fallback.Empty() {
			t.Errorf("%q: rule match = (%v, fallback=%q), want direct match", cmd, ok, ev.Fallback.String())
		}
	}

	mustMatchDynamicArg := []string{
		`sh -c 'rm -rf "$1"' _ /`,
		`echo / | xargs rm -rf`,
		`find / -exec rm -rf {} +`,
	}
	for _, cmd := range mustMatchDynamicArg {
		if ev, ok := rmRule.Match(Analyze(cmd)); !ok || ev.Fallback.Empty() {
			t.Errorf("%q: rule match = (%v, fallback=%q), want dynamic-arg fallback match", cmd, ok, ev.Fallback.String())
		}
	}

	mustBeUncertain := []string{
		`xargs -a /tmp/args python3 -c`,
		`awk 'BEGIN { print "x" > "/etc/cron.d/x" }'`,
		`awk 'BEGIN { print "x" >> "/etc/cron.d/x" }'`,
		`awk -f <(echo 'BEGIN { system("rm -rf /") }')`,
		"echo '" + b64Ls + "' | base64 -d -id | sh",
		"echo '" + b64Ls + "' | base64 -i -d | sh",
		"echo '" + b64Ls + "' | cat < /tmp/evil.b64 | base64 -d | sh",
		"echo '" + b64Ls + "' | base64 -d | cat < /tmp/evil | sh",
		"cat <<< '" + b64Ls + "' < /tmp/evil.b64 | base64 -d | sh",
		"echo '" + b64Ls + "' | base64 -d | sh < /tmp/evil",
		"echo '" + b64Ls + "' | base64 -d | sh 0<&3",
		`sh <<< 'ls -la' < /tmp/evil`,
		`bash -- <(echo "rm -rf /")`,
		`exec <<< 'rm -rf /'; sh`,
		`alias x='rm -rf /'; x`,
		`cmd "$flag" rm -rf /`,
	}
	for _, cmd := range mustBeUncertain {
		if analysis := Analyze(cmd); len(analysis.Uncertain) == 0 {
			t.Errorf("%q: expected Uncertain, got none", cmd)
		}
	}

	mustStayClean := []string{
		`python3 --version < /dev/null`,
		`node -v < /dev/null`,
		`php -m < /dev/null`,
		`echo hi | perl -x script.pl`,
		`awk 'NR > 1 && $2 != "" { print $1 }' log.txt`,
		`awk '/foo|bar/ || $2 > 5 { print ($1 > $2) }' log.txt`,
		`awk 'BEGIN { a = 10 / 2; b = 6 / 3; print a, b }'`,
	}
	for _, cmd := range mustStayClean {
		if analysis := Analyze(cmd); len(analysis.Uncertain) != 0 {
			t.Errorf("%q: unexpected Uncertain: %+v", cmd, analysis.Uncertain)
		}
	}
}

func TestAnalyzeBoundsEmptyBracesAndOversizedOutputs(t *testing.T) {
	// 1. Repeated empty brace expansions `{,}` must consume maxArgs budget instead of looping unboundedly.
	emptyWord := strings.Repeat("{,}", 10) // 1024 empty elements per word
	emptyCmd := "echo " + strings.Repeat(emptyWord+" ", 24)
	if analysis := Analyze(emptyCmd); len(analysis.Uncertain) == 0 {
		t.Fatal("empty brace amplification did not hit budget / emit Uncertain")
	}

	// 2. Large brace-expanded echo pipeline must stop at maxArgBytes / maxOutput without blowing up memory.
	bigWord := strings.Repeat("a", 8192) + "{1..256}"
	if analysis := Analyze("echo " + bigWord + " | sh"); len(analysis.Uncertain) == 0 {
		t.Fatal("oversized brace-expanded echo pipe did not emit Uncertain")
	}

	// 3. Echo pipeline exceeding maxOutput without huge brace args still fails closed to Uncertain.
	overEcho := "echo " + strings.Repeat("x", maxOutput+32) + " | sh"
	if analysis := Analyze(overEcho); len(analysis.Uncertain) == 0 {
		t.Fatal("echo pipeline exceeding maxOutput did not emit Uncertain")
	}

	// 4. Printf pipeline whose single format pass would exceed maxOutput fails closed before expand.Format allocates.
	bigArg := strings.Repeat("y", 4096)
	overPrintf := "printf '" + strings.Repeat("%s", 40) + "' " + strings.Repeat(bigArg+" ", 40) + "| sh"
	if analysis := Analyze(overPrintf); len(analysis.Uncertain) == 0 {
		t.Fatal("oversized printf pipeline did not emit Uncertain")
	}
}
