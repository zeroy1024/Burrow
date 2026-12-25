package filesview

import (
	"cmp"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type fileEntry struct {
	name, path         string
	size               int64
	dir                bool
	symlink            bool
	modified           time.Time
	permissions, owner string
}

func fileRows(items []app.FileItem) []fileEntry {
	rows := make([]fileEntry, len(items))
	for i, item := range items {
		rows[i] = fileEntry{name: item.Name, path: item.Path, size: item.Size, dir: item.Directory, symlink: item.Symlink, modified: item.Modified, permissions: item.Permissions, owner: item.Owner}
	}
	return rows
}
func fileItems(rows []fileEntry) []app.FileItem {
	items := make([]app.FileItem, len(rows))
	for i, row := range rows {
		items[i] = app.FileItem{Path: row.path, Entry: app.FileEntry{Name: row.name, Size: row.size, Directory: row.dir, Symlink: row.symlink, Modified: row.modified, Permissions: row.permissions, Owner: row.owner}}
	}
	return items
}

type filePaneEntriesCache struct {
	valid        bool
	hideDotfiles bool
	shownPath    string
	total        int
	path         string
	query        string
	raw          []fileEntry
	sort         ui.SortOrder
	sortBy       []ui.SortOrder
	entries      []fileEntry
	rows         *filePaneRowCache
}

type filePaneRowCache struct {
	entries []fileEntry
	locale  string
	kinds   []uikit.FileKind
	values  [][]string
}

func (c *filePaneRowCache) get(index int) (uikit.FileKind, []string) {
	if c == nil || index < 0 || index >= len(c.entries) {
		return uikit.FileRegular, nil
	}
	if c.values[index] == nil {
		c.kinds[index], c.values[index] = fileTableRowData(c.entries[index], c.locale)
	}
	return c.kinds[index], c.values[index]
}

type filePaneState struct {
	loading      bool
	errorText    locales.Text
	path         string
	remote       bool
	directories  map[string][]fileEntry
	entriesCache filePaneEntriesCache
	table        uikit.TableState
	scroll       ui.ScrollState
	focus        ui.Handle
	history      []string
	historyIndex int
	query        string
	searchOpen   bool
	search       ui.Handle
	reveal       string
	shownPath    string
	hoverFolder  string
	hoverStarted time.Time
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

func newFilePane(remote bool) *filePaneState {
	p := &filePaneState{
		remote:       remote,
		directories:  map[string][]fileEntry{},
		historyIndex: -1,
		table:        uikit.TableState{Cursor: -1, Sort: ui.SortOrder{Column: "name"}},
	}
	if !remote {
		p.path = "~"
	}
	return p
}

func (e fileEntry) hidden() bool {
	return strings.HasPrefix(e.name, ".") && e.name != "." && e.name != ".."
}

func (p *filePaneState) revealEntry(target string, hideDotfiles bool) {
	p.reveal, p.shownPath = "", ""
	p.table.Clear()
	for _, entry := range p.directories[p.path] {
		if entry.path == target {
			p.query, p.reveal = "", target
			if hideDotfiles && entry.hidden() {
				p.shownPath = target
			}
			p.table.Select(target)
			return
		}
	}
}

func (p *filePaneState) entries(hideDotfiles bool) []fileEntry {
	if p.shownPath != "" && (!hideDotfiles || !p.table.Selection.Has(p.shownPath)) {
		p.shownPath = ""
	}
	raw := p.directories[p.path]
	cache := &p.entriesCache
	sameRaw := len(raw) == len(cache.raw) && (len(raw) == 0 || &raw[0] == &cache.raw[0])
	if cache.valid && sameRaw && cache.path == p.path && cache.query == p.query &&
		cache.hideDotfiles == hideDotfiles && cache.shownPath == p.shownPath &&
		cache.sort == p.table.Sort && slices.Equal(cache.sortBy, p.table.SortBy) {
		return cache.entries
	}
	entries := make([]fileEntry, 0, len(raw))
	query := strings.ToLower(p.query)
	total := 0
	for _, entry := range raw {
		if hideDotfiles && entry.hidden() && entry.path != p.shownPath {
			continue
		}
		total++
		if query == "" || strings.Contains(strings.ToLower(entry.name), query) {
			entries = append(entries, entry)
		}
	}
	orders := p.table.SortBy
	if len(orders) == 0 && p.table.Sort.Column != "" {
		orders = []ui.SortOrder{p.table.Sort}
	}
	slices.SortStableFunc(entries, func(a, b fileEntry) int {
		if a.dir != b.dir {
			if a.dir {
				return -1
			}
			return 1
		}
		for _, order := range orders {
			var comparison int
			switch order.Column {
			case "size":
				comparison = cmp.Compare(a.size, b.size)
			case "modified":
				comparison = a.modified.Compare(b.modified)
			default:
				comparison = strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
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
	p.table.RetainRows(len(entries), func(i int) string { return entries[i].path })
	cache.hideDotfiles, cache.shownPath, cache.total = hideDotfiles, p.shownPath, total
	cache.valid, cache.path, cache.query, cache.raw = true, p.path, p.query, raw
	cache.sort, cache.sortBy = p.table.Sort, slices.Clone(p.table.SortBy)
	cache.entries, cache.rows = entries, nil
	return entries
}

func (p *filePaneState) rowCacheFor(entries []fileEntry, formatLocale string) *filePaneRowCache {
	cache := &p.entriesCache
	sameEntries := cache.rows != nil && cache.rows.locale == formatLocale &&
		len(cache.rows.entries) == len(entries) &&
		(len(entries) == 0 || &cache.rows.entries[0] == &entries[0])
	if sameEntries {
		return cache.rows
	}
	rows := &filePaneRowCache{
		entries: entries,
		locale:  formatLocale,
		kinds:   make([]uikit.FileKind, len(entries)),
		values:  make([][]string, len(entries)),
	}
	cache.rows = rows
	return rows
}

func (p *filePaneState) selection(hideDotfiles bool) []fileEntry {
	if p.table.Selection.Len() == 0 {
		return nil
	}
	return p.selectionFromEntries(p.entries(hideDotfiles))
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

func fileWritable(pane *filePaneState, target string) bool {
	if !pane.remote && target == app.LocalDrivesPath {
		return false
	}
	// ACLs and server permissions are authoritative at I/O time.
	return !pane.loading && target != ""
}

func (v *View) navigateFiles(session *fileSession, pane *filePaneState, target string) {
	v.queueDirectory(session, pane, fileNavigation{path: target, historyIndex: -1})
}

func (v *View) fileHistory(session *fileSession, pane *filePaneState, delta int) {
	index := pane.historyIndex + delta
	if index < 0 || index >= len(pane.history) {
		return
	}
	v.queueDirectory(session, pane, fileNavigation{path: pane.history[index], historyIndex: index})
}

func (v *View) renderConnectionPage(c *ui.Context, session *fileSession) {
	message := locales.T("messageSessionDisconnected")
	switch session.state {
	case connConnecting:
		message = locales.T("messageConnectingTo") + session.endpoint.Name + "…"
	case connFailed:
		message = locales.T("messageConnectionFailed")
	}
	props := uikit.EmptyProps{
		Kind:   uikit.EmptyConnection,
		Icon:   uikit.IconSVG(uikit.IconFiles),
		Title:  message,
		Error:  session.errorText.String(),
		Detail: session.endpoint.User + "@" + session.endpoint.Host,
	}
	if session.state != connConnecting {
		props.Action = locales.T("messageReconnect")
	}
	parts := uikit.EmptyState(c, props)
	if props.Action != "" {
		parts.Action.OnClick(func() { v.reconnectSession(session) })
	}
}

func (v *View) renderPanels(c *ui.Context, session *fileSession) {
	t := v.theme()

	area := uikit.FilePanels(c)
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyL) {
		v.ToggleLocalPane()
	}
	width := area.Bounds().W
	area.DrawOver(func(_ *ui.Painter, rect ui.Rect) {
		if rect.W != width {
			c.Invalidate()
		}
	})
	if width <= 0 {
		c.AnimationFrame()
		return
	}
	available := width - uikit.WorkspaceGap
	localWidth := max(t.Size.PaneMinLocal, min(available*v.ratio, available-t.Size.PaneMinRemote))
	// The remote pane keeps its minimum; on a narrow window the local drawer
	// clips rather than reflowing its contents during a spring or resize.
	canExpand := available >= t.Size.PaneMinLocal+t.Size.PaneMinRemote
	if !canExpand {
		localWidth = t.Size.PaneMinLocal
	}
	target := float32(0)
	if v.localOpen && canExpand {
		target = 1
	}
	localSpring := uikit.Spring(t.Motion.Spring.Displace)
	localSpring.Precision = 0.003
	if target == 0 {
		// Ease into the edge without a bounce. Stop once the remaining
		// travel is under half a point, independent of the split width.
		localSpring = ui.SpringOptions{Duration: t.Motion.Duration.Collapse, Precision: .5 / float64(localWidth+uikit.WorkspaceGap)}
	}
	if target == 1 && area.Settled("local-open") && area.Velocity("local-open") < 0 {
		// Clear any residual negative velocity left by the overshoot clamp below.
		localSpring.Velocity = 1e-6
	}
	motion := v.positionAnimation(ui.Animation{Spring: localSpring})
	progress := area.AnimateTo("local-open", target, motion)
	if target == 0 && progress == 1 && motion.Duration == 0 {
		area.Jump("local-open", 1-float32(localSpring.Progress(t.Motion.Duration.FrameInterval/2)))
		progress = area.AnimateTo("local-open", target, motion)
	}
	if target == 0 && progress < 0 {
		progress = area.Jump("local-open", 0)
	}
	opacity := t.Opacity.RevealFrom + (1-t.Opacity.RevealFrom)*min(max(progress, 0), 1)
	if v.reduceMotion(c) {
		opacity = uikit.Visual(area, "local-fade", target, t.Motion.Duration.Focus)
	}
	area.Children(func() {
		if target == 1 && area.Settled("local-open") {
			divider := uikit.FileDivider(c, localWidth).ZIndex(1)
			dx, _, dragging := divider.Dragged()
			dx += uikit.DividerKeyDelta(divider, ui.KeyLeft, ui.KeyRight)
			// The window may temporarily constrain the preferred split.
			// Only an actual movement should replace its saved ratio.
			resized := min(max(localWidth+dx, t.Size.PaneMinLocal), available-t.Size.PaneMinRemote)
			if divider.DoubleClicked() {
				v.ratio = t.Opacity.SplitDefaultRatio
				v.resizing = true
			} else if resized != localWidth {
				v.ratio = resized / available
				v.resizing = true
			}
			if v.resizing && !dragging {
				v.resizing = false
				v.saveFilePreferences()
			}
			localWidth = min(max(available*v.ratio, t.Size.PaneMinLocal), available-t.Size.PaneMinRemote)
			divider.Left(localWidth).Range(float64(t.Size.PaneMinLocal), float64(available-t.Size.PaneMinRemote), float64(localWidth))
			uikit.StyleFileDivider(c, divider, dragging)
		}
		remoteLeft := max(progress, 0) * (localWidth + uikit.WorkspaceGap)
		remoteTargetWidth := width
		if target == 1 {
			remoteTargetWidth -= localWidth + uikit.WorkspaceGap
		}
		localVisible := target != 0 || !area.Settled("local-open") || v.reduceMotion(c) && opacity > 0
		localOverlay := v.reduceMotion(c) && target == 0 && opacity > 0
		localPane := func() {
			x := -(1 - progress) * (localWidth + uikit.WorkspaceGap)
			if v.reduceMotion(c) {
				x = 0
			}
			local := ui.Box(c).Key("local-card").Absolute().Left(x).Top(0).Bottom(0).
				Width(localWidth).Opacity(opacity)
			local.Children(func() {
				if target == 1 {
					ui.Box(c).Key("local-content").Fill().Transition(ui.ElementTransition{
						Colors: true, Duration: t.Motion.Duration.Focus, Exit: &ui.Motion{},
					}).Children(func() { v.renderPane(c, session, session.local, localWidth, localWidth) })
				}
			})
		}
		if localVisible && !localOverlay {
			localPane()
		}
		ui.Box(c).Key("remote-card").Absolute().Left(remoteLeft).Right(0).Top(0).Bottom(0).Children(func() {
			v.renderPane(c, session, session.remote, remoteTargetWidth, width-remoteLeft)
		})
		if localVisible && localOverlay {
			localPane()
		}
	})
}

func (v *View) renderPane(c *ui.Context, session *fileSession, pane *filePaneState, targetWidth, displayedWidth float32) {
	t := v.theme()
	compact := targetWidth < t.Size.FileCompactWidth
	columns := fileTableColumns(t, compact)
	paneTitle := locales.T("messageLocalFiles")
	if pane.remote {
		paneTitle = locales.T("messageRemoteFiles")
	}
	card := uikit.FilePane(c, pane, paneTitle, &pane.focus, v.activeRemote == pane.remote)
	if card.FocusWithin() {
		v.activeRemote = pane.remote
	}
	if card.Clicked() {
		v.activeRemote = pane.remote
		pane.focus.Focus()
	}
	v.handlePaneKeys(card, session, pane)
	headHeight := t.Size.FileToolbar + t.Size.ListRow
	footerHeight := t.Size.StatusBar
	var folderTarget string
	card.Children(func() {
		entries := pane.entries(v.hideDotfiles)
		rows := pane.rowCacheFor(entries, v.formatLocale())
		selection := pane.selectionFromEntries(entries)
		menu := v.paneMenu(session, pane, selection)
		var backdrop func(int) uikit.TableBackdropRow
		if v.translucencyEnabled() {
			backdrop = func(index int) uikit.TableBackdropRow {
				entry := rows.entries[index]
				kind, values := rows.get(index)
				return uikit.TableBackdropRow{
					Values: values,
					Leading: func(p *ui.Painter, rect ui.Rect) {
						uikit.PaintFileIcon(p, rect, kind, entry.name, uikit.FileIconProps{
							Selected: pane.table.Selection.Has(entry.path),
							Focused:  v.activeRemote == pane.remote,
						})
					},
				}
			}
		}
		table := uikit.DataTable(c.Key("file-scroll"), &pane.table, &pane.scroll, columns, uikit.TableProps{
			Count:             len(entries),
			HeaderHeight:      headHeight,
			FooterHeight:      footerHeight,
			Width:             displayedWidth,
			Focused:           v.activeRemote == pane.remote,
			Zebra:             true,
			CustomDragPreview: true,
			Label:             paneTitle,
			Key:               func(index int) string { return entries[index].path },
			RowLabel:          func(index int) string { return entries[index].name },
			Reveal:            pane.reveal,
			Underlay:          func() { v.renderScrollEdge(c, headHeight, false); v.renderScrollEdge(c, footerHeight, true) },
			Backdrop:          backdrop,
		}, func(row uikit.TableRow, table uikit.TableParts) {
			if row.DragHandle.Clicked() || row.DragHandle.RightClicked() {
				selection = pane.selectionFromEntries(entries)
				menu = v.paneMenu(session, pane, selection)
			}
			kind, values := rows.get(row.Index)
			if target := v.renderRow(c, session, pane, entries[row.Index], selection, menu, kind, values, row, table); target != "" {
				folderTarget = target
			}
		}, func() {
			message := locales.T("messageThisFolderIsEmpty")
			if pane.loading {
				message = locales.T("messageReadingDirectory")
			} else if !pane.errorText.Empty() {
				message = pane.errorText.String()
			} else if pane.query != "" && pane.entriesCache.total > 0 {
				message = locales.T("messageNoMatchingResults")
			}
			uikit.EmptyMessage(c, message, uikit.EmptyFolder).PassThrough()
		})
		pane.reveal = ""
		if card.Focused() {
			table.Root.Focus()
		}
		if table.Open >= 0 && table.Open < len(entries) {
			entry := entries[table.Open]
			if entry.dir {
				v.navigateFiles(session, pane, entry.path)
			} else if entry.symlink {
				v.queueDirectory(session, pane, fileNavigation{path: entry.path, historyIndex: -1, link: &entry})
			} else {
				v.setDialog(&fileActionDialog{session: session, pane: pane, kind: "preview", preview: entry})
			}
		}
		if table.Preview >= 0 && table.Preview < len(entries) && v.drag == nil {
			v.setDialog(&fileActionDialog{session: session, pane: pane, kind: "preview", preview: entries[table.Preview]})
		}
		if table.Delete >= 0 && pane.table.Selection.Len() > 0 && fileWritable(pane, pane.path) {
			v.setDialog(&fileActionDialog{session: session, pane: pane, kind: "delete"})
		}
		ui.Column(c).Absolute().Top(0).Left(0).Right(0).PassThrough().Children(func() {
			v.renderToolbar(c, session, pane, compact)
		})
		v.renderStatus(c, session, pane, compact)
	})
	v.handleDropTarget(c, card, session, pane, pane.path, folderTarget == "")
	if folderTarget == "" {
		pane.hoverFolder = ""
	}
	if folderTarget != "" {
		if pane.hoverFolder != folderTarget {
			pane.hoverFolder, pane.hoverStarted = folderTarget, c.Now()
		}
		if c.Now().Sub(pane.hoverStarted) >= t.Motion.Duration.AutoExpand {
			v.navigateFiles(session, pane, folderTarget)
			pane.hoverFolder = ""
		} else {
			c.After(t.Motion.Duration.AutoExpand - c.Now().Sub(pane.hoverStarted))
		}
	}
}

func (v *View) renderToolbar(c *ui.Context, session *fileSession, pane *filePaneState, compact bool) {
	t := v.theme()
	uikit.FilePaneHeader(c).Children(func() {
		if pane.remote {
			label := locales.T("messageShowLocalPane")
			if v.localOpen {
				label = locales.T("messageHideLocalPane")
			}
			toggle := uikit.PaneToggle(c, &v.localOpen, uikit.PaneToggleProps{
				Label:    label,
				Icon:     uikit.IconSVG(uikit.IconSidebar),
				IconOn:   uikit.IconSVG(uikit.IconSidebarClose),
				Shortcut: uikit.ShortcutDisplay("Cmd+Shift+L"),
			})
			if toggle.Changed() {
				if !v.localOpen {
					v.activeRemote = true
				}
				v.saveFilePreferences()
			}
		}
		v.renderPaneLabel(c, pane)
		backBinding, forwardBinding := "Alt+Left", "Alt+Right"
		if runtime.GOOS == "darwin" {
			backBinding, forwardBinding = "Cmd+Left", "Cmd+Right"
		}
		history := uikit.HistoryButtons(
			c,
			pane.historyIndex > 0,
			pane.historyIndex+1 < len(pane.history),
			uikit.IconSVG(uikit.IconArrowLeft),
			uikit.IconSVG(uikit.IconArrowRight),
			uikit.HistoryButtonProps{
				BackShortcut:    uikit.ShortcutDisplay(backBinding),
				ForwardShortcut: uikit.ShortcutDisplay(forwardBinding),
			},
		)
		history.Back.OnClick(func() { v.fileHistory(session, pane, -1) })
		history.Forward.OnClick(func() { v.fileHistory(session, pane, 1) })
		if compact {
			pane.searchOpen = pane.searchOpen || pane.query != "" || pane.search.Focused(c)
			v.renderSearchSlot(c, session, pane)
			label := locales.T("messageSearchCurrentFolder")
			if pane.searchOpen {
				label = locales.T("messageCloseSearch")
			}
			uikit.IconButton(c, uikit.IconSVG(uikit.IconSearch), uikit.IconButtonProps{
				Key:   "file-search-toggle",
				Label: label,
			}).Expanded(pane.searchOpen).OnClick(func() {
				pane.searchOpen = !pane.searchOpen
				if pane.searchOpen {
					pane.search.Focus()
					c.AnimationFrame()
				} else {
					pane.query = ""
					pane.focus.Focus()
				}
			})
		} else {
			v.renderBreadcrumbs(c, session, pane)
			v.renderSearchInput(c, pane).Width(t.Size.FileSearchWidth)
			pane.searchOpen = false
		}
		if pane.remote {
			uikit.IconButton(c, uikit.IconSVG(uikit.IconUpload), uikit.IconButtonProps{
				Label: locales.T("messageUploadFiles"),
			}).OnClick(func() { v.chooseUpload(session) })
		}
		uikit.IconButton(c, uikit.IconSVG(uikit.IconFolderPlus), uikit.IconButtonProps{
			Label:    locales.T("messageNewFolder"),
			Disabled: !fileWritable(pane, pane.path),
		}).OnClick(func() {
			v.setDialog(&fileActionDialog{session: session, pane: pane, kind: "mkdir", name: locales.T("messageNewFolder")})
		})
		uikit.IconButton(c, uikit.IconSVG(uikit.IconRefresh), uikit.IconButtonProps{
			Label: locales.T("messageRefresh"),
		}).OnClick(func() { v.refreshPane(session, pane) })
		uikit.MenuOn(
			c,
			uikit.IconButton(c, uikit.IconSVG(uikit.IconMore), uikit.IconButtonProps{Label: locales.T("messageMoreFileActions")}),
			v.paneMenu(session, pane, pane.selection(v.hideDotfiles)),
			v.motion(c),
		)
	})
}

func (v *View) renderSearchSlot(c *ui.Context, session *fileSession, pane *filePaneState) {
	t := v.theme()
	slot := ui.Row(c).Key("file-location-search").Grow(1).MinWidth(0).Height(t.Size.ControlMd).ClipX()
	target := float32(0)
	if pane.searchOpen {
		target = 1
	}
	progress := slot.AnimateTo("search-open", target, v.positionAnimation(ui.Animation{
		Duration: t.Motion.Duration.Focus,
		Ease:     uikit.Easing(t.Motion.Easing.Search),
	}))
	reduced := v.reduceMotion(c)
	transition := ui.ElementTransition{Colors: true, Duration: t.Motion.Duration.Focus, Enter: &ui.Motion{}, Exit: &ui.Motion{}}
	slot.Children(func() {
		location := ui.Box(c).Key("file-location").WidthPercent((1 - progress) * 100).Shrink(0).
			Height(t.Size.ControlMd).MinWidth(0).ClipX().PassThrough()
		search := ui.Box(c).Key("file-search").WidthPercent(progress * 100).Shrink(0).
			Height(t.Size.ControlMd).MinWidth(0).ClipX().PassThrough()
		if reduced {
			location.Absolute().Top(0).Left(0).WidthPercent(100)
			search.Absolute().Top(0).Left(0).WidthPercent(100)
		}
		location.Children(func() {
			if !pane.searchOpen {
				ui.Box(c).Key("location-content").Fill().Transition(transition).
					Children(func() { v.renderBreadcrumbs(c, session, pane) })
			}
		})
		search.Children(func() {
			if pane.searchOpen {
				ui.Box(c).Key("search-content").Fill().Transition(transition).
					Children(func() { v.renderSearchInput(c, pane).Fill() })
			}
		})
	})
}

func (v *View) renderSearchInput(c *ui.Context, pane *filePaneState) ui.Element {
	t := v.theme()
	focused := pane.search.Focused(c)
	parts := uikit.SearchField(c.Key("file-query"), &pane.query, uikit.SearchProps{
		Variant:     uikit.SearchFilter,
		Height:      t.Size.ControlMd,
		Handle:      &pane.search,
		Label:       locales.T("messageSearchCurrentFolder"),
		Placeholder: locales.T("messageSearchFiles"),
	})
	// Compact mode moves the input into the breadcrumb slot, changing its UI identity.
	if focused && !parts.Input.Focused() {
		parts.Input.Focus()
	}
	return parts.Root.MinWidth(0)
}

func (v *View) renderPaneLabel(c *ui.Context, pane *filePaneState) {
	label := locales.T("messageLocal")
	if pane.remote {
		label = locales.T("messageRemote")
	}
	uikit.PaneLabel(c, label, v.localOpen, v.activeRemote == pane.remote)
}

func fileBreadcrumbSegments(remote bool, endpointName, location string) []uikit.PathSegment {
	if remote {
		segments := []uikit.PathSegment{{Label: endpointName, Target: "/"}}
		current := "/"
		for _, part := range strings.Split(strings.Trim(location, "/"), "/") {
			if part != "" {
				current = path.Join(current, part)
				segments = append(segments, uikit.PathSegment{Label: part, Target: current})
			}
		}
		return segments
	}
	return localBreadcrumbSegments(location, string(filepath.Separator), filepath.VolumeName(location), locales.T("messageThisComputer"))
}

func localBreadcrumbSegments(location, sep, vol, computerLabel string) []uikit.PathSegment {
	if location == app.LocalDrivesPath {
		return []uikit.PathSegment{{Label: computerLabel, Target: app.LocalDrivesPath}}
	}
	segments := []uikit.PathSegment{}
	if vol != "" {
		segments = append(segments, uikit.PathSegment{Label: computerLabel, Target: app.LocalDrivesPath})
		rest := strings.TrimPrefix(location, vol)
		rootTarget := vol
		if strings.HasPrefix(rest, sep) || strings.HasPrefix(rest, "/") {
			rootTarget = vol + sep
		}
		label := rootTarget
		if strings.HasPrefix(vol, sep+sep) || strings.HasPrefix(vol, "//") {
			label = vol
		}
		segments = append(segments, uikit.PathSegment{Label: label, Target: rootTarget})
		current := rootTarget
		for _, part := range strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || (len(sep) == 1 && r == rune(sep[0])) }) {
			if strings.HasSuffix(current, sep) || strings.HasSuffix(current, "/") {
				current += part
			} else {
				current += sep + part
			}
			segments = append(segments, uikit.PathSegment{Label: part, Target: current})
		}
		return segments
	}
	current := ""
	// Preserve the local root: relative breadcrumb targets would otherwise
	// resolve against the application's working directory instead of pane.path.
	if strings.HasPrefix(location, sep) || strings.HasPrefix(location, "/") {
		current = sep
	}
	for _, part := range strings.FieldsFunc(location, func(r rune) bool { return r == '/' || (len(sep) == 1 && r == rune(sep[0])) }) {
		if current == "" {
			current = part
		} else if strings.HasSuffix(current, sep) || strings.HasSuffix(current, "/") {
			current += part
		} else {
			current += sep + part
		}
		segments = append(segments, uikit.PathSegment{Label: part, Target: current})
	}
	if len(segments) == 0 {
		segments = append(segments, uikit.PathSegment{Label: sep, Target: sep})
	}
	return segments
}

func (v *View) renderBreadcrumbs(c *ui.Context, session *fileSession, pane *filePaneState) {
	segments := fileBreadcrumbSegments(pane.remote, session.endpoint.Name, pane.path)
	icon := uikit.IconSVG(uikit.IconLaptop)
	if pane.remote {
		icon = uikit.IconSVG(uikit.IconServer)
	}
	displayPath := pane.path
	if !pane.remote && pane.path == app.LocalDrivesPath {
		displayPath = locales.T("messageThisComputer")
	}
	bar := uikit.PathBar(c, uikit.PathBarProps{
		Motion:    v.motion(c),
		Path:      displayPath,
		Segments:  segments,
		Icon:      icon,
		Separator: uikit.IconSVG(uikit.IconArrowRight),
	})
	if bar.Chosen {
		v.navigateFiles(session, pane, bar.Target)
	}
}

func fileTableColumns(t *theme.Theme, compact bool) []uikit.Column {
	columns := []uikit.Column{
		{ID: "name", Title: locales.T("commonName"), SortLabel: locales.T("messageSortByName"), MinWidth: t.Size.FileNameMinWidth, LeadingWidth: t.Size.Icon + t.Space.LG, MiddleEllipsis: true, Sortable: true},
		{ID: "size", Title: locales.T("messageSize"), SortLabel: locales.T("messageSortBySize"), Width: t.Size.FileSizeWidth, MinWidth: t.Size.FileSizeWidth, Align: uikit.AlignEnd, Sortable: true, TextStyle: uikit.ColumnMetadata},
		{ID: "modified", Title: locales.T("messageModified"), SortLabel: locales.T("messageSortByModifiedDate"), Width: t.Size.FileDateWidth, MinWidth: t.Size.FileDateWidth, Sortable: true, TextStyle: uikit.ColumnMetadata},
		{ID: "permissions", Title: locales.T("messagePermissions"), SortLabel: locales.T("messageSortByPermissions"), Width: t.Size.FilePermissionsWidth, MinWidth: t.Size.FilePermissionsWidth, TextStyle: uikit.ColumnMonoMetadata},
		{ID: "owner", Title: locales.T("messageOwner"), SortLabel: locales.T("messageSortByOwner"), Width: t.Size.FileOwnerWidth, MinWidth: t.Size.FileOwnerWidth, TextStyle: uikit.ColumnMetadata},
	}
	if compact {
		return columns[:3]
	}
	return columns
}

func (v *View) renderRow(
	c *ui.Context,
	session *fileSession,
	pane *filePaneState,
	entry fileEntry,
	selection []fileEntry,
	menu []uikit.MenuEntry,
	kind uikit.FileKind,
	values []string,
	tableRow uikit.TableRow,
	table uikit.TableParts,
) string {
	t := v.theme()
	row := tableRow.Element
	handle := tableRow.DragHandle
	canDrag := pane.remote || pane.path != app.LocalDrivesPath
	if canDrag {
		drag := ui.Local(handle, "file-drag-source", func() fileDrag { return fileDrag{} })
		if v.drag != drag && !handle.Dragging() {
			v.flushFileDrag(drag)
			dragEntries := selection
			if !pane.table.Selection.Has(entry.path) {
				dragEntries = []fileEntry{entry}
			}
			*drag = fileDrag{session: session, remote: pane.remote, entries: dragEntries}
		}
		handle.Drag(*drag)
		handle.HandleInput(func(event ui.InputEvent) bool {
			if event.Kind == ui.InputPointerDown && event.Button == 0 {
				if v.drag != drag {
					prev := v.drag
					v.drag = drag
					v.flushFileDrag(prev)
				}
			}
			return false
		})
		if handle.Dragging() {
			v.drag, v.dragSeen, v.dragActive = drag, true, true
		} else if v.drag == drag && handle.Pressed() {
			v.drag, v.dragSeen = drag, true
		}
		if drag := v.drag; drag != nil && drag.session == session && drag.remote == pane.remote &&
			slices.ContainsFunc(drag.entries, func(source fileEntry) bool { return source.path == entry.path }) {
			row.Opacity(t.Opacity.DragSource)
		}
	}
	uikit.ContextMenuOn(
		tableRow.Context,
		handle,
		menu,
		uikit.MotionOverride(v.reduceMotion(tableRow.Context)),
	)
	row.Children(func() {
		uikit.FileIcon(c, kind, entry.name, uikit.FileIconProps{Selected: tableRow.Selected, Focused: tableRow.Focused})
		table.Cells(c, values)
	})
	if entry.dir {
		return v.handleDropTarget(c, row, session, pane, entry.path, true)
	}
	return ""
}

func fileTableRowData(entry fileEntry, formatLocale string) (uikit.FileKind, []string) {
	kind, size := uikit.FileRegular, "—"
	if entry.dir {
		kind = uikit.FileDirectory
	} else {
		size = transferBytes(entry.size)
	}
	modified := "—"
	if !entry.modified.IsZero() {
		modified = i18n.FormatDate(formatLocale, entry.modified, i18n.DateOptions{Skeleton: "MMMdjm"})
	}
	return kind, []string{
		entry.name,
		size,
		modified,
		entry.permissions,
		entry.owner,
	}
}

func (v *View) paneMenu(session *fileSession, pane *filePaneState, selection []fileEntry) []uikit.MenuEntry {
	label, icon := locales.T("messageUploadSelectedItems"), uikit.IconUpload
	target := session.remote
	if pane.remote {
		label, icon = locales.T("messageDownloadSelectedItems"), uikit.IconDownload
		target = session.local
	}
	writable := fileWritable(pane, pane.path)
	canTransfer := len(selection) > 0 &&
		(pane.remote || pane.path != app.LocalDrivesPath) &&
		(!pane.remote || target.path != app.LocalDrivesPath)
	entries := []uikit.MenuEntry{
		{
			ID:       "transfer",
			Label:    label,
			Icon:     icon,
			Disabled: !canTransfer,
			OnChoose: func() {
				if pane.remote {
					v.localOpen = true
				}
				v.requestFileTransfer(fileDrag{session: session, remote: pane.remote, entries: selection}, target, target.path)
			},
		},
		{ID: "transfer-divider", Separator: true},
		{
			ID:       "mkdir",
			Label:    locales.T("messageNewFolder"),
			Icon:     uikit.IconFolder,
			Disabled: !writable,
			OnChoose: func() {
				v.setDialog(&fileActionDialog{session: session, pane: pane, kind: "mkdir", name: locales.T("messageNewFolder")})
			},
		},
		{
			ID:       "rename",
			Label:    locales.T("messageRename"),
			Icon:     uikit.IconEdit,
			Disabled: len(selection) != 1 || !writable,
			OnChoose: func() {
				v.setDialog(&fileActionDialog{session: session, pane: pane, kind: "rename", name: selection[0].name, original: selection[0].name})
			},
		},
		{
			ID:       "copy-path",
			Label:    locales.T("messageCopyPath"),
			Icon:     uikit.IconCopy,
			Disabled: len(selection) != 1,
			OnChoose: func() { v.copyText(selection[0].path) },
		},
	}
	if !pane.remote {
		entries = append(entries,
			uikit.MenuEntry{ID: "local-divider", Separator: true},
			uikit.MenuEntry{
				ID:       "local-reveal",
				Label:    locales.T("messageShowInFileManager"),
				Icon:     uikit.IconFolder,
				Disabled: len(selection) != 1,
				OnChoose: func() { v.showInFolder(selection[0].path) },
			},
		)
	}
	showHidden := !v.hideDotfiles
	entries = append(entries,
		uikit.MenuEntry{ID: "toggle-hidden", Label: locales.T("messageShowHiddenFiles"), Icon: uikit.IconEye, Checked: &showHidden, OnChoose: v.toggleHiddenFiles},
		uikit.MenuEntry{ID: "danger-divider", Separator: true},
		uikit.MenuEntry{
			ID:       "delete",
			Label:    locales.T("messageDeleteSelectedItems"),
			Icon:     uikit.IconTrash,
			Danger:   true,
			Disabled: len(selection) == 0 || !writable,
			OnChoose: func() {
				v.setDialog(&fileActionDialog{session: session, pane: pane, kind: "delete"})
			},
		},
	)
	return entries
}

func (v *View) handlePaneKeys(card ui.Element, session *fileSession, pane *filePaneState) {
	if card.Shortcut(0, ui.KeyTab) && v.localOpen {
		target := session.local
		if !pane.remote {
			target = session.remote
		}
		v.activeRemote = target.remote
		target.focus.Focus()
	}
	navMod := ui.Alt
	if runtime.GOOS == "darwin" {
		navMod = ui.Cmd
	}
	if card.Shortcut(navMod, ui.KeyLeft) {
		back := func() { v.fileHistory(session, pane, -1) }
		if !v.deferDragAction(back) {
			back()
		}
	}
	if card.Shortcut(navMod, ui.KeyRight) {
		forward := func() { v.fileHistory(session, pane, 1) }
		if !v.deferDragAction(forward) {
			forward()
		}
	}
}

func (v *View) renderStatus(c *ui.Context, session *fileSession, pane *filePaneState, compact bool) {
	t := v.theme()
	selection := pane.selection(v.hideDotfiles)
	var total int64
	for _, entry := range selection {
		total += entry.size
	}
	count := uikit.FormatSelection(len(pane.entriesCache.entries), len(selection), total)
	items := []string{}
	source := ""
	if !compact || !pane.remote {
		source = locales.T("messageThisComputer")
		if pane.remote {
			source = session.endpoint.User + "@" + session.endpoint.Name
		}
	}
	showProtocol := pane.remote && !compact
	if !showProtocol {
		items = append(items, count)
	}
	leadingSVG := uikit.IconSVG(uikit.IconLaptop)
	if pane.remote {
		leadingSVG = uikit.IconSVG(uikit.IconLock)
	}
	footer := uikit.FilePaneFooter(c, uikit.FooterProps{
		LeadingSVG: leadingSVG,
		Source:     source,
		Items:      items,
		NoDividers: true,
	}).FontSize(t.Font.Size.Footnote)
	footer.Children(func() {
		if showProtocol {
			protocol := "SFTP"
			if isFTPProtocol(session.endpoint.Protocol) {
				protocol = "FTP"
			}
			uikit.ProtocolBadge(c, protocol)
			uikit.Text(c, count, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).
				FontSize(t.Font.Size.Footnote).TextColor(uikit.Color(t.Color.Text.Secondary)).SingleLine().MinWidth(0)
		}
		ui.Spacer(c)
	})
}

func (v *View) handleDropTarget(c *ui.Context, element ui.Element, session *fileSession, pane *filePaneState, directory string, decorate bool) string {
	if v.drag != nil && v.drag.cancelRequested() {
		return ""
	}
	t := v.theme()
	drag, over := ui.DragOver[fileDrag](element)
	external := pane.remote && element.FileDragOver()
	valid := over && drag.remote != pane.remote && drag.session == session
	writable := fileWritable(pane, directory)
	if source, dropped := ui.Drop[fileDrag](element); dropped && source.session == session && writable {
		v.requestFileTransfer(source, pane, directory)
	}
	if pane.remote {
		if paths := element.DroppedFiles(); len(paths) > 0 {
			v.uploadLocalPaths(session, paths, directory)
		}
	}
	if !(valid || external) || !decorate {
		return ""
	}
	if !writable {
		uikit.Tip(c, element, locales.T("messageThisDirectoryIsNotWritable"))
		return ""
	}
	if directory != pane.path && pane.hoverFolder != directory {
		pane.hoverFolder, pane.hoverStarted = directory, c.Now()
	}
	hoverStarted := pane.hoverStarted
	reduced := v.reduceMotion(c)
	element.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if directory == pane.path {
			inset := t.Size.FocusRing
			box := ui.Rect{X: r.X + inset, Y: r.Y + inset, W: max(0, r.W-2*inset), H: max(0, r.H-2*inset)}
			uikit.DrawDropIndicator(p, box, uikit.DropIndicatorProps{
				Background:  uikit.Color(t.Color.Accent.Tint035),
				Border:      uikit.Color(t.Color.Accent.Indicator).Alpha(uikit.DropBorderAlpha),
				Radius:      theme.InsetRadius(t.Radius.Card, inset),
				BorderWidth: t.Size.FocusRing,
			})
		} else {
			uikit.DrawDropIndicator(p, r, uikit.DropIndicatorProps{
				Background:  uikit.Color(t.Color.Accent.Tint06),
				Border:      uikit.Color(t.Color.Accent.Indicator).Alpha(uikit.DropBorderAlpha),
				Radius:      theme.InsetRadius(t.Radius.Card, t.Space.XS),
				BorderWidth: 1.25,
			})
			uikit.DrawDropExpandBar(p, r, hoverStarted, reduced)
		}
	})
	if directory == pane.path {
		direction := "download"
		if pane.remote {
			direction = "upload"
		}
		label := locales.Named("filesDropTarget", "direction", direction, "target", directory)
		if valid {
			var total int64
			for _, entry := range drag.entries {
				total += entry.size
			}
			label += locales.Named("filesDropCount", "count", len(drag.entries), "size", transferBytes(total))
		}
		element.Children(func() {
			uikit.DropHint(c, label, t.Size.StatusBar+t.Space.MD)
		})
		return ""
	}
	return directory
}

func (v *View) chooseUpload(session *fileSession) {
	if v.deps.Dialogs == nil || session == nil {
		return
	}
	targetDir := session.remote.path
	opts := host.OpenFileOptions{
		Title:    locales.T("messageChooseFilesToUpload"),
		Multiple: true,
		Message:  locales.T("messageUploadToTheCurrentRemoteDirectory"),
	}
	v.deps.Dialogs.OpenFilesAsync(v.lifetimeCtx(), opts, func(paths []string, err error) {
		if err != nil {
			v.showToast(host.Toast{
				ID:         locales.T("messageUnableToOpenFilePicker") + err.Error(),
				Tone:       uikit.ToneDanger,
				TitleText:  locales.Key("messageUnableToOpenFilePicker2"),
				DetailText: locales.ErrorText(err),
			})
			return
		}
		if len(paths) == 0 || !slices.Contains(v.sessions, session) {
			return
		}
		v.uploadLocalPaths(session, paths, targetDir)
		v.markDirty()
	})
}

func (v *View) uploadLocalPaths(session *fileSession, paths []string, target string) {
	if len(paths) == 0 || session == nil {
		return
	}
	sources := slices.Clone(paths)
	ownerLabel := locales.T("messageThisComputer")
	ctx := v.lifetimeCtx()
	v.goWorker(func() {
		items, err := app.InspectLocalFiles(ctx, sources)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			v.runOnUI(func() {
				v.showToast(host.Toast{ID: locales.T("messageUnableToReadFileInformation") + err.Error(), Tone: uikit.ToneDanger, TitleText: locales.Key("messageUnableToReadFileInformation2"), DetailText: locales.ErrorText(err)})
				v.markDirty()
			})
			return
		}
		entries := fileRows(items)
		for i := range entries {
			entries[i].owner = ownerLabel
		}
		v.runOnUI(func() {
			if !slices.Contains(v.sessions, session) {
				return
			}
			v.requestFileTransfer(fileDrag{session: session, entries: entries}, session.remote, target)
			v.markDirty()
		})
	})
}

func (v *View) renderScrollEdge(c *ui.Context, height float32, bottom bool) {
	background := uikit.CardSurfaceBg(c, v.theme())
	edge := uikit.EdgeTop
	if bottom {
		edge = uikit.EdgeBottom
	}
	uikit.ScrollFade(c, edge, uikit.ScrollFadeProps{
		Height:      height,
		Background:  background,
		Translucent: v.translucencyEnabled(),
		Uniform:     true,
	})
}
