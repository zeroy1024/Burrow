package core_test

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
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
	layerL4MCP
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
	case layerL4MCP:
		return "L4MCP"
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
		"internal/infra/shellcmd":    layerL1Infra,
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

		// L3App: the optional MCP module composes App and the admin contract.
		"app":          layerL3App,
		"app/mcp":      layerL3App,
		"app/mcpadmin": layerL3App,

		// L4MCP: the HTTP and SDK adapter consumes the MCP application API.
		"mcp": layerL4MCP,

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
		layerL4MCP:     {layerL0Domain, layerL3App},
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
			if srcLayer == layerL4MCP {
				if strings.HasPrefix(imp, "net/") && imp != "net/url" && imp != "net/http" {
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

			const sdk = "github.com/modelcontextprotocol/go-sdk/"
			if strings.HasPrefix(imp, sdk) && srcLayer != layerL4MCP {
				t.Errorf("%s imports the MCP SDK outside the protocol adapter", path)
			}
			if srcLayer == layerL4MCP && !strings.HasPrefix(imp, sdk) {
				t.Errorf("%s imports %q, the adapter may only use the MCP SDK and application API", path, imp)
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
	for _, root := range []string{"domain", "design", "internal", "app", "mcp", "testkit"} {
		if err := filepath.WalkDir(root, visit); err != nil {
			t.Fatalf("walk %s packages: %v", root, err)
		}
	}

	t.Run("MCPClientOperations", checkMCPClientOperations)
	for pkg := range pkgLayers {
		if !seen[pkg] {
			t.Errorf("registered package %q has no non-test .go files; remove stale entry from core/arch_test.go", pkg)
		}
	}
}

func checkCorePackageSpecificImport(t *testing.T, path, pkgDir, rel string, dstLayer archLayer) {
	t.Helper()
	if rel == "app/mcp" && pkgDir != "mcp" {
		t.Errorf("%s imports the MCP implementation, use app/mcpadmin", path)
	}
	switch pkgDir {
	case "internal/infra/store":
		if rel == "internal/infra/vault" {
			t.Errorf("%s imports forbidden package %q (store must not depend on vault)", path, rel)
		}
	case "mcp":
		if rel != "app/mcp" && rel != "domain/errcode" {
			t.Errorf("%s imports %q outside the MCP application API", path, rel)
		}
	case "app", "app/mcpadmin":
		if dstLayer == layerL3App {
			t.Errorf("%s depends on optional application module %q", path, rel)
		}
	case "app/mcp":
		if rel == "internal/infra/vault" {
			t.Errorf("%s imports %q directly, use the catalog for credentials", path, rel)
		}
	}
}

func checkMCPClientOperations(t *testing.T) {
	const mcpPackage = coreModulePrefix + "mcp"
	args := []string{"list", "-deps", "-export", "-json=Dir,GoFiles,ImportPath,Export"}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "-race" && setting.Value == "true" {
				args = append(args, "-race")
			}
		}
	}
	args = append(args, "./mcp")
	cmd := exec.Command(goBinaryPath(), args...)
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	type pkg struct {
		Dir, ImportPath, Export string
		GoFiles                 []string
	}
	exports := map[string]string{}
	var target pkg
	decoder := json.NewDecoder(bytes.NewReader(data))
	for decoder.More() {
		var p pkg
		if err := decoder.Decode(&p); err != nil {
			t.Fatal(err)
		}
		exports[p.ImportPath] = p.Export
		if p.ImportPath == mcpPackage {
			target = p
		}
	}
	fset := token.NewFileSet()
	cfg := types.Config{Importer: importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(exports[path])
	})}
	forbidden := func(obj types.Object) bool {
		if obj.Pkg() == nil {
			return false
		}
		name := obj.Name()
		switch obj.Pkg().Path() {
		case coreModulePrefix + "app/mcp":
			if field, ok := obj.(*types.Var); ok && field.IsField() {
				return false
			}
			switch name {
			case "Protocol", "Caller", "Request", "Response", "Failure", "Server", "Config", "Arguments",
				"Version", "Begin", "Authenticate", "Release", "BeginAudit", "FinishAudit", "Batch", "Tools", "Call",
				"CanonicalLoopbackHost", "ErrorCode", "MaxAuditResponse", "MaxText", "MaxExecTimeout", "DefaultExecTimeout",
				"ErrAuthBusy", "ErrAuthLimited", "ErrRequestsBusy", "ErrUnauthorized", "ErrAuditEncoding":
				return false
			}
			return true
		case "net/http":
			if obj.Parent() == obj.Pkg().Scope() {
				switch name {
				case "Client", "DefaultClient", "Transport", "DefaultTransport", "Get", "Head", "Post", "PostForm":
					return true
				}
			}
		case "net":
			return name != "JoinHostPort" && name != "SplitHostPort" && name != "Listener"
		}
		return false
	}
	check := func(files []*ast.File) []string {
		t.Helper()
		info := types.Info{Uses: map[*ast.Ident]types.Object{}}
		if _, err := cfg.Check(mcpPackage, fset, files, &info); err != nil {
			t.Fatal(err)
		}
		var violations []string
		for id, obj := range info.Uses {
			if forbidden(obj) {
				violations = append(violations, fset.Position(id.Pos()).String()+" "+obj.Pkg().Name()+"."+obj.Name())
			}
		}
		slices.Sort(violations)
		return violations
	}
	var files []*ast.File
	for _, name := range target.GoFiles {
		file, err := parser.ParseFile(fset, filepath.Join(target.Dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	for _, violation := range check(files) {
		t.Errorf("%s bypasses the MCP client API", violation)
	}

	probe, err := parser.ParseFile(fset, "probe.go", `package probe
import (
	"net/http"
	m "github.com/zeroy1024/Burrow/core/app/mcp"
)
func bind(r *m.Request, h http.Header) {
	_ = m.New
	_ = m.NewService
	_ = http.Get
	_ = http.DefaultClient
	_ = r.Call
	_ = h.Get
}`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	got := check([]*ast.File{probe})
	want := []string{"mcp.New", "mcp.NewService", "http.Get", "http.DefaultClient"}
	for _, name := range want {
		if !slices.ContainsFunc(got, func(v string) bool { return strings.HasSuffix(v, " "+name) }) {
			t.Errorf("mcp probe missed %s: %v", name, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("mcp unexpected boundary probe results: %v", got)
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

func TestAppDoesNotDependOnMCPTransport(t *testing.T) {
	out, err := exec.Command(goBinaryPath(), "list", "-deps", "-test", "./app/...").CombinedOutput()
	if err != nil {
		t.Fatalf("go list app dependencies: %v\n%s", err, out)
	}
	for dep := range strings.SplitSeq(string(out), "\n") {
		dep = strings.TrimSpace(dep)
		if dep == coreModulePrefix+"mcp" || strings.HasPrefix(dep, "github.com/modelcontextprotocol/go-sdk/") {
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
