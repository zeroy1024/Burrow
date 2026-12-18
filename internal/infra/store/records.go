package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func hostIdentity(address string, remote net.Addr) (string, int, error) {
	if address == "" {
		if remote == nil {
			return "", 0, errors.New("missing SSH host address")
		}
		address = remote.String()
	}
	host, service, err := net.SplitHostPort(address)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.Atoi(service)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("invalid SSH port %q", service)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.Unmap().String()
	} else {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
	}
	if host == "" || strings.ContainsAny(host, "\x00\r\n") {
		return "", 0, errors.New("invalid SSH host")
	}
	return host, port, nil
}

func checkHostKey(ctx context.Context, tx *sql.Tx, host string, port int, key ssh.PublicKey) error {
	rows, err := tx.QueryContext(ctx, "SELECT host,public_key,revoked FROM host_keys WHERE (host=? AND port=?) OR (public_key=? AND revoked=1)", host, port, key.Marshal())
	if err != nil {
		return err
	}
	defer rows.Close()
	mismatch := &knownhosts.KeyError{}
	matched := false
	for rows.Next() {
		var name string
		var data []byte
		var revoked bool
		if err := rows.Scan(&name, &data, &revoked); err != nil {
			return err
		}
		stored, err := ssh.ParsePublicKey(data)
		if err != nil {
			return fmt.Errorf("invalid stored SSH host key: %w", err)
		}
		known := knownhosts.KnownKey{Key: stored, Filename: "Burrow SQLite", Line: 0}
		if revoked && bytes.Equal(data, key.Marshal()) {
			return &knownhosts.RevokedError{Revoked: known}
		}
		if !revoked {
			mismatch.Want = append(mismatch.Want, known)
			matched = matched || bytes.Equal(data, key.Marshal())
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if matched {
		return nil
	}
	return mismatch
}

func (s *Store) CheckHostKey(ctx context.Context, address string, remote net.Addr, key ssh.PublicKey) error {
	host, port, err := hostIdentity(address, remote)
	if err != nil {
		return err
	}
	return s.tx(ctx, true, func(tx *sql.Tx) error { return checkHostKey(ctx, tx, host, port, key) })
}

func (s *Store) TrustHostKey(ctx context.Context, address string, remote net.Addr, key ssh.PublicKey) error {
	host, port, err := hostIdentity(address, remote)
	if err != nil {
		return err
	}
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		err := checkHostKey(ctx, tx, host, port, key)
		if err == nil {
			return nil
		}
		var mismatch *knownhosts.KeyError
		if !errors.As(err, &mismatch) || len(mismatch.Want) > 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO host_keys(host,port,algorithm,public_key,created_at) VALUES(?,?,?,?,?)",
			host, port, key.Type(), key.Marshal(), time.Now().UTC().Format(time.RFC3339Nano))
		return err
	})
}

func (s *Store) RevokeHostKey(ctx context.Context, key ssh.PublicKey) error {
	_, err := s.db.ExecContext(ctx, "UPDATE host_keys SET revoked=1 WHERE public_key=?", key.Marshal())
	return err
}

// HostKeyAlgorithms returns trusted, non-revoked SSH host key algorithms for
// (host, port) in stable registration order.
func (s *Store) HostKeyAlgorithms(ctx context.Context, host string, port int) ([]string, error) {
	normHost, normPort, err := hostIdentity(net.JoinHostPort(strings.Trim(host, "[]"), strconv.Itoa(port)), nil)
	if err != nil {
		return nil, err
	}
	var algos []string
	err = s.tx(ctx, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			"SELECT algorithm FROM host_keys WHERE host=? AND port=? AND revoked=0 ORDER BY created_at ASC, algorithm ASC",
			normHost, normPort)
		if err != nil {
			return err
		}
		defer rows.Close()
		seen := make(map[string]bool)
		for rows.Next() {
			var algo string
			if err := rows.Scan(&algo); err != nil {
				return err
			}
			if algo != "" && !seen[algo] {
				seen[algo] = true
				algos = append(algos, algo)
			}
		}
		return rows.Err()
	})
	return algos, err
}

type Theme struct {
	Name, Filename string
	Source         []byte
}

func (s *Store) Themes(ctx context.Context) ([]Theme, error) {
	var themes []Theme
	err := readRows(ctx, s.db, &themes, "SELECT name,filename,source FROM themes ORDER BY name",
		func(r rowScanner) (Theme, error) { var t Theme; return t, r.Scan(&t.Name, &t.Filename, &t.Source) })
	return themes, err
}

func (s *Store) SaveTheme(ctx context.Context, t Theme) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		var existing []Theme
		if err := readRows(ctx, tx, &existing, "SELECT name,filename,source FROM themes WHERE name=? OR filename=?",
			func(r rowScanner) (Theme, error) {
				var old Theme
				return old, r.Scan(&old.Name, &old.Filename, &old.Source)
			},
			t.Name, t.Filename); err != nil {
			return err
		}
		for _, old := range existing {
			if old.Name != t.Name {
				return errcode.Errorf("messageAColorSchemeFileNamedAlreadyExists", t.Filename)
			}
			if old.Filename != t.Filename {
				return errcode.Errorf("messageColorSchemeNameIsAlreadyUsedByFile", t.Name, old.Filename)
			}
			if !bytes.Equal(old.Source, t.Source) {
				return errcode.Errorf("messageAColorSchemeFileNamedAlreadyExistsRenameItBeforeImporting", t.Filename)
			}
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO themes VALUES(?,?,?) ON CONFLICT(name) DO NOTHING", t.Name, t.Filename, t.Source)
		return err
	})
}

func (s *Store) DeleteTheme(ctx context.Context, name string) error {
	result, err := s.db.ExecContext(ctx, "DELETE FROM themes WHERE name=?", name)
	if err := mcpChanged(result, err); errors.Is(err, sql.ErrNoRows) {
		return errcode.New("messageTheColorSchemeDoesNotExist")
	} else {
		return err
	}
}

// OpenSnapshot reads a standalone database without initializing, migrating or
// opening a WAL. The caller must keep the file unchanged until Close.
func OpenSnapshot(ctx context.Context, name string) (*Store, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqliteURI(abs)+"?mode=ro&immutable=1&_pragma=trusted_schema(0)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var version, application int
	err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
	if err == nil {
		err = db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&application)
	}
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if (version < 5 || version > schemaVersion) || application != applicationID {
		return nil, errors.Join(fmt.Errorf("invalid Burrow snapshot schema %d (application %x)", version, application), db.Close())
	}
	return &Store{db: db, readOnly: true, transferCheckpoints: version >= 6, nestedGroups: version >= 7}, nil
}

func (s *Store) ValidateSnapshot(ctx context.Context, snapshot *Store) error {
	want, err := s.schemaObjects(ctx)
	if err != nil {
		return err
	}
	if !snapshot.transferCheckpoints {
		want = slices.DeleteFunc(want, func(object [4]string) bool {
			return object[0] == "table" && object[1] == "transfer_checkpoints"
		})
	}
	if !snapshot.nestedGroups {
		want = slices.DeleteFunc(want, func(o [4]string) bool { return o[0] == "index" && o[1] == "catalog_siblings" })
		start := strings.Index(schema, "CREATE TABLE catalog_groups (")
		legacy, _, _ := strings.Cut(schema[start:], ";")
		for i, o := range want {
			if o[0] == "table" && o[1] == "catalog_groups" {
				want[i][3] = legacy
			}
		}
	}
	got, err := snapshot.schemaObjects(ctx)
	if err != nil {
		return err
	}
	if !slices.Equal(want, got) {
		return errors.New("Burrow snapshot schema does not match the current database")
	}
	var integrity string
	if err := snapshot.db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("Burrow snapshot failed the SQLite integrity check")
	}
	rows, err := snapshot.db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return errors.New("Burrow snapshot contains invalid foreign keys")
	}
	return rows.Err()
}

func (s *Store) schemaObjects(ctx context.Context) ([][4]string, error) {
	objects := [][4]string{}
	err := readRows(ctx, s.db, &objects,
		`SELECT type, name, tbl_name, sql FROM sqlite_schema WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%' ORDER BY type, name`,
		func(r rowScanner) ([4]string, error) {
			var o [4]string
			return o, r.Scan(&o[0], &o[1], &o[2], &o[3])
		})
	return objects, err
}

type VaultHeader struct {
	Version                 int
	ID, Mode, LocalKeyID    string
	KeyStorage              string
	Epoch                   int64
	Salt, Nonce, WrappedKey []byte
	Memory, Iterations      uint32
	Parallelism             uint8
}

type VaultItem struct {
	ID, Kind, Revision string
	Epoch              int64
	Nonce, Ciphertext  []byte
}

type VaultChanges struct {
	Epoch  int64
	Put    []VaultItem
	Delete []string
}

type VaultSnapshot struct {
	State  string
	Header VaultHeader
	Items  []VaultItem
}

// ErrVaultConflict reports that vault metadata or encrypted items changed
// between reading a snapshot and committing an update.
var ErrVaultConflict = errors.New("vault changed before commit")

func scanVaultItem(r rowScanner) (VaultItem, error) {
	var item VaultItem
	return item, r.Scan(&item.ID, &item.Kind, &item.Revision, &item.Epoch, &item.Nonce, &item.Ciphertext)
}

func vaultHeadersEqual(a, b VaultHeader) bool {
	return a.Version == b.Version &&
		a.ID == b.ID &&
		a.Mode == b.Mode &&
		a.LocalKeyID == b.LocalKeyID &&
		a.KeyStorage == b.KeyStorage &&
		a.Epoch == b.Epoch &&
		a.Memory == b.Memory &&
		a.Iterations == b.Iterations &&
		a.Parallelism == b.Parallelism &&
		bytes.Equal(a.Salt, b.Salt) &&
		bytes.Equal(a.Nonce, b.Nonce) &&
		bytes.Equal(a.WrappedKey, b.WrappedKey)
}

func vaultItemsEqual(existing, expected []VaultItem) bool {
	if len(existing) != len(expected) {
		return false
	}
	byID := make(map[string]VaultItem, len(existing))
	for _, item := range existing {
		byID[item.ID] = item
	}
	for _, want := range expected {
		got, ok := byID[want.ID]
		if !ok || got.Kind != want.Kind || got.Revision != want.Revision || got.Epoch != want.Epoch ||
			!bytes.Equal(got.Nonce, want.Nonce) || !bytes.Equal(got.Ciphertext, want.Ciphertext) {
			return false
		}
		delete(byID, want.ID)
	}
	return len(byID) == 0
}

func (s *Store) ReadVault(ctx context.Context) (VaultSnapshot, error) {
	var result VaultSnapshot
	err := s.tx(ctx, true, func(tx *sql.Tx) error {
		var data string
		if err := tx.QueryRowContext(ctx, "SELECT state,value FROM vault_meta WHERE id=1").Scan(&result.State, &data); err != nil {
			return fmt.Errorf("read vault header: %w", err)
		}
		if err := json.Unmarshal([]byte(data), &result.Header); err != nil {
			return err
		}
		return readRows(ctx, tx, &result.Items, "SELECT secret_id,kind,revision,crypto_epoch,nonce,ciphertext FROM vault_items ORDER BY secret_id", scanVaultItem)
	})
	return result, err
}

func (s *Store) ReadVaultItem(ctx context.Context, id string) (VaultItem, error) {
	var item VaultItem
	err := s.db.QueryRowContext(ctx,
		"SELECT secret_id,kind,revision,crypto_epoch,nonce,ciphertext FROM vault_items WHERE secret_id=?",
		id).Scan(&item.ID, &item.Kind, &item.Revision, &item.Epoch, &item.Nonce, &item.Ciphertext)
	return item, err
}

// UpdateVaultItem replaces the ciphertext only if the owner and vault generation still match.
func (s *Store) UpdateVaultItem(ctx context.Context, item VaultItem) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		if err := checkVaultEpoch(ctx, tx, item.Epoch); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, "UPDATE vault_items SET nonce=?,ciphertext=? WHERE secret_id=? AND kind=? AND revision=? AND crypto_epoch=?", item.Nonce, item.Ciphertext, item.ID, item.Kind, item.Revision, item.Epoch)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrVaultConflict
		}
		return nil
	})
}

func checkVaultEpoch(ctx context.Context, tx *sql.Tx, epoch int64) error {
	var state, data string
	if err := tx.QueryRowContext(ctx, "SELECT state,value FROM vault_meta WHERE id=1").Scan(&state, &data); err != nil {
		return err
	}
	var header VaultHeader
	if err := json.Unmarshal([]byte(data), &header); err != nil {
		return err
	}
	if state != "ready" || header.Epoch != epoch {
		return ErrVaultConflict
	}
	return nil
}

// SaveVaultChanges updates standalone secrets without rewriting the catalog.
func (s *Store) SaveVaultChanges(ctx context.Context, changes *VaultChanges) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error { return saveVaultChanges(ctx, tx, changes) })
}

func saveVaultChanges(ctx context.Context, tx *sql.Tx, changes *VaultChanges) error {
	if changes == nil {
		return nil
	}
	if err := checkVaultEpoch(ctx, tx, changes.Epoch); err != nil {
		return err
	}
	for _, item := range changes.Put {
		if item.Epoch != changes.Epoch {
			return errors.New("invalid vault item epoch")
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO vault_items VALUES(?,?,?,?,?,?) ON CONFLICT(secret_id) DO UPDATE SET kind=excluded.kind,revision=excluded.revision,crypto_epoch=excluded.crypto_epoch,nonce=excluded.nonce,ciphertext=excluded.ciphertext",
			item.ID, item.Kind, item.Revision, item.Epoch, item.Nonce, item.Ciphertext); err != nil {
			return err
		}
	}
	for _, id := range changes.Delete {
		if _, err := tx.ExecContext(ctx, "DELETE FROM vault_items WHERE secret_id=?", id); err != nil {
			return err
		}
	}
	return nil
}

// ReplaceVault commits a complete new key generation. Migration updates private
// key references in this same transaction, after all external reads succeeded.
// Both the vault header and the full vault_items set must match previous so a
// concurrent same-epoch write between ReadVault and ReplaceVault cannot be lost.
func (s *Store) ReplaceVault(ctx context.Context, previous VaultSnapshot, next VaultSnapshot, keys map[string]string) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		var state, data string
		if err := tx.QueryRowContext(ctx, "SELECT state,value FROM vault_meta WHERE id=1").Scan(&state, &data); err != nil {
			return err
		}
		var current VaultHeader
		if err := json.Unmarshal([]byte(data), &current); err != nil {
			return err
		}
		if state != previous.State || !vaultHeadersEqual(current, previous.Header) {
			return ErrVaultConflict
		}
		var existing []VaultItem
		if err := readRows(ctx, tx, &existing, "SELECT secret_id,kind,revision,crypto_epoch,nonce,ciphertext FROM vault_items ORDER BY secret_id", scanVaultItem); err != nil {
			return err
		}
		if !vaultItemsEqual(existing, previous.Items) {
			return ErrVaultConflict
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM vault_items"); err != nil {
			return err
		}
		for _, item := range next.Items {
			if item.Epoch != next.Header.Epoch {
				return errors.New("invalid replacement epoch")
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO vault_items VALUES(?,?,?,?,?,?)",
				item.ID, item.Kind, item.Revision, item.Epoch, item.Nonce, item.Ciphertext); err != nil {
				return err
			}
		}
		for id, secretID := range keys {
			result, err := tx.ExecContext(ctx, "UPDATE managed_keys SET secret_id=? WHERE id=?", secretID, id)
			if err := mcpChanged(result, err); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return errors.New("migration private key reference disappeared")
				}
				return err
			}
		}
		encoded, err := json.Marshal(next.Header)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE vault_meta SET state='ready',value=? WHERE id=1", string(encoded))
		return err
	})
}

func (s *Store) LegacyCredentialProfiles(ctx context.Context) ([][]byte, error) {
	values := [][]byte{}
	err := readRows(ctx, s.db, &values, "SELECT value FROM profiles UNION SELECT value FROM endpoints",
		func(r rowScanner) ([]byte, error) { var data []byte; return data, r.Scan(&data) })
	return values, err
}
