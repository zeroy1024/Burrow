package desktop

import (
	"path/filepath"
	"testing"

	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/infra/store"
)

func TestMigrationValidatesApplicationPreferences(t *testing.T) {
	const sourceImport = "Migration Source Theme"
	const receiverImport = "Migration Receiver Theme"

	termtheme.Register(&termtheme.Scheme{Name: receiverImport})
	t.Cleanup(func() {
		if err := termtheme.Unregister(receiverImport); err != nil {
			t.Error(err)
		}
	})

	for _, tt := range []struct {
		name        string
		preferences string
		wantError   bool
	}{
		{"no preferences", "", false},
		{"legacy defaults", `{"version":1}`, false},
		{"imported theme available in source", `{"termMode":"fixed:Migration Source Theme","termFollowDark":"Migration Source Theme"}`, false},
		{"receiver-only theme", `{"termMode":"fixed:Migration Receiver Theme"}`, true},
		{"invalid preferences", `{"transferParallel":0}`, true},
		{"invalid version", `{"version":2}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			theme := store.Theme{
				Name: sourceImport, Filename: sourceImport + ".conf",
				Source: []byte("background = #123456\nforeground = #abcdef\n"),
			}
			if err := db.SaveTheme(ctx, theme); err != nil {
				t.Fatal(err)
			}
			if tt.preferences != "" {
				if err := db.SaveSetting(ctx, "preferences", []byte(tt.preferences)); err != nil {
					t.Fatal(err)
				}
			}
			err = (&app{ctx: ctx}).validateMigrationRecords(db)
			if (err != nil) != tt.wantError {
				t.Fatalf("validateMigrationRecords returned %v, want error: %v", err, tt.wantError)
			}
			if _, registered := termtheme.Lookup(sourceImport); registered {
				t.Fatal("migration preflight registered the incoming theme in the running application")
			}
		})
	}
}
