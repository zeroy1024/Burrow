package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// LocalUserKeyName identifies local management audit records written by the
// application itself rather than an MCP API key.
const LocalUserKeyName = "burrow:local_user"

type MCPGrant struct {
	ConnectionID      string `json:"connection_id"`
	EndpointDigest    string `json:"endpoint_digest"`
	Read, Write, Exec bool
}

type MCPKey struct {
	ID, Name, Prefix, State  string
	Digest                   []byte `json:"-"`
	CreatedAt, LastUsedAt    time.Time
	Grants                   []MCPGrant
	UploadDirs, DownloadDirs []string
}

type MCPCommandRule struct {
	Mode, Pattern string
	IgnoreCase    bool `json:",omitempty"`
}

type MCPFileRule struct {
	Side, Kind, Path string
	IncludeSubdirs   bool
	DeniedActions    map[string]bool
}

type MCPPolicy struct {
	ID, Name, Description, Category  string
	Effect                           string `json:",omitempty"`
	Enabled, AllConnections, AllKeys bool
	Version                          int
	ConnectionIDs, KeyIDs            []string
	CommandRules                     []MCPCommandRule
	FileRules                        []MCPFileRule
}

// Older policies were exclusively blocking rules.
func (p MCPPolicy) Decision() string {
	if p.Effect == "" {
		return "deny"
	}
	return p.Effect
}

type MCPHit struct {
	PolicyID, Name, Category, Rule, Action string
	Version                                int
	Effect                                 string `json:",omitempty"`
}

type MCPEvent struct {
	Stage, Detail string
	At            time.Time
	Approval      string `json:",omitempty"`
}

type MCPOperation struct {
	ID, KeyID, KeyName, ConnectionID, Action, Status, ErrorCode, Error string
	StartedAt, FinishedAt                                              time.Time
	Target, Request, Result                                            json.RawMessage
	Hits                                                               []MCPHit
	Timeline                                                           []MCPEvent
	TaskID                                                             int
}

type MCPFileEvent struct {
	ID                                             int64
	OperationID, Path, Side, Action, Status, Error string
	Bytes                                          int64
	At                                             time.Time
}

type MCPTask struct {
	ID                                             int
	OperationID, KeyID, ConnectionID, State, Error string
	Done, Total                                    int64
	CreatedAt, UpdatedAt                           time.Time
}

// A transfer worker stays active while MCP waits for a decision. Neither a
// queue checkpoint nor a delayed worker start can answer that prompt.
func (task MCPTask) WouldOverwritePrompt(status string) bool {
	return status == "waiting_user" && (task.State == "running" || task.State == "queued")
}

type MCPOperationFilter struct {
	KeyID, Status, Action, PolicyID, ActionPrefix string
	Approval                                      string
	ToolsOnly                                     bool
	ConnectionIDs, Statuses                       []string
	Since, Until                                  time.Time
	Limit, Offset                                 int
}

// MCPAuditPayload is loaded only for a selected operation. Nil fields mean
// "not provided" when updating, preserving a request across task progress writes.
type MCPAuditPayload struct {
	Request, Response json.RawMessage
}

const (
	mcpDateLayout       = "2006-01-02T15:04:05.000000000Z"
	mcpKeyColumns       = "id,name,prefix,state,digest,created_at,last_used_at,grants,upload_dirs,download_dirs"
	mcpOperationColumns = "id,key_id,key_name,connection_id,action,status,error_code,error,started_at,finished_at,target,request,result,hits,timeline,task_id"
	mcpFileColumns      = "id,operation_id,path,side,action,status,error,bytes,at"
	mcpTaskColumns      = "id,operation_id,key_id,connection_id,state,error,done,total,created_at,updated_at"
)

var (
	ErrMCPKeyRevoked    = errors.New("revoked MCP key cannot be reactivated")
	ErrMCPPolicyVersion = errors.New("MCP policy version must increase")
)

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

func mcpRaw(value json.RawMessage) string {
	if len(value) == 0 {
		return "null"
	}
	return string(value)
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
	if err := row.Scan(&key.ID, &key.Name, &key.Prefix, &key.State, &key.Digest, &created, &used, &grants, &upload, &download); err != nil {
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
	grants, upload, download, err := marshalMCPKeyFields(key)
	if err != nil {
		return err
	}
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mcp_keys(`+mcpKeyColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			key.ID, key.Name, key.Prefix, key.State, key.Digest, mcpDate(key.CreatedAt), mcpDate(key.LastUsedAt), grants, upload, download); err != nil {
			return err
		}
		return mcpManagement(ctx, tx, "key.create", key)
	})
}

func (s *Store) MCPConfigure(ctx context.Context, config []byte) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('mcp',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(config)); err != nil {
			return err
		}
		return mcpManagement(ctx, tx, "service.configure", json.RawMessage(config))
	})
}

func (s *Store) MCPUpdateKey(ctx context.Context, key MCPKey) error {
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
		if _, err := tx.ExecContext(ctx, `UPDATE mcp_keys SET name=?,state=?,grants=?,upload_dirs=?,download_dirs=? WHERE id=?`,
			key.Name, key.State, grants, upload, download, key.ID); err != nil {
			return err
		}
		action := "key.update"
		if oldState != key.State {
			action = "key." + key.State
		}
		return mcpManagement(ctx, tx, action, key)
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
		return mcpManagement(ctx, tx, "key."+state, key)
	})
	return key, err
}

func (s *Store) MCPTouchKey(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE mcp_keys SET last_used_at=? WHERE id=? AND state='active'", mcpDate(time.Now()), id)
	return mcpChanged(result, err)
}

func (s *Store) MCPPolicies(ctx context.Context) ([]MCPPolicy, error) {
	policies := []MCPPolicy{}
	return policies, readRows(ctx, s.db, &policies, "SELECT value FROM mcp_policies ORDER BY id", func(r rowScanner) (MCPPolicy, error) {
		var raw []byte
		var p MCPPolicy
		if err := r.Scan(&raw); err != nil {
			return p, err
		}
		return p, json.Unmarshal(raw, &p)
	})
}

func (s *Store) MCPSavePolicy(ctx context.Context, policy MCPPolicy) error {
	value, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		var version int
		err := tx.QueryRowContext(ctx, "SELECT version FROM mcp_policies WHERE id=?", policy.ID).Scan(&version)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		action := "policy.create"
		if err == nil {
			if policy.Version <= version {
				return ErrMCPPolicyVersion
			}
			action = "policy.update"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO mcp_policies(id,version,enabled,category,value) VALUES(?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET version=excluded.version,enabled=excluded.enabled,category=excluded.category,value=excluded.value`,
			policy.ID, policy.Version, policy.Enabled, policy.Category, string(value)); err != nil {
			return err
		}
		return mcpManagement(ctx, tx, action, policy)
	})
}

func (s *Store) MCPSetPolicyEnabled(ctx context.Context, id string, enabled bool) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		var value []byte
		if err := tx.QueryRowContext(ctx, `UPDATE mcp_policies SET enabled=?,value=json_set(value,'$.Enabled',json(?)) WHERE id=? RETURNING value`,
			enabled, strconv.FormatBool(enabled), id).Scan(&value); err != nil {
			return err
		}
		action := "policy.disable"
		if enabled {
			action = "policy.enable"
		}
		return mcpManagement(ctx, tx, action, json.RawMessage(value))
	})
}

func (s *Store) MCPDeletePolicy(ctx context.Context, id string) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		var value []byte
		if err := tx.QueryRowContext(ctx, "SELECT value FROM mcp_policies WHERE id=?", id).Scan(&value); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM mcp_policies WHERE id=?", id); err != nil {
			return err
		}
		return mcpManagement(ctx, tx, "policy.delete", json.RawMessage(value))
	})
}

func mcpManagement(ctx context.Context, tx *sql.Tx, action string, target any) error {
	value, err := json.Marshal(target)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	return mcpInsertOperation(ctx, tx, MCPOperation{
		ID: "op_" + rand.Text(), KeyName: LocalUserKeyName, Action: action, Status: "completed",
		StartedAt: now, FinishedAt: now, Target: value,
		Timeline: []MCPEvent{{Stage: "completed", Detail: action, At: now}},
	})
}

func mcpInsertOperation(ctx context.Context, tx *sql.Tx, op MCPOperation) error {
	hits, err := json.Marshal(op.Hits)
	if err != nil {
		return err
	}
	timeline, err := json.Marshal(op.Timeline)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO mcp_operations(`+mcpOperationColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		op.ID, op.KeyID, op.KeyName, op.ConnectionID, op.Action, op.Status, op.ErrorCode, op.Error,
		mcpDate(op.StartedAt), mcpDate(op.FinishedAt), mcpRaw(op.Target), mcpRaw(op.Request), mcpRaw(op.Result),
		string(hits), string(timeline), op.TaskID)
	return err
}

func (s *Store) MCPBegin(ctx context.Context, op MCPOperation, task *MCPTask) error {
	return s.mcpBegin(ctx, op, task, nil)
}

func (s *Store) MCPBeginWithPayload(ctx context.Context, op MCPOperation, payload MCPAuditPayload) error {
	if err := validateMCPPayload(payload); err != nil {
		return err
	}
	return s.mcpBegin(ctx, op, nil, &payload)
}

func (s *Store) mcpBegin(ctx context.Context, op MCPOperation, task *MCPTask, payload *MCPAuditPayload) error {
	if task != nil {
		if task.OperationID != op.ID || task.KeyID != op.KeyID || task.ConnectionID != op.ConnectionID {
			return errors.New("MCP task identity does not match its operation")
		}
		op.TaskID = task.ID
	}
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		if err := mcpInsertOperation(ctx, tx, op); err != nil {
			return err
		}
		if payload != nil {
			if err := writeMCPPayload(ctx, tx, op.ID, *payload); err != nil {
				return err
			}
		}
		if task != nil {
			_, err := tx.ExecContext(ctx, `INSERT INTO mcp_tasks(`+mcpTaskColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
				task.ID, task.OperationID, task.KeyID, task.ConnectionID, task.State, task.Error,
				task.Done, task.Total, mcpDate(task.CreatedAt), mcpDate(task.UpdatedAt))
			return err
		}
		return nil
	})
}

func (s *Store) MCPFinish(ctx context.Context, op MCPOperation) error {
	hits, err := json.Marshal(op.Hits)
	if err != nil {
		return err
	}
	timeline, err := json.Marshal(op.Timeline)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE mcp_operations SET connection_id=?,target=?,request=?,status=?,error_code=?,error=?,finished_at=?,result=?,hits=?,timeline=? WHERE id=?`,
		op.ConnectionID, mcpRaw(op.Target), mcpRaw(op.Request), op.Status, op.ErrorCode, op.Error,
		mcpDate(op.FinishedAt), mcpRaw(op.Result), string(hits), string(timeline), op.ID)
	return mcpChanged(result, err)
}

// MCPAddPolicyHits keeps one snapshot per rule even when a transfer is resumed.
func (s *Store) MCPAddPolicyHits(ctx context.Context, id string, hits []MCPHit) error {
	data, err := json.Marshal(hits)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE mcp_operations SET hits=(
		SELECT json_group_array(json(value)) FROM (
			SELECT DISTINCT value FROM (
				SELECT value FROM json_each(mcp_operations.hits) WHERE type='object'
				UNION ALL SELECT value FROM json_each(?)
			)
		)
	) WHERE id=?`, string(data), id)
	return mcpChanged(result, err)
}

const latestApprovalSQL = `(SELECT json_extract(e.value,'$.Approval') FROM json_each(mcp_operations.timeline) e
	WHERE e.type='object' AND json_extract(e.value,'$.Approval') IS NOT NULL ORDER BY e.key DESC LIMIT 1)`

// MCPRecordPrompt records a prompt without resuming a paused or finished transfer.
func (s *Store) MCPRecordPrompt(ctx context.Context, id string, taskID int, event MCPEvent) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE mcp_operations
			SET status=?, timeline=json_insert(coalesce(nullif(timeline,'null'),'[]'),'$[#]',json(?))
			WHERE id=? AND finished_at='' AND status IN ('running','queued','waiting_user')
			AND (?=0 OR EXISTS (SELECT 1 FROM mcp_tasks WHERE id=? AND operation_id=?
				AND state IN ('running','queued','waiting_user')))`,
			event.Stage, string(data), id, taskID, taskID, id)
		if err != nil || taskID == 0 {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count == 0 {
			// A pause or cancellation can reach storage before the approval
			// worker exits. Only settle its open prompt, leaving both states intact.
			if event.Approval != "" && event.Approval != "pending" {
				_, err = tx.ExecContext(ctx, `UPDATE mcp_operations
					SET timeline=json_insert(timeline,'$[#]',json_set(?, '$.Stage', status))
					WHERE id=? AND task_id=? AND `+latestApprovalSQL+`='pending'`, string(data), id, taskID)
			}
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE mcp_tasks SET state=?, updated_at=? WHERE id=? AND operation_id=?",
			event.Stage, mcpDate(event.At), taskID, id)
		return err
	})
}

func (s *Store) MCPOperation(ctx context.Context, id string) (MCPOperation, error) {
	return scanMCPOperation(s.db.QueryRowContext(ctx, "SELECT "+mcpOperationColumns+" FROM mcp_operations WHERE id=?", id))
}

func scanMCPOperation(row rowScanner) (MCPOperation, error) {
	var op MCPOperation
	var started, finished string
	var target, request, result, hits, timeline []byte
	if err := row.Scan(&op.ID, &op.KeyID, &op.KeyName, &op.ConnectionID, &op.Action, &op.Status, &op.ErrorCode, &op.Error,
		&started, &finished, &target, &request, &result, &hits, &timeline, &op.TaskID); err != nil {
		return op, err
	}
	op.Target, op.Request, op.Result = target, request, result
	var err error
	if op.StartedAt, err = mcpParseDate(started); err != nil {
		return op, err
	}
	if op.FinishedAt, err = mcpParseDate(finished); err != nil {
		return op, err
	}
	if err := json.Unmarshal(hits, &op.Hits); err != nil {
		return op, err
	}
	return op, json.Unmarshal(timeline, &op.Timeline)
}

const mcpToolOperations = "key_id<>'' AND action<>'authentication' AND substr(action,1,4)<>'mcp.'"

// MCPCallBucket holds aggregated tool call counts for one time bucket.
type MCPCallBucket struct {
	Start  time.Time
	Total  int
	Issues int
}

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
		"denied", "permission_denied", "auth_failed", "authentication_failed",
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
	if filter.PolicyID != "" {
		where = append(where, "EXISTS (SELECT 1 FROM json_each(mcp_operations.hits) hit WHERE json_extract(hit.value,'$.PolicyID')=?)")
		args = append(args, filter.PolicyID)
	}
	if filter.Approval != "" {
		// A transfer may require multiple decisions. Filter by the latest one,
		// independently of the final execution status.
		where = append(where, latestApprovalSQL+"=?")
		args = append(args, filter.Approval)
		if filter.Approval == "pending" {
			where = append(where, "status='waiting_user'")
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

func (s *Store) MCPAddFile(ctx context.Context, event MCPFileEvent) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO mcp_files(operation_id,path,side,action,status,error,bytes,at) VALUES(?,?,?,?,?,?,?,?)`,
		event.OperationID, event.Path, event.Side, event.Action, event.Status, event.Error, event.Bytes, mcpDate(event.At))
	return err
}

func (s *Store) MCPAddFiles(ctx context.Context, events []MCPFileEvent) error {
	if len(events) == 0 {
		return nil
	}
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO mcp_files(operation_id,path,side,action,status,error,bytes,at) VALUES(?,?,?,?,?,?,?,?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, e := range events {
			if _, err := stmt.ExecContext(ctx, e.OperationID, e.Path, e.Side, e.Action, e.Status, e.Error, e.Bytes, mcpDate(e.At)); err != nil {
				return err
			}
		}
		return nil
	})
}

func scanMCPFile(row rowScanner) (MCPFileEvent, error) {
	var file MCPFileEvent
	var at string
	if err := row.Scan(&file.ID, &file.OperationID, &file.Path, &file.Side, &file.Action, &file.Status, &file.Error, &file.Bytes, &at); err != nil {
		return file, err
	}
	var err error
	file.At, err = mcpParseDate(at)
	return file, err
}

func (s *Store) MCPFileSummary(ctx context.Context, operationID string, limit, offset int) ([]MCPFileEvent, int, map[string]int, error) {
	limit, err := mcpPage(limit, offset)
	if err != nil {
		return nil, 0, nil, err
	}
	const latest = `WITH latest AS (
 SELECT f.* FROM mcp_files f JOIN (
  SELECT max(id) id FROM mcp_files WHERE operation_id=? GROUP BY side,path
 ) grouped ON grouped.id=f.id
) `
	files, counts, total := []MCPFileEvent{}, map[string]int{}, 0
	err = s.tx(ctx, true, func(tx *sql.Tx) error {
		var rows []struct {
			status string
			count  int
		}
		if err := readRows(ctx, tx, &rows, latest+"SELECT status,count(*) FROM latest GROUP BY status",
			func(r rowScanner) (struct {
				status string
				count  int
			}, error) {
				var v struct {
					status string
					count  int
				}
				return v, r.Scan(&v.status, &v.count)
			}, operationID); err != nil {
			return err
		}
		for _, r := range rows {
			counts[r.status] = r.count
			total += r.count
		}
		return readRows(ctx, tx, &files, latest+"SELECT "+mcpFileColumns+" FROM latest ORDER BY side,path LIMIT ? OFFSET ?",
			scanMCPFile, operationID, limit, offset)
	})
	return files, total, counts, err
}

func scanMCPTask(row rowScanner) (MCPTask, error) {
	var task MCPTask
	var created, updated string
	if err := row.Scan(&task.ID, &task.OperationID, &task.KeyID, &task.ConnectionID, &task.State, &task.Error, &task.Done, &task.Total, &created, &updated); err != nil {
		return task, err
	}
	var err error
	if task.CreatedAt, err = mcpParseDate(created); err != nil {
		return task, err
	}
	task.UpdatedAt, err = mcpParseDate(updated)
	return task, err
}

func (s *Store) MCPTasksPage(ctx context.Context, keyID, state string, limit, offset int) ([]MCPTask, int, error) {
	if limit < 1 || limit > 1000 || offset < 0 {
		return nil, 0, errors.New("MCP task page requires a limit from 1 to 1000 and a nonnegative offset")
	}
	where, args := "key_id=?", []any{keyID}
	if state != "" {
		where += " AND state=?"
		args = append(args, state)
	}
	tasks, total := []MCPTask{}, 0
	err := s.tx(ctx, true, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM mcp_tasks WHERE "+where, args...).Scan(&total); err != nil {
			return err
		}
		return readRows(ctx, tx, &tasks, "SELECT "+mcpTaskColumns+" FROM mcp_tasks WHERE "+where+" ORDER BY id DESC LIMIT ? OFFSET ?",
			scanMCPTask, append(args, limit, offset)...)
	})
	return tasks, total, err
}

func (s *Store) MCPTask(ctx context.Context, id int) (MCPTask, error) {
	return scanMCPTask(s.db.QueryRowContext(ctx, "SELECT "+mcpTaskColumns+" FROM mcp_tasks WHERE id=?", id))
}

func (s *Store) MCPProgress(ctx context.Context, id int, done, total int64) error {
	const terminal = "state IN ('completed','failed','cancelled','intercepted','partial_intercepted')"
	result, err := s.db.ExecContext(ctx,
		"UPDATE mcp_tasks SET "+
			"done=CASE WHEN "+terminal+" THEN done ELSE ? END,"+
			"total=CASE WHEN "+terminal+" THEN total ELSE ? END,"+
			"updated_at=CASE WHEN "+terminal+" THEN updated_at ELSE ? END "+
			"WHERE id=?",
		done, max(total, done), mcpDate(time.Now()), id)
	return mcpChanged(result, err)
}

func (s *Store) MCPSaveTask(ctx context.Context, task MCPTask) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error { return mcpSaveTask(ctx, tx, task) })
}

type MCPTaskFinalization struct {
	Task        MCPTask
	CleanupOnly bool
}

func mcpFinalizeTask(ctx context.Context, tx *sql.Tx, final MCPTaskFinalization) error {
	task := final.Task
	if final.CleanupOnly {
		return mcpSaveTaskEvent(ctx, tx, task)
	}
	if err := mcpSaveTask(ctx, tx, task); err != nil {
		return err
	}
	event, err := json.Marshal(MCPEvent{Stage: task.State, Detail: task.Error, At: task.UpdatedAt})
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE mcp_operations SET
		finished_at=CASE WHEN status=? AND finished_at<>'' THEN finished_at ELSE ? END,
		timeline=CASE WHEN status=? AND finished_at<>'' THEN timeline
			ELSE json_insert(coalesce(nullif(timeline,'null'),'[]'),'$[#]',json(?)) END,
		status=?, error=?, error_code=''
		WHERE id=? AND task_id=?`,
		task.State, mcpDate(task.UpdatedAt), task.State, string(event),
		task.State, task.Error, task.OperationID, task.ID)
	return mcpChanged(result, err)
}

func (s *Store) MCPSaveTaskEvent(ctx context.Context, task MCPTask) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error { return mcpSaveTaskEvent(ctx, tx, task) })
}

func mcpSaveTaskEvent(ctx context.Context, tx *sql.Tx, task MCPTask) error {
	current, err := scanMCPTask(tx.QueryRowContext(ctx,
		"SELECT "+mcpTaskColumns+" FROM mcp_tasks WHERE id=?",
		task.ID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if current.OperationID == task.OperationID && current.KeyID == task.KeyID &&
		current.ConnectionID == task.ConnectionID && current.State == "completed" {
		return nil
	}
	if err := mcpSaveTask(ctx, tx, task); err != nil {
		return err
	}
	event, err := json.Marshal(MCPEvent{Stage: task.State, Detail: task.Error, At: task.UpdatedAt})
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE mcp_operations SET timeline=json_insert(coalesce(nullif(timeline,'null'),'[]'),'$[#]',json(?)) WHERE id=?`, string(event), task.OperationID)
	return mcpChanged(result, err)
}

func mcpSaveTask(ctx context.Context, tx *sql.Tx, task MCPTask) error {
	return mcpUpsertTask(ctx, tx, task,
		"state=excluded.state,error=excluded.error,done=excluded.done,total=excluded.total,updated_at=excluded.updated_at")
}

func mcpSyncQueuedTask(ctx context.Context, tx *sql.Tx, task MCPTask) error {
	result, err := tx.ExecContext(ctx,
		`UPDATE mcp_operations SET task_id=? WHERE id=? AND key_id=? AND connection_id=? AND task_id IN (0,?)`,
		task.ID, task.OperationID, task.KeyID, task.ConnectionID, task.ID)
	if err := mcpChanged(result, err); err != nil {
		return err
	}
	current, err := scanMCPTask(tx.QueryRowContext(ctx,
		"SELECT "+mcpTaskColumns+" FROM mcp_tasks WHERE id=?", task.ID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		result, err = tx.ExecContext(ctx,
			`INSERT INTO mcp_tasks(`+mcpTaskColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			task.ID, task.OperationID, task.KeyID, task.ConnectionID, task.State, task.Error,
			task.Done, task.Total, mcpDate(task.CreatedAt), mcpDate(task.UpdatedAt))
		if err := mcpChanged(result, err); err != nil {
			return err
		}
		return mcpSyncQueuedOperation(ctx, tx, task, true)
	}
	if current.OperationID != task.OperationID || current.KeyID != task.KeyID || current.ConnectionID != task.ConnectionID {
		return sql.ErrNoRows
	}
	// Never let a late queue snapshot overwrite a committed terminal task outcome.
	if current.State == "completed" || current.State == "cancelled" {
		return nil
	}
	if task.WouldOverwritePrompt(current.State) {
		task.State, task.Error = current.State, current.Error
	}
	stateChanged := current.State != task.State || current.Error != task.Error
	if !stateChanged && current.Done == task.Done && current.Total == task.Total {
		return nil
	}
	if err := mcpSaveTask(ctx, tx, task); err != nil {
		return err
	}
	if !stateChanged {
		return nil
	}
	return mcpSyncQueuedOperation(ctx, tx, task, false)
}

func mcpSyncQueuedOperation(ctx context.Context, tx *sql.Tx, task MCPTask, initialInsert bool) error {
	if task.State == "cleanup_pending" || task.State == "cleaning" {
		if initialInsert && task.Error == "" {
			return nil
		}
		event, err := json.Marshal(MCPEvent{Stage: task.State, Detail: task.Error, At: task.UpdatedAt})
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx,
			`UPDATE mcp_operations SET timeline=json_insert(coalesce(nullif(timeline,'null'),'[]'),'$[#]',json(?)) WHERE id=?`,
			string(event), task.OperationID)
		return mcpChanged(result, err)
	}

	var currentStatus, currentError, currentFinished, rawTimeline string
	if err := tx.QueryRowContext(ctx,
		`SELECT status,error,finished_at,timeline FROM mcp_operations WHERE id=? AND task_id=?`,
		task.OperationID, task.ID).Scan(&currentStatus, &currentError, &currentFinished, &rawTimeline); err != nil {
		return err
	}
	if currentStatus == "completed" || currentStatus == "cancelled" {
		return nil
	}
	if currentStatus == task.State && currentError == task.Error {
		return nil
	}

	var timeline []MCPEvent
	if rawTimeline != "" && rawTimeline != "null" {
		_ = json.Unmarshal([]byte(rawTimeline), &timeline)
	}
	if n := len(timeline); n == 0 || timeline[n-1].Stage != task.State || timeline[n-1].Detail != task.Error {
		timeline = append(timeline, MCPEvent{Stage: task.State, Detail: task.Error, At: task.UpdatedAt})
	}
	timelineJSON, err := json.Marshal(timeline)
	if err != nil {
		return err
	}

	switch task.State {
	case "queued", "running", "paused", "cancel_requested":
		result, err := tx.ExecContext(ctx,
			`UPDATE mcp_operations SET status=?,error=?,error_code='',finished_at='',timeline=? WHERE id=? AND task_id=?`,
			task.State, task.Error, string(timelineJSON), task.OperationID, task.ID)
		return mcpChanged(result, err)
	default:
		finishedAt := currentFinished
		if finishedAt == "" {
			finishedAt = mcpDate(task.UpdatedAt)
		}
		result, err := tx.ExecContext(ctx,
			`UPDATE mcp_operations SET status=?,error=?,finished_at=?,timeline=? WHERE id=? AND task_id=?`,
			task.State, task.Error, finishedAt, string(timelineJSON), task.OperationID, task.ID)
		return mcpChanged(result, err)
	}
}

func mcpUpsertTask(ctx context.Context, tx *sql.Tx, task MCPTask, conflictUpdate string) error {
	result, err := tx.ExecContext(ctx, `UPDATE mcp_operations SET task_id=? WHERE id=? AND key_id=? AND connection_id=? AND task_id IN (0,?)`,
		task.ID, task.OperationID, task.KeyID, task.ConnectionID, task.ID)
	if err := mcpChanged(result, err); err != nil {
		return err
	}
	result, err = tx.ExecContext(ctx, `INSERT INTO mcp_tasks(`+mcpTaskColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET `+conflictUpdate+`
 WHERE mcp_tasks.operation_id=excluded.operation_id AND mcp_tasks.key_id=excluded.key_id AND mcp_tasks.connection_id=excluded.connection_id`,
		task.ID, task.OperationID, task.KeyID, task.ConnectionID, task.State, task.Error,
		task.Done, task.Total, mcpDate(task.CreatedAt), mcpDate(task.UpdatedAt))
	return mcpChanged(result, err)
}

func (s *Store) MCPInterrupt(ctx context.Context) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		now := time.Now().UTC()
		event, err := json.Marshal(MCPEvent{Stage: "interrupted", Detail: "application stopped before completion; result requires verification", At: now})
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mcp_operations SET status='interrupted',error_code='interrupted',error='application stopped before completion; result requires verification',finished_at=?,timeline=json_insert(coalesce(nullif(timeline,'null'),'[]'),'$[#]',json(?)) WHERE finished_at='' AND status IN ('queued','running','waiting','waiting_user','cancelling','cancel_requested','pausing')`, mcpDate(now), string(event)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mcp_tasks SET state='interrupted',error='application stopped before completion; requires manual resume',updated_at=? WHERE state IN ('queued','running','waiting','waiting_user','cancelling','cancel_requested','pausing')`, mcpDate(now)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mcp_tasks SET state='cleanup_pending',error='temporary file cleanup interrupted; requires manual retry',updated_at=? WHERE state='cleaning'`, mcpDate(now)); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE mcp_files SET status='interrupted',error='application stopped before completion' WHERE status IN ('queued','running','started','reading','writing')`)
		return err
	})
}

func (s *Store) MCPPrune(ctx context.Context, before time.Time) error {
	if before.IsZero() {
		return errors.New("MCP audit cleanup requires an explicit cutoff")
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM mcp_operations WHERE finished_at<>'' AND finished_at<?
 AND status IN ('completed','done','success','failed','cancelled','canceled','intercepted','partial_intercepted','interrupted','denied','auth_failed','authentication_failed','permission_denied','timed_out','partial')
 AND NOT EXISTS (SELECT 1 FROM mcp_tasks t WHERE t.operation_id=mcp_operations.id AND t.state NOT IN ('completed','done','success','failed','cancelled','canceled','intercepted','partial_intercepted','interrupted'))
 AND NOT EXISTS (SELECT 1 FROM mcp_tasks t JOIN transfer_tasks q ON q.id=t.id WHERE t.operation_id=mcp_operations.id)`, mcpDate(before))
	return err
}

func validateMCPPayload(payload MCPAuditPayload) error {
	for _, value := range []json.RawMessage{payload.Request, payload.Response} {
		if value != nil && !json.Valid(value) {
			return errors.New("invalid MCP audit payload JSON")
		}
	}
	return nil
}

func writeMCPPayload(ctx context.Context, tx *sql.Tx, operationID string, payload MCPAuditPayload) error {
	var request, response any
	if payload.Request != nil {
		request = string(payload.Request)
	}
	if payload.Response != nil {
		response = string(payload.Response)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO mcp_payloads(operation_id,request,response) VALUES(?,?,?)
 ON CONFLICT(operation_id) DO UPDATE SET request=coalesce(excluded.request,mcp_payloads.request),
 response=coalesce(excluded.response,mcp_payloads.response)`, operationID, request, response)
	return err
}

func (s *Store) MCPUpdatePayload(ctx context.Context, operationID string, payload MCPAuditPayload) error {
	if err := validateMCPPayload(payload); err != nil {
		return err
	}
	return s.tx(ctx, false, func(tx *sql.Tx) error { return writeMCPPayload(ctx, tx, operationID, payload) })
}

func (s *Store) MCPPayload(ctx context.Context, operationID string) (MCPAuditPayload, error) {
	var request, response []byte
	err := s.db.QueryRowContext(ctx, "SELECT request,response FROM mcp_payloads WHERE operation_id=?", operationID).Scan(&request, &response)
	return MCPAuditPayload{Request: request, Response: response}, err
}
