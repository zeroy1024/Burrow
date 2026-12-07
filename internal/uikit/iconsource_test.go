package uikit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"strconv"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/theme"
)

func TestLucideIconsCompleteAndParseable(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "iconsource.go", nil, 0)
	if err != nil {
		t.Fatalf("parse iconsource.go: %v", err)
	}

	var names []IconName
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			ident, ok := vs.Type.(*ast.Ident)
			if !ok || ident.Name != "IconName" {
				continue
			}
			for _, value := range vs.Values {
				lit, ok := value.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("IconName constant must use string literal, got %T", value)
				}
				unquoted, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("unquote IconName %s: %v", lit.Value, err)
				}
				names = append(names, IconName(unquoted))
			}
		}
	}
	if len(names) == 0 {
		t.Fatal("no IconName constants found in iconsource.go")
	}

	usedFiles := make(map[string]bool, len(iconFiles))
	for _, name := range names {
		if name != IconMCP {
			fileName, ok := iconFiles[name]
			if !ok {
				t.Errorf("IconName %q is missing from iconFiles", name)
				continue
			}
			usedFiles[fileName+".svg"] = true
		}
		if svg := IconSVG(name); svg == nil {
			t.Errorf("IconSVG(%q) returned nil", name)
		}
	}

	entries, err := fs.ReadDir(lucideIcons, "icons/lucide")
	if err != nil {
		t.Fatalf("read embedded lucide icons: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".svg") {
			continue
		}
		if !usedFiles[entry.Name()] {
			t.Errorf("embedded Lucide icon icons/lucide/%s is not mapped in iconFiles", entry.Name())
		}
	}
}
