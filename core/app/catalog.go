package app

import (
	"context"
	"slices"

	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/hostinfo"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
)

// Clients receive copies of records and snapshots, never a mutable service.
type (
	CatalogSnapshot  = catalog.Snapshot
	Scope            = catalog.Scope
	HostRecord       = catalog.HostRecord
	GroupTree        = catalog.GroupTree
	GroupRecord      = catalog.GroupRecord
	GatewayRecord    = catalog.GatewayRecord
	GatewayLoopError = catalog.GatewayLoopError
	HostFacts        = hostinfo.Facts
	ManagedKey       = store.Key
)

func IndexGroups(groups []GroupRecord) GroupTree { return catalog.IndexGroups(groups) }
func PreviewGroupMove(groups []GroupRecord, id, parent string, position int) ([]GroupRecord, error) {
	return catalog.ReorderGroups(groups, id, parent, position)
}

const (
	MaxGroupDepth = catalog.MaxGroupDepth
	ScopeSSH      = catalog.ScopeSSH
	ScopeFiles    = catalog.ScopeFiles
	DirectGateway = catalog.DirectGateway
)

func (a *App) CatalogSnapshot() CatalogSnapshot  { return a.catalog.Snapshot() }
func (a *App) CatalogRevision() uint64           { return a.catalog.Rev() }
func (a *App) LoadErrors() catalog.LoadErrors    { return a.catalog.LoadErrors() }
func (a *App) Host(id string) (HostRecord, bool) { return a.catalog.HostByID(id) }
func (a *App) HasHost(id string) bool            { return a.catalog.HasHost(id) }

func (a *App) GroupDeleteDestination(id string) (GroupRecord, bool) {
	return a.catalog.GroupDeleteDestination(id)
}

// Commits across hosts, keys, gateways and forwards share one ordering with
// vault transitions and shutdown. Only the durable draft becomes observable.
func (a *App) editCatalog(ctx context.Context, change func(*catalog.Service) (*store.VaultChanges, error)) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	return a.commitCatalog(ctx, nil, nil, change)
}

func (a *App) commitCatalog(ctx context.Context, ws *workspace.Snapshot, order []SourcePlacement, change func(*catalog.Service) (*store.VaultChanges, error)) error {
	if err := a.checkBusinessReady(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return a.catalog.Edit(func(draft *catalog.Service) error {
		changes, err := change(draft)
		if err != nil {
			return err
		}
		return <-a.saveCatalogAsync(ctx, draft, ws, changes, order)
	})
}

func (a *App) SaveGroup(ctx context.Context, scope Scope, id, name string) (GroupRecord, error) {
	return a.saveGroup(ctx, scope, id, name, nil)
}
func (a *App) SaveGroupIn(ctx context.Context, scope Scope, id, name, parent string) (GroupRecord, error) {
	return a.saveGroup(ctx, scope, id, name, &parent)
}
func (a *App) saveGroup(ctx context.Context, scope Scope, id, name string, parent *string) (GroupRecord, error) {
	var group GroupRecord
	err := a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		var err error
		if parent != nil {
			group, err = draft.SaveGroupIn(scope, id, name, *parent)
		} else if id == "" {
			group, err = draft.UpsertGroup(scope, "", name)
		} else {
			group, err = draft.RenameGroup(id, name)
		}
		return nil, err
	})
	if err != nil {
		return GroupRecord{}, err
	}
	return group, nil
}

func (a *App) DeleteGroup(ctx context.Context, id, destinationID string) error {
	return a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		_, err := draft.DeleteGroup(id, destinationID)
		return nil, err
	})
}

func (a *App) SetGroupCollapsed(ctx context.Context, id string, collapsed bool) error {
	return a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		return nil, draft.SetGroupCollapsed(id, collapsed)
	})
}

type SourcePlacement = store.SourcePlacement

func (a *App) SourceOrder(ctx context.Context) ([]SourcePlacement, error) {
	db := a.Store()
	if db == nil {
		return nil, ErrNotBooted
	}
	return db.SourceOrder(ctx)
}

type CatalogMove struct {
	SourceOrder     []SourcePlacement
	HostID, GroupID string
	ParentID        *string // nil preserves the current parent, empty moves to root.
	Position        int
	Expand          []string
}

func (a *App) MoveCatalogItem(ctx context.Context, move CatalogMove) error {
	a.lifecycleMu.Lock()
	defer a.lifecycleMu.Unlock()
	// A site-only drag updates one local setting. Mixed local group moves
	// persist both orderings together in the catalog transaction.
	if move.HostID == "" && move.GroupID == "" && len(move.Expand) == 0 {
		if err := a.checkBusinessReady(); err != nil {
			return err
		}
		if move.SourceOrder == nil {
			return nil
		}
		db := a.Store()
		order := slices.Clone(move.SourceOrder)
		return a.writer.Submit(ctx, func(wctx context.Context) error { return db.SaveSourceOrder(wctx, order) })
	}
	return a.commitCatalog(ctx, nil, move.SourceOrder, func(draft *catalog.Service) (*store.VaultChanges, error) {
		if move.HostID != "" {
			if move.GroupID != "" {
				if err := draft.MoveHost(move.HostID, move.GroupID, move.Position); err != nil {
					return nil, err
				}
			}
		} else if move.GroupID != "" {
			var err error
			if move.ParentID == nil {
				err = draft.MoveGroup(move.GroupID, move.Position)
			} else {
				err = draft.MoveGroupTo(move.GroupID, *move.ParentID, move.Position)
			}
			if err != nil {
				return nil, err
			}
		}
		for _, id := range move.Expand {
			if err := draft.SetGroupCollapsed(id, false); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
}

func (a *App) SiteTransfers(id string) []TransferTask {
	tasks := a.transfer.Snapshot().Tasks
	return slices.DeleteFunc(tasks, func(t TransferTask) bool {
		return t.ProfileID != id && t.Session.Endpoint.ID != id
	})
}

func (a *App) CheckHostGatewaySelection(id, selection string) error {
	return a.catalog.CheckHostGatewaySelection(id, selection)
}

func (a *App) SavedHostFacts(ep profile.Endpoint) *HostFacts {
	return a.SiteHostFacts(ep, nil)
}

// SiteHostFacts prefers a draft's test only while it still describes the current route.
func (a *App) SiteHostFacts(ep profile.Endpoint, tested *ConnectionTestResult) *HostFacts {
	if ep.Protocol != "" && ep.Protocol != "ssh" {
		return nil
	}
	route, err := a.catalog.CaptureGatewayRoute(ep)
	if err != nil {
		return nil
	}
	key := profile.HostFactsKey(route, ep)
	if tested != nil && tested.Err == nil && tested.HostFacts != nil && tested.HostFactsKey == key {
		facts := *tested.HostFacts
		return &facts
	}
	facts, ok := a.catalog.HostFactsByKey(key)
	if !ok {
		return nil
	}
	return &facts
}
