package desktop

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/persistence"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
	"github.com/zeroy1024/Burrow/internal/store"
	coretransfer "github.com/zeroy1024/Burrow/internal/transfer"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

type desktopLegacyCredentialStore struct{}

func (desktopLegacyCredentialStore) Get(account string) ([]byte, error) {
	value, err := legacyCredentialStore().Get(account)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, svccatalog.ErrLegacySecretNotFound
	}
	return value, err
}

type desktopConnPrompter struct {
	a *app
}

func (p desktopConnPrompter) PromptAuth(ctx context.Context, req svcconn.AuthPromptRequest) (svcconn.AuthPromptReply, error) {
	if p.a == nil || p.a.windowAtomic.Load() == nil {
		return svcconn.AuthPromptReply{}, svcconn.ErrCanceled
	}
	title := locales.FromText(req.Title)
	if title.Empty() {
		title = locales.Key("messageEnterSshPassword")
	}
	var detail locales.Text
	parts := make([]string, 0, 3)
	if s := locales.FromText(req.Detail).String(); s != "" {
		parts = append(parts, s)
	}
	if req.Instruction != "" {
		parts = append(parts, req.Instruction)
	}
	if req.Question != "" {
		parts = append(parts, req.Question)
	}
	if len(parts) > 0 {
		detail = locales.Raw(strings.Join(parts, "\n"))
	}
	answer := p.a.askSSH(ctx, &sshPrompt{
		address: req.Address,
		title:   title,
		detail:  detail,
		echo:    req.Echo,
	})
	return svcconn.AuthPromptReply{
		Accepted: answer.accepted,
		Secret:   answer.secret,
	}, nil
}

func (p desktopConnPrompter) PromptHostKey(ctx context.Context, req svcconn.HostKeyPromptRequest) (svcconn.HostKeyDecision, error) {
	if p.a == nil || p.a.windowAtomic.Load() == nil {
		return svcconn.HostKeyDecision{}, svcconn.ErrCanceled
	}
	title := locales.FromText(req.Title)
	if title.Empty() {
		title = locales.Key("messageTrustTheServerSHostKey")
	}
	answer := p.a.askSSH(ctx, &sshPrompt{
		address:     req.Hostname,
		title:       title,
		fingerprint: req.Fingerprint,
		keyType:     req.KeyType,
	})
	return svcconn.HostKeyDecision{Trusted: answer.accepted}, nil
}

func startupNoticeToast(notice *coreapp.StartupNotice) *uikit.ToastProps {
	if notice == nil {
		return nil
	}
	switch notice.ID {
	case "migration-rolled-back":
		return migrationRollbackNotice(notice.Err)
	case "migration-cleanup":
		return &uikit.ToastProps{
			ID:     "migration-cleanup",
			Title:  locales.Key("migrationCleanupFailed"),
			Detail: locales.ErrorText(notice.Err),
			Tone:   uikit.ToneWarning,
		}
	case "migration-imported":
		toast := &uikit.ToastProps{
			ID:     "migration-imported",
			Title:  locales.Key("migrationImported"),
			Detail: locales.Format(locales.Fn("migrationBackupLocation"), notice.BackupPath),
			Tone:   uikit.ToneSuccess,
		}
		if notice.Err != nil {
			toast.Tone = uikit.ToneWarning
			toast.Detail = locales.Format(locales.Fn("migrationBackupSyncFailed"), notice.BackupPath, notice.Err)
		}
		return toast
	default:
		return nil
	}
}

func (a *app) initCoreApp(directory string) *coreapp.App {
	core := coreapp.New(coreapp.Capabilities{
		DataDir:               directory,
		EnableMCP:             true,
		LegacyKeyStore:        legacyUnlockKeys(),
		LegacyCredentialStore: desktopLegacyCredentialStore{},
		Prompter:              desktopConnPrompter{a: a},
		AppVersion:            appVersion(),
		SupportedLocales:      []string{"zh-Hans", "en"},
		SyncGlobalTermTheme:   false,
		TransferOptions: &svctransfer.Options{
			OnPersist: a.persistCoreTransferPayload,
		},
	}, coreapp.DesktopProfile())
	a.core = core
	a.coreDirtyUnsub = core.SubscribeDirty(a.handleCoreDirty)
	return core
}

func (a *app) handleCoreDirty(topic coreapp.Topic) {
	if a.ctx != nil && a.ctx.Err() != nil {
		return
	}
	if topic.Has(coreapp.TopicMCP) {
		a.mcpDirty.Store(true)
	}
	if a.dirtyPending.Swap(true) {
		return
	}
	w := a.windowAtomic.Load()
	if w == nil {
		a.dirtyPending.Store(false)
		return
	}
	w.Update(func() {
		a.dirtyPending.Store(false)
		if a.ctx != nil && a.ctx.Err() != nil {
			return
		}
		if a.mcpDirty.Swap(false) {
			a.onCoreMCPDirty()
		}
		w.Invalidate()
		if a.tray.panel != nil {
			a.tray.panel.Invalidate()
		}
	})
}

func (a *app) syncCoreCatalogFromStore(ctx context.Context) {
	if a.core == nil || a.store == nil {
		return
	}
	if ctx == nil {
		ctx = a.ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	initial, err := svccatalog.ReadInitialData(ctx, a.store)
	if err != nil {
		return
	}
	_ = a.core.Catalog().Load(initial)
}

func (a *app) syncMCPApproverAttached(attached bool) {
	if a.mcpCtrl != nil {
		a.mcpCtrl.Approvals().SetInteractiveApproverAttached(attached)
	}
}

// transferMergeState coordinates durable SQLite transfer writes between
// desktop's UI transfer queue (MCP == nil) and core.Transfer() (OwnerMCP)
// while desktop's file transfer UI finishes migrating onto core.Transfer().
type transferMergeState struct {
	mu               sync.Mutex
	desktopSnap      *storedTransferQueue
	desktopPreserve  map[int]bool
	mcpSnap          *storedTransferQueue
	mcpPreserve      map[int]bool
	mcpTasks         []svctransfer.TaskSnapshot
	mcpPayloadLoaded bool
}

func (a *app) setDesktopTransferSnapshot(snap *storedTransferQueue, preserve map[int]bool) {
	a.transferMerge.mu.Lock()
	a.transferMerge.desktopSnap = snap
	a.transferMerge.desktopPreserve = preserve
	a.transferMerge.mu.Unlock()
}

func (a *app) persistCoreTransferPayload(ctx context.Context, payload svctransfer.PersistPayload) error {
	if a.core == nil || a.core.Store() == nil {
		return nil
	}
	a.transferMerge.mu.Lock()
	a.transferMerge.mcpSnap = payload.Snapshot
	a.transferMerge.mcpPreserve = payload.PreserveManifest
	a.transferMerge.mcpTasks = slices.Clone(payload.MCPTasks)
	a.transferMerge.mcpPayloadLoaded = true
	a.transferMerge.mu.Unlock()

	return a.saveMergedTransfers(ctx)
}

func (a *app) saveMergedTransfers(ctx context.Context) error {
	if a.core == nil {
		return nil
	}
	db := a.core.Store()
	if db == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	a.transferMerge.mu.Lock()
	desktopSnap := a.transferMerge.desktopSnap
	desktopPreserve := a.transferMerge.desktopPreserve
	mcpSnap := a.transferMerge.mcpSnap
	mcpPreserve := a.transferMerge.mcpPreserve
	mcpTasks := slices.Clone(a.transferMerge.mcpTasks)
	mcpLoaded := a.transferMerge.mcpPayloadLoaded
	a.transferMerge.mu.Unlock()

	if !mcpLoaded {
		if encoded, err := a.core.Transfer().EncodeSnapshot(); err == nil {
			mcpSnap = encoded
		}
		coreSnap := a.core.Transfer().Snapshot()
		mcpTasks = mcpTasks[:0]
		mcpPreserve = make(map[int]bool)
		for _, task := range coreSnap.Tasks {
			if task.Owner == svctransfer.OwnerMCP {
				mcpTasks = append(mcpTasks, task)
				if task.Active {
					mcpPreserve[task.ID] = true
				}
			}
		}
	}

	merged, preserve := mergeTransferQueues(mcpSnap, mcpPreserve, desktopSnap, desktopPreserve)
	if err := merged.Validate(); err != nil {
		return err
	}
	encoded, err := persistence.EncodeTransfers(merged)
	if err != nil {
		return err
	}
	for i := range encoded.Tasks {
		encoded.Tasks[i].PreserveManifest = preserve[encoded.Tasks[i].ID]
	}
	now := time.Now().UTC()
	owners := make([]store.MCPTask, 0, len(mcpTasks))
	for _, task := range mcpTasks {
		owners = append(owners, encodeCoreMCPTaskRow(task, now))
	}
	return a.core.PersistWriter().Submit(ctx, func(wctx context.Context) error {
		return db.SaveTransfersWithMCP(wctx, encoded, owners)
	})
}

func mergeTransferQueues(
	mcpSnap *storedTransferQueue,
	mcpPreserve map[int]bool,
	desktopSnap *storedTransferQueue,
	desktopPreserve map[int]bool,
) (*storedTransferQueue, map[int]bool) {
	out := &storedTransferQueue{
		Version:     4,
		Batches:     []storedTransferBatch{},
		Sessions:    []storedTransferSession{},
		Connections: []storedTransferConnection{},
		Tasks:       []storedTransferTask{},
	}
	outPreserve := map[int]bool{}
	usedBatches := map[int]bool{}
	usedTaskIDs := map[int]bool{}

	appendFiltered := func(src *storedTransferQueue, keep func(storedTransferTask) bool, preserveSrc map[int]bool) {
		if src == nil {
			return
		}
		out.NextID = max(out.NextID, src.NextID)
		out.NextBatchID = max(out.NextBatchID, src.NextBatchID)

		var keptTasks []storedTransferTask
		for _, task := range src.Tasks {
			if keep(task) {
				keptTasks = append(keptTasks, task)
			}
		}
		if len(keptTasks) == 0 {
			return
		}

		srcConns := make(map[int]storedTransferConnection, len(src.Connections))
		for _, c := range src.Connections {
			srcConns[c.ID] = c
		}
		srcSessions := make(map[int]storedTransferSession, len(src.Sessions))
		for _, s := range src.Sessions {
			srcSessions[s.ID] = s
		}
		srcBatches := make(map[int]storedTransferBatch, len(src.Batches))
		for _, b := range src.Batches {
			srcBatches[b.ID] = b
		}

		connMap := map[int]int{}
		sessionMap := map[int]int{}
		batchMap := map[int]int{}

		for _, task := range keptTasks {
			if usedTaskIDs[task.ID] {
				continue
			}
			usedTaskIDs[task.ID] = true

			newSessionID, ok := sessionMap[task.Session]
			if !ok {
				sess := srcSessions[task.Session]
				newConnID := 0
				if sess.Session.Connection > 0 {
					var connOK bool
					newConnID, connOK = connMap[sess.Session.Connection]
					if !connOK {
						conn := srcConns[sess.Session.Connection]
						newConnID = len(out.Connections) + 1
						conn.ID = newConnID
						out.Connections = append(out.Connections, conn)
						connMap[sess.Session.Connection] = newConnID
					}
				}
				newSessionID = len(out.Sessions) + 1
				sess.ID = newSessionID
				sess.Session.Connection = newConnID
				out.Sessions = append(out.Sessions, sess)
				sessionMap[task.Session] = newSessionID
			}

			newBatchID, ok := batchMap[task.Batch]
			if !ok {
				batch := srcBatches[task.Batch]
				newBatchID = batch.ID
				if newBatchID <= 0 || usedBatches[newBatchID] {
					out.NextBatchID++
					newBatchID = out.NextBatchID
				}
				usedBatches[newBatchID] = true
				batch.ID = newBatchID
				out.Batches = append(out.Batches, batch)
				batchMap[task.Batch] = newBatchID
			}

			task.Session = newSessionID
			task.Batch = newBatchID
			out.NextID = max(out.NextID, task.ID)
			out.NextBatchID = max(out.NextBatchID, newBatchID)
			out.Tasks = append(out.Tasks, task)
			if preserveSrc != nil && preserveSrc[task.ID] {
				outPreserve[task.ID] = true
			}
		}
	}

	appendFiltered(mcpSnap, func(t storedTransferTask) bool { return t.MCP != nil }, mcpPreserve)
	appendFiltered(desktopSnap, func(t storedTransferTask) bool { return t.MCP == nil }, desktopPreserve)
	return out, outPreserve
}

func encodeCoreMCPTaskRow(task svctransfer.TaskSnapshot, now time.Time) store.MCPTask {
	state := map[coretransfer.State]string{
		coretransfer.Queued:  "queued",
		coretransfer.Running: "running",
		coretransfer.Paused:  "paused",
		coretransfer.Done:    "completed",
		coretransfer.Failed:  "failed",
	}[task.State]
	if task.State == coretransfer.Failed && task.MCPOutcome != "" {
		state = task.MCPOutcome
	}
	if task.RemoveRequested {
		state = "cancelled"
		if task.Active {
			state = "cancel_requested"
		}
	}
	if task.MCPCleanupOnly {
		state = "cleanup_pending"
		if task.Active {
			state = "cleaning"
		} else if !task.HasTemporary {
			state = "completed"
		}
	}
	message := locales.FromText(task.ErrorText).String()
	if task.MCPCleanupOnly && state == "completed" {
		message = ""
	}
	done := max(task.Transferred, 0)
	total := max(task.Total, done)
	return store.MCPTask{
		ID:           task.ID,
		OperationID:  task.MCPOperationID,
		KeyID:        task.MCPKeyID,
		ConnectionID: task.MCPConnectionID,
		State:        state,
		Error:        message,
		Done:         done,
		Total:        total,
		CreatedAt:    task.MCPCreatedAt,
		UpdatedAt:    now,
	}
}
