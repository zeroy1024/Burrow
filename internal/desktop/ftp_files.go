package desktop

import (
	"cmp"
	"context"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/transfer"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

type fileEntry struct {
	name, path         string
	size               int64
	dir                bool
	symlink            bool
	modified           time.Time
	permissions, owner string
}

type filePaneState struct {
	loading      bool
	errorText    locales.Text
	path         string
	remote       bool
	directories  map[string][]fileEntry
	table        uikit.TableState
	scroll       ui.ScrollState
	focus        ui.Handle
	history      []string
	historyIndex int
	query        string
	searchOpen   bool
	search       ui.Handle
	reveal       string
	hoverFolder  string
	hoverStarted time.Time
}

type fileWorkspaceState struct {
	localOpen, activeRemote bool
	ratio                   float32
	localPaths              map[string]string
	resizing                bool
	notice                  *uikit.ToastProps
	dialog                  *fileActionDialog
	conflict                *fileConflict
	drag                    *fileDrag
	dragSeen                bool
}

type fileActionDialog struct {
	modal     uikit.ModalController
	busy      bool
	session   *fileSession
	pane      *filePaneState
	preview   fileEntry
	kind      string
	name      string
	original  string
	errorText locales.Text
}

type fileDrag struct {
	afterCancel       func()
	publishDirectory  func()
	publishDisconnect func()
	session           *fileSession
	remote            bool
	entries           []fileEntry
}

func (d *fileDrag) cancelRequested() bool {
	return d.afterCancel != nil || d.publishDirectory != nil || d.publishDisconnect != nil
}

type fileConflict struct {
	session      *fileSession
	sourceRemote bool
	entries      []fileEntry
	target       string
	index        int
	applyAll     bool
	choice       int
	ctx          context.Context
	reply        chan transferConflictChoice
	task         *transferTask
}

func newFilePane(remote bool) *filePaneState {
	p := &filePaneState{
		remote: remote, directories: map[string][]fileEntry{}, historyIndex: -1,
		table: uikit.TableState{Cursor: -1, Sort: ui.SortOrder{Column: "name"}},
	}
	if !remote {
		p.path = "~"
	}
	return p
}

func (p *filePaneState) entries() []fileEntry {
	entries := []fileEntry{}
	query := strings.ToLower(p.query)
	for _, entry := range p.directories[p.path] {
		if query == "" || strings.Contains(strings.ToLower(entry.name), query) {
			entries = append(entries, entry)
		}
	}
	slices.SortStableFunc(entries, func(a, b fileEntry) int {
		if a.dir != b.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		orders := p.table.SortBy
		if len(orders) == 0 && p.table.Sort.Column != "" {
			orders = []ui.SortOrder{p.table.Sort}
		}
		for _, order := range orders {
			comparison := strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
			switch order.Column {
			case "size":
				comparison = cmp.Compare(a.size, b.size)
			case "modified":
				comparison = a.modified.Compare(b.modified)
			}
			if order.Descending {
				comparison = -comparison
			}
			if comparison != 0 {
				return comparison
			}
		}
		return 0
	})
	return entries
}

func (p *filePaneState) selection() []fileEntry {
	if p.table.Selection.Len() == 0 {
		return nil
	}
	return p.selectionFromEntries(p.entries())
}

func (p *filePaneState) selectionFromEntries(entries []fileEntry) []fileEntry {
	count := p.table.Selection.Len()
	if count == 0 {
		return nil
	}
	selected := make([]fileEntry, 0, min(count, len(entries)))
	for _, entry := range entries {
		if p.table.Selection.Has(entry.path) {
			selected = append(selected, entry)
		}
	}
	return selected
}

func (a *app) navigateFiles(c *ui.Context, session *fileSession, pane *filePaneState, target string) {
	a.queueFileDirectory(session, pane, fileNavigation{path: target, historyIndex: -1})
}

func (a *app) fileHistory(c *ui.Context, session *fileSession, pane *filePaneState, delta int) {
	index := pane.historyIndex + delta
	if index < 0 || index >= len(pane.history) {
		return
	}
	a.queueFileDirectory(session, pane, fileNavigation{path: pane.history[index], historyIndex: index})
}

func fileWritable(pane *filePaneState, target string) bool {
	// ACLs and server permissions are authoritative at I/O time.
	return !pane.loading && target != ""
}

func (a *app) requestFileTransfer(c *ui.Context, drag fileDrag, target *filePaneState, directory string) {
	if drag.remote == target.remote || len(drag.entries) == 0 {
		return
	}
	a.enqueueFiles(c, drag.session, drag.remote, slices.Clone(drag.entries), directory)
}

func (a *app) resolveFileConflicts(c *ui.Context) {
	conflict := a.files.conflict
	if conflict == nil {
		return
	}
	if conflict.applyAll {
		conflict.task.Job.Batch.Policy.Store(int32(conflict.choice))
		a.persistTransfers()
	}
	select {
	case conflict.reply <- transferConflictChoice{choice: conflict.choice, applyAll: conflict.applyAll}:
	default:
	}
	a.transfers.conflicts = slices.DeleteFunc(a.transfers.conflicts, func(candidate *fileConflict) bool { return candidate == conflict })
	a.files.conflict = nil
	a.advanceTransferConflicts()
}

func (a *app) completeFileTransfer(task *transferTask) {
	view := task.View
	if view == nil || !slices.Contains(a.fileSessions, view) || !task.SourceRemote && !sameTransferView(view, task.Session) {
		return
	}
	pane := view.remote
	if task.SourceRemote {
		pane = view.local
	}
	if pane.remote && view.state != connected {
		return
	}
	a.refreshFilePane(view, pane)
}

func (a *app) revealTransferredFile(c *ui.Context, task *transferTask) {
	if task.SourceRemote {
		location, err := localFileLocation(transfer.Join(false, task.TargetPath, task.Entry.Name))
		if err != nil {
			uikit.Toast(
				c,
				uikit.ToastProps{ID: "transfer-reveal-error", Tone: uikit.ToneDanger, Title: locales.Deferred(
					locales.MessageUnableToLocateFile,
				), Detail: locales.ErrorText(
					err,
				)},
			)
			return
		}
		a.sshWorkers.Go(func() {
			_, err := os.Lstat(location)
			if a.ctx.Err() != nil {
				return
			}
			a.window.Update(func() {
				if err != nil {
					a.files.notice = &uikit.ToastProps{ID: "transfer-reveal-error", Tone: uikit.ToneDanger, Title: locales.Deferred(
						locales.MessageUnableToLocateFile,
					), Detail: locales.ErrorText(
						err,
					)}
					return
				}
				mygo.Shell.ShowItemInFolder(location)
			})
		})
		return
	}
	view := task.View
	if !sameTransferView(view, task.Session) || !slices.Contains(a.fileSessions, view) {
		view = nil
	}
	index := slices.Index(a.fileSessions, view)
	if view == nil {
		endpoint := task.Session.endpoint
		profile := hostID(slices.IndexFunc(a.hosts, func(candidate host) bool {
			return candidate.session.ID == endpoint.session.ID && candidate.protocol == endpoint.protocol
		}))
		view = a.newFileSession(profile, endpoint, task.Session.temporary || profile < 0, task.Session.connection)
		view.ftpSecret = task.Session.ftpSecret
		a.fileSessions = append(a.fileSessions, view)
		index = len(a.fileSessions) - 1
	}
	// A separate destination browser does not acquire this task's ownership.
	a.switchSection(sectionFiles)
	a.activeFile = index
	if view.state != connected && view.state != connecting {
		a.startFileSession(view, false)
	}
	pane := view.remote
	pane.reveal = transfer.Join(pane.remote, task.TargetPath, task.Entry.Name)
	pane.query = ""
	a.files.activeRemote = pane.remote
	a.queueFileDirectory(view, pane, fileNavigation{path: task.TargetPath, historyIndex: -1})
	pane.focus.Focus()
}
