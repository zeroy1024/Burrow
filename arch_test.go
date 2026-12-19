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
		"sdk/contract": layerL0Domain,
		"sdk":          layerL0Domain,
		"sdk/errcode":  layerL0Domain,
		"sdk/asset":    layerL0Domain,
		"sdk/wgconfig": layerL0Domain,
		"sdk/site":     layerL1Infra,
		"sdk/gateway":  layerL1Infra,
		"sdk/rpc":      layerL1Infra,
		"sdk/desktop":  layerL0Domain,
		// L0Domain: Go stdlib + L0Domain only.
		"internal/domain/plugin":    layerL0Domain,
		"internal/domain/remote":    layerL0Domain,
		"internal/domain/asset":     layerL0Domain,
		"internal/domain/errcode":   layerL0Domain,
		"internal/domain/profile":   layerL0Domain,
		"internal/domain/workspace": layerL0Domain,

		// Design: Go stdlib + Design only.
		"internal/design/ansi":      layerDesign,
		"internal/design/theme":     layerDesign,
		"internal/design/termtheme": layerDesign,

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
		"internal/infra/pluginrpc":   layerL1Infra,
		"internal/infra/tsnode":      layerL1Infra,
		"internal/infra/wgconfig":    layerL1Infra,
		"internal/infra/overlaynode": layerL1Infra,
		"internal/infra/mesh":        layerL1Infra,
		"internal/infra/migration":   layerL1Infra,
		"internal/infra/session":     layerL1Infra,
		"internal/infra/shellcmd":    layerL1Infra,
		"internal/infra/sshclient":   layerL1Infra,
		"internal/infra/store":       layerL1Infra,
		"internal/infra/vault":       layerL1Infra,
		"internal/infra/wggateway":   layerL1Infra,

		// L2Service: L0Domain + Design + L1Infra only (no cross-L2 edges).
		"internal/service/remotedesktop": layerL2Service,
		"internal/service/jumpserver":    layerL2Service,
		"internal/service/catalog":       layerL2Service,
		"internal/service/plugins":       layerL2Service,
		"internal/service/conn":          layerL2Service,
		"internal/service/monitor":       layerL2Service,
		"internal/service/transfer":      layerL2Service,

		// L3App: the optional MCP module composes App and the admin contract.
		"internal/app":          layerL3App,
		"internal/app/mcp":      layerL3App,
		"internal/app/mcpadmin": layerL3App,
		"internal/app/updater":  layerL3App,

		// L4MCP: the HTTP and SDK adapter consumes the MCP application API.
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
		layerL3App:     {layerL0Domain, layerDesign, layerL1Infra, layerL2Service, layerL3App},
		layerL4MCP:     {layerL0Domain, layerL3App},
		layerL4Desktop: {layerL0Domain, layerDesign, layerL3App, layerL4Desktop},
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
				t.Errorf("unregistered internal package %q (discovered via %s); register it in arch_test.go", pkgDir, path)
			}
			return nil
		}
		seen[pkgDir] = true

		client := srcLayer == layerL4MCP || pkgDir == "internal/desktop/shell" || strings.HasPrefix(pkgDir, "internal/desktop/views/")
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
				if strings.HasPrefix(imp, "net/") && imp != "net/url" && !(srcLayer == layerL4MCP && imp == "net/http") {
					t.Errorf("%s imports %q directly, keep network access in app or host adapters", path, imp)
				}
				switch imp {
				case "database/sql", "os", "os/exec", "os/user", "io/ioutil", "syscall", "unsafe", "crypto/tls":
					t.Errorf("%s imports %q directly, use app operations or a platform adapter", path, imp)
				}
			}
			first, _, _ := strings.Cut(imp, "/")
			if !(imp == "C" || strings.Contains(first, ".")) {
				continue // Go standard library.
			}

			if strings.HasPrefix(imp, modulePrefix) {
				rel := strings.TrimPrefix(imp, modulePrefix)
				if strings.HasPrefix(pkgDir, "sdk") && strings.HasPrefix(rel, "internal/") {
					t.Errorf("%s imports a host-private package %s", path, rel)
				}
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

			const sdk = "github.com/modelcontextprotocol/go-sdk/"
			if strings.HasPrefix(imp, sdk) && srcLayer != layerL4MCP {
				t.Errorf("%s imports the MCP SDK outside the protocol adapter", path)
			}
			if srcLayer == layerL4MCP && !strings.HasPrefix(imp, sdk) {
				t.Errorf("%s imports %q, the adapter may only use the MCP SDK and application API", path, imp)
			}

			if client && srcLayer == layerL4Desktop && !isMygoImport(imp) {
				t.Errorf("%s imports %q in a desktop client, use an app operation or host adapter", path, imp)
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
	}
	for _, root := range []string{"internal", "sdk"} {
		if err := filepath.WalkDir(root, visit); err != nil {
			t.Fatalf("walk %s packages: %v", root, err)
		}
	}

	t.Run("ClientOperations", checkClientOperations)
	for pkg := range pkgLayers {
		if !seen[pkg] {
			t.Errorf("registered package %q has no non-test .go files; remove stale entry from arch_test.go", pkg)
		}
	}
}

func checkPackageSpecificImport(t *testing.T, path, pkgDir, rel string, dstLayer archLayer) {
	t.Helper()
	if rel == "internal/app/mcp" && pkgDir != "internal/mcp" && pkgDir != "internal/desktop" && pkgDir != "internal/desktop/shell" {
		t.Errorf("%s imports the MCP implementation, use internal/app/mcpadmin", path)
	}
	switch pkgDir {
	case "internal/infra/store":
		if rel == "internal/infra/vault" {
			t.Errorf("%s imports forbidden package %q (store must not depend on vault)", path, rel)
		}
	case "internal/mcp":
		if rel != "internal/app/mcp" && rel != "internal/domain/errcode" {
			t.Errorf("%s imports %q outside the MCP application API", path, rel)
		}
	case "internal/app", "internal/app/mcpadmin":
		if dstLayer == layerL3App {
			t.Errorf("%s depends on optional application module %q", path, rel)
		}
	case "internal/app/updater":
		if dstLayer == layerL3App && rel != "internal/app" {
			t.Errorf("%s imports unrelated application module %q", path, rel)
		}
	case "internal/app/mcp":
		if rel == "internal/infra/vault" {
			t.Errorf("%s imports %q directly, use the catalog for credentials", path, rel)
		}
	case "internal/desktop":
		if rel != "internal/desktop/shell" && rel != "internal/app/mcp" {
			t.Errorf("%s imports %q outside shell startup and server injection", path, rel)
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
			strings.HasPrefix(rel, "internal/desktop/views/") {
			t.Errorf("%s imports forbidden package %q (layering violation for internal/desktop/host)", path, rel)
		}
	case "internal/desktop/vt":
		if rel == "internal/desktop" ||
			rel == "internal/desktop/shell" ||
			strings.HasPrefix(rel, "internal/desktop/views/") {
			t.Errorf("%s imports forbidden package %q (layering violation for internal/desktop/vt)", path, rel)
		}
	case "internal/desktop/shell":
		file := filepath.Base(path)
		if rel == "internal/app/mcp" && file != "shell.go" && file != "lifecycle.go" {
			t.Errorf("%s imports %q outside MCP initialization", path, rel)
		}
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
		}
	}
}

func TestHeadlessCoreZeroMygo(t *testing.T) {
	goBin := goBinaryPath()
	cmd := exec.Command(
		goBin, "list", "-test", "-deps",
		"./internal/domain/...",
		"./internal/design/...",
		"./internal/infra/...",
		"./internal/service/...",
		"./internal/app/...",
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

func TestAppDoesNotDependOnMCPTransport(t *testing.T) {
	out, err := exec.Command(goBinaryPath(), "list", "-deps", "-test", "./internal/app/...").CombinedOutput()
	if err != nil {
		t.Fatalf("go list app dependencies: %v\n%s", err, out)
	}
	for dep := range strings.SplitSeq(string(out), "\n") {
		dep = strings.TrimSpace(dep)
		if dep == modulePrefix+"internal/mcp" || strings.HasPrefix(dep, "github.com/modelcontextprotocol/go-sdk/") {
			t.Errorf("app depends on MCP transport %q", dep)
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

func allowsWireGuardPackage(id, dep string) bool {
	// Tailscale's Windows network monitor and DNS code use this IP Helper
	// API wrapper. The WireGuard engine remains exclusive to its worker.
	return id == "wireguard" || id == "tailscale" && dep == "golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
}

func TestWireGuardPackageBoundary(t *testing.T) {
	const prefix = "golang.zx2c4.com/wireguard/"
	const helper = prefix + "windows/tunnel/winipcfg"
	if !allowsWireGuardPackage("tailscale", helper) || !allowsWireGuardPackage("wireguard", prefix+"device") {
		t.Fatal("required network dependency rejected")
	}
	if allowsWireGuardPackage("tailscale", prefix+"device") || allowsWireGuardPackage("tailscale", prefix+"windows/tunnel") ||
		allowsWireGuardPackage("jumpserver", helper) || allowsWireGuardPackage(modulePrefix, helper) {
		t.Fatal("Windows helper exception leaked across package or provider boundaries")
	}
}

// The desktop can render saved metadata without linking protocol engines.
// A provider may import host contracts, never a sibling implementation.
func TestPluginDependencyBoundaries(t *testing.T) {
	out, err := exec.Command(goBinaryPath(), "list", "-f", `{{.ImportPath}} {{join .Deps " "}}`, ".", "./cmd/...").CombinedOutput()
	if err != nil {
		t.Fatalf("list plugin dependencies: %v\n%s", err, out)
	}
	allowed := map[string][]string{
		"infra/guacamole":    {"jumpserver"},
		"infra/mesh":         {"easytier", "zerotier"},
		"infra/tsnode":       {"tailscale"},
		"infra/wggateway":    {"wireguard"},
		"infra/rdp":          {"rdp"},
		"infra/vnc":          {"vnc"},
		"infra/lion":         {"jumpserver"},
		"infra/koko":         {"jumpserver"},
		"infra/jumpserver":   {"jumpserver"},
		"service/jumpserver": {"jumpserver"},
	}
	seen := map[string]bool{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Fields(line)
		if len(parts) < 2 {
			t.Fatalf("invalid dependency list: %.80s", line)
		}
		id := strings.TrimPrefix(parts[0], modulePrefix+"cmd/plugin-")
		seen[id] = true
		for _, dep := range parts[1:] {
			if strings.HasPrefix(parts[0], modulePrefix+"cmd/plugin-") && strings.HasPrefix(dep, modulePrefix+"internal/") && allowed[strings.TrimPrefix(dep, modulePrefix+"internal/")] == nil {
				t.Errorf("%s must build with its own engine and the public SDK, found %s", id, dep)
			}
			if owners := allowed[strings.TrimPrefix(dep, modulePrefix+"internal/")]; owners != nil && !slices.Contains(owners, id) {
				t.Errorf("%s links an external provider %s", parts[0], dep)
			}
			if id != "tailscale" && strings.HasPrefix(dep, "tailscale.com/") ||
				strings.HasPrefix(dep, "golang.zx2c4.com/wireguard/") && !allowsWireGuardPackage(id, dep) ||
				id != "wireguard" && id != "tailscale" && strings.HasPrefix(dep, "gvisor.dev/gvisor/") {
				t.Errorf("%s links an unrelated network stack %s", parts[0], dep)
			}
			if strings.HasPrefix(parts[0], modulePrefix+"cmd/plugin-") &&
				(isMygoImport(dep) || dep == modulePrefix+"internal/app" || dep == modulePrefix+"internal/infra/vault" || dep == modulePrefix+"internal/infra/store") {
				t.Errorf("%s imports host-private package %s", parts[0], dep)
			}
		}
	}
	for _, id := range []string{"wireguard", "easytier", "zerotier", "tailscale", "jumpserver", "rdp", "vnc"} {
		if !seen[id] {
			t.Errorf("missing independent provider executable for %s", id)
		}
	}
}
