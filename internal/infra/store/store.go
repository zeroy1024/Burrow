// Package store owns Burrow's local database. Callers pass immutable values;
// filesystem, keychain and network operations stay outside its transactions.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/infra/localfs"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

//go:embed mcp_schema.sql
var mcpSchema string

//go:embed mcp_payload_schema.sql
var mcpPayloadSchema string

//go:embed vault_schema.sql
var vaultSchema string

type Store struct {
	db                  *sql.DB
	lock                *os.File
	readOnly            bool
	transferCheckpoints bool
}

// ReadOnly reports whether the store was opened as an immutable snapshot without
// acquiring the database lock.
func (s *Store) ReadOnly() bool {
	return s.readOnly
}

type rowScanner interface{ Scan(...any) error }
type rowQuerier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) tx(ctx context.Context, readOnly bool, fn func(*sql.Tx) error) error {
	// Write transactions rely on _txlock=immediate from OpenPrepared so SQLite
	// acquires the write lock up front; readOnly stays BEGIN DEFERRED.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: readOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// readRows keeps rows already read if a later scan or iteration fails.
func readRows[T any](
	ctx context.Context, q rowQuerier, values *[]T, query string, scan func(rowScanner) (T, error), args ...any,
) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		value, err := scan(rows)
		if err != nil {
			rows.Close()
			return err
		}
		*values = append(*values, value)
	}
	return closeRows(rows)
}

const (
	applicationID = 0x42525731 // BRW1
	schemaVersion = 6
)

func Open(ctx context.Context, name string) (*Store, error) {
	return OpenPrepared(ctx, name, nil)
}

// OpenPrepared runs prepare with the database lock held, before opening SQLite.
func OpenPrepared(ctx context.Context, name string, prepare func() error) (*Store, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	name = abs
	if err := localfs.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return nil, err
	}
	// A second app instance has stale in-memory catalog/task state even when
	// SQLite serializes its SQL. Keep one owner per data directory, including
	// plain go run and dev bundles sharing the same directory.
	lock, err := localfs.OpenFile(name+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockDatabase(lock); err != nil {
		lock.Close()
		return nil, fmt.Errorf("lock Burrow database (another instance may be running): %w", err)
	}
	opened := false
	defer func() {
		if !opened {
			lock.Close()
		}
	}()
	if prepare != nil {
		if err := prepare(); err != nil {
			return nil, err
		}
	}
	file, err := localfs.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(localfs.Protect(file), file.Close()); err != nil {
		return nil, err
	}
	// URI escaping prevents a filename containing ? or # from becoming options.
	// _txlock=immediate upgrades non-ReadOnly transactions to BEGIN IMMEDIATE,
	// preventing SQLITE_BUSY_SNAPSHOT when a read-then-write tx upgrades locks.
	dsn := sqliteURI(name) +
		"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=busy_timeout(5000)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)
	s := &Store{db: db, lock: lock}
	var originalVersion, originalApplication int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&originalVersion); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&originalApplication); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	for _, upgrade := range []struct {
		ok        bool
		tag, desc string
	}{
		{originalVersion >= 1 && originalVersion <= 3 && originalApplication == applicationID, "before-vault", "vault"},
		{originalVersion == 4 && originalApplication == applicationID, "before-gateways", "gateway"},
	} {
		if upgrade.ok {
			backup := name + "." + upgrade.tag + "-" + time.Now().UTC().Format("20060102T150405.000000000") + ".bak"
			if err := s.Backup(ctx, backup); err != nil {
				return nil, errors.Join(fmt.Errorf("backup before %s upgrade: %w", upgrade.desc, err), db.Close())
			}
		}
	}
	if err := s.initialize(ctx); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	opened = true
	return s, nil
}

func sqliteURI(name string) string {
	path := filepath.ToSlash(name)
	// Windows UNC paths (//host/share/...) use an empty URI authority so SQLite
	// receives //host/share/... rather than treating host as a URI authority.
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func (s *Store) initialize(ctx context.Context) error {
	if err := s.tx(ctx, false, func(tx *sql.Tx) error {
		var version, application int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "PRAGMA application_id").Scan(&application); err != nil {
			return err
		}
		fresh := version == 0 && application == 0
		if fresh {
			var tables int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&tables); err != nil {
				return err
			}
			if tables != 0 {
				return errors.New("database is not an empty Burrow database")
			}
			if _, err := tx.ExecContext(ctx, schema); err != nil {
				return fmt.Errorf("create database schema: %w", err)
			}
			version = 1
		} else if version < 1 || version > schemaVersion || application != applicationID {
			return fmt.Errorf("unsupported Burrow database schema %d (application %x)", version, application)
		}
		if version == 1 {
			if _, err := tx.ExecContext(ctx, mcpSchema); err != nil {
				return fmt.Errorf("upgrade database schema to version 2: %w", err)
			}
			version = 2
		}
		if version == 2 {
			if _, err := tx.ExecContext(ctx, mcpPayloadSchema); err != nil {
				return fmt.Errorf("upgrade database schema to version 3: %w", err)
			}
			version = 3
		}
		if version == 3 {
			if _, err := tx.ExecContext(ctx, vaultSchema); err != nil {
				return fmt.Errorf("upgrade database schema to version 4: %w", err)
			}
			state := "pending_migration"
			if fresh {
				state = "pending_init"
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO vault_meta VALUES(1,?,?)", state, "{}"); err != nil {
				return err
			}
			version = 4
		}
		if version == 4 {
			if err := migrateGateways(ctx, tx); err != nil {
				return fmt.Errorf("upgrade database schema to version 5: %w", err)
			}
			version = 5
		}
		if version == 5 {
			if _, err := tx.ExecContext(ctx, `CREATE TABLE transfer_checkpoints (
 task_id INTEGER NOT NULL REFERENCES transfer_tasks(id) ON DELETE CASCADE,
 source TEXT NOT NULL, value TEXT NOT NULL CHECK(json_valid(value)),
 PRIMARY KEY(task_id, source)
) STRICT, WITHOUT ROWID;
 PRAGMA user_version=6;`); err != nil {
				return fmt.Errorf("upgrade database schema to version 6: %w", err)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	s.transferCheckpoints = true
	return nil
}

func (s *Store) Close() error {
	err := s.db.Close()
	if s.lock != nil {
		err = errors.Join(err, s.lock.Close())
	}
	return err
}

// Backup creates a consistent standalone database, including committed WAL
// contents. SQLite refuses to overwrite a nonempty destination.
func (s *Store) Backup(ctx context.Context, destination string) error {
	file, err := localfs.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(localfs.Protect(file), file.Close()); err != nil {
		_ = os.Remove(destination)
		return err
	}
	_, err = s.db.ExecContext(ctx, "VACUUM INTO ?", destination)
	if err != nil {
		_ = os.Remove(destination)
	}
	return err
}

func (s *Store) ReadSetting(ctx context.Context, key string, value *[]byte) (bool, error) {
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(value)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) SaveSetting(ctx context.Context, key string, value []byte) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, string(value))
	return err
}
