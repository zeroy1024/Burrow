package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// LocalUserKeyName identifies local management records written by the
// application itself rather than an MCP API key.
const LocalUserKeyName = "burrow:local_user"

const (
	MCPApprovalAuto          = "auto"
	MCPApprovalWritesAndExec = "writes_and_exec"
	MCPApprovalAll           = "all"
)

// ValidMCPApprovalMode reports whether mode is a recognized approval mode.
func ValidMCPApprovalMode(mode string) bool {
	return mode == MCPApprovalAuto || mode == MCPApprovalWritesAndExec || mode == MCPApprovalAll
}

type MCPGrant struct {
	ConnectionID   string `json:"connection_id"`
	EndpointDigest string `json:"endpoint_digest"`
	Read           bool
	Write          bool
	Exec           bool
	// ApprovalMode optionally overrides the key-level approval mode for this
	// connection ("", "auto", "writes_and_exec", or "all").
	ApprovalMode string `json:"approval_mode,omitempty"`
}

type MCPKey struct {
	ID           string
	Name         string
	Prefix       string
	State        string
	ApprovalMode string
	Digest       []byte `json:"-"`
	CreatedAt    time.Time
	LastUsedAt   time.Time
	Grants       []MCPGrant
	UploadDirs   []string
	DownloadDirs []string
}

type MCPOperation struct {
	ID             string
	KeyID          string
	KeyName        string
	ConnectionID   string
	ConnectionName string
	Action         string
	Summary        string
	Status         string
	ErrorCode      string
	Error          string
	StartedAt      time.Time
	FinishedAt     time.Time
}

type MCPOperationFilter struct {
	KeyID         string
	Status        string
	Action        string
	ActionPrefix  string
	ToolsOnly     bool
	ConnectionIDs []string
	Statuses      []string
	Since         time.Time
	Until         time.Time
	Limit         int
	Offset        int
}

// MCPCallBucket holds aggregated tool call counts for one time bucket.
type MCPCallBucket struct {
	Start  time.Time
	Total  int
	Issues int
}

const (
	mcpDateLayout       = "2006-01-02T15:04:05.000000000Z"
	mcpKeyColumns       = "id,name,prefix,state,approval_mode,digest,created_at,last_used_at,grants,upload_dirs,download_dirs"
	mcpOperationColumns = "id,key_id,key_name,connection_id,connection_name,action,summary,status,error_code,error,started_at,finished_at"
)

var ErrMCPKeyRevoked = errors.New("revoked MCP key cannot be reactivated")

// migrateMCPSlim upgrades a v7 database to v8: retains mcp_keys (adding
// approval_mode) and summarized mcp_operations, drops legacy policy/task/
// file/payload tables, and removes orphaned MCP transfer queue rows.
func migrateMCPSlim(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
DROP TABLE IF EXISTS mcp_payloads;
DROP TABLE IF EXISTS mcp_files;
DROP TABLE IF EXISTS mcp_tasks;
DROP TABLE IF EXISTS mcp_policies;
DELETE FROM transfer_tasks WHERE json_extract(value, '$.mcp') IS NOT NULL;
DELETE FROM transfer_batches WHERE id NOT IN (SELECT DISTINCT batch_id FROM transfer_tasks);
DELETE FROM transfer_sessions WHERE id NOT IN (SELECT DISTINCT session_id FROM transfer_tasks);
DELETE FROM transfer_connections WHERE id NOT IN (
 SELECT DISTINCT json_extract(value, '$.session.connection')
 FROM transfer_sessions
 WHERE json_extract(value, '$.session.connection') > 0
);
`); err != nil {
		return err
	}
	var hasApprovalMode int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('mcp_keys') WHERE name='approval_mode'").Scan(&hasApprovalMode); err != nil {
		return err
	}
	if hasApprovalMode == 0 {
		if _, err := tx.ExecContext(ctx, `ALTER TABLE mcp_keys ADD COLUMN approval_mode TEXT NOT NULL DEFAULT 'writes_and_exec' CHECK(approval_mode IN ('auto','writes_and_exec','all'))`); err != nil {
			return err
		}
	}
	var hasSummary int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('mcp_operations') WHERE name='summary'").Scan(&hasSummary); err != nil {
		return err
	}
	if hasSummary == 0 {
		if _, err := tx.ExecContext(ctx, `
CREATE TABLE mcp_operations_v8 (
 id TEXT PRIMARY KEY,
 key_id TEXT NOT NULL,
 key_name TEXT NOT NULL,
 connection_id TEXT NOT NULL,
 connection_name TEXT NOT NULL,
 action TEXT NOT NULL,
 summary TEXT NOT NULL,
 status TEXT NOT NULL,
 error_code TEXT NOT NULL,
 error TEXT NOT NULL,
 started_at TEXT NOT NULL,
 finished_at TEXT NOT NULL
) STRICT;
INSERT INTO mcp_operations_v8(id,key_id,key_name,connection_id,connection_name,action,summary,status,error_code,error,started_at,finished_at)
SELECT
 id,
 key_id,
 key_name,
 connection_id,
 coalesce(json_extract(target,'$.name'),''),
 action,
 coalesce(
  nullif(json_extract(request,'$.command'),''),
  nullif(json_extract(request,'$.path'),''),
  nullif(json_extract(request,'$.local_path'),''),
  ''
 ),
 status,
 error_code,
 error,
 started_at,
 finished_at
FROM mcp_operations;
DROP TABLE mcp_operations;
ALTER TABLE mcp_operations_v8 RENAME TO mcp_operations;
CREATE INDEX mcp_operations_time ON mcp_operations(started_at DESC,id);
CREATE INDEX mcp_operations_key ON mcp_operations(key_id,started_at DESC);
CREATE INDEX mcp_operations_connection ON mcp_operations(connection_id,started_at DESC);
`); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version=8;"); err != nil {
		return err
	}
	var remaining int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM transfer_tasks").Scan(&remaining); err != nil {
		return err
	}
	if remaining == 0 {
		if _, err := tx.ExecContext(ctx, "DELETE FROM transfer_endpoints"); err != nil {
			return err
		}
		return collectEndpoints(ctx, tx)
	}
	return nil
}

func mcpDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(mcpDateLayout)
}

func mcpParseDate(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, value)
}

func mcpChanged(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func mcpPage(limit, offset int) (int, error) {
	if limit == 0 {
		limit = 100
	}
	if limit < 1 || limit > 1000 || offset < 0 {
		return 0, errors.New("MCP page requires a limit from 1 to 1000 and a nonnegative offset")
	}
	return limit, nil
}

func normalizeApprovalMode(mode string) string {
	if ValidMCPApprovalMode(mode) {
		return mode
	}
	return MCPApprovalWritesAndExec
}

func marshalMCPKeyFields(key MCPKey) (grants, upload, download string, err error) {
	var g, u, d []byte
	if g, err = json.Marshal(key.Grants); err != nil {
		return
	}
	if u, err = json.Marshal(key.UploadDirs); err != nil {
		return
	}
	if d, err = json.Marshal(key.DownloadDirs); err != nil {
		return
	}
	return string(g), string(u), string(d), nil
}

func scanMCPKey(row rowScanner) (MCPKey, error) {
	var key MCPKey
	var created, used string
	var grants, upload, download []byte
	if err := row.Scan(
		&key.ID, &key.Name, &key.Prefix, &key.State, &key.ApprovalMode,
		&key.Digest, &created, &used, &grants, &upload, &download,
	); err != nil {
		return key, err
	}
	var err error
	if key.CreatedAt, err = mcpParseDate(created); err != nil {
		return key, err
	}
	if key.LastUsedAt, err = mcpParseDate(used); err != nil {
		return key, err
	}
	if err := json.Unmarshal(grants, &key.Grants); err != nil {
		return key, err
	}
	if err := json.Unmarshal(upload, &key.UploadDirs); err != nil {
		return key, err
	}
	return key, json.Unmarshal(download, &key.DownloadDirs)
}

func (s *Store) MCPKeys(ctx context.Context) ([]MCPKey, error) {
	keys := []MCPKey{}
	return keys, readRows(ctx, s.db, &keys, "SELECT "+mcpKeyColumns+" FROM mcp_keys ORDER BY created_at DESC,id", scanMCPKey)
}

func (s *Store) MCPKey(ctx context.Context, id string) (MCPKey, error) {
	return scanMCPKey(s.db.QueryRowContext(ctx, "SELECT "+mcpKeyColumns+" FROM mcp_keys WHERE id=?", id))
}

func (s *Store) MCPCreateKey(ctx context.Context, key MCPKey) error {
	key.ApprovalMode = normalizeApprovalMode(key.ApprovalMode)
	grants, upload, download, err := marshalMCPKeyFields(key)
	if err != nil {
		return err
	}
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mcp_keys(`+mcpKeyColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			key.ID, key.Name, key.Prefix, key.State, key.ApprovalMode, key.Digest,
			mcpDate(key.CreatedAt), mcpDate(key.LastUsedAt), grants, upload, download); err != nil {
			return err
		}
		return mcpManagement(ctx, tx, "key.create", key.Name)
	})
}

func (s *Store) MCPConfigure(ctx context.Context, config []byte) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('mcp',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(config)); err != nil {
			return err
		}
		return mcpManagement(ctx, tx, "service.configure", "")
	})
}

func (s *Store) MCPUpdateKey(ctx context.Context, key MCPKey) error {
	key.ApprovalMode = normalizeApprovalMode(key.ApprovalMode)
	grants, upload, download, err := marshalMCPKeyFields(key)
	if err != nil {
		return err
	}
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		var oldState string
		if err := tx.QueryRowContext(ctx, "SELECT state FROM mcp_keys WHERE id=?", key.ID).Scan(&oldState); err != nil {
			return err
		}
		if oldState == "revoked" && key.State != "revoked" {
			return ErrMCPKeyRevoked
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mcp_keys SET name=?,state=?,approval_mode=?,grants=?,upload_dirs=?,download_dirs=? WHERE id=?`,
			key.Name, key.State, key.ApprovalMode, grants, upload, download, key.ID); err != nil {
			return err
		}
		action := "key.update"
		if oldState != key.State {
			action = "key." + key.State
		}
		return mcpManagement(ctx, tx, action, key.Name)
	})
}

func (s *Store) MCPSetKeyState(ctx context.Context, id, state string) (MCPKey, error) {
	var key MCPKey
	err := s.tx(ctx, false, func(tx *sql.Tx) error {
		var err error
		if key, err = scanMCPKey(tx.QueryRowContext(ctx, "SELECT "+mcpKeyColumns+" FROM mcp_keys WHERE id=?", id)); err != nil {
			return err
		}
		if key.State == "revoked" && state != "revoked" {
			return ErrMCPKeyRevoked
		}
		key.State = state
		if state == "revoked" {
			key.Grants, key.UploadDirs, key.DownloadDirs = nil, nil, nil
			_, err = tx.ExecContext(ctx, "UPDATE mcp_keys SET state=?,grants='null',upload_dirs='null',download_dirs='null' WHERE id=?", state, id)
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE mcp_keys SET state=? WHERE id=?", state, id)
		}
		if err != nil {
			return err
		}
		return mcpManagement(ctx, tx, "key."+state, key.Name)
	})
	return key, err
}

func (s *Store) MCPTouchKey(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE mcp_keys SET last_used_at=? WHERE id=? AND state='active'", mcpDate(time.Now()), id)
	return mcpChanged(result, err)
}

func mcpManagement(ctx context.Context, tx *sql.Tx, action, summary string) error {
	now := time.Now().UTC()
	return mcpInsertOperation(ctx, tx, MCPOperation{
		ID:         "op_" + rand.Text(),
		KeyName:    LocalUserKeyName,
		Action:     action,
		Summary:    summary,
		Status:     "completed",
		StartedAt:  now,
		FinishedAt: now,
	})
}

func mcpInsertOperation(ctx context.Context, tx *sql.Tx, op MCPOperation) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO mcp_operations(`+mcpOperationColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		op.ID, op.KeyID, op.KeyName, op.ConnectionID, op.ConnectionName,
		op.Action, op.Summary, op.Status, op.ErrorCode, op.Error,
		mcpDate(op.StartedAt), mcpDate(op.FinishedAt))
	return err
}

func (s *Store) MCPBegin(ctx context.Context, op MCPOperation) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		return mcpInsertOperation(ctx, tx, op)
	})
}

func (s *Store) MCPFinish(ctx context.Context, op MCPOperation) error {
	result, err := s.db.ExecContext(ctx, `UPDATE mcp_operations SET connection_id=?,connection_name=?,summary=?,status=?,error_code=?,error=?,finished_at=? WHERE id=?`,
		op.ConnectionID, op.ConnectionName, op.Summary, op.Status, op.ErrorCode, op.Error, mcpDate(op.FinishedAt), op.ID)
	return mcpChanged(result, err)
}

func (s *Store) MCPOperation(ctx context.Context, id string) (MCPOperation, error) {
	return scanMCPOperation(s.db.QueryRowContext(ctx, "SELECT "+mcpOperationColumns+" FROM mcp_operations WHERE id=?", id))
}

func scanMCPOperation(row rowScanner) (MCPOperation, error) {
	var op MCPOperation
	var started, finished string
	if err := row.Scan(
		&op.ID, &op.KeyID, &op.KeyName, &op.ConnectionID, &op.ConnectionName,
		&op.Action, &op.Summary, &op.Status, &op.ErrorCode, &op.Error,
		&started, &finished,
	); err != nil {
		return op, err
	}
	var err error
	if op.StartedAt, err = mcpParseDate(started); err != nil {
		return op, err
	}
	op.FinishedAt, err = mcpParseDate(finished)
	return op, err
}

const mcpToolOperations = "key_id<>'' AND action<>'authentication' AND substr(action,1,4)<>'mcp.'"

func (s *Store) MCPCallCountSince(ctx context.Context, since time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		"SELECT count(*) FROM mcp_operations WHERE "+mcpToolOperations+" AND started_at>=?",
		mcpDate(since),
	).Scan(&count)
	return count, err
}

// MCPCallHistory aggregates tool calls into count consecutive buckets of size
// bucket starting at start.
func (s *Store) MCPCallHistory(ctx context.Context, start time.Time, bucket time.Duration, count int) ([]MCPCallBucket, error) {
	if bucket <= 0 || count <= 0 {
		return nil, nil
	}
	buckets := make([]MCPCallBucket, count)
	for i := range buckets {
		buckets[i].Start = start.Add(time.Duration(i) * bucket)
	}
	end := start.Add(time.Duration(count) * bucket)
	rows, err := s.db.QueryContext(ctx,
		"SELECT started_at, status FROM mcp_operations WHERE "+mcpToolOperations+" AND started_at>=? AND started_at<?",
		mcpDate(start), mcpDate(end),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var started, status string
		if err := rows.Scan(&started, &status); err != nil {
			return nil, err
		}
		at, err := mcpParseDate(started)
		if err != nil {
			return nil, err
		}
		idx := int(at.Sub(start) / bucket)
		if idx < 0 || idx >= count {
			continue
		}
		buckets[idx].Total++
		if isMCPIssueStatus(status) {
			buckets[idx].Issues++
		}
	}
	return buckets, rows.Err()
}

func isMCPIssueStatus(status string) bool {
	switch status {
	case "failed", "partial_failed", "partial", "intercepted", "partial_intercepted",
		"denied", "approval_denied", "permission_denied", "auth_failed", "authentication_failed",
		"timed_out", "interrupted", "cancelled", "canceled":
		return true
	default:
		return false
	}
}

func (s *Store) MCPOperations(ctx context.Context, filter MCPOperationFilter) ([]MCPOperation, int, error) {
	limit, err := mcpPage(filter.Limit, filter.Offset)
	if err != nil {
		return nil, 0, err
	}
	where, args := []string{"1=1"}, []any{}
	for _, field := range []struct{ column, value string }{
		{"key_id", filter.KeyID}, {"status", filter.Status}, {"action", filter.Action},
	} {
		if field.value != "" {
			where = append(where, field.column+"=?")
			args = append(args, field.value)
		}
	}
	for _, in := range []struct {
		column string
		values []string
	}{{"connection_id", filter.ConnectionIDs}, {"status", filter.Statuses}} {
		if len(in.values) > 0 {
			where = append(where, in.column+" IN ("+strings.TrimSuffix(strings.Repeat("?,", len(in.values)), ",")+")")
			for _, v := range in.values {
				args = append(args, v)
			}
		}
	}
	if filter.ActionPrefix != "" {
		where = append(where, "substr(action,1,length(?))=?")
		args = append(args, filter.ActionPrefix, filter.ActionPrefix)
	}
	if filter.ToolsOnly {
		where = append(where, mcpToolOperations)
	}
	if !filter.Since.IsZero() {
		where = append(where, "started_at>=?")
		args = append(args, mcpDate(filter.Since))
	}
	if !filter.Until.IsZero() {
		where = append(where, "started_at<=?")
		args = append(args, mcpDate(filter.Until))
	}
	condition := strings.Join(where, " AND ")
	ops, total := []MCPOperation{}, 0
	err = s.tx(ctx, true, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM mcp_operations WHERE "+condition, args...).Scan(&total); err != nil {
			return err
		}
		return readRows(ctx, tx, &ops,
			"SELECT "+mcpOperationColumns+" FROM mcp_operations WHERE "+condition+" ORDER BY started_at DESC,id DESC LIMIT ? OFFSET ?",
			scanMCPOperation, append(args, limit, filter.Offset)...)
	})
	return ops, total, err
}

func (s *Store) MCPInterrupt(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE mcp_operations SET status='interrupted',error_code='interrupted',error='application stopped before completion',finished_at=?
		 WHERE finished_at='' AND status IN ('queued','running','waiting','waiting_user','cancelling','cancel_requested','pausing')`,
		mcpDate(time.Now().UTC()))
	return err
}

func (s *Store) MCPPrune(ctx context.Context, before time.Time) error {
	if before.IsZero() {
		return errors.New("MCP audit cleanup requires an explicit cutoff")
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM mcp_operations WHERE finished_at<>'' AND finished_at<?`, mcpDate(before))
	return err
}
