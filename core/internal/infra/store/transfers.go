package store

import (
	"context"
	"database/sql"
	"errors"
)

type TransferBatch struct{ ID, Policy int }
type TransferValue struct {
	ID    int
	Value []byte
}
type TransferTask struct {
	ID, BatchID, SessionID int
	Value                  []byte
	PreserveManifest       bool
}
type TransferCheckpoint struct {
	TaskID int
	Source string
	Value  []byte
}
type Transfers struct {
	NextID, NextBatchID   int
	Batches               []TransferBatch
	Sessions, Connections []TransferValue
	Tasks                 []TransferTask
	Endpoints             []Endpoint
	Checkpoints           []TransferCheckpoint
}

func (s *Store) ReadTransfers(ctx context.Context) (Transfers, error) {
	var q Transfers
	err := s.tx(ctx, true, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, "SELECT next_id,next_batch_id FROM transfer_state WHERE id=1").Scan(&q.NextID, &q.NextBatchID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := readRows(ctx, tx, &q.Batches, "SELECT id,policy FROM transfer_batches ORDER BY id",
			func(r rowScanner) (TransferBatch, error) { var b TransferBatch; return b, r.Scan(&b.ID, &b.Policy) }); err != nil {
			return err
		}
		for _, target := range []struct {
			table  string
			values *[]TransferValue
		}{{"transfer_sessions", &q.Sessions}, {"transfer_connections", &q.Connections}} {
			if err := readRows(ctx, tx, target.values, "SELECT id,value FROM "+target.table+" ORDER BY id",
				func(r rowScanner) (TransferValue, error) { var v TransferValue; return v, r.Scan(&v.ID, &v.Value) }); err != nil {
				return err
			}
		}
		if err := readRows(ctx, tx, &q.Tasks, "SELECT id,batch_id,session_id,value FROM transfer_tasks ORDER BY id",
			func(r rowScanner) (TransferTask, error) {
				var t TransferTask
				return t, r.Scan(&t.ID, &t.BatchID, &t.SessionID, &t.Value)
			}); err != nil {
			return err
		}
		if err := readRows(ctx, tx, &q.Endpoints,
			"SELECT e.id,coalesce(e.key_id,''),e.value FROM endpoints e JOIN transfer_endpoints t ON t.endpoint_id=e.id", scanEndpoint); err != nil {
			return err
		}
		if s.transferCheckpoints {
			return readRows(ctx, tx, &q.Checkpoints, "SELECT task_id,source,value FROM transfer_checkpoints ORDER BY task_id, source",
				func(r rowScanner) (TransferCheckpoint, error) {
					var c TransferCheckpoint
					return c, r.Scan(&c.TaskID, &c.Source, &c.Value)
				})
		}
		return nil
	})
	return q, err
}

func (s *Store) SaveTransfers(ctx context.Context, q Transfers) error {
	return s.SaveTransfersWithMCP(ctx, q, nil)
}

// SaveTransfersWithMCP commits the recoverable queue and MCP task/operation
// audit state together in one transaction. In-queue status changes (such as
// pause or temporary-file cleanup failure) sync alongside transfer_tasks while
// never overwriting already-committed terminal states; terminal finalizations
// commit atomically with queue removal.
func (s *Store) SaveTransfersWithMCP(ctx context.Context, q Transfers, tasks []MCPTask, finalized ...MCPTaskFinalization) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		var old []int
		if err := readRows(ctx, tx, &old, "SELECT id FROM transfer_tasks",
			func(r rowScanner) (int, error) { var id int; return id, r.Scan(&id) }); err != nil {
			return err
		}
		keep := map[int]bool{}
		for _, t := range q.Tasks {
			keep[t.ID] = true
		}
		for _, id := range old {
			if !keep[id] {
				if _, err := tx.ExecContext(ctx, "DELETE FROM transfer_tasks WHERE id=?", id); err != nil {
					return err
				}
			}
		}
		for _, table := range []string{"transfer_batches", "transfer_sessions", "transfer_connections"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table); err != nil {
				return err
			}
		}
		for _, b := range q.Batches {
			if _, err := tx.ExecContext(ctx, "INSERT INTO transfer_batches VALUES(?,?)", b.ID, b.Policy); err != nil {
				return err
			}
		}
		for _, target := range []struct {
			table  string
			values []TransferValue
		}{{"transfer_sessions", q.Sessions}, {"transfer_connections", q.Connections}} {
			for _, v := range target.values {
				if _, err := tx.ExecContext(ctx, "INSERT INTO "+target.table+" VALUES(?,?)", v.ID, string(v.Value)); err != nil {
					return err
				}
			}
		}
		for _, t := range q.Tasks {
			value := "excluded.value"
			if t.PreserveManifest {
				value = `json_set(excluded.value,
 '$.root',json_extract(transfer_tasks.value,'$.root'),
 '$.temporary',json_extract(transfer_tasks.value,'$.temporary'),
 '$.total',json_extract(transfer_tasks.value,'$.total'),
 '$.doneBytes',json_extract(transfer_tasks.value,'$.doneBytes'),
 '$.sourcePath',json_extract(transfer_tasks.value,'$.sourcePath'),
 '$.targetPath',json_extract(transfer_tasks.value,'$.targetPath'),
 '$.entry.Name',json_extract(transfer_tasks.value,'$.entry.Name'))`
			}
			query := `INSERT INTO transfer_tasks VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET batch_id=excluded.batch_id,session_id=excluded.session_id,value=` + value + ` WHERE transfer_tasks.batch_id!=excluded.batch_id OR
 transfer_tasks.session_id!=excluded.session_id OR transfer_tasks.value!=` + value
			if _, err := tx.ExecContext(ctx, query, t.ID, t.BatchID, t.SessionID, string(t.Value)); err != nil {
				return err
			}
			if !t.PreserveManifest {
				if _, err := tx.ExecContext(ctx, "DELETE FROM transfer_checkpoints WHERE task_id=?", t.ID); err != nil {
					return err
				}
			}
		}
		if err := saveEndpoints(ctx, tx, "transfer_endpoints", q.Endpoints); err != nil {
			return err
		}
		if err := collectEndpoints(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO transfer_state VALUES(1,?,?) ON CONFLICT(id) DO UPDATE SET next_id=excluded.next_id,next_batch_id=excluded.next_batch_id", q.NextID, q.NextBatchID); err != nil {
			return err
		}
		for _, task := range tasks {
			if !keep[task.ID] {
				return errors.New("MCP task has no recoverable transfer row")
			}
			if err := mcpSyncQueuedTask(ctx, tx, task); err != nil {
				return err
			}
		}
		for _, final := range finalized {
			task := final.Task
			if (task.State != "completed" && task.State != "cancelled") || task.UpdatedAt.IsZero() || keep[task.ID] {
				return errors.New("invalid finalized MCP transfer")
			}
			if err := mcpFinalizeTask(ctx, tx, final); err != nil {
				return err
			}
		}
		return nil
	})
}

// Manifest contains only fields owned by the active transfer worker.
type Manifest struct {
	Root, Temporary                   []byte
	Total, Done                       int64
	SourcePath, TargetPath, EntryName string
}

// SaveManifest atomically publishes a checkpoint and its associated paths.
func (s *Store) SaveManifest(ctx context.Context, id int, m Manifest) error {
	return s.tx(ctx, false, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE transfer_tasks SET value=json_set(value,'$.root',json(?),'$.temporary',json(?),'$.total',?,'$.doneBytes',?,'$.sourcePath',?,'$.targetPath',?,'$.entry.Name',?) WHERE id=?`, string(m.Root), string(m.Temporary), m.Total, m.Done, m.SourcePath, m.TargetPath, m.EntryName, id)
		if err := mcpChanged(result, err); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("transfer task is not persisted")
			}
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM transfer_checkpoints WHERE task_id=?", id)
		return err
	})
}

// The row with an empty source stores the header shared by the node patches.
func (s *Store) SaveTransferCheckpoint(ctx context.Context, id int, source string, node, header []byte) error {
	if source == "" {
		return errors.New("transfer checkpoint source is required")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO transfer_checkpoints VALUES(?,?,?), (?, '', ?)
ON CONFLICT(task_id,source) DO UPDATE SET value=excluded.value`, id, source, string(node), id, string(header))
	return err
}
