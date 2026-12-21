package app

import (
	"context"
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

type TransferTask = transfer.TaskSnapshot

const (
	TransferQueued  = transfer.Queued
	TransferRunning = transfer.Running
	TransferPaused  = transfer.Paused
	TransferDone    = transfer.Done
	TransferFailed  = transfer.Failed
	OwnerDesktop    = transfer.OwnerDesktop
	OwnerMCP        = transfer.OwnerMCP
)

type (
	TransferSession  = transfer.SessionSpec
	TransferSummary  = transfer.Summary
	TransferSnapshot = transfer.Snapshot
	ConflictRequest  = transfer.ConflictRequest
	ConflictDecision = transfer.ConflictDecision
	ConflictAction   = transfer.ConflictAction
)

const (
	ConflictCancel    = transfer.ConflictCancel
	ConflictOverwrite = transfer.ConflictOverwrite
	ConflictSkip      = transfer.ConflictSkip
	ConflictRename    = transfer.ConflictRename
	ConflictPause     = transfer.ConflictPause
)

func JoinFilePath(remote bool, parent, name string) string {
	return transfer.Join(remote, parent, name)
}

func FileParent(remote bool, location string) string { return transfer.Dir(remote, location) }

func (a *App) transferNeedsPassword(spec transfer.SessionSpec) bool {
	ep := spec.Endpoint
	if ep.Protocol != "ftp" && ep.Protocol != "ftps" {
		return false
	}
	if ep.Auth == "anonymous" || ep.PasswordSaved {
		return false
	}
	groupID := spec.ConnectionID
	if groupID == "" {
		groupID = spec.RestoreID
	}
	return !a.conn.HasCachedFTPPassword(conn.ScopeTerminal, conn.EndpointSpec{
		ProfileID: spec.ProfileID,
		GroupID:   groupID,
		Endpoint:  ep,
	})
}

func SummarizeTransfers(tasks []transfer.TaskSnapshot) transfer.Summary {
	var s transfer.Summary
	for _, task := range tasks {
		switch task.State {
		case transfer.Queued:
			s.Queued++
		case transfer.Running:
			s.Running++
			s.Speed += task.Speed
		case transfer.Paused:
			s.Paused++
		case transfer.Done:
			s.Done++
		}
		if task.State != transfer.Done && task.State != transfer.Failed {
			s.Bytes += task.Transferred
			s.Total += max(task.Total, task.Transferred)
		}
	}
	return s
}

func SameTransferSession(view, spec TransferSession) bool {
	one := view.Endpoint
	two := spec.Endpoint
	if one.Host != two.Host || one.Port != two.Port || one.User != two.User || one.Protocol != two.Protocol ||
		one.ID != two.ID || one.Auth != two.Auth || one.KeyID != two.KeyID ||
		one.PasswordSaved != two.PasswordSaved || one.PasswordRevision != two.PasswordRevision || !one.UpdatedAt.Equal(two.UpdatedAt) {
		return false
	}
	if (one.Files == nil) != (two.Files == nil) || (one.Files != nil && *one.Files != *two.Files) {
		return false
	}
	if !profile.SameRoute(one.GatewayRoute, two.GatewayRoute) {
		return false
	}
	if IsFTP(one.Protocol) {
		return true
	}
	// Workspace and transfer journals number their connections independently.
	// Only the original tab identity survives both restorations.
	if strings.HasPrefix(spec.ConnectionID, "restored:") && spec.RestoreID != "" && view.RestoreID == spec.RestoreID {
		return true
	}
	return spec.ConnectionID == "" || view.ConnectionID == spec.ConnectionID
}

func (a *App) TransferHost(spec TransferSession) string {
	if !spec.Temporary {
		for _, id := range []string{spec.ProfileID, spec.Endpoint.ID} {
			if saved, ok := a.Host(id); ok && saved.Endpoint.Protocol == spec.Endpoint.Protocol {
				return saved.ID
			}
		}
	}
	return ""
}

type SkippedFile struct {
	Name   string
	Reason errcode.Code
}

func (a *App) EnqueueFiles(ctx context.Context, session TransferSession, sourceRemote bool, files []FileItem, target string) ([]SkippedFile, error) {
	if a.Store() == nil {
		return nil, errcode.New("messageTheTransferHistoryDirectoryIsUnavailable")
	}
	if a.SiteDeletionPending(session.Endpoint.ID) {
		return nil, ErrSiteDeletionInProgress
	}
	source := session.LocalDir
	if sourceRemote {
		source = session.RemoteDir
	}
	var skipped []SkippedFile
	entries := make([]transfer.EnqueueEntry, 0, len(files))
	for _, file := range files {
		location := file.Path
		if location == "" {
			location = transfer.Join(sourceRemote, source, file.Name)
		}
		switch {
		case !transfer.ValidPaths(location, target):
			skipped = append(skipped, SkippedFile{file.Name, "messageTransferPathEncodingInvalid"})
		case !transfer.SafeName(file.Name):
			skipped = append(skipped, SkippedFile{file.Name, "messageTheFilenameCannotBeSafelyUsedInTheDestinationPath"})
		default:
			entries = append(entries, transfer.EnqueueEntry{SourcePath: location, Entry: file.Entry})
		}
	}
	if len(entries) == 0 {
		return skipped, nil
	}
	_, err := a.transfer.EnqueueBatch(transfer.EnqueueBatchRequest{
		Context: ctx, Owner: transfer.OwnerDesktop, Session: session,
		SourceRemote: sourceRemote, TargetPath: target, Entries: entries,
		ConflictPolicy: a.Preferences().ConflictPolicy,
	})
	return skipped, err
}

// SiteViewTransfers excludes temporary sessions and tasks owned by MCP.
func (a *App) SiteViewTransfers(id string) []TransferTask {
	return slices.DeleteFunc(a.Transfers().Tasks, func(task TransferTask) bool {
		return task.Owner != OwnerDesktop || task.ProfileID != id || task.Session.Temporary
	})
}

func (a *App) Transfers() TransferSnapshot                 { return a.transfer.Snapshot() }
func (a *App) TransferByID(id int) (TransferTask, bool)    { return a.transfer.Task(id) }
func (a *App) ViewTransfers(viewID string) []TransferTask  { return a.transfer.TasksForView(viewID) }
func (a *App) DetachedTransfers(views map[string]bool) int { return a.transfer.DetachedCount(views) }
func (a *App) AttachTransfers(ids []int, viewID string)    { a.transfer.AttachView(ids, viewID) }
func (a *App) ReconcileTransfers(views map[string]bool)    { a.transfer.ReconcileViews(views) }

func (a *App) ReattachTransfers(viewID string) {
	if viewID == "" {
		return
	}
	var ids []int
	for _, task := range a.Transfers().Tasks {
		if task.Owner == OwnerDesktop && task.RestoreID == viewID && task.ViewID != viewID {
			ids = append(ids, task.ID)
		}
	}
	if len(ids) > 0 {
		a.AttachTransfers(ids, viewID)
	}
}

func (a *App) DetachFileView(viewID string, ep profile.Endpoint) {
	a.transfer.DetachView(viewID)
	if !IsFTP(ep.Protocol) {
		return
	}
	for _, task := range a.Transfers().Tasks {
		if task.Owner == OwnerDesktop && (task.RestoreID == viewID || task.ViewID == viewID) {
			return
		}
	}
	a.conn.CloseGroup(conn.ScopeTerminal, viewID)
}

func (a *App) AcknowledgeTransferFailure(id int)    { a.transfer.AckFailureNotice(id) }
func (a *App) ClearFinishedTransfers(viewID string) { a.transfer.ClearFinished(viewID) }
func (a *App) ResumeTransfers(viewID string)        { a.transfer.ResumeAll(viewID) }
func (a *App) PauseTransfers(viewID string)         { a.transfer.PauseAll(viewID) }
func (a *App) PauseTransfer(id int) error           { return a.transfer.Pause(id, OwnerDesktop) }

func (a *App) ResumeTransfer(id int) error {
	if task, ok := a.transfer.Task(id); ok && task.Owner == OwnerDesktop {
		if a.SiteDeletionPending(task.ProfileID) {
			return ErrSiteDeletionInProgress
		}
		if task.CleanupPending {
			return a.transfer.Remove(id, OwnerDesktop)
		}
	}
	return a.transfer.Resume(id, OwnerDesktop)
}

func (a *App) RemoveTransfer(id int) error { return a.transfer.Remove(id, OwnerDesktop) }
