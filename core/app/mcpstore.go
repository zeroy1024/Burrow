package app

import (
	"context"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

const (
	LocalUserKeyName         = store.LocalUserKeyName
	MCPApprovalAuto          = store.MCPApprovalAuto
	MCPApprovalWritesAndExec = store.MCPApprovalWritesAndExec
	MCPApprovalAll           = store.MCPApprovalAll
)

var ErrMCPKeyRevoked = store.ErrMCPKeyRevoked

type (
	MCPGrant           = store.MCPGrant
	MCPKey             = store.MCPKey
	MCPOperation       = store.MCPOperation
	MCPOperationFilter = store.MCPOperationFilter
	MCPCallBucket      = store.MCPCallBucket
)

func ValidMCPApprovalMode(mode string) bool {
	return store.ValidMCPApprovalMode(mode)
}

func (a *App) MCPReadConfig(ctx context.Context) ([]byte, bool, error) {
	db := a.Store()
	if db == nil {
		return nil, false, ErrNotBooted
	}
	var data []byte
	found, err := db.ReadSetting(ctx, "mcp", &data)
	return data, found, err
}

func (a *App) MCPConfigure(ctx context.Context, config []byte) error {
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.MCPConfigure(wctx, config)
	})
}

func (a *App) MCPKeys(ctx context.Context) ([]MCPKey, error) {
	db := a.Store()
	if db == nil {
		return nil, ErrNotBooted
	}
	return db.MCPKeys(ctx)
}

func (a *App) MCPKey(ctx context.Context, id string) (MCPKey, error) {
	db := a.Store()
	if db == nil {
		return MCPKey{}, ErrNotBooted
	}
	return db.MCPKey(ctx, id)
}

func (a *App) MCPCreateKey(ctx context.Context, key MCPKey) error {
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.MCPCreateKey(wctx, key)
	})
}

func (a *App) MCPUpdateKey(ctx context.Context, key MCPKey) error {
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.MCPUpdateKey(wctx, key)
	})
}

func (a *App) MCPSetKeyState(ctx context.Context, id, state string) (MCPKey, error) {
	db := a.Store()
	if db == nil {
		return MCPKey{}, ErrNotBooted
	}
	var updated MCPKey
	err := a.writer.Submit(ctx, func(wctx context.Context) error {
		var err error
		updated, err = db.MCPSetKeyState(wctx, id, state)
		return err
	})
	return updated, err
}

func (a *App) MCPTouchKey(ctx context.Context, id string) error {
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.MCPTouchKey(wctx, id)
	})
}

func (a *App) MCPBeginOperation(ctx context.Context, op MCPOperation) error {
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.MCPBegin(wctx, op)
	})
}

func (a *App) MCPFinishOperation(ctx context.Context, op MCPOperation) error {
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.MCPFinish(wctx, op)
	})
}

func (a *App) MCPOperations(ctx context.Context, filter MCPOperationFilter) ([]MCPOperation, int, error) {
	db := a.Store()
	if db == nil {
		return nil, 0, ErrNotBooted
	}
	return db.MCPOperations(ctx, filter)
}

func (a *App) MCPCallCountSince(ctx context.Context, since time.Time) (int, error) {
	db := a.Store()
	if db == nil {
		return 0, ErrNotBooted
	}
	return db.MCPCallCountSince(ctx, since)
}

func (a *App) MCPCallHistory(ctx context.Context, start time.Time, bucket time.Duration, count int) ([]MCPCallBucket, error) {
	db := a.Store()
	if db == nil {
		return nil, ErrNotBooted
	}
	return db.MCPCallHistory(ctx, start, bucket, count)
}

func (a *App) MCPInterruptOperations(ctx context.Context) error {
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.MCPInterrupt(wctx)
	})
}

func (a *App) MCPPruneOperations(ctx context.Context, before time.Time) error {
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.MCPPrune(wctx, before)
	})
}
