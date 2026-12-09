// Package shellcmd finds the programs a shell command line would run, so MCP
// command rules can match invocations instead of raw text. It guards against
// mistakes, not adversaries: anything that cannot be resolved statically is
// reported as uncertain, and callers fall back to conservative keyword matching.
package shellcmd

import (
	"bytes"
	"encoding/base64"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// Budgets bound the work for one command line. Hitting one makes the affected
// text uncertain instead of silently skipping it.
const (
	maxDepth    = 8
	maxCalls    = 4096
	maxScripts  = 256
	maxArgs     = 16384
	maxArgBytes = 1 << 20
	maxOutput   = 64 * 1024
)

// Arg is one argument after quote removal and brace expansion.
type Arg struct {
	Value string
	// Dynamic marks parameter, command or arithmetic expansion: the value is
	// only known on the remote host.
	Dynamic bool
	raw     string
	// glob keeps shell quoting and escapes, independently of the literal value.
	glob string
	// tail is the literal basename after the last '/' of a dynamic word, as in
	// "$HOME/bin/tool", which still names the program.
	tail string
	// assign marks a dynamic word whose leading literal prefix is a valid
	// NAME=... environment assignment (e.g. PATH="$HOME/bin").
	assign bool
}

// Call is one program invocation.
type Call struct {
	Args  []Arg
	names []string
	// Text is the simple command as written in its script; Via lists the
	// launchers it ran through, outermost first.
	Text   string
	script string
	Via    []errcode.Text
}

// Uncertain is text whose invocations could not be determined.
type Uncertain struct {
	Text   string
	Reason errcode.Text
	Via    []errcode.Text
}

type Analysis struct {
	Calls     []Call
	Uncertain []Uncertain
}

func Analyze(command string) Analysis {
	a := analyzer{parsed: map[string]bool{}, cfg: &expand.Config{}}
	a.script(command, nil, 0)
	return a.out
}

type analyzer struct {
	out      Analysis
	parsed   map[string]bool
	scripts  int
	args     int
	argBytes int
	cfg      *expand.Config
}

// input is text a command reads on stdin. Shells run it as a script; when it
// carries unexpanded parts it is only usable for keyword matching.
type input struct {
	text  string
	parse bool
}

func equalText(a, b errcode.Text) bool {
	if a.Code != b.Code || a.Raw != b.Raw || a.Cause != b.Cause || a.Sep != b.Sep || len(a.Parts) != len(b.Parts) {
		return false
	}
	if (a.Err == nil) != (b.Err == nil) {
		return false
	}
	if a.Err != nil && a.Err.Error() != b.Err.Error() {
		return false
	}
	for i := range a.Parts {
		if !equalText(a.Parts[i], b.Parts[i]) {
			return false
		}
	}
	return true
}

func (a *analyzer) uncertain(text string, reason errcode.Text, via []errcode.Text) {
	for _, u := range a.out.Uncertain {
		if u.Text == text && equalText(u.Reason, reason) {
			return
		}
	}
	a.out.Uncertain = append(a.out.Uncertain, Uncertain{Text: text, Reason: reason, Via: slices.Clone(via)})
}

func (a *analyzer) script(src string, via []errcode.Text, depth int) {
	a.scriptWithContext(src, "", via, depth)
}

func (a *analyzer) scriptWithContext(src, enclosing string, via []errcode.Text, depth int) {
	if strings.TrimSpace(src) == "" {
		return
	}
	fallbackScript := src
	if enclosing != "" {
		if strings.Contains(enclosing, src) {
			fallbackScript = enclosing
		} else {
			fallbackScript = enclosing + "\n" + src
		}
	}
	parsedKey := src
	if enclosing != "" {
		parsedKey = src + "\x00" + enclosing
	}
	if a.parsed[parsedKey] {
		return
	}
	if depth > maxDepth || a.scripts >= maxScripts {
		a.uncertain(fallbackScript, errcode.Key("messageNestingDepthOrParsingVolumeExceedsTheLimit"), via)
		return
	}
	a.parsed[parsedKey] = true
	a.scripts++
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(src), "")
	if err != nil {
		a.uncertain(fallbackScript, errcode.FromError(errcode.Wrap("messageUnableToFullyParseTheCommand", err)), via)
		return
	}
	// Collect before expanding: expansion may rewrite brace words into nodes
	// that syntax.Walk does not traverse.
	type pipe struct{ from, to *syntax.Stmt }
	var stmts []*syntax.Stmt
	var compounds []*syntax.Stmt
	var pipes []pipe
	syntax.Walk(file, func(node syntax.Node) bool {
		switch n := node.(type) {
		case *syntax.Stmt:
			if _, ok := n.Cmd.(*syntax.CallExpr); ok {
				stmts = append(stmts, n)
			} else if n.Cmd != nil {
				compounds = append(compounds, n)
			}
		case *syntax.BinaryCmd:
			if n.Op == syntax.Pipe || n.Op == syntax.PipeAll {
				pipes = append(pipes, pipe{n.X, n.Y})
			}
		}
		return true
	})
	feeds := map[*syntax.Stmt][]input{}
	piped := map[*syntax.Stmt]bool{}
	for _, p := range pipes {
		piped[p.to] = true
		feeds[p.to] = append(feeds[p.to], a.output(src, p.from)...)
	}
	// Propagate piped or redirected stdin from compound statements (subshells,
	// blocks, conditionals) to inner simple commands that do not define their own.
	hasOwnStdin := func(stmt *syntax.Stmt) bool {
		return piped[stmt] || hasInputRedirect(stmt) || len(a.redirectInput(src, stmt)) > 0
	}
	for _, outer := range compounds {
		outerStdin := append(a.redirectInput(src, outer), feeds[outer]...)
		if hasInputRedirect(outer) {
			outerStdin = append(outerStdin, input{text: span(src, outer)})
		}
		if !piped[outer] && !hasInputRedirect(outer) && len(outerStdin) == 0 {
			continue
		}
		syntax.Walk(outer.Cmd, func(node syntax.Node) bool {
			inner, ok := node.(*syntax.Stmt)
			if !ok {
				return true
			}
			if hasOwnStdin(inner) {
				return false
			}
			if _, isCall := inner.Cmd.(*syntax.CallExpr); isCall {
				piped[inner] = true
				feeds[inner] = append(feeds[inner], outerStdin...)
			}
			return true
		})
	}
	for _, stmt := range stmts {
		call := stmt.Cmd.(*syntax.CallExpr)
		if len(call.Args) == 0 {
			continue
		}
		stdin := append(a.redirectInput(src, stmt), feeds[stmt]...)
		if hasInputRedirect(stmt) {
			stdin = append(stdin, input{text: span(src, stmt)})
		}
		hasStdin := piped[stmt] || hasInputRedirect(stmt) || len(stdin) > 0
		args, ok := a.words(src, call.Args)
		if !ok {
			a.uncertain(fallbackScript, errcode.Key("messageNestingDepthOrParsingVolumeExceedsTheLimit"), via)
			continue
		}
		a.invoke(args, frame{text: span(src, call), script: fallbackScript, stdin: stdin, hasStdin: hasStdin, via: via, depth: depth})
	}
}

// frame is where an invocation sits: its simple command, the enclosing script
// (the keyword-fallback text), stdin, the launcher chain and nesting depth.
type frame struct {
	text, script string
	stdin        []input
	hasStdin     bool
	via          []errcode.Text
	depth        int
}

func (f frame) through(label string) frame {
	return f.throughText(errcode.RawText(label))
}

func (f frame) throughText(label errcode.Text) frame {
	f.via = append(slices.Clip(f.via), label)
	return f
}

func (a *analyzer) invoke(args []Arg, f frame) {
	if len(args) == 0 {
		return
	}
	program := args[0]
	if program.Dynamic && program.tail == "" {
		a.uncertain(f.script, errcode.Key("messageTheCommandNameCannotBeDeterminedStatically"), f.via)
		return
	}
	if len(a.out.Calls) >= maxCalls {
		a.uncertain(f.script, errcode.Key("messageTheNumberOfCommandsExceedsTheLimit"), f.via)
		return
	}
	names := programNames(program)
	a.out.Calls = append(a.out.Calls, Call{Args: args, names: names, Text: f.text, script: f.script, Via: slices.Clone(f.via)})
	a.launch(names[0], args, f)
}

// nested runs a command string given as an argument, such as bash -c's. The
// string is unknown when it carries expansions, so the whole enclosing script
// becomes keyword-fallback text.
func (a *analyzer) nested(arg Arg, reason errcode.Text, f frame) {
	a.nestedWithContext(arg, reason, f, "")
}

func (a *analyzer) nestedWithContext(arg Arg, reason errcode.Text, f frame, enclosing string) {
	if arg.Dynamic {
		a.uncertain(f.script, reason, f.via)
		return
	}
	a.scriptWithContext(arg.Value, enclosing, f.via, f.depth+1)
}

func (a *analyzer) stdinScripts(f frame) {
	f = f.throughText(errcode.Key("messageStandardInput"))
	if len(f.stdin) == 0 {
		if f.hasStdin {
			a.uncertain(f.script, errcode.Key("messageStandardInputContainsDynamicContent"), f.via)
		}
		return
	}
	for _, in := range f.stdin {
		if in.parse {
			a.script(in.text, f.via, f.depth+1)
		} else {
			a.uncertain(f.script, errcode.Key("messageStandardInputContainsDynamicContent"), f.via)
		}
	}
}

func hasInputRedirect(stmt *syntax.Stmt) bool {
	for _, r := range stmt.Redirs {
		if (r.Op == syntax.RdrIn || r.Op == syntax.RdrInOut || r.Op == syntax.DplIn) && (r.N == nil || r.N.Value == "0") {
			return true
		}
	}
	return false
}

// output returns what a pipeline producer writes when it is fixed text:
// echo/printf arguments, the here-document cat copies, or decoded base64.
func (a *analyzer) output(src string, stmt *syntax.Stmt) []input {
	if stmt == nil {
		return nil
	}
	if bin, ok := stmt.Cmd.(*syntax.BinaryCmd); ok && (bin.Op == syntax.Pipe || bin.Op == syntax.PipeAll) {
		if bin.Y != nil {
			if call, ok := bin.Y.Cmd.(*syntax.CallExpr); ok && len(call.Args) > 0 {
				args, expanded := a.words(src, call.Args)
				if !expanded {
					return []input{{text: span(src, stmt)}}
				}
				if len(args) == 1 && !args[0].Dynamic && programNames(args[0])[0] == "cat" {
					if hasInputRedirect(bin.Y) {
						return []input{{text: span(src, stmt)}}
					}
					return append(a.redirectInput(src, bin.Y), a.output(src, bin.X)...)
				}
				switch base64DecodeMode(args) {
				case base64Stdin:
					return a.decodeBase64Stmt(src, bin.Y, span(src, stmt), a.output(src, bin.X))
				case base64Dynamic:
					return []input{{text: span(src, stmt)}}
				}
			}
		}
		return nil
	}
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 {
		return nil
	}
	args, expanded := a.words(src, call.Args)
	if !expanded {
		return []input{{text: span(src, call)}}
	}
	if len(args) == 0 || args[0].Dynamic {
		return nil
	}
	rest := args[1:]
	switch programNames(args[0])[0] {
	case "echo":
		interpretEscapes := false
		for len(rest) > 0 && !rest[0].Dynamic && isEchoOption(rest[0].Value) {
			for _, ch := range rest[0].Value[1:] {
				switch ch {
				case 'e':
					interpretEscapes = true
				case 'E':
					interpretEscapes = false
				}
			}
			rest = rest[1:]
		}
		values := make([]string, len(rest))
		total := 0
		for i, arg := range rest {
			if arg.Dynamic {
				return []input{{text: span(src, call)}}
			}
			if i > 0 {
				total++
			}
			total += len(arg.Value)
			if total > maxOutput {
				return []input{{text: span(src, call)}}
			}
			values[i] = arg.Value
		}
		text := strings.Join(values, " ")
		if interpretEscapes {
			text = decodeEchoEscapes(text)
		}
		if len(text) > maxOutput {
			return []input{{text: span(src, call)}}
		}
		return []input{{text: text, parse: true}}
	case "printf":
		if len(rest) == 0 {
			return nil
		}
		for _, arg := range rest {
			if arg.Dynamic {
				return []input{{text: span(src, call)}}
			}
		}
		if rest[0].Value == "--" {
			rest = rest[1:]
			if len(rest) == 0 {
				return nil
			}
		} else if strings.HasPrefix(rest[0].Value, "-") {
			return []input{{text: span(src, call)}}
		}
		format := rest[0].Value
		fmtArgs := make([]string, len(rest)-1)
		for i, arg := range rest[1:] {
			fmtArgs[i] = arg.Value
		}
		text, ok := a.formatPrintf(format, fmtArgs)
		if !ok {
			return []input{{text: span(src, call)}}
		}
		return []input{{text: text, parse: true}}
	case "cat":
		if len(rest) == 0 {
			if hasInputRedirect(stmt) {
				return []input{{text: span(src, stmt)}}
			}
			return a.redirectInput(src, stmt)
		}
		return nil
	case "base64", "gbase64", "openssl":
		switch base64DecodeMode(args) {
		case base64Stdin:
			return a.decodeBase64Stmt(src, stmt, span(src, stmt), nil)
		case base64Dynamic:
			return []input{{text: span(src, call)}}
		}
		return nil
	default:
		return nil
	}
}

type base64Mode int

const (
	base64None base64Mode = iota
	base64Stdin
	base64Dynamic
)

func base64DecodeMode(args []Arg) base64Mode {
	if len(args) == 0 || args[0].Dynamic {
		return base64None
	}
	switch programNames(args[0])[0] {
	case "base64", "gbase64":
		decode, dynamicOrFile, optionsDone := false, false, false
		for i := 1; i < len(args); i++ {
			arg := args[i]
			if arg.Dynamic {
				dynamicOrFile = true
				continue
			}
			v := arg.Value
			if !optionsDone && len(v) > 1 && v[0] == '-' {
				if v == "--" {
					optionsDone = true
					continue
				}
				if strings.HasPrefix(v, "--") {
					opt, _, hasEq := strings.Cut(v, "=")
					switch opt {
					case "--decode":
						decode = true
					case "--ignore-garbage":
					case "--wrap", "--break":
						if !hasEq {
							i++
						}
					default:
						dynamicOrFile = true
						if !hasEq && (opt == "--input" || opt == "--output") {
							i++
						}
					}
					continue
				}
				for j := 1; j < len(v); j++ {
					switch v[j] {
					case 'd', 'D':
						decode = true
					case 'i':
						// macOS/BSD base64 treats -i as --input <file>, while GNU uses it
						// for --ignore-garbage. Fail closed whenever an argument follows -i
						// (attached like -id or next word like -i -d); trailing -di on BSD
						// fails immediately with exit 64 and on GNU decodes stdin.
						if j+1 < len(v) || i+1 < len(args) {
							dynamicOrFile = true
							j = len(v)
						}
					case 'w', 'b':
						if j+1 == len(v) {
							i++
						}
						j = len(v)
					case 'o':
						dynamicOrFile = true
						if j+1 == len(v) {
							i++
						}
						j = len(v)
					default:
						dynamicOrFile = true
						j = len(v)
					}
				}
				continue
			}
			if v != "-" {
				dynamicOrFile = true
			}
		}
		if dynamicOrFile {
			return base64Dynamic
		}
		if decode {
			return base64Stdin
		}
		return base64None
	case "openssl":
		if len(args) < 2 {
			return base64None
		}
		if args[1].Dynamic {
			return base64Dynamic
		}
		sub := args[1].Value
		if sub != "base64" && sub != "enc" {
			return base64None
		}
		hasBase64 := sub == "base64"
		decode, dynamicOrFile := false, false
		for i := 2; i < len(args); i++ {
			if args[i].Dynamic {
				dynamicOrFile = true
				continue
			}
			switch args[i].Value {
			case "-d", "-decode", "--decode":
				decode = true
			case "-base64", "-a":
				hasBase64 = true
			case "-A":
			case "-in", "-out":
				dynamicOrFile = true
				i++
			default:
				dynamicOrFile = true
			}
		}
		if !hasBase64 {
			return base64None
		}
		if dynamicOrFile {
			return base64Dynamic
		}
		if decode {
			return base64Stdin
		}
		return base64None
	default:
		return base64None
	}
}

func (a *analyzer) decodeBase64Stmt(src string, redirStmt *syntax.Stmt, fallback string, upstream []input) []input {
	if hasInputRedirect(redirStmt) {
		return []input{{text: fallback}}
	}
	if redir := a.redirectInput(src, redirStmt); len(redir) > 0 {
		return decodeBase64Inputs(redir, fallback)
	}
	return decodeBase64Inputs(upstream, fallback)
}

func decodeBase64Inputs(inputs []input, fallback string) []input {
	if len(inputs) == 0 {
		return []input{{text: fallback}}
	}
	decoded := make([]input, 0, len(inputs))
	for _, in := range inputs {
		if !in.parse {
			return []input{{text: fallback}}
		}
		text, ok := decodeBase64Payload(in.text)
		if !ok {
			return []input{{text: fallback}}
		}
		decoded = append(decoded, input{text: text, parse: true})
	}
	return decoded
}

func decodeBase64Payload(text string) (string, bool) {
	var cleaned strings.Builder
	cleaned.Grow(min(len(text), maxOutput*2))
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case ' ', '\t', '\r', '\n':
			continue
		default:
			cleaned.WriteByte(text[i])
			if base64.StdEncoding.DecodedLen(cleaned.Len()) > maxOutput+2 {
				return "", false
			}
		}
	}
	s := cleaned.String()
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil && !strings.ContainsRune(s, '=') && len(s)%4 != 1 {
		data, err = base64.RawStdEncoding.DecodeString(s)
	}
	if err != nil || len(data) > maxOutput || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", false
	}
	return string(data), true
}

func (a *analyzer) formatPrintf(format string, args []string) (string, bool) {
	if len(format) > maxOutput {
		return "", false
	}
	specs, ok := countSimplePrintfSpecs(format)
	if !ok {
		return "", false
	}
	var out strings.Builder
	remaining := args
	for pass := 0; pass < 256; pass++ {
		est := len(format)
		if specs > 0 {
			for i := 0; i < specs && i < len(remaining); i++ {
				est += max(len(remaining[i]), 24)
				if out.Len()+est > maxOutput*2 {
					return "", false
				}
			}
		}
		chunk, consumed, err := expand.Format(a.cfg, format, remaining)
		if err != nil || out.Len()+len(chunk) > maxOutput {
			return "", false
		}
		out.WriteString(chunk)
		if consumed <= 0 || consumed >= len(remaining) {
			return out.String(), true
		}
		remaining = remaining[consumed:]
	}
	return "", false
}

// countSimplePrintfSpecs rejects field widths/flags after '%' so a format like
// "%999999999s" cannot trigger huge allocations inside expand.Format, and
// returns the number of argument-consuming format specifiers.
func countSimplePrintfSpecs(format string) (int, bool) {
	specs := 0
	for i := 0; i < len(format); i++ {
		if format[i] == '\\' {
			i++
			continue
		}
		if format[i] != '%' {
			continue
		}
		if i+1 >= len(format) {
			return 0, false
		}
		switch format[i+1] {
		case '%':
			i++
		case 's', 'b', 'c', 'd', 'i', 'u', 'o', 'x':
			specs++
			i++
		default:
			return 0, false
		}
	}
	return specs, true
}

func decodeEchoEscapes(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			out.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'a':
			out.WriteByte('\a')
		case 'b':
			out.WriteByte('\b')
		case 'c':
			return out.String()
		case 'e', 'E':
			out.WriteByte('\x1b')
		case 'f':
			out.WriteByte('\f')
		case 'n':
			out.WriteByte('\n')
		case 'r':
			out.WriteByte('\r')
		case 't':
			out.WriteByte('\t')
		case 'v':
			out.WriteByte('\v')
		case '\\':
			out.WriteByte('\\')
		case '0':
			val, digits := byte(0), 0
			for digits < 3 && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '7' {
				i++
				val = val*8 + (s[i] - '0')
				digits++
			}
			out.WriteByte(val)
		case 'x', 'u', 'U':
			kind := s[i]
			limit := 2
			if kind == 'u' {
				limit = 4
			} else if kind == 'U' {
				limit = 8
			}
			var val rune
			digits := 0
			for digits < limit && i+1 < len(s) {
				d, ok := hexDigit(s[i+1])
				if !ok {
					break
				}
				i++
				val = val*16 + d
				digits++
			}
			if digits == 0 {
				out.WriteByte('\\')
				out.WriteByte(kind)
			} else if kind == 'x' {
				out.WriteByte(byte(val))
			} else {
				out.WriteRune(val)
			}
		default:
			out.WriteByte('\\')
			out.WriteByte(s[i])
		}
	}
	return out.String()
}

func hexDigit(b byte) (rune, bool) {
	switch {
	case b >= '0' && b <= '9':
		return rune(b - '0'), true
	case b >= 'a' && b <= 'f':
		return rune(b-'a') + 10, true
	case b >= 'A' && b <= 'F':
		return rune(b-'A') + 10, true
	default:
		return 0, false
	}
}

func isEchoOption(v string) bool {
	return len(v) > 1 && v[0] == '-' && strings.Trim(v[1:], "neE") == ""
}

func (a *analyzer) redirectInput(src string, stmt *syntax.Stmt) []input {
	var out []input
	for _, r := range stmt.Redirs {
		if r.N != nil && r.N.Value != "0" {
			continue
		}
		switch r.Op {
		case syntax.Hdoc, syntax.DashHdoc:
			if r.Hdoc == nil {
				continue
			}
			if !dynamic(r.Hdoc) {
				if text, err := expand.Literal(a.cfg, r.Hdoc); err == nil {
					out = append(out, input{text: text, parse: true})
					continue
				}
			}
			// Expansions in the body still run as written; drop the
			// delimiter line that ends the span.
			body := span(src, r.Hdoc)
			if i := strings.LastIndexByte(body, '\n'); i >= 0 {
				out = append(out, input{text: body[:i], parse: true})
			}
		case syntax.WordHdoc:
			if dynamic(r.Word) {
				out = append(out, input{text: span(src, r.Word)})
				continue
			}
			if text, err := expand.Literal(a.cfg, r.Word); err == nil {
				out = append(out, input{text: text, parse: true})
			}
		}
	}
	return out
}

func (a *analyzer) chargeArgBytes(n int) bool {
	if n < 0 {
		return false
	}
	a.argBytes += n
	return a.argBytes <= maxArgBytes
}

func (a *analyzer) words(src string, list []*syntax.Word) ([]Arg, bool) {
	var args []Arg
	for _, w := range list {
		raw := span(src, w)
		if dynamic(w) {
			if a.args >= maxArgs {
				return nil, false
			}
			a.args++
			assign := wordIsAssignment(w)
			var tail, glob string
			if !assign {
				tail, glob = a.literalTail(w)
			}
			if !a.chargeArgBytes(len(raw) + len(tail) + len(glob)) {
				return nil, false
			}
			args = append(args, Arg{Dynamic: true, raw: raw, tail: tail, glob: glob, assign: assign})
			continue
		}
		// Expand braces before removing quotes so each resulting argument keeps
		// its own glob pattern, including mixed quoted and unquoted characters.
		word := *w
		syntax.SplitBraces(&word)
		start := len(args)
		for field, err := range expand.BracesSeq(a.cfg, &word) {
			if a.args >= maxArgs {
				return nil, false
			}
			a.args++
			if err != nil {
				if !a.chargeArgBytes(len(raw)) {
					return nil, false
				}
				args = append(args[:start], Arg{Dynamic: true, raw: raw})
				break
			}
			// Bash elides unquoted empty brace elements such as `{,}`, but each
			// generated element still consumes expansion budget above.
			if unquotedEmpty(field) {
				continue
			}
			arg, ok, err := a.staticArg(field, raw)
			if err != nil {
				if !a.chargeArgBytes(len(raw)) {
					return nil, false
				}
				args = append(args[:start], Arg{Dynamic: true, raw: raw})
				break
			}
			if !ok {
				continue
			}
			if !a.chargeArgBytes(len(arg.Value) + len(arg.glob)) {
				return nil, false
			}
			args = append(args, arg)
		}
	}
	return args, true
}

func unquotedEmpty(w *syntax.Word) bool {
	for _, part := range w.Parts {
		lit, ok := part.(*syntax.Lit)
		if !ok || lit.Value != "" {
			return false
		}
	}
	return true
}

func (a *analyzer) staticArg(w *syntax.Word, raw string) (Arg, bool, error) {
	// expand.Fields unescapes unquoted POSIX backslashes (unlike expand.Literal)
	// and elides empty unquoted words without touching the filesystem when
	// ReadDir is unset.
	fields, err := expand.Fields(a.cfg, w)
	if err != nil {
		return Arg{}, false, err
	}
	if len(fields) == 0 {
		return Arg{}, false, nil
	}
	value := strings.Join(fields, " ")
	glob, err := expand.Pattern(a.cfg, w)
	if err != nil {
		return Arg{}, false, err
	}
	return Arg{Value: value, raw: raw, glob: glob}, true, nil
}

func dynamic(w *syntax.Word) bool {
	found := false
	syntax.Walk(w, func(node syntax.Node) bool {
		switch node.(type) {
		case *syntax.ParamExp, *syntax.CmdSubst, *syntax.ArithmExp, *syntax.ProcSubst:
			found = true
		}
		return !found
	})
	return found
}

// wordIsAssignment reports whether a dynamic word has a static leading
// NAME=... environment assignment prefix (e.g. PATH="$HOME/bin").
func wordIsAssignment(w *syntax.Word) bool {
	if w == nil || len(w.Parts) == 0 {
		return false
	}
	var prefix strings.Builder
	var collect func(parts []syntax.WordPart) bool
	collect = func(parts []syntax.WordPart) bool {
		for _, part := range parts {
			switch p := part.(type) {
			case *syntax.Lit:
				prefix.WriteString(p.Value)
				if strings.ContainsRune(p.Value, '=') {
					return true
				}
			case *syntax.SglQuoted:
				prefix.WriteString(p.Value)
				if strings.ContainsRune(p.Value, '=') {
					return true
				}
			case *syntax.DblQuoted:
				if collect(p.Parts) {
					return true
				}
			default:
				return false
			}
		}
		return false
	}
	if !collect(w.Parts) {
		return false
	}
	return isAssignment(prefix.String())
}

func (a *analyzer) literalTail(w *syntax.Word) (string, string) {
	parts := w.Parts
	if len(parts) == 0 {
		return "", ""
	}
	quoted, ok := parts[len(parts)-1].(*syntax.DblQuoted)
	if ok {
		parts = quoted.Parts
	}
	if len(parts) < 2 {
		return "", ""
	}
	lit, ok := parts[len(parts)-1].(*syntax.Lit)
	if !ok {
		return "", ""
	}
	i := strings.LastIndexAny(lit.Value, `/\`)
	if i < 0 || i == len(lit.Value)-1 {
		return "", ""
	}
	tail := *lit
	tail.Value = lit.Value[i+1:]
	word := &syntax.Word{Parts: []syntax.WordPart{&tail}}
	if quoted != nil {
		word.Parts = []syntax.WordPart{&syntax.DblQuoted{Parts: word.Parts}}
	}
	arg, ok, err := a.staticArg(word, "")
	if err != nil || !ok {
		return "", ""
	}
	return arg.Value, arg.glob
}

func span(src string, node syntax.Node) string {
	return src[node.Pos().Offset():node.End().Offset()]
}

// programNames normalizes a command word: basename, lower case (case-folding
// file systems run RM as rm) and no .exe. The raw spelling is kept as a second
// candidate because shell quoting removes Windows path backslashes.
func programNames(arg Arg) []string {
	value := arg.Value
	if arg.Dynamic {
		value = arg.tail
	}
	names := []string{normalize(value)}
	if raw := strings.Trim(arg.raw, `"'`); !arg.Dynamic && strings.ContainsRune(raw, '\\') {
		if name := normalize(raw); name != names[0] {
			names = append(names, name)
		}
	}
	return names
}

func normalize(name string) string {
	name = strings.ToLower(name)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	return strings.TrimSuffix(name, ".exe")
}
