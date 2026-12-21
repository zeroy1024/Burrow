package main

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	coreModulePrefix    = "github.com/zeroy1024/Burrow/core/"
	desktopModulePrefix = "github.com/zeroy1024/Burrow/desktop/"
	mygoModule          = "github.com/egoist/mygo"
)

func isMygoImport(imp string) bool {
	return imp == mygoModule || strings.HasPrefix(imp, mygoModule+"/")
}

func goBinaryPath() string {
	name := "go"
	if runtime.GOOS == "windows" {
		name = "go.exe"
	}
	if goroot := runtime.GOROOT(); goroot != "" {
		candidate := filepath.Join(goroot, "bin", name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return name
}

func TestDesktopPackageBoundaries(t *testing.T) {
	knownPackages := map[string]bool{
		".":                       true,
		"assets":                  true,
		"internal/host":           true,
		"internal/locales":        true,
		"internal/shell":          true,
		"internal/uikit":          true,
		"internal/updater":        true,
		"internal/views/catalog":  true,
		"internal/views/files":    true,
		"internal/views/gateway":  true,
		"internal/views/mcp":      true,
		"internal/views/settings": true,
		"internal/views/ssh":      true,
		"internal/vt":             true,
		"test/terminal-pane":      true,
	}

	seen := make(map[string]bool, len(knownPackages))
	unregistered := make(map[string]bool)
	fset := token.NewFileSet()

	visit := func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path == "resources" || path == "licenses" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		pkgDir := filepath.ToSlash(filepath.Dir(path))
		if !knownPackages[pkgDir] {
			if !unregistered[pkgDir] {
				unregistered[pkgDir] = true
				t.Errorf("unregistered desktop package %q (discovered via %s); register it in desktop/arch_test.go", pkgDir, path)
			}
			return nil
		}
		seen[pkgDir] = true

		client := pkgDir == "internal/shell" || strings.HasPrefix(pkgDir, "internal/views/")
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, spec := range file.Imports {
			imp, unquoteErr := strconv.Unquote(spec.Path.Value)
			if unquoteErr != nil {
				return unquoteErr
			}
			if client {
				if strings.HasPrefix(imp, "net/") && imp != "net/url" {
					t.Errorf("%s imports %q directly, keep network access in core/app or host adapters", path, imp)
				}
				switch imp {
				case "database/sql", "os", "os/exec", "os/user", "io/ioutil", "syscall", "unsafe", "crypto/tls":
					t.Errorf("%s imports %q directly, use core/app operations or a platform adapter", path, imp)
				}
			}

			first, _, _ := strings.Cut(imp, "/")
			if !(imp == "C" || strings.Contains(first, ".")) {
				continue // Go standard library.
			}

			if strings.HasPrefix(imp, coreModulePrefix) {
				rel := strings.TrimPrefix(imp, coreModulePrefix)
				if (rel == "testkit" || strings.HasPrefix(rel, "testkit/")) && pkgDir != "test/terminal-pane" {
					t.Errorf("%s imports test-only package %q in production code", path, imp)
					continue
				}
				checkDesktopCoreImport(t, path, pkgDir, rel)
				continue
			}

			if strings.HasPrefix(imp, desktopModulePrefix) {
				rel := strings.TrimPrefix(imp, desktopModulePrefix)
				if !knownPackages[rel] {
					t.Errorf("%s imports unregistered desktop package %q", path, rel)
					continue
				}
				checkDesktopLocalImport(t, path, pkgDir, rel)
				continue
			}

			if pkgDir == "internal/updater" && isMygoImport(imp) {
				t.Errorf("%s imports forbidden mygo package %q; updater must stay headless", path, imp)
				continue
			}
			if client && !isMygoImport(imp) {
				t.Errorf("%s imports %q in a desktop client, use a core/app operation or host adapter", path, imp)
				continue
			}
			if strings.HasPrefix(pkgDir, "internal/views/") && isMygoImport(imp) {
				allowed := imp == mygoModule+"/ui" ||
					imp == mygoModule+"/i18n" ||
					(pkgDir == "internal/views/ssh" && imp == mygoModule+"/plugins/terminal")
				if !allowed {
					t.Errorf("%s imports disallowed mygo package %q; views may only import mygo/ui, mygo/i18n (and mygo/plugins/terminal in views/ssh)", path, imp)
				}
			}
		}
		return nil
	}

	if err := filepath.WalkDir(".", visit); err != nil {
		t.Fatalf("walk desktop packages: %v", err)
	}

	t.Run("ClientOperations", checkDesktopClientOperations)
	for pkg := range knownPackages {
		if !seen[pkg] {
			t.Errorf("registered package %q has no non-test .go files; remove stale entry from desktop/arch_test.go", pkg)
		}
	}
}

func checkDesktopCoreImport(t *testing.T, path, pkgDir, rel string) {
	t.Helper()
	if rel == "app/mcp" && pkgDir != "." && pkgDir != "internal/shell" {
		t.Errorf("%s imports the MCP implementation, use core/app/mcpadmin", path)
	}
	if rel == "mcp" && pkgDir != "." {
		t.Errorf("%s imports core/mcp outside desktop main entrypoint", path)
	}
	switch pkgDir {
	case ".":
		if rel != "app" && rel != "app/mcp" && rel != "mcp" {
			t.Errorf("%s imports %q outside desktop startup and MCP server injection", path, rel)
		}
	case "assets":
		t.Errorf("%s imports %q; assets must remain stdlib-only", path, rel)
	case "internal/locales":
		if !strings.HasPrefix(rel, "domain/") {
			t.Errorf("%s imports %q; desktop/internal/locales may only import core/domain packages", path, rel)
		}
	case "internal/uikit":
		if !strings.HasPrefix(rel, "design/") {
			t.Errorf("%s imports forbidden core package %q; uikit may only import core/design", path, rel)
		}
	case "internal/updater":
		if rel != "app" && rel != "domain/errcode" {
			t.Errorf("%s imports forbidden core package %q; updater may only import core/app and core/domain/errcode", path, rel)
		}
	case "internal/shell":
		file := filepath.Base(path)
		if rel == "app/mcp" && file != "shell.go" && file != "lifecycle.go" {
			t.Errorf("%s imports %q outside MCP initialization", path, rel)
		}
	}
}

func checkDesktopLocalImport(t *testing.T, path, pkgDir, rel string) {
	t.Helper()
	switch pkgDir {
	case ".":
		if rel != "internal/shell" {
			t.Errorf("%s imports %q outside shell startup", path, rel)
		}
	case "assets":
		t.Errorf("%s imports %q; assets must remain stdlib-only", path, rel)
	case "internal/locales":
		t.Errorf("%s imports %q; locales must not import other desktop packages", path, rel)
	case "internal/uikit":
		if rel != "internal/locales" && rel != "assets" {
			t.Errorf("%s imports forbidden package %q; uikit may only import locales and assets", path, rel)
		}
	case "internal/updater":
		t.Errorf("%s imports %q; updater must not depend on desktop UI packages", path, rel)
	case "internal/host":
		if rel == "internal/shell" || rel == "internal/vt" || strings.HasPrefix(rel, "internal/views/") {
			t.Errorf("%s imports forbidden package %q (layering violation for desktop/internal/host)", path, rel)
		}
	case "internal/vt":
		if rel == "internal/shell" || strings.HasPrefix(rel, "internal/views/") {
			t.Errorf("%s imports forbidden package %q (layering violation for desktop/internal/vt)", path, rel)
		}
	case "internal/shell":
		if rel == "." {
			t.Errorf("%s imports forbidden root entry package %q", path, rel)
		}
	default:
		if strings.HasPrefix(pkgDir, "internal/views/") {
			if rel == "." || rel == "internal/shell" || strings.HasPrefix(rel, "internal/views/") {
				t.Errorf("%s imports forbidden package %q (views must stay isolated from desktop root, shell, and sibling views)", path, rel)
			}
		}
	}
}

func TestUIBaseProtocolEngineEncapsulation(t *testing.T) {
	out, err := exec.Command(
		goBinaryPath(), "list", "-deps",
		"./internal/uikit/...",
		"./internal/locales/...",
		"./internal/vt/...",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("list ui-base dependencies: %v\n%s", err, out)
	}
	forbidden := []string{
		coreModulePrefix + "internal/infra/wggateway",
		coreModulePrefix + "internal/infra/mesh",
		coreModulePrefix + "internal/infra/tsnode",
		coreModulePrefix + "internal/infra/rdp",
		coreModulePrefix + "internal/infra/vnc",
		coreModulePrefix + "internal/service/jumpserver",
		"tailscale.com/",
		"golang.zx2c4.com/wireguard/",
		"gvisor.dev/gvisor/",
	}
	for dep := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		dep = strings.TrimSpace(dep)
		if dep == "" {
			continue
		}
		if slices.ContainsFunc(forbidden, func(bad string) bool {
			return dep == bad || strings.HasPrefix(dep, bad)
		}) {
			t.Errorf("protocol engine leaked into desktop ui-base: %s", dep)
		}
	}
}
