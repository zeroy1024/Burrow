package mcpserver

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/internal/infra/shellcmd"
	"github.com/zeroy1024/Burrow/internal/infra/store"
)

func ValidatePolicy(p store.MCPPolicy) error {
	if strings.TrimSpace(p.Name) == "" || len(p.Name) > 200 {
		return failErr("invalid_argument", errcode.New("messageEnterAValidPolicyNameUpToBytes"))
	}
	if !p.AllConnections && len(p.ConnectionIDs) == 0 {
		return failErr("invalid_argument", errcode.New("messageSelectApplicableConnectionsOrUseAllConnections"))
	}
	if len(p.ConnectionIDs) > 1000 {
		return failErr("invalid_argument", errcode.New("messageAPolicyCanApplyToAtMostConnections"))
	}
	if !p.AllKeys && len(p.KeyIDs) == 0 {
		return failErr("invalid_argument", errcode.New("messageSelectApplicableKeys"))
	}
	if p.Category == "ssh" {
		if len(p.CommandRules) == 0 || len(p.CommandRules) > 100 {
			return failErr("invalid_argument", errcode.New("messageTheNumberOfCommandRulesMustBeBetweenAnd"))
		}
		for _, r := range p.CommandRules {
			if r.Pattern == "" || len(r.Pattern) > 8192 {
				return failErr("invalid_argument", errcode.New("messageTheCommandRuleIsEmptyOrTooLong"))
			}
			if r.IgnoreCase && r.Mode != "command" {
				return failErr("invalid_argument", errcode.New("messageOnlyCommandMatchingSupportsCaseInsensitiveArguments"))
			}
			switch r.Mode {
			case "exact", "contains":
			case "command":
				if _, err := shellcmd.ParseRule(r.Pattern, r.IgnoreCase); err != nil {
					return failErr("invalid_argument", err)
				}
			case "regex":
				if _, err := compilePolicyRegex(r.Pattern); err != nil {
					return errcode.Wrap("messageInvalidRegularExpression2", err)
				}
			default:
				return failErr("invalid_argument", errcode.New("messageInvalidCommandMatchMode"))
			}
		}
		return nil
	}
	if p.Category != "files" || len(p.FileRules) == 0 || len(p.FileRules) > 100 {
		return failErr("invalid_argument", errcode.New("messageInvalidFilePolicyOrNumberOfRules"))
	}
	for _, r := range p.FileRules {
		if r.Side != "local" && r.Side != "remote" || r.Kind != "file" && r.Kind != "dir" || r.Path == "" || len(r.Path) > 4096 || strings.ContainsRune(r.Path, 0) {
			return failErr("invalid_argument", errcode.New("messageInvalidFilePathRule"))
		}
		if r.Side == "remote" && (!path.IsAbs(r.Path) || strings.ContainsRune(r.Path, '\\')) {
			return failErr("invalid_argument", errcode.New("messageRemoteRulesMustUseAbsolutePaths"))
		}
		if r.Side == "local" {
			if _, err := LocalPath(r.Path); err != nil {
				return err
			}
		}
		for action := range r.DeniedActions {
			if !slices.Contains([]string{"browse", "read", "create", "write", "rename", "move", "delete"}, action) {
				return failErr("invalid_argument", errcode.New("messageInvalidFileActionType"))
			}
		}
	}
	return nil
}

func applies(p store.MCPPolicy, keyID, connectionID, category string, aliases ...string) bool {
	connectionMatches := p.AllConnections || slices.Contains(p.ConnectionIDs, connectionID)
	for _, alias := range aliases {
		connectionMatches = connectionMatches || alias != "" && slices.Contains(p.ConnectionIDs, alias)
	}
	return p.Enabled && p.Category == category && connectionMatches && (p.AllKeys || slices.Contains(p.KeyIDs, keyID))
}

func (s *Service) loadPolicies(ctx context.Context) ([]store.MCPPolicy, error) {
	policies, err := s.Store.MCPPolicies(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, s.storageFault(err)
	}
	return policies, nil
}

func (s *Service) CheckCommand(ctx context.Context, keyID, connectionID, command string) error {
	_, err := s.checkCommand(ctx, keyID, connectionID, command, false)
	return err
}

func (s *Service) checkCommand(ctx context.Context, keyID, connectionID, command string, needAnalysis bool) (*shellcmd.Analysis, error) {
	policies, err := s.loadPolicies(ctx)
	if err != nil {
		return nil, err
	}
	var hits []store.MCPHit
	var matches []Match
	var reasons []errcode.Text
	var analysis *shellcmd.Analysis
	for _, p := range policies {
		if !applies(p, keyID, connectionID, "ssh") {
			continue
		}
		for i, r := range p.CommandRules {
			rule := r.Mode + ": " + r.Pattern
			if r.IgnoreCase {
				rule += errcode.Key("messageCaseInsensitiveArguments").String()
			}
			hit := store.MCPHit{PolicyID: p.ID, Name: p.Name, Version: p.Version,
				Category: p.Category, Rule: rule, Action: "exec"}
			reasonParts := []errcode.Text{errcode.FromError(errcode.Errorf("messagePolicyRule", p.Name, rule))}
			if r.Mode == "command" {
				matcher, err := s.cachedCommandRule(p, i, r)
				if err != nil {
					return nil, failErr("invalid_policy", errcode.New("messageTheSavedPolicyIsInvalidExecutionDenied"))
				}
				// One parse serves every command rule of every policy.
				if analysis == nil {
					result := shellcmd.Analyze(command)
					analysis = &result
				}
				ev, ok := matcher.Match(*analysis)
				if !ok {
					continue
				}
				match := Match{Text: ev.Text, Via: errcode.Concat(" ▸ ", ev.Via...).String(), Fallback: ev.Fallback.String()}
				if !ev.Fallback.Empty() {
					reasonParts = append(reasonParts, errcode.FromError(errcode.Errorf("messageConservativelyMatchedByKeyword", ev.Fallback, clip(ev.Text))))
				} else {
					reasonParts = append(reasonParts, errcode.FromError(errcode.Errorf("messageMatchedCommand", clip(ev.Text))))
					if match.Via != "" {
						reasonParts = append(reasonParts, errcode.NamedText("policyVia", "via", match.Via))
					}
					if ev.Count > 1 {
						reasonParts = append(reasonParts, errcode.NamedText("policyMatchCount", "count", ev.Count))
					}
				}
				hits, matches, reasons = append(hits, hit), append(matches, match), append(reasons, errcode.Concat("", reasonParts...))
				continue
			}
			start, end := -1, -1
			switch r.Mode {
			case "exact":
				if command == r.Pattern {
					start, end = 0, len(command)
				}
			case "contains":
				if start = strings.Index(command, r.Pattern); start >= 0 {
					end = start + len(r.Pattern)
				}
			case "regex":
				re, err := s.cachedRegexRule(p, i, r)
				if err != nil {
					return nil, failErr("invalid_policy", errcode.New("messageTheSavedPolicyIsInvalidExecutionDenied"))
				}
				if span := re.FindStringIndex(command); span != nil {
					start, end = span[0], span[1]
				}
			}
			if start < 0 {
				continue
			}
			match := Match{Text: command[start:end], Context: commandWord(command, start, end)}
			switch {
			case r.Mode == "exact":
				reasonParts = append(reasonParts, errcode.Key("messageExactlyMatchesTheFullCommand"))
			case match.Text == "":
				reasonParts = append(reasonParts, errcode.FromError(errcode.Errorf("messageMatchedEmptyTextAtByte", start)))
			case match.Context != match.Text:
				reasonParts = append(reasonParts, errcode.FromError(errcode.Errorf("messageMatchedIn", clip(match.Text), clip(match.Context))))
			default:
				reasonParts = append(reasonParts, errcode.FromError(errcode.Errorf("messageMatched", clip(match.Text))))
			}
			hits, matches, reasons = append(hits, hit), append(matches, match), append(reasons, errcode.Concat("", reasonParts...))
		}
	}
	if len(hits) > 0 {
		reasonText := errcode.Concat("", errcode.Key("messageCommandDeniedByInterceptionPolicy"), errcode.Concat("; ", reasons...))
		return analysis, &Failure{Code: "intercepted", Message: reasonText.String(), Text: reasonText, Hits: hits, Matches: matches}
	}
	if needAnalysis && analysis == nil {
		result := shellcmd.Analyze(command)
		analysis = &result
	}
	return analysis, nil
}

func (s *Service) cachedRule(policy store.MCPPolicy, idx int, r store.MCPCommandRule, load func() (compiledCommandRule, error), ready func(compiledCommandRule) bool) (compiledCommandRule, error) {
	if policy.ID != "" {
		s.policyMu.Lock()
		if entry, ok := s.policyCache[policy.ID]; ok && entry.version == policy.Version && idx < len(entry.rules) && len(entry.rules) == len(policy.CommandRules) {
			cr := entry.rules[idx]
			if ready(cr) && cr.mode == r.Mode && cr.pattern == r.Pattern && cr.ignoreCase == r.IgnoreCase {
				s.policyMu.Unlock()
				return cr, nil
			}
		}
		s.policyMu.Unlock()
	}
	compiled, err := load()
	if err != nil {
		return compiledCommandRule{}, err
	}
	compiled.mode, compiled.pattern, compiled.ignoreCase = r.Mode, r.Pattern, r.IgnoreCase
	if policy.ID != "" {
		s.policyMu.Lock()
		if s.policyCache == nil {
			s.policyCache = make(map[string]compiledPolicyEntry)
		}
		entry, ok := s.policyCache[policy.ID]
		if !ok || entry.version != policy.Version || len(entry.rules) != len(policy.CommandRules) {
			entry = compiledPolicyEntry{version: policy.Version, rules: make([]compiledCommandRule, len(policy.CommandRules))}
		}
		entry.rules[idx] = compiled
		s.policyCache[policy.ID] = entry
		s.policyMu.Unlock()
	}
	return compiled, nil
}

func (s *Service) cachedCommandRule(policy store.MCPPolicy, idx int, r store.MCPCommandRule) (shellcmd.Rule, error) {
	cr, err := s.cachedRule(policy, idx, r, func() (compiledCommandRule, error) {
		parsed, err := shellcmd.ParseRule(r.Pattern, r.IgnoreCase)
		return compiledCommandRule{cmdReady: true, cmdRule: parsed}, err
	}, func(cr compiledCommandRule) bool { return cr.cmdReady })
	return cr.cmdRule, err
}

func (s *Service) cachedRegexRule(policy store.MCPPolicy, idx int, r store.MCPCommandRule) (*regexp.Regexp, error) {
	cr, err := s.cachedRule(policy, idx, r, func() (compiledCommandRule, error) {
		re, err := compilePolicyRegex(r.Pattern)
		return compiledCommandRule{re: re}, err
	}, func(cr compiledCommandRule) bool { return cr.re != nil })
	return cr.re, err
}

const maxPolicyRegexComplexity = 16384

// compilePolicyRegex bounds bounded-repetition AST expansion before
// regexp.Compile runs Simplify(), preventing nested quantifiers such as
// ((a{100}){100}){300} from allocating tens of megabytes.
func compilePolicyRegex(pattern string) (*regexp.Regexp, error) {
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, err
	}
	if _, ok := regexExpansionCost(parsed, maxPolicyRegexComplexity); !ok {
		return nil, errors.New("regular expression repetition complexity exceeds limit")
	}
	return regexp.Compile(pattern)
}

func regexExpansionCost(re *syntax.Regexp, limit int) (int, bool) {
	if re == nil {
		return 0, true
	}
	switch re.Op {
	case syntax.OpRepeat:
		child := 1
		if len(re.Sub) > 0 {
			var ok bool
			child, ok = regexExpansionCost(re.Sub[0], limit)
			if !ok {
				return 0, false
			}
		}
		copies := re.Max
		if copies < 0 {
			copies = re.Min + 1
		}
		if copies < 1 {
			copies = 1
		}
		if child > limit/copies {
			return 0, false
		}
		cost := child * copies
		if cost > limit {
			return 0, false
		}
		return max(cost, 1), true
	case syntax.OpCharClass:
		cost := max(len(re.Rune)/2, 1)
		if cost > limit {
			return 0, false
		}
		return cost, true
	default:
		cost := 1
		if re.Op == syntax.OpLiteral && len(re.Rune) > 1 {
			cost = len(re.Rune)
		}
		if cost > limit {
			return 0, false
		}
		for _, sub := range re.Sub {
			subCost, ok := regexExpansionCost(sub, limit-cost)
			if !ok {
				return 0, false
			}
			cost += subCost
			if cost > limit {
				return 0, false
			}
		}
		return cost, true
	}
}

// commandWord widens a match to the surrounding whitespace-delimited word so
// the agent can see why, e.g., "rm" matched inside "format". A word longer
// than the clip limit is not useful context and is omitted.
func commandWord(command string, start, end int) string {
	from := strings.LastIndexAny(command[:start], " \t\r\n") + 1
	to := len(command)
	if i := strings.IndexAny(command[end:], " \t\r\n"); i >= 0 {
		to = end + i
	}
	if to-from > clipBytes {
		return ""
	}
	return command[from:to]
}

const clipBytes = 120

// clip shortens text echoed in messages without splitting a UTF-8 sequence.
func clip(text string) string {
	if len(text) <= clipBytes {
		return text
	}
	cut := clipBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

type remoteFileCaps struct {
	os             string
	caseSensitive  *bool
	canonicalPaths *bool
}

func remoteCaps(c Connection) remoteFileCaps {
	return remoteFileCaps{os: c.OS, caseSensitive: c.CaseSensitive, canonicalPaths: c.CanonicalPaths}
}

func (s *Service) CheckFile(ctx context.Context, keyID, connectionID, side, name, action string, client fileclient.Client, aliases ...string) error {
	return s.CheckFileForOS(ctx, keyID, connectionID, side, "", name, action, client, aliases...)
}

func (s *Service) CheckFileForOS(ctx context.Context, keyID, connectionID, side, remoteOS, name, action string, client fileclient.Client, aliases ...string) error {
	return s.checkFileWithClient(ctx, keyID, connectionID, side, remoteFileCaps{os: remoteOS}, name, action, client, false, aliases...)
}

func (s *Service) CheckFileForConnection(ctx context.Context, keyID string, c Connection, side, name, action string, client fileclient.Client, aliases ...string) error {
	if displayID := c.DisplayID(); displayID != "" && displayID != c.ID && !slices.Contains(aliases, displayID) {
		aliases = append(slices.Clone(aliases), displayID)
	}
	return s.checkFileWithClient(ctx, keyID, c.ID, side, remoteCaps(c), name, action, client, false, aliases...)
}

func (s *Service) checkFileWithClient(ctx context.Context, keyID, connectionID, side string, caps remoteFileCaps, name, action string, client fileclient.Client, allowLeafSymlink bool, aliases ...string) error {
	targetCanonical := canonicalLocal
	ruleCanonical := canonicalLocal
	if side == "remote" {
		targetCanonical = func(p string) (string, error) { return canonicalRemotePath(ctx, client, p, allowLeafSymlink) }
		ruleCanonical = func(p string) (string, error) { return canonicalRemotePath(ctx, client, p, false) }
	}
	return s.checkFile(ctx, keyID, connectionID, side, caps, name, action, targetCanonical, ruleCanonical, aliases...)
}

func (s *Service) checkFile(ctx context.Context, keyID, connectionID, side string, caps remoteFileCaps, name, action string, targetCanonical, ruleCanonical func(string) (string, error), aliases ...string) error {
	policies, err := s.loadPolicies(ctx)
	if err != nil {
		return err
	}
	var hits []store.MCPHit
	var matches []Match
	var reasons []errcode.Text
	foldRemote := false
	nfcRemote := false
	if side == "remote" {
		if caps.caseSensitive != nil {
			foldRemote = !*caps.caseSensitive
		} else {
			foldRemote = !strings.EqualFold(caps.os, "linux")
		}
		// Case-sensitive APFS/HFS+ on macOS still treats NFC and NFD paths identically.
		nfcRemote = foldRemote || strings.EqualFold(caps.os, "darwin")
	}
	for _, p := range policies {
		if !applies(p, keyID, connectionID, "files", aliases...) {
			continue
		}
		for _, r := range p.FileRules {
			if r.Side != side || !r.DeniedActions[action] {
				continue
			}
			if side == "remote" && caps.canonicalPaths != nil && !*caps.canonicalPaths {
				return failErr("path_unverifiable", errcode.New("messageUnableToVerifyTheActualLocationOfTheProtectedPath"))
			}
			target, err := targetCanonical(name)
			if err != nil {
				return failErr("path_unverifiable", errcode.New("messageUnableToVerifyTheActualLocationOfTheProtectedPath"))
			}
			protected, err := ruleCanonical(r.Path)
			if err != nil {
				return failErr("path_unverifiable", errcode.New("messageUnableToVerifyTheActualPathOfTheInterceptionRule"))
			}
			actual := target
			// Match conservatively on platforms where case and Unicode aliases
			// are common (including unprobed remote hosts). This only broadens
			// a denial, never a grant.
			if side == "local" && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") {
				target, protected = canonicalCaseless(target), canonicalCaseless(protected)
			} else if side == "remote" {
				target, protected = path.Clean(target), path.Clean(protected)
				if foldRemote {
					target, protected = canonicalCaseless(target), canonicalCaseless(protected)
				} else if nfcRemote {
					target, protected = norm.NFC.String(target), norm.NFC.String(protected)
				}
			}
			matched := target == protected
			if r.Kind == "dir" {
				if r.IncludeSubdirs {
					if side == "local" {
						matched = localWithin(protected, target)
					} else {
						matched = target == protected || strings.HasPrefix(target, strings.TrimSuffix(protected, "/")+"/")
					}
				} else {
					if side == "local" {
						matched = target == protected || filepath.Dir(target) == protected
					} else {
						matched = target == protected || (target != "/" && path.Dir(target) == protected)
					}
				}
			}
			if matched {
				hit := store.MCPHit{PolicyID: p.ID, Name: p.Name, Version: p.Version,
					Category: p.Category, Rule: side + ": " + r.Path, Action: action}
				// Report the canonical path: it may differ from the requested
				// name when a symlink or alias led into the protected location.
				hits, matches = append(hits, hit), append(matches, Match{Text: actual})
				reasons = append(reasons, errcode.FromError(errcode.Errorf("messagePolicyRuleBlocksActualPathIsProtected", p.Name, hit.Rule, action, actual)))
			}
		}
	}
	if len(hits) > 0 {
		reasonText := errcode.Concat("", errcode.Key("messageFileOperationDeniedByInterceptionPolicy"), errcode.Concat("; ", reasons...))
		return &Failure{Code: "intercepted", Message: reasonText.String(), Text: reasonText, Hits: hits, Matches: matches}
	}
	return nil
}

// canonicalCaseless implements Unicode UAX #15 / D145 canonical caseless
// normalization (NFC -> Fold -> NFC) so folded decompositions still match.
func canonicalCaseless(s string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(s)))
}

// Canonicalize the existing ancestor; a create target may not exist yet. A
// protocol unable to resolve directories cannot enforce an alias-aware rule.
func canonicalRemote(ctx context.Context, client fileclient.Client, name string) (string, error) {
	return canonicalRemotePath(ctx, client, name, false)
}

func canonicalRemotePath(ctx context.Context, client fileclient.Client, name string, allowLeafSymlink bool) (string, error) {
	resolver, ok := client.(fileclient.CanonicalDirectoryResolver)
	if !ok {
		return "", errors.New("protocol cannot resolve paths")
	}
	if strings.ContainsRune(name, '\\') {
		return "", errors.New("remote path cannot contain backslashes")
	}
	name = path.Clean(name)
	entry, statErr := client.Stat(ctx, name)
	if statErr == nil {
		if entry.Symlink && !allowLeafSymlink {
			return "", errors.New("symbolic links are not traversed")
		}
		if entry.Directory && !entry.Symlink {
			resolved, err := resolver.ResolveCanonicalDirectory(ctx, name)
			if err != nil {
				return "", err
			}
			if !path.IsAbs(resolved) || strings.ContainsRune(resolved, '\\') {
				return "", errors.New("invalid canonical path")
			}
			return resolved, nil
		}
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return "", statErr
	}
	parent, suffix := path.Dir(name), path.Base(name)
	if name == "/" {
		parent, suffix = "/", ""
	}
	for {
		resolved, err := resolver.ResolveCanonicalDirectory(ctx, parent)
		if err == nil {
			if !path.IsAbs(resolved) || strings.ContainsRune(resolved, '\\') {
				return "", errors.New("nonabsolute canonical path")
			}
			return path.Join(resolved, suffix), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || parent == "/" {
			return "", err
		}
		suffix, parent = path.Join(path.Base(parent), suffix), path.Dir(parent)
	}
}

func canonicalLocal(name string) (string, error) {
	name, err := LocalPath(name)
	if err != nil {
		return "", err
	}
	var suffix []string
	for {
		resolved, err := filepath.EvalSymlinks(name)
		if err == nil {
			slices.Reverse(suffix)
			return filepath.Join(append([]string{resolved}, suffix...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(name) == name {
			return "", err
		}
		suffix = append(suffix, filepath.Base(name))
		name = filepath.Dir(name)
	}
}

func localWithin(root, name string) bool {
	rel, err := filepath.Rel(root, name)
	return err == nil && filepath.IsLocal(rel)
}

// localRelToRoot finds the relative path from the authorized directory to name
// without traversing an external symlink into root. Matching by os.SameFile on
// non-symlink ancestors handles symlinked OS prefixes (/tmp -> /private/tmp,
// /var -> /private/var) and case-insensitive paths on macOS/Windows.
func localRelToRoot(dir, root string, rootInfo os.FileInfo, name string) (string, bool) {
	if rel, err := filepath.Rel(root, name); err == nil && filepath.IsLocal(rel) {
		return rel, true
	}
	if rel, err := filepath.Rel(dir, name); err == nil && filepath.IsLocal(rel) {
		return rel, true
	}
	var tail []string
	cur := name
	for {
		info, err := os.Lstat(cur)
		if err == nil && info.Mode()&os.ModeSymlink == 0 && os.SameFile(info, rootInfo) {
			slices.Reverse(tail)
			if len(tail) == 0 {
				return ".", true
			}
			return filepath.Join(tail...), true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func ensureNoLocalSymlinks(root, rel string) error {
	if rel == "" || rel == "." {
		return nil
	}
	cur := root
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return failErr("path_unverifiable", errcode.New("messageLocalTransferPathsCannotTraverseSymbolicLinks"))
		}
	}
	return nil
}

func AuthorizeLocal(key store.MCPKey, name string, download bool) (string, error) {
	name, err := LocalPath(name)
	if err != nil {
		return "", err
	}
	actual, err := canonicalLocal(name)
	if err != nil {
		return "", err
	}
	dirs := key.UploadDirs
	if download {
		dirs = key.DownloadDirs
	}
	var fallbackErr error
	for _, dir := range dirs {
		root, err := canonicalLocal(dir)
		if err != nil {
			if localWithin(dir, name) && fallbackErr == nil {
				fallbackErr = err
			}
			continue
		}
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			if (localWithin(dir, name) || localWithin(root, actual)) && fallbackErr == nil {
				if err != nil {
					fallbackErr = err
				} else {
					fallbackErr = failErr("path_unverifiable", errcode.New("messageTheLocalPathIsOutsideThisKeySAuthorizedDirectories"))
				}
			}
			continue
		}
		if !localWithin(root, actual) {
			continue
		}
		rel, ok := localRelToRoot(dir, root, info, name)
		if !ok {
			return "", failErr("path_unverifiable", errcode.New("messageLocalTransferPathsCannotTraverseSymbolicLinks"))
		}
		if err := ensureNoLocalSymlinks(root, rel); err != nil {
			return "", err
		}
		return actual, nil
	}
	if fallbackErr != nil {
		return "", fallbackErr
	}
	return "", failErr("permission_denied", errcode.New("messageTheLocalPathIsOutsideThisKeySAuthorizedDirectories"))
}
