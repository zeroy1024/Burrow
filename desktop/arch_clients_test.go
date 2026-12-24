package main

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
	"runtime/debug"
	"slices"
	"strings"
	"testing"
)

const (
	appPackage            = coreModulePrefix + "app"
	desktopInternalPrefix = desktopModulePrefix + "internal"
	desktopShellPackage   = desktopInternalPrefix + "/shell"
	desktopViewsPrefix    = desktopInternalPrefix + "/views/"
)

// Inspect resolved objects, including method values and expressions. Checking
// calls by spelling alone misses saved methods and confuses App.Store with atomic.Store.
func checkDesktopClientOperations(t *testing.T) {
	args := []string{"list", "-deps", "-export", "-json=Dir,GoFiles,ImportPath,Export"}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "-race" && setting.Value == "true" {
				args = append(args, "-race")
			}
		}
	}
	args = append(args, "./internal/...")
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
	var clients []pkg
	decoder := json.NewDecoder(bytes.NewReader(data))
	for decoder.More() {
		var p pkg
		if err := decoder.Decode(&p); err != nil {
			t.Fatal(err)
		}
		exports[p.ImportPath] = p.Export
		if strings.HasPrefix(p.ImportPath, desktopInternalPrefix+"/") {
			clients = append(clients, p)
		}
	}
	fset := token.NewFileSet()
	cfg := types.Config{Importer: importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(exports[path])
	})}
	check := func(path string, files []*ast.File) []string {
		t.Helper()
		info := types.Info{Uses: map[*ast.Ident]types.Object{}}
		if _, err := cfg.Check(path, fset, files, &info); err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			checkLayoutTokens(t, fset, &info, file)
		}
		var violations []string
		for id, obj := range info.Uses {
			if forbiddenClientUse(path, obj) {
				violations = append(violations, fset.Position(id.Pos()).String()+" "+obj.Pkg().Name()+"."+obj.Name())
			}
		}
		slices.Sort(violations)
		return violations
	}
	for _, client := range clients {
		var files []*ast.File
		for _, name := range client.GoFiles {
			file, err := parser.ParseFile(fset, filepath.Join(client.Dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, file)
		}
		for _, violation := range check(client.ImportPath, files) {
			t.Errorf("%s bypasses the client API", violation)
		}
	}

	probe := func(client, source string, want ...string) {
		t.Helper()
		file, err := parser.ParseFile(fset, "probe.go", source, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		got := check(client, []*ast.File{file})
		for _, name := range want {
			if !slices.ContainsFunc(got, func(v string) bool { return strings.HasSuffix(v, " "+name) }) {
				t.Errorf("%s missed %s: %v", client, name, got)
			}
		}
		if len(got) != len(want) {
			t.Errorf("%s unexpected boundary probe results: %v", client, got)
		}
	}
	probe(desktopViewsPrefix+"probe", `package probe
import (
	"net"
	"sync/atomic"
	core "github.com/zeroy1024/Burrow/core/app"
)
func bind(a *core.App, v *atomic.Int32) {
	open := a.Store
	_ = open()
	_ = a.Vault
	_ = (*core.App).Conn
	_ = a.SaveSetting
	_ = net.Dial
	v.Store(1)
	_ = a.CatalogSnapshot
	_ = net.JoinHostPort
}`, "app.Store", "app.Vault", "app.Conn", "app.SaveSetting", "net.Dial")
}

// Keep fixed layout and typography in the theme. Zero clears an edge, and expressions
// can account for measured text, borders, safe areas and drag positions.
func checkLayoutTokens(t *testing.T, fset *token.FileSet, info *types.Info, file *ast.File) {
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		name := sel.Sel.Name
		switch name {
		case "Gap", "Radius", "Size", "Width", "Height", "MinWidth", "MinHeight", "MaxWidth", "MaxHeight", "Basis", "FontSize", "FixedLineHeight":
		default:
			if !strings.HasPrefix(name, "Padding") && !strings.HasPrefix(name, "Margin") {
				return true
			}
		}
		fn, ok := info.Uses[sel.Sel].(*types.Func)
		if !ok || fn.Pkg() == nil || fn.Pkg().Path() != mygoModule+"/ui" {
			return true
		}
		for _, arg := range call.Args {
			arg = ast.Unparen(arg)
			if neg, ok := arg.(*ast.UnaryExpr); ok {
				arg = ast.Unparen(neg.X)
			}
			if lit, ok := arg.(*ast.BasicLit); ok && lit.Value != "0" {
				t.Errorf("%s: use a design token for %s instead of %s", fset.Position(arg.Pos()), name, lit.Value)
			}
		}
		return true
	})
}

// Check the result type so a renamed accessor cannot expose a service under a new name.
func backendHandle(t types.Type) bool {
	t = types.Unalias(t)
	if ptr, ok := t.(*types.Pointer); ok {
		t = types.Unalias(ptr.Elem())
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return false
	}
	path, name := named.Obj().Pkg().Path(), named.Obj().Name()
	switch path {
	case coreModulePrefix + "internal/infra/store":
		return name == "Store"
	case coreModulePrefix + "internal/infra/vault":
		return name == "Manager"
	case "database/sql":
		return name == "DB" || name == "Tx"
	}
	return strings.HasPrefix(path, coreModulePrefix+"internal/service/") && name == "Service"
}

func forbiddenClientUse(client string, obj types.Object) bool {
	if obj.Pkg() == nil {
		return false
	}
	name := obj.Name()
	switch obj.Pkg().Path() {
	case appPackage, appPackage + "/mcpadmin":
		if fn, ok := obj.(*types.Func); ok {
			for result := range fn.Signature().Results().Variables() {
				if backendHandle(result.Type()) {
					return true
				}
			}
		} else if backendHandle(obj.Type()) {
			return true
		}
		if obj.Pkg().Path() != appPackage {
			return false
		}
		switch name {
		case "Capabilities":
			_, method := obj.(*types.Func)
			return method || client != desktopShellPackage
		case "New":
			return client != desktopShellPackage
		case "PersistWriter",
			"NewPersistWriter", "Writer", "NewWriter", "ValidateDatabase", "AttachLifecycle", "DetachLifecycle",
			"SaveCatalogWithWorkspace", "SaveCatalogWithWorkspaceAsync", "SaveSetting", "SaveSettingAsync",
			"SaveTheme", "DeleteTheme", "DeleteThemeAsync", "SaveTransfersWithMCP", "RecordMCPTransferNode",
			"EncodeWorkspace", "DecodeWorkspace", "EncodeTransfers", "DecodeTransfers", "EncodeTransferCheckpoint",
			"ConnOptions", "MonitorOptions", "TransferOptions":
			return true
		}
	case appPackage + "/mcp":
		if field, ok := obj.(*types.Var); ok && field.IsField() {
			return false
		}
		if client != desktopShellPackage {
			return true
		}
		switch name {
		case "ServerFactory", "Options", "New", "ValidateMigration":
			return false
		}
		return true
	case "net":
		if client == desktopShellPackage || strings.HasPrefix(client, desktopViewsPrefix) {
			return name != "JoinHostPort" && name != "SplitHostPort"
		}
	}
	return false
}
