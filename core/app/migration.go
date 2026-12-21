package app

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/migration"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
)

const MigrationExtension = migration.Extension

type MigrationVersionMismatch = migration.VersionMismatch

var (
	ErrMigrationVersion = migration.ErrVersion
	ErrMigrationInvalid = migration.ErrInvalid
	ErrMigrationDecrypt = migration.ErrDecrypt
)

func (a *App) Version() string            { return a.caps.AppVersion }
func (a *App) SupportedLocales() []string { return slices.Clone(a.caps.SupportedLocales) }

func (a *App) CheckMigrationVersion(path string) error {
	return migration.CheckVersion(path, a.Version())
}

func (a *App) ValidateMigrationPassword(password, repeat string) error {
	if !migration.ValidVersion(a.Version()) {
		return ErrMigrationVersion
	}
	if n := utf8.RuneCountInString(password); n < 12 || n > 128 {
		return errcode.New("migrationPasswordLength")
	}
	if password != repeat {
		return errcode.New("migrationPasswordsDiffer")
	}
	return nil
}

func (a *App) ExportMigration(ctx context.Context, path, password string) error {
	if err := a.ValidateMigrationPassword(password, password); err != nil {
		return err
	}
	suffix := "." + MigrationExtension
	if !strings.HasSuffix(strings.ToLower(path), suffix) {
		path += suffix
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return errcode.New("migrationChooseNewName")
		}
	}
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if err := a.checkBusinessReady(); err != nil {
		return err
	}
	if err := <-a.SaveDesktopStateAsync(ctx, nil); err != nil {
		return err
	}
	return a.writer.Submit(ctx, func(ctx context.Context) error {
		return migration.Export(ctx, a.Vault(), migration.ExportOptions{
			Directory: a.caps.DataDir, Destination: path, Version: a.Version(), Password: password,
		})
	})
}

func (a *App) validateMigrationRecords(ctx context.Context, db *store.Store) error {
	return ValidateDatabase(ctx, db, catalog.Options{SupportedLocales: a.caps.SupportedLocales}, a.caps.ValidateMigrationMCP)
}

// InspectMigration validates an isolated copy. Until StageMigration succeeds,
// the caller owns the stage and can discard it without affecting live data.
func (a *App) InspectMigration(ctx context.Context, path, password string) (string, bool, error) {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if err := a.checkBusinessReady(); err != nil {
		return "", false, err
	}
	stage, err := migration.Extract(ctx, migration.ImportOptions{
		Directory: a.caps.DataDir, Source: path, Version: a.Version(), Password: password,
	})
	if err != nil {
		return "", false, err
	}
	required, err := migration.Preflight(ctx, a.Store(), stage, func(db *store.Store) error {
		return a.validateMigrationRecords(ctx, db)
	})
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return "", false, errors.Join(err, migration.DiscardStaging(a.caps.DataDir, stage))
	}
	return stage, required, nil
}

func (a *App) VerifyMigrationPassword(ctx context.Context, stage, password string) error {
	if err := migration.ValidateStaging(a.caps.DataDir, stage); err != nil {
		return err
	}
	unlock := []byte(password)
	defer clear(unlock)
	return migration.VerifyPassword(ctx, stage, unlock)
}

func (a *App) DiscardMigrationDraft(stage string) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	if a.MigrationStage() == stage {
		return ErrMigrationInvalid
	}
	return migration.DiscardStaging(a.caps.DataDir, stage)
}
