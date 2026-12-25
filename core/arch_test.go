package core_test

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
	desktopModulePrefix = "github.com/zeroy1024/Burrow/desktop"
	mygoModule          = "github.com/egoist/mygo"
)

type archLayer int

const (
	layerL0Domain archLayer = iota
	layerDesign
	layerL1Infra
	layerL2Service
	layerL3App
	layerTestkit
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
	case layerTestkit:
		return "Testkit"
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
		"domain/extension":  layerL0Domain,
		"domain/remote":     layerL0Domain,
		"domain/asset":      layerL0Domain,
		"domain/errcode":    layerL0Domain,
		"domain/profile":    layerL0Domain,
		"domain/workspace":  layerL0Domain,
		"internal/contract": layerL0Domain,

		// Design: Go stdlib + Design only.
		"design/ansi":      layerDesign,
		"design/theme":     layerDesign,
		"design/termtheme": layerDesign,

		// L1Infra: L0Domain + L1Infra only.
		"internal/infra/guacamole":   layerL1Infra,
		"internal/infra/lion":        layerL1Infra,
		"internal/infra/rdp":         layerL1Infra,
		"internal/infra/desktoptls":  layerL1Infra,
		"internal/infra/vnc":         layerL1Infra,
		"internal/infra/jumpserver":  layerL1Infra,
		"internal/infra/koko":        layerL1Infra,
		"internal/infra/fileclient":  layerL1Infra,
		"internal/infra/hostinfo":    layerL1Infra,
		"internal/infra/localfs":     layerL1Infra,
		"internal/infra/netstats":    layerL1Infra,
		"internal/infra/tsnode":      layerL1Infra,
		"internal/infra/wgconfig":    layerL1Infra,
		"internal/infra/overlaynode": layerL1Infra,
		"internal/infra/mesh":        layerL1Infra,
		"internal/infra/migration":   layerL1Infra,
		"internal/infra/session":     layerL1Infra,
		"internal/infra/sshclient":   layerL1Infra,
		"internal/infra/store":       layerL1Infra,
		"internal/infra/vault":       layerL1Infra,
		"internal/infra/wggateway":   layerL1Infra,

		// L2Service: L0Domain + Design + L1Infra only (no cross-L2 edges).
		"internal/service/remotedesktop": layerL2Service,
		"internal/service/jumpserver":    layerL2Service,
		"internal/service/catalog":       layerL2Service,
		"internal/service/conn":          layerL2Service,
		"internal/service/monitor":       layerL2Service,
		"internal/service/transfer":      layerL2Service,

		// L3App: application coordinator and shared protocol-agnostic agent primitives.
		"app":            layerL3App,
		"app/agenttools": layerL3App,

		// Testkit: cross-module test helpers (never imported by production code).
		"testkit":            layerTestkit,
		"testkit/desktop":    layerTestkit,
		"testkit/jumpserver": layerTestkit,
	}

	allowedLayers := map[archLayer][]archLayer{
		layerL0Domain:  {layerL0Domain},
		layerDesign:    {layerDesign},
		layerL1Infra:   {layerL0Domain, layerL1Infra},
		layerL2Service: {layerL0Domain, layerDesign, layerL1Infra},
		layerL3App:     {layerL0Domain, layerDesign, layerL1Infra, layerL2Service, layerL3App},
		layerTestkit:   {layerL0Domain, layerDesign, layerL1Infra, layerL2Service, layerL3App, layerTestkit},
	}

	seen := make(map[string]bool, len(pkgLayers))
	unregistered := make(map[string]bool)
	fset := token.NewFileSet()

	visit := func(path string, d os.DirEntry, walkErr error) error {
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
				t.Errorf("unregistered core package %q (discovered via %s); register it in core/arch_test.go", pkgDir, path)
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

			if imp == desktopModulePrefix || strings.HasPrefix(imp, desktopModulePrefix+"/") {
				t.Errorf("%s imports forbidden desktop package %q; core must stay headless", path, imp)
				continue
			}
			if isMygoImport(imp) {
				t.Errorf("%s imports forbidden mygo package %q; core must stay headless", path, imp)
				continue
			}

			if strings.HasPrefix(imp, coreModulePrefix) {
				rel := strings.TrimPrefix(imp, coreModulePrefix)
				dstLayer, known := pkgLayers[rel]
				if !known {
					t.Errorf("%s imports unregistered core package %q", path, rel)
					continue
				}
				if !slices.Contains(allowedLayers[srcLayer], dstLayer) {
					t.Errorf("%s (%s) imports %q (%s); disallowed layer dependency", path, srcLayer, rel, dstLayer)
					continue
				}
				checkCorePackageSpecificImport(t, path, pkgDir, rel, dstLayer)
				continue
			}

			if strings.HasPrefix(imp, "github.com/modelcontextprotocol/go-sdk") || strings.HasPrefix(imp, "mvdan.cc/sh") {
				t.Errorf("%s imports forbidden desktop-only dependency %q; core must remain MCP-free", path, imp)
			}

			if srcLayer == layerL0Domain || srcLayer == layerDesign {
				if imp == "C" {
					t.Errorf("%s imports cgo pseudo-package %q; %s must remain stdlib-only", path, imp, srcLayer)
				} else {
					t.Errorf("%s imports third-party package %q; %s must remain stdlib-only", path, imp, srcLayer)
				}
			}
		}
		return nil
	}
	for _, root := range []string{"domain", "design", "internal", "app", "testkit"} {
		if err := filepath.WalkDir(root, visit); err != nil {
			t.Fatalf("walk %s packages: %v", root, err)
		}
	}

	for pkg := range pkgLayers {
		if !seen[pkg] {
			t.Errorf("registered package %q has no non-test .go files; remove stale entry from core/arch_test.go", pkg)
		}
	}
}

func checkCorePackageSpecificImport(t *testing.T, path, pkgDir, rel string, dstLayer archLayer) {
	t.Helper()
	switch pkgDir {
	case "internal/infra/store":
		if rel == "internal/infra/vault" {
			t.Errorf("%s imports forbidden package %q (store must not depend on vault)", path, rel)
		}
	case "app":
		if dstLayer == layerL3App {
			t.Errorf("%s depends on optional application module %q", path, rel)
		}
	case "app/agenttools":
		if rel == "internal/infra/vault" {
			t.Errorf("%s imports %q directly, use the catalog for credentials", path, rel)
		}
	}
}

func TestHeadlessCoreZeroMygo(t *testing.T) {
	goBin := goBinaryPath()
	cmd := exec.Command(goBin, "list", "-test", "-deps", "./...")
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
		if dep == desktopModulePrefix || strings.HasPrefix(dep, desktopModulePrefix+"/") {
			t.Errorf("headless core transitively depends on forbidden desktop package %q", dep)
		}
	}
}

func TestCoreZeroMCPDependencies(t *testing.T) {
	out, err := exec.Command(goBinaryPath(), "list", "-deps", "-test", "./...").CombinedOutput()
	if err != nil {
		t.Fatalf("go list core dependencies: %v\n%s", err, out)
	}
	for dep := range strings.SplitSeq(string(out), "\n") {
		dep = strings.TrimSpace(dep)
		if strings.HasPrefix(dep, "github.com/modelcontextprotocol/go-sdk") || strings.HasPrefix(dep, "mvdan.cc/sh") {
			t.Errorf("core depends on forbidden desktop-only package %q", dep)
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

func TestProtocolEngineEncapsulation(t *testing.T) {
	out, err := exec.Command(goBinaryPath(), "list", "-deps", "./domain/...", "./design/...").CombinedOutput()
	if err != nil {
		t.Fatalf("list domain/design dependencies: %v\n%s", err, out)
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
		for _, bad := range forbidden {
			if dep == bad || strings.HasPrefix(dep, bad) {
				t.Errorf("protocol engine leaked into domain/design: %s", dep)
			}
		}
	}
}
