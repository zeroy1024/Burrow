package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

type Group struct {
	ID, Scope, Name, ParentID string
	Position                  int
	Collapsed                 bool
}

type Key struct {
	PublicKey                                                 []byte
	ID, Name, Kind, Fingerprint, SecretID, Comment, CreatedAt string
	Bits                                                      int
}

type Profile struct {
	ID, GroupID, KeyID, GatewayID string
	Position                      int
	Value                         []byte
}

type Gateway struct {
	ID, SSHProfileID, UpstreamID string
	Value                        []byte
}

type Endpoint struct {
	ID, KeyID string
	Value     []byte
}
type Workspace struct {
	Layout    []byte
	Endpoints []Endpoint
}

const sourceOrderKey = "sidebar.ssh.sourceOrder"

// Sites sharing an anchor appear in slice order. An empty anchor precedes all local groups.
type SourcePlacement struct {
	SourceID     string `json:"sourceID"`
	AfterGroupID string `json:"afterGroupID,omitempty"`
}

func (s *Store) SaveSourceOrder(ctx context.Context, order []SourcePlacement) error {
	data, err := json.Marshal(order)
	if err != nil {
		return err
	}
	return s.SaveSetting(ctx, sourceOrderKey, data)
}

func (s *Store) SourceOrder(ctx context.Context) ([]SourcePlacement, error) {
	var raw []byte
	if found, err := s.ReadSetting(ctx, sourceOrderKey, &raw); err != nil || !found {
		return nil, err
	}
	var order []SourcePlacement
	err := json.Unmarshal(raw, &order)
	return order, err
}

type Catalog struct {
	SourceOrder      []SourcePlacement // nil leaves the sidebar order unchanged
	Gateways         []Gateway
	DefaultGatewayID string
	Groups           []Group
	Profiles         []Profile
	Keys             []Key
	Workspace        *Workspace
	VaultChanges     *VaultChanges
}

// EndpointID makes immutable connection snapshots independent of profile edits.
func EndpointID(value []byte) string { sum := sha256.Sum256(value); return hex.EncodeToString(sum[:]) }

func (s *Store) ReadCatalog(ctx context.Context) (Catalog, error) {
	var c Catalog
	err := s.tx(ctx, true, func(tx *sql.Tx) error {
		parent := "''"
		if s.nestedGroups {
			parent = "coalesce(parent_id,'')"
		}
		if err := readRows(ctx, tx, &c.Groups, "SELECT id,scope,name,position,collapsed,"+parent+" FROM catalog_groups ORDER BY position,id",
			func(r rowScanner) (Group, error) {
				var g Group
				return g, r.Scan(&g.ID, &g.Scope, &g.Name, &g.Position, &g.Collapsed, &g.ParentID)
			}); err != nil {
			return err
		}
		if err := readRows(ctx, tx, &c.Profiles, "SELECT id,group_id,position,coalesce(key_id,''),coalesce(gateway_id,''),value FROM profiles ORDER BY group_id,position",
			func(r rowScanner) (Profile, error) {
				var p Profile
				return p, r.Scan(&p.ID, &p.GroupID, &p.Position, &p.KeyID, &p.GatewayID, &p.Value)
			}); err != nil {
			return err
		}
		if err := readRows(ctx, tx, &c.Gateways, "SELECT id,coalesce(ssh_profile_id,''),coalesce(upstream_id,''),value FROM gateways ORDER BY rowid",
			func(r rowScanner) (Gateway, error) {
				var g Gateway
				return g, r.Scan(&g.ID, &g.SSHProfileID, &g.UpstreamID, &g.Value)
			}); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(default_id,'') FROM gateway_settings WHERE id=1").Scan(&c.DefaultGatewayID); err != nil {
			return err
		}
		if err := readRows(ctx, tx, &c.Keys, "SELECT id,name,kind,fingerprint,secret_id,comment,bits,created_at,public_key FROM managed_keys ORDER BY created_at,id",
			func(r rowScanner) (Key, error) {
				var k Key
				return k, r.Scan(&k.ID, &k.Name, &k.Kind, &k.Fingerprint, &k.SecretID, &k.Comment, &k.Bits, &k.CreatedAt, &k.PublicKey)
			}); err != nil {
			return err
		}
		var layout []byte
		err := tx.QueryRowContext(ctx, "SELECT layout FROM workspace WHERE id=1").Scan(&layout)
		if err == nil {
			c.Workspace = &Workspace{Layout: layout}
			return readRows(ctx, tx, &c.Workspace.Endpoints,
				"SELECT e.id,coalesce(e.key_id,''),e.value FROM endpoints e JOIN workspace_endpoints w ON w.endpoint_id=e.id", scanEndpoint)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return nil
	})
	return c, err
}

func scanEndpoint(row rowScanner) (Endpoint, error) {
	var endpoint Endpoint
	err := row.Scan(&endpoint.ID, &endpoint.KeyID, &endpoint.Value)
	return endpoint, err
}

func closeRows(rows *sql.Rows) error {
	err := rows.Err()
	closeErr := rows.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (s *Store) SaveCatalog(ctx context.Context, c Catalog) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		if c.SourceOrder != nil {
			data, err := json.Marshal(c.SourceOrder)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", sourceOrderKey, string(data)); err != nil {
				return err
			}
		}
		if err := saveVaultChanges(ctx, tx, c.VaultChanges); err != nil {
			return err
		}
		for _, table := range []string{"profiles", "gateways", "catalog_groups", "managed_keys"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
				return err
			}
		}
		for _, k := range c.Keys {
			if _, err := tx.ExecContext(ctx, "INSERT INTO managed_keys VALUES(?,?,?,?,?,?,?,?,?)", k.ID, k.Name, k.Kind, k.Fingerprint, k.SecretID, k.Comment, k.Bits, k.CreatedAt, k.PublicKey); err != nil {
				return err
			}
		}
		for _, g := range c.Groups {
			if _, err := tx.ExecContext(ctx, "INSERT INTO catalog_groups VALUES(?,?,?,?,?,?)", g.ID, g.Scope, g.Name, g.Position, g.Collapsed, nullable(g.ParentID)); err != nil {
				return err
			}
		}
		for _, p := range c.Profiles {
			if _, err := tx.ExecContext(ctx, "INSERT INTO profiles VALUES(?,?,?,?,?,?)", p.ID, p.GroupID, p.Position, nullable(p.KeyID), nullable(p.GatewayID), string(p.Value)); err != nil {
				return err
			}
		}
		for _, g := range c.Gateways {
			if _, err := tx.ExecContext(ctx, "INSERT INTO gateways VALUES(?,?,?,?)", g.ID, nullable(g.SSHProfileID), nullable(g.UpstreamID), string(g.Value)); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE gateway_settings SET default_id=? WHERE id=1", nullable(c.DefaultGatewayID)); err != nil {
			return err
		}
		if c.Workspace != nil {
			return saveWorkspace(ctx, tx, c.Workspace)
		}
		return nil
	})
}

func saveEndpoints(ctx context.Context, tx *sql.Tx, table string, values []Endpoint) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
		return err
	}
	for _, e := range values {
		if e.ID != EndpointID(e.Value) {
			return fmt.Errorf("invalid immutable endpoint %s", e.ID)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO endpoints(id,key_id,value) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING", e.ID, nullable(e.KeyID), string(e.Value)); err != nil {
			return err
		}
		if err := saveEndpointKeys(ctx, tx, e.ID, e.Value); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+table+"(endpoint_id) VALUES(?) ON CONFLICT DO NOTHING", e.ID); err != nil {
			return err
		}
	}
	return nil
}

func saveEndpointKeys(ctx context.Context, tx *sql.Tx, id string, value []byte) error {
	var endpoint struct {
		GatewayRoute []struct {
			SSH *struct {
				KeyID string `json:"keyId"`
			} `json:"ssh"`
		} `json:"gatewayRoute"`
	}
	if err := json.Unmarshal(value, &endpoint); err != nil {
		return err
	}
	for _, hop := range endpoint.GatewayRoute {
		if hop.SSH == nil || hop.SSH.KeyID == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO endpoint_keys VALUES(?,?) ON CONFLICT DO NOTHING", id, hop.SSH.KeyID); err != nil {
			return err
		}
	}
	return nil
}

// Keep the last pre-upgrade layout and all of its immutable endpoint values
// together. Normal endpoint GC must not discard the only copy of a V2 route.
// The backup has no live key references and cannot be opened automatically.
const WorkspaceV2Backup = "workspace.preRemote.v2"

func backupOlderWorkspace(ctx context.Context, tx *sql.Tx, next []byte) error {
	var header struct{ Version int }
	if json.Unmarshal(next, &header) != nil || header.Version != 3 {
		return nil
	}
	var prior Workspace
	err := tx.QueryRowContext(ctx, "SELECT layout FROM workspace WHERE id=1 AND json_valid(layout) AND json_extract(layout,'$.version')=2").Scan(&prior.Layout)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = readRows(ctx, tx, &prior.Endpoints, "SELECT e.id, coalesce(e.key_id,''), e.value FROM endpoints e JOIN workspace_endpoints w ON w.endpoint_id=e.id ORDER BY e.id", scanEndpoint); err != nil {
		return err
	}
	value, err := json.Marshal(prior)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", WorkspaceV2Backup, string(value))
	return err
}

func saveWorkspace(ctx context.Context, tx *sql.Tx, w *Workspace) error {
	if err := backupOlderWorkspace(ctx, tx, w.Layout); err != nil {
		return err
	}
	if err := saveEndpoints(ctx, tx, "workspace_endpoints", w.Endpoints); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO workspace(id,version,layout) VALUES(1,1,?) ON CONFLICT(id) DO UPDATE SET layout=excluded.layout", string(w.Layout))
	if err != nil {
		return err
	}
	return collectEndpoints(ctx, tx)
}

func collectEndpoints(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM endpoints WHERE id NOT IN (SELECT endpoint_id FROM workspace_endpoints UNION SELECT endpoint_id FROM transfer_endpoints)")
	return err
}

func (s *Store) SaveWorkspace(ctx context.Context, w Workspace) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error { return saveWorkspace(ctx, tx, &w) })
}

func (s *Store) SaveDesktopState(ctx context.Context, w *Workspace, settings map[string][]byte) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		if w != nil {
			if err := saveWorkspace(ctx, tx, w); err != nil {
				return err
			}
		}
		for key, value := range settings {
			if _, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, string(value)); err != nil {
				return err
			}
		}
		return nil
	})
}
