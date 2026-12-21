//go:build integration

package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zeroy1024/Burrow/core/internal/infra/migration"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
	svccatalog "github.com/zeroy1024/Burrow/core/internal/service/catalog"
)

func TestMigrationIntegrationStartupRollsBackUnopenableDatabase(t *testing.T) {
	ctx := t.Context()
	const version = "1.2.3"

	requireOK := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	create := func(directory, marker string) (*store.Store, *vault.Manager) {
		t.Helper()
		db, err := store.Open(ctx, filepath.Join(directory, "burrow.db"))
		requireOK(err)
		manager, err := vault.OpenWithKeyStore(ctx, db, directory, nil)
		requireOK(err)
		requireOK(manager.Initialize(ctx, nil, nil))
		requireOK(db.SaveSetting(ctx, "migration-fixture", []byte(marker)))
		return db, manager
	}

	source, target := t.TempDir(), t.TempDir()
	archive := filepath.Join(t.TempDir(), "migration-fixture")
	const fixturePhrase = "{{SECRET_w60NxHok}}"
	sourceDB, sourceVault := create(source, `"source"`)
	requireOK(migration.Export(ctx, sourceVault, migration.ExportOptions{
		Directory: source, Destination: archive, Version: version, Password: fixturePhrase,
	}))
	sourceVault.Close()
	requireOK(sourceDB.Close())

	targetDB, targetVault := create(target, `"target"`)
	targetVault.Close()
	requireOK(targetDB.Close())
	caps := Capabilities{
		DataDir:          target,
		AppVersion:       version,
		SupportedLocales: []string{"zh-Hans", "en"},
	}
	receiver := New(caps, DesktopProfile())
	t.Cleanup(func() { _ = receiver.Close() })
	requireOK(receiver.Boot(ctx))
	stage, err := migration.Extract(ctx, migration.ImportOptions{
		Directory: target, Source: archive, Version: version, Password: fixturePhrase,
	})
	requireOK(err)
	_, err = migration.Preflight(ctx, receiver.Store(), stage, func(db *store.Store) error {
		return ValidateDatabase(ctx, db, svccatalog.Options{SupportedLocales: []string{"zh-Hans", "en"}})
	})
	requireOK(err)

	// Corrupt only the validated staging file, as if it were damaged between
	// confirmation and restart. Startup must still open the receiving data.
	requireOK(os.WriteFile(filepath.Join(stage, "incoming", "burrow.db"), []byte("corrupt"), 0600))
	requireOK(receiver.StageMigration(ctx, stage))
	requireOK(receiver.PrepareQuit(ctx))

	core := New(caps, DesktopProfile())
	requireOK(core.Boot(ctx))
	defer func() {
		requireOK(core.Close())
	}()

	notice := core.StartupNotice()
	if core.Vault() == nil || !core.Vault().Unlocked() || notice == nil || notice.ID != "migration-rolled-back" {
		t.Fatalf("startup did not report recovery to original unlockable vault: notice=%+v", notice)
	}
	var marker []byte
	found, err := core.Store().ReadSetting(ctx, "migration-fixture", &marker)
	requireOK(err)
	if !found || string(marker) != `"target"` {
		t.Fatal("startup did not recover the original database")
	}
}
