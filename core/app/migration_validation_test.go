package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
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

	mcpCalled := 0
	a := New(Capabilities{
		ValidateMigrationMCP: func(_ context.Context, _ *store.Store) error {
			mcpCalled++
			return nil
		},
	}, DesktopProfile())
	t.Cleanup(func() { _ = a.Close() })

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
			t.Cleanup(func() { _ = db.Close() })
			record := store.Theme{
				Name: sourceImport, Filename: sourceImport + ".conf",
				Source: []byte("background = #123456\nforeground = #abcdef\n"),
			}
			if err := db.SaveTheme(ctx, record); err != nil {
				t.Fatal(err)
			}
			if tt.preferences != "" {
				if err := db.SaveSetting(ctx, "preferences", []byte(tt.preferences)); err != nil {
					t.Fatal(err)
				}
			}
			err = a.validateMigrationRecords(ctx, db)
			if (err != nil) != tt.wantError {
				t.Fatalf("ValidateMigrationRecords returned %v, want error: %v", err, tt.wantError)
			}
			if _, registered := termtheme.Lookup(sourceImport); registered {
				t.Fatal("migration preflight registered the incoming theme in the running application")
			}
		})
	}
	if mcpCalled != 3 {
		t.Fatalf("ValidateMigrationMCP called %d times, want 3 (once per valid DB)", mcpCalled)
	}
}
