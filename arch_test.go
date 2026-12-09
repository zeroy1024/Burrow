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
	modulePrefix = "github.com/zeroy1024/Burrow/"
	mygoModule   = "github.com/egoist/mygo"
)

type archLayer int

const (
	layerL0Domain archLayer = iota
	layerDesign
	layerL1Infra
	layerL2Service
	layerL3App
	layerL4MCP
	layerL4Desktop
)

func (l archLayer) String() string {
	switch l {
	case layerL0Domain:
		return "L0Domain"
	case layerDesign:
		return "Design"
	case layerL1Infra:
		return "L1Infra"
	case layerL2Service:
		return "L2Service"
	case layerL3App:
		return "L3App"
	case layerL4MCP:
		return "L4MCP"
	case layerL4Desktop:
		return "L4Desktop"
	default:
		return "Unknown"
	}
}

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

func TestPackageLayerBoundaries(t *testing.T) {
	pkgLayers := map[string]archLayer{
		// L0Domain: Go stdlib + L0Domain only.
		"internal/domain/errcode":   layerL0Domain,
		"internal/domain/profile":   layerL0Domain,
		"internal/domain/workspace": layerL0Domain,

		// Design: Go stdlib + Design only.
		"internal/design/theme":     layerDesign,
		"internal/design/termtheme": layerDesign,

		// L1Infra: L0Domain + L1Infra only.
		"internal/infra/fileclient": layerL1Infra,
		"internal/infra/hostinfo":   layerL1Infra,
		"internal/infra/localfs":    layerL1Infra,
		"internal/infra/migration":  layerL1Infra,
		"internal/infra/session":    layerL1Infra,
		"internal/infra/shellcmd":   layerL1Infra,
		"internal/infra/sshclient":  layerL1Infra,
		"internal/infra/store":      layerL1Infra,
		"internal/infra/vault":      layerL1Infra,
		"internal/infra/wggateway":  layerL1Infra,

		// L2Service: L0Domain + Design + L1Infra only (no cross-L2 edges).
		"internal/service/catalog":  layerL2Service,
		"internal/service/conn":     layerL2Service,
		"internal/service/monitor":  layerL2Service,
		"internal/service/transfer": layerL2Service,

		// L3App: L0Domain + Design + L1Infra + L2Service.
		"internal/app": layerL3App,

		// L4MCP: L0Domain + Design + L1Infra + L2Service + L3App.
		"internal/mcp": layerL4MCP,

		// L4Desktop: desktop entry, host adapter, locales, UI kit, VT, views, and shell.
		"internal/desktop":                layerL4Desktop,
		"internal/desktop/host":           layerL4Desktop,
		"internal/desktop/locales":        layerL4Desktop,
		"internal/desktop/shell":          layerL4Desktop,
		"internal/desktop/uikit":          layerL4Desktop,
		"internal/desktop/vt":             layerL4Desktop,
		"internal/desktop/views/catalog":  layerL4Desktop,
		"internal/desktop/views/files":    layerL4Desktop,
		"internal/desktop/views/gateway":  layerL4Desktop,
		"internal/desktop/views/mcp":      layerL4Desktop,
		"internal/desktop/views/settings": layerL4Desktop,
		"internal/desktop/views/ssh":      layerL4Desktop,
	}

	allowedLayers := map[archLayer][]archLayer{
		layerL0Domain:  {layerL0Domain},
		layerDesign:    {layerDesign},
		layerL1Infra:   {layerL0Domain, layerL1Infra},
		layerL2Service: {layerL0Domain, layerDesign, layerL1Infra},
		layerL3App:     {layerL0Domain, layerDesign, layerL1Infra, layerL2Service},
		layerL4MCP:     {layerL0Domain, layerDesign, layerL1Infra, layerL2Service, layerL3App},
		layerL4Desktop: {layerL0Domain, layerDesign, layerL1Infra, layerL2Service, layerL3App, layerL4MCP, layerL4Desktop},
	}

	seen := make(map[string]bool, len(pkgLayers))
	unregistered := make(map[string]bool)
	fset := token.NewFileSet()

	err := filepath.WalkDir("internal", func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		pkgDir := filepath.ToSlash(filepath.Dir(path))
		srcLayer, ok := pkgLayers[pkgDir]
		if !ok {
			if !unregistered[pkgDir] {
				unregistered[pkgDir] = true
				t.Errorf("unregistered internal package %q (discovered via %s); register it in arch_test.go", pkgDir, path)
			}
			return nil
		}
		seen[pkgDir] = true

		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, spec := range file.Imports {
			imp, unquoteErr := strconv.Unquote(spec.Path.Value)
			if unquoteErr != nil {
				return unquoteErr
			}
			first, _, _ := strings.Cut(imp, "/")
			if !(imp == "C" || strings.Contains(first, ".")) {
				continue // Go standard library.
			}

			if strings.HasPrefix(imp, modulePrefix) {
				rel := strings.TrimPrefix(imp, modulePrefix)
				if rel == "assets" {
					if srcLayer != layerL4Desktop || pkgDir == "internal/desktop/locales" {
						t.Errorf("%s imports %q; assets is only allowed in L4Desktop UI/host packages", path, rel)
					}
					continue
				}
				dstLayer, known := pkgLayers[rel]
				if !known {
					t.Errorf("%s imports unregistered module package %q", path, rel)
					continue
				}
				if !slices.Contains(allowedLayers[srcLayer], dstLayer) {
					t.Errorf("%s (%s) imports %q (%s); disallowed layer dependency", path, srcLayer, rel, dstLayer)
					continue
				}
				checkPackageSpecificImport(t, path, pkgDir, rel, dstLayer)
				continue
			}

			// External third-party or cgo import.
			if srcLayer == layerL0Domain || srcLayer == layerDesign {
				if imp == "C" {
					t.Errorf("%s imports cgo pseudo-package %q; %s must remain stdlib-only", path, imp, srcLayer)
				} else {
					t.Errorf("%s imports third-party package %q; %s must remain stdlib-only", path, imp, srcLayer)
				}
				continue
			}
			if srcLayer != layerL4Desktop && isMygoImport(imp) {
				t.Errorf("%s imports forbidden mygo package %q; %s must stay headless", path, imp, srcLayer)
				continue
			}
			if strings.HasPrefix(pkgDir, "internal/desktop/views/") && isMygoImport(imp) {
				allowed := imp == mygoModule+"/ui" ||
					imp == mygoModule+"/i18n" ||
					(pkgDir == "internal/desktop/views/ssh" && imp == mygoModule+"/plugins/terminal")
				if !allowed {
					t.Errorf("%s imports disallowed mygo package %q; views may only import mygo/ui, mygo/i18n (and mygo/plugins/terminal in views/ssh)", path, imp)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal packages: %v", err)
	}

	for pkg := range pkgLayers {
		if !seen[pkg] {
			t.Errorf("registered package %q has no non-test .go files; remove stale entry from arch_test.go", pkg)
		}
	}
}

func checkPackageSpecificImport(t *testing.T, path, pkgDir, rel string, dstLayer archLayer) {
	t.Helper()
	switch pkgDir {
	case "internal/infra/store":
		if rel == "internal/infra/vault" {
			t.Errorf("%s imports forbidden package %q (store must not depend on vault)", path, rel)
		}
	case "internal/mcp":
		if rel == "internal/infra/vault" {
			t.Errorf("%s imports forbidden package %q (mcp must not depend directly on vault)", path, rel)
		}
	case "internal/desktop":
		if rel != "internal/desktop/shell" {
			t.Errorf("%s imports %q; thin internal/desktop entry may only import internal/desktop/shell", path, rel)
		}
	case "internal/desktop/locales":
		if dstLayer != layerL0Domain {
			t.Errorf("%s imports %q; internal/desktop/locales may only import L0Domain packages", path, rel)
		}
	case "internal/desktop/uikit":
		if dstLayer != layerDesign && rel != "internal/desktop/locales" {
			t.Errorf("%s imports forbidden package %q; uikit may only import Design, internal/desktop/locales, and assets", path, rel)
		}
	case "internal/desktop/host":
		if rel == "internal/desktop" ||
			rel == "internal/desktop/shell" ||
			rel == "internal/desktop/vt" ||
			rel == "internal/mcp" ||
			strings.HasPrefix(rel, "internal/desktop/views/") {
			t.Errorf("%s imports forbidden package %q (layering violation for internal/desktop/host)", path, rel)
		}
	case "internal/desktop/vt":
		if rel == "internal/desktop" ||
			rel == "internal/desktop/shell" ||
			strings.HasPrefix(rel, "internal/desktop/views/") ||
			rel == "internal/infra/sshclient" ||
			rel == "internal/infra/store" ||
			rel == "internal/infra/vault" ||
			rel == "internal/mcp" {
			t.Errorf("%s imports forbidden package %q (layering violation for internal/desktop/vt)", path, rel)
		}
	case "internal/desktop/shell":
		if rel == "internal/desktop" {
			t.Errorf("%s imports forbidden root entry package %q", path, rel)
		}
	default:
		if strings.HasPrefix(pkgDir, "internal/desktop/views/") {
			if rel == "internal/desktop" ||
				rel == "internal/desktop/shell" ||
				strings.HasPrefix(rel, "internal/desktop/views/") {
				t.Errorf("%s imports forbidden package %q (views must stay isolated from desktop root, shell, and sibling views)", path, rel)
			}
			if dstLayer == layerL1Infra && !slices.Contains(allowedViewInfra[pkgDir], rel) {
				t.Errorf("%s imports disallowed L1Infra package %q; route new infra operations through L2Service/L3App instead of expanding view->infra coupling", path, rel)
			}
		}
	}
}

// allowedViewInfra ratchets existing view->L1Infra imports so desktop views
// cannot accumulate new direct infrastructure dependencies.
var allowedViewInfra = map[string][]string{
	"internal/desktop/views/catalog":  {"internal/infra/hostinfo", "internal/infra/store"},
	"internal/desktop/views/files":    {"internal/infra/fileclient", "internal/infra/localfs"},
	"internal/desktop/views/gateway":  {"internal/infra/store", "internal/infra/wggateway"},
	"internal/desktop/views/mcp":      {"internal/infra/shellcmd", "internal/infra/store"},
	"internal/desktop/views/settings": {"internal/infra/migration", "internal/infra/store", "internal/infra/vault"},
	"internal/desktop/views/ssh":      {"internal/infra/hostinfo", "internal/infra/session"},
}

func TestHeadlessCoreZeroMygo(t *testing.T) {
	goBin := goBinaryPath()
	cmd := exec.Command(
		goBin, "list", "-test", "-deps",
		"./internal/domain/...",
		"./internal/design/...",
		"./internal/infra/...",
		"./internal/service/...",
		"./internal/app",
		"./internal/mcp",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s list -deps failed: %v\n%s", goBin, err, out)
	}
	for dep := range strings.SplitSeq(string(out), "\n") {
		dep = strings.TrimSpace(dep)
		if dep == "" {
			continue
		}
		if isMygoImport(dep) {
			t.Errorf("headless core transitively depends on forbidden mygo package %q", dep)
		}
		if dep == modulePrefix+"internal/desktop" || strings.HasPrefix(dep, modulePrefix+"internal/desktop/") {
			t.Errorf("headless core transitively depends on forbidden desktop package %q", dep)
		}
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
	entries, err := os.ReadDir(filepath.Join("internal", "infra", "hostinfo"))
	if err != nil {
		t.Fatalf("read internal/infra/hostinfo: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		for _, suffix := range goosSuffixes {
			if strings.HasSuffix(name, suffix) {
				t.Errorf("internal/infra/hostinfo/%s uses GOOS build-constraint suffix %q; use *_host.go instead", name, suffix)
			}
		}
	}
}
