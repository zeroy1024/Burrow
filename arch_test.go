package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const modulePrefix = "github.com/zeroy1024/Burrow/"

func TestPackageLayerBoundaries(t *testing.T) {
	stdlibOnly := map[string]bool{
		"internal/theme":     true,
		"internal/termtheme": true,
	}
	forbidden := map[string][]string{
		"internal/uikit": {
			"internal/desktop",
			"internal/fileclient",
			"internal/hostinfo",
			"internal/localfs",
			"internal/mcpserver",
			"internal/migration",
			"internal/persistence",
			"internal/profile",
			"internal/session",
			"internal/shellcmd",
			"internal/sshclient",
			"internal/store",
			"internal/transfer",
			"internal/vault",
			"internal/wggateway",
			"internal/workspace",
		},
		"internal/store": {
			"internal/desktop",
			"internal/mcpserver",
			"internal/uikit",
			"internal/vault",
		},
		"internal/mcpserver": {
			"internal/desktop",
			"internal/terminalpane",
			"internal/uikit",
			"internal/vault",
		},
		"internal/terminalpane": {
			"internal/desktop",
			"internal/sshclient",
			"internal/store",
			"internal/vault",
		},
	}

	fset := token.NewFileSet()
	err := filepath.WalkDir("internal", func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		pkgDir := filepath.ToSlash(filepath.Dir(path))
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, spec := range file.Imports {
			imp, unquoteErr := strconv.Unquote(spec.Path.Value)
			if unquoteErr != nil {
				return unquoteErr
			}
			if stdlibOnly[pkgDir] {
				first, _, _ := strings.Cut(imp, "/")
				if strings.Contains(first, ".") {
					t.Errorf("%s imports non-stdlib package %q; %s must remain stdlib-only", path, imp, pkgDir)
				}
			}
			if denied, ok := forbidden[pkgDir]; ok && strings.HasPrefix(imp, modulePrefix) {
				rel := strings.TrimPrefix(imp, modulePrefix)
				if slices.Contains(denied, rel) {
					t.Errorf("%s imports forbidden package %q (layering violation for %s)", path, rel, pkgDir)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal packages: %v", err)
	}
}

func TestHostinfoAvoidsGOOSFilenameSuffixes(t *testing.T) {
	// Remote host collectors target the SSH server OS, not the local build OS.
	// Using Go GOOS suffixes (e.g. _linux.go) silently excludes collectors on other hosts.
	goosSuffixes := []string{
		"_aix.go", "_android.go", "_darwin.go", "_dragonfly.go", "_freebsd.go",
		"_hurd.go", "_illumos.go", "_ios.go", "_js.go", "_linux.go", "_netbsd.go",
		"_openbsd.go", "_plan9.go", "_solaris.go", "_wasip1.go", "_windows.go",
	}
	entries, err := os.ReadDir(filepath.Join("internal", "hostinfo"))
	if err != nil {
		t.Fatalf("read internal/hostinfo: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		for _, suffix := range goosSuffixes {
			if strings.HasSuffix(name, suffix) {
				t.Errorf("internal/hostinfo/%s uses GOOS build-constraint suffix %q; use *_host.go instead", name, suffix)
			}
		}
	}
}
