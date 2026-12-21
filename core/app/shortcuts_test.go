package app

import (
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
)

func TestDefaultShortcutSpecsPerPlatform(t *testing.T) {
	darwin := defaultShortcutSpecsForOS("darwin")
	if len(darwin) == 0 {
		t.Fatal("darwin shortcut specs must not be empty")
	}
	for _, goos := range []string{"darwin", "windows", "linux"} {
		specs := defaultShortcutSpecsForOS(goos)
		if len(specs) != len(darwin) {
			t.Fatalf("%s shortcut count = %d, want %d", goos, len(specs), len(darwin))
		}
		seen := map[string]string{}
		for i, spec := range specs {
			if spec.ID != darwin[i].ID {
				t.Fatalf("%s spec[%d].ID = %q, want %q", goos, i, spec.ID, darwin[i].ID)
			}
			if !catalog.ValidShortcutBinding(spec.DefaultBinding) {
				t.Fatalf("%s spec %q has invalid binding %q", goos, spec.ID, spec.DefaultBinding)
			}
			if prev, dup := seen[spec.DefaultBinding]; dup {
				t.Fatalf("%s duplicate binding %q on %q and %q", goos, spec.DefaultBinding, prev, spec.ID)
			}
			seen[spec.DefaultBinding] = spec.ID
			if goos != "darwin" {
				parts := strings.Split(spec.DefaultBinding, "+")
				if len(parts) == 2 && parts[0] == "Cmd" {
					t.Fatalf("%s spec %q uses bare Cmd binding %q which collides with terminal Ctrl chords", goos, spec.ID, spec.DefaultBinding)
				}
			}
		}
	}
}
