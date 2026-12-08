package desktop

import (
	"github.com/egoist/mygo/i18n"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var (
	fileLaptopIcon    = uikit.IconSVG(uikit.IconLaptop)
	fileNewFolderIcon = uikit.IconSVG(uikit.IconFolderPlus)
	fileRefreshIcon   = uikit.IconSVG(uikit.IconRefresh)
	fileBackIcon      = uikit.IconSVG(uikit.IconArrowLeft)
	fileForwardIcon   = uikit.IconSVG(uikit.IconArrowRight)
	fileSidebarOnIcon = uikit.IconSVG(uikit.IconSidebarClose)
)

func (a *app) fileWorkspace(c *ui.Context) {
	t := theme.Current()
	workspace := uikit.FileWorkspace(c)
	a.splash.pose(c, workspace, splashMainPane)
	workspace.Children(func() {
		session := a.currentFileSession()
		if session == nil {
			uikit.EmptyState(c, uikit.EmptyProps{Kind: uikit.EmptyFiles, Icon: filesIcon,
				Title: locales.T("messageSelectASiteToBrowseRemoteFiles"), Detail: locales.T("messageOpenAnSftpFtpSessionFromTheSiteSidebar")})
		} else if session.state != connected {
			a.fileConnectionPage(c, session)
		} else {
			a.filePanels(c, session)
		}
		minFileHeight := t.Size.FileToolbar + t.Size.ListRow +
			t.Size.ListRow + t.Size.StatusBar
		a.transferDock(c, workspace.Bounds().H-minFileHeight-8)
	})
}

func (a *app) fileConnectionPage(c *ui.Context, session *fileSession) {
	message := locales.T("messageSessionDisconnected")
	switch session.state {
	case connecting:
		message = locales.T("messageConnectingTo") + session.endpoint.name + "…"
	case connectionFailed:
		message = locales.T("messageConnectionFailed")
	}
	props := uikit.EmptyProps{Kind: uikit.EmptyConnection, Icon: filesIcon, Title: message,
		Error: session.errorText.String(), Detail: session.endpoint.user + "@" + session.endpoint.address}
	if session.state != connecting {
		props.Action = locales.T("messageReconnect")
	}
	parts := uikit.EmptyState(c, props)
	if props.Action != "" {
		parts.Action.OnClick(func() { a.reconnectFileSession(session) })
	}
}

func (a *app) toggleLocalFiles(c *ui.Context) {
	if a.deferWorkspaceDragAction(func() { a.toggleLocalFiles(c) }) {
		return
	}
	a.files.localOpen = !a.files.localOpen
	if !a.files.localOpen {
		a.files.activeRemote = true
		if session := a.currentFileSession(); session != nil {
			session.remote.focus.Focus()
		}
	}
	a.saveFilePreferences(c)
}

func (a *app) filePanels(c *ui.Context, session *fileSession) {
	t := theme.Current()

	area := uikit.FilePanels(c)
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyL) {
		a.toggleLocalFiles(c)
	}
	width := area.Bounds().W
	if width <= 0 {
		c.AnimationFrame()
		return
	}
	available := width - 8
	localWidth := max(t.Size.PaneMinLocal, min(available*a.files.ratio, available-t.Size.PaneMinRemote))
	// The remote pane keeps its minimum; on a narrow window the local drawer
	// clips rather than reflowing its contents during a spring or resize.
	canExpand := available >= t.Size.PaneMinLocal+t.Size.PaneMinRemote
	if !canExpand {
		localWidth = t.Size.PaneMinLocal
	}
	target := float32(0)
	if a.files.localOpen && canExpand {
		target = 1
	}
	localSpring := uikit.Spring(t.Motion.Spring.Displace)
	localSpring.Precision = 0.003
	if target == 1 && area.Settled("local-open") && area.Velocity("local-open") < 0 {
		// Clear any residual negative velocity left by the overshoot clamp below.
		localSpring.Velocity = 1e-6
	}
	progress := area.AnimateTo("local-open", target, a.positionAnimation(ui.Animation{Spring: localSpring}))
	if target == 0 && progress < 0 {
		progress = area.Jump("local-open", 0)
	}
	opacity := t.Opacity.RevealFrom + (1-t.Opacity.RevealFrom)*min(max(progress, 0), 1)
	if a.reduceMotion(c) {
		opacity = uikit.Visual(area, "local-fade", target, t.Motion.Duration.Focus)
	}
	remoteLeft := max(progress, 0) * (localWidth + 8)
	remoteTargetWidth := width
	if target == 1 {
		remoteTargetWidth -= localWidth + 8
	}
	area.Children(func() {
		localVisible := target != 0 || !area.Settled("local-open") || a.reduceMotion(c) && opacity > 0
		localOverlay := a.reduceMotion(c) && target == 0 && opacity > 0
		localPane := func() {
			x := -(1 - progress) * (localWidth + 8)
			if a.reduceMotion(c) {
				x = 0
			}
			local := ui.Box(c).Key("local-card").Absolute().Left(x).Top(0).Bottom(0).
				Width(localWidth).Opacity(opacity)
			local.Children(func() {
				if target == 1 {
					ui.Box(c).Key("local-content").Fill().Transition(ui.ElementTransition{
						Duration: t.Motion.Duration.Focus, Exit: &ui.Motion{},
					}).Children(func() { a.filePane(c, session, session.local, localWidth) })
				}
			})
		}
		if localVisible && !localOverlay {
			localPane()
		}
		ui.Box(c).Key("remote-card").Absolute().Left(remoteLeft).Right(0).Top(0).Bottom(0).Children(func() {
			a.filePane(c, session, session.remote, remoteTargetWidth)
		})
		if localVisible && localOverlay {
			localPane()
		}
		if target == 1 && area.Settled("local-open") {
			divider := uikit.FileDivider(c, localWidth)
			dx, _, dragging := divider.Dragged()
			if dragging {
				a.files.ratio = min(max((localWidth+dx)/available, t.Size.PaneMinLocal/available), 1-t.Size.PaneMinRemote/available)
			}
			if a.files.resizing && !dragging {
				a.saveFilePreferences(c)
			}
			a.files.resizing = dragging
			if divider.DoubleClicked() {
				a.files.ratio = t.Opacity.SplitDefaultRatio
				a.saveFilePreferences(c)
			}
			if divider.Shortcut(0, ui.KeyLeft) {
				a.files.ratio = max(t.Size.PaneMinLocal/available, a.files.ratio-10/available)
				a.saveFilePreferences(c)
			}
			if divider.Shortcut(0, ui.KeyRight) {
				a.files.ratio = min(1-t.Size.PaneMinRemote/available, a.files.ratio+10/available)
				a.saveFilePreferences(c)
			}
			divider.Range(float64(t.Size.PaneMinLocal), float64(available-t.Size.PaneMinRemote), float64(localWidth))
			uikit.StyleFileDivider(c, divider, dragging)
		}
	})
}

func (a *app) filePane(c *ui.Context, session *fileSession, pane *filePaneState, targetWidth float32) {
	t := theme.Current()
	compact := targetWidth < t.Size.FileCompactWidth
	columns := fileTableColumns(t, compact)
	card := uikit.FilePane(
		c,
		pane,
		map[bool]string{true: locales.T("messageRemoteFiles"), false: locales.T("messageLocalFiles")}[pane.remote],
		&pane.focus,
		a.files.activeRemote == pane.remote,
	)
	if card.FocusWithin() {
		a.files.activeRemote = pane.remote
	}
	if card.Clicked() {
		a.files.activeRemote = pane.remote
		pane.focus.Focus()
	}
	a.filePaneKeys(c, card, session, pane)
	headHeight := t.Size.FileToolbar + t.Size.ListRow
	footerHeight := t.Size.StatusBar
	var folderTarget string
	card.Children(func() {
		entries := pane.entries()
		formatLocale := mygo.App.Region().FormatLocale(mygo.App.Locale())
		rows := pane.rowCacheFor(entries, formatLocale)
		selection := pane.selectionFromEntries(entries)
		menu := a.filePaneMenu(c, session, pane, selection)
		var backdrop func(int) uikit.TableBackdropRow
		if a.translucencyEnabled(c) {
			backdrop = func(index int) uikit.TableBackdropRow {
				entry := rows.entries[index]
				kind, values := rows.get(index)
				return uikit.TableBackdropRow{Values: values, Leading: func(p *ui.Painter, rect ui.Rect) {
					uikit.PaintFileIcon(p, rect, kind, entry.name, uikit.FileIconProps{
						Selected: pane.table.Selection.Has(entry.path), Focused: a.files.activeRemote == pane.remote,
					})
				}}
			}
		}
		table := uikit.DataTable(c.Key("file-scroll"), &pane.table, &pane.scroll, columns, uikit.TableProps{
			Count: len(entries), HeaderHeight: headHeight, FooterHeight: footerHeight,
			Width: targetWidth, Focused: a.files.activeRemote == pane.remote, Zebra: true, Label: map[bool]string{true: locales.T("messageRemoteFiles"), false: locales.T("messageLocalFiles")}[pane.remote],
			Key: func(index int) string { return entries[index].path }, RowLabel: func(index int) string { return entries[index].name }, Reveal: pane.reveal,
			Underlay: func() { a.fileScrollEdge(c, headHeight, false); a.fileScrollEdge(c, footerHeight, true) },
			Backdrop: backdrop,
		}, func(row uikit.TableRow, table uikit.TableParts) {
			if row.Element.Clicked() || row.Element.RightClicked() {
				selection = pane.selectionFromEntries(entries)
				menu = a.filePaneMenu(c, session, pane, selection)
			}
			kind, values := rows.get(row.Index)
			if target := a.fileRow(c, session, pane, entries[row.Index], selection, menu, kind, values, row, table); target != "" {
				folderTarget = target
			}
		}, func() {
			message := locales.T("messageThisFolderIsEmpty")
			if pane.loading {
				message = locales.T("messageReadingDirectory")
			} else if !pane.errorText.Empty() {
				message = pane.errorText.String()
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
				a.navigateFiles(c, session, pane, entry.path)
			} else if entry.symlink {
				a.queueFileDirectory(session, pane, fileNavigation{path: entry.path, historyIndex: -1, link: &entry})
			} else {
				a.files.dialog = &fileActionDialog{session: session, pane: pane, kind: "preview", preview: entry}
			}
		}
		if table.Preview >= 0 && table.Preview < len(entries) && a.files.drag == nil {
			a.files.dialog = &fileActionDialog{session: session, pane: pane, kind: "preview", preview: entries[table.Preview]}
		}
		if table.Delete >= 0 && pane.table.Selection.Len() > 0 && fileWritable(pane, pane.path) {
			a.files.dialog = &fileActionDialog{session: session, pane: pane, kind: "delete"}
		}
		ui.Column(c).Absolute().Top(0).Left(0).Right(0).PassThrough().Children(func() {
			a.fileToolbar(c, session, pane, compact)
		})
		a.fileStatus(c, session, pane, compact)
	})
	a.fileDropTarget(c, card, session, pane, pane.path, folderTarget == "")
	if folderTarget == "" {
		pane.hoverFolder = ""
	}
	if folderTarget != "" {
		if pane.hoverFolder != folderTarget {
			pane.hoverFolder, pane.hoverStarted = folderTarget, c.Now()
		}
		if c.Now().Sub(pane.hoverStarted) >= t.Motion.Duration.AutoExpand {
			a.navigateFiles(c, session, pane, folderTarget)
			pane.hoverFolder = ""
		} else {
			c.After(t.Motion.Duration.AutoExpand - c.Now().Sub(pane.hoverStarted))
		}
	}
}

func (a *app) fileToolbar(c *ui.Context, session *fileSession, pane *filePaneState, compact bool) {
	t := theme.Current()
	uikit.FilePaneHeader(c).Children(func() {
		if pane.remote {
			label := locales.T("messageShowLocalPane")
			if a.files.localOpen {
				label = locales.T("messageHideLocalPane")
			}
			toggle := uikit.PaneToggle(c, &a.files.localOpen, uikit.PaneToggleProps{
				Label: label, Icon: sidebarIcon, IconOn: fileSidebarOnIcon, Shortcut: shortcutDisplay("Cmd+Shift+L"),
			})
			if toggle.Changed() {
				if !a.files.localOpen {
					a.files.activeRemote = true
				}
				a.saveFilePreferences(c)
			}
		}
		a.filePaneLabel(c, pane)
		history := uikit.HistoryButtons(c, pane.historyIndex > 0, pane.historyIndex+1 < len(pane.history), fileBackIcon, fileForwardIcon, uikit.HistoryButtonProps{
			BackShortcut: shortcutDisplay("Cmd+Left"), ForwardShortcut: shortcutDisplay("Cmd+Right"),
		})
		history.Back.OnClick(func() { a.fileHistory(c, session, pane, -1) })
		history.Forward.OnClick(func() { a.fileHistory(c, session, pane, 1) })
		if compact {
			a.fileSearchSlot(c, session, pane)
			label := locales.T("messageSearchCurrentFolder")
			if pane.searchOpen {
				label = locales.T("messageCloseSearch")
			}
			uikit.IconButton(c, searchIcon, uikit.IconButtonProps{Key: "file-search-toggle", Label: label}).
				Expanded(pane.searchOpen).OnClick(func() {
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
			a.fileBreadcrumbs(c, session, pane)
			fileSearchInput(c, pane).Width(t.Size.FileSearchWidth)
		}
		if pane.remote {
			uikit.IconButton(c, transferUpIcon, uikit.IconButtonProps{Label: locales.T("messageUploadFiles")}).
				OnClick(func() { a.chooseUpload(c, session) })
		}
		uikit.IconButton(c, fileNewFolderIcon, uikit.IconButtonProps{Label: locales.T("messageNewFolder"), Disabled: !fileWritable(pane, pane.path)}).OnClick(func() {
			a.files.dialog = &fileActionDialog{session: session, pane: pane, kind: "mkdir", name: locales.T("messageNewFolder")}
		})
		uikit.IconButton(c, fileRefreshIcon, uikit.IconButtonProps{Label: locales.T("messageRefresh")}).OnClick(func() { a.refreshFilePane(session, pane) })
		uikit.MenuOn(
			c,
			uikit.IconButton(c, moreIcon, uikit.IconButtonProps{Label: locales.T("messageMoreFileActions")}),
			a.filePaneMenu(c, session, pane, pane.selection()),
			a.motion(c),
		)
	})
}

func (a *app) fileSearchSlot(c *ui.Context, session *fileSession, pane *filePaneState) {
	t := theme.Current()
	slot := ui.Row(c).Key("file-location-search").Grow(1).MinWidth(0).Height(t.Size.ControlMd).ClipX()
	target := float32(0)
	if pane.searchOpen {
		target = 1
	}
	progress := slot.AnimateTo("search-open", target, a.positionAnimation(ui.Animation{
		Duration: t.Motion.Duration.Focus, Ease: uikit.Easing(t.Motion.Easing.Search),
	}))
	reduced := a.reduceMotion(c)
	transition := ui.ElementTransition{Duration: t.Motion.Duration.Focus, Enter: &ui.Motion{}, Exit: &ui.Motion{}}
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
					Children(func() { a.fileBreadcrumbs(c, session, pane) })
			}
		})
		search.Children(func() {
			if pane.searchOpen {
				ui.Box(c).Key("search-content").Fill().Transition(transition).
					Children(func() { fileSearchInput(c, pane).Fill() })
			}
		})
	})
}

func fileSearchInput(c *ui.Context, pane *filePaneState) ui.Element {
	t := theme.Current()
	parts := uikit.SearchField(c.Key("file-query"), &pane.query, uikit.SearchProps{Variant: uikit.SearchFilter, Height: t.Size.ControlMd,
		Handle: &pane.search, Label: locales.T("messageSearchCurrentFolder"), Placeholder: locales.T("messageSearchFiles")})
	return parts.Root.MinWidth(0)
}

func (a *app) filePaneLabel(c *ui.Context, pane *filePaneState) {
	label := locales.T("messageLocal")
	if pane.remote {
		label = locales.T("messageRemote")
	}
	uikit.PaneLabel(c, label, a.files.localOpen, a.files.activeRemote == pane.remote)
}

func fileBreadcrumbSegments(remote bool, endpointName, location string) []uikit.PathSegment {
	segments := []uikit.PathSegment{}
	if remote {
		segments = append(segments, uikit.PathSegment{Label: endpointName, Target: "/"})
		current := "/"
		for _, part := range strings.Split(strings.Trim(location, "/"), "/") {
			if part != "" {
				current = path.Join(current, part)
				segments = append(segments, uikit.PathSegment{Label: part, Target: current})
			}
		}
		return segments
	}
	sep := string(filepath.Separator)
	if vol := filepath.VolumeName(location); vol != "" {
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
		for _, part := range strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == filepath.Separator }) {
			current = filepath.Join(current, part)
			segments = append(segments, uikit.PathSegment{Label: part, Target: current})
		}
		return segments
	}
	current := ""
	// Preserve the local root: relative breadcrumb targets would otherwise
	// resolve against the application's working directory instead of pane.path.
	if filepath.IsAbs(location) {
		current = sep
	}
	for _, part := range strings.FieldsFunc(location, func(r rune) bool { return r == '/' || r == filepath.Separator }) {
		if current == "" {
			current = part
		} else {
			current = filepath.Join(current, part)
		}
		segments = append(segments, uikit.PathSegment{Label: part, Target: current})
	}
	if len(segments) == 0 {
		segments = append(segments, uikit.PathSegment{Label: sep, Target: sep})
	}
	return segments
}

func (a *app) fileBreadcrumbs(c *ui.Context, session *fileSession, pane *filePaneState) {
	segments := fileBreadcrumbSegments(pane.remote, session.endpoint.name, pane.path)
	icon := fileLaptopIcon
	if pane.remote {
		icon = serverIcon
	}
	bar := uikit.PathBar(c, uikit.PathBarProps{Motion: a.motion(c), Path: pane.path, Segments: segments, Icon: icon, Separator: fileForwardIcon})
	if bar.Chosen {
		a.navigateFiles(c, session, pane, bar.Target)
	}
}

func fileTableColumns(t *theme.Theme, compact bool) []uikit.Column {
	columns := []uikit.Column{
		{ID: "name", Title: locales.T("commonName"), SortLabel: locales.T("messageSortByName"), MinWidth: t.Size.FileNameMinWidth, LeadingWidth: t.Size.Icon + 16, MiddleEllipsis: true, Sortable: true},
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

func (a *app) fileRow(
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
	t := theme.Current()
	row := tableRow.Element
	drag := ui.Local(row, "file-drag-source", func() fileDrag { return fileDrag{} })
	if a.files.drag != drag && !row.Dragging() {
		a.flushFileDrag(drag)
		dragEntries := selection
		if !pane.table.Selection.Has(entry.path) {
			dragEntries = []fileEntry{entry}
		}
		*drag = fileDrag{session: session, remote: pane.remote, entries: dragEntries}
	}
	row.Drag(*drag)
	row.HandleInput(func(event ui.InputEvent) bool {
		if event.Kind == ui.InputPointerDown && event.Button == 0 {
			if a.files.drag != drag {
				prev := a.files.drag
				a.files.drag = drag
				a.flushFileDrag(prev)
			}
		}
		return false
	})
	if row.Dragging() || a.files.drag == drag && row.Pressed() {
		a.files.drag, a.files.dragSeen = drag, true
	}
	if drag := a.files.drag; drag != nil && drag.session == session && drag.remote == pane.remote &&
		slices.ContainsFunc(drag.entries, func(source fileEntry) bool { return source.path == entry.path }) {
		row.Opacity(t.Opacity.DragSource)
	}
	uikit.ContextMenuOn(
		tableRow.Context,
		row,
		menu,
		uikit.MotionOverride(a.reduceMotion(tableRow.Context)),
	)
	row.Children(func() {
		uikit.FileIcon(c, kind, entry.name, uikit.FileIconProps{Selected: tableRow.Selected, Focused: tableRow.Focused})
		table.Cells(c, values)
	})
	if entry.dir {
		return a.fileDropTarget(c, row, session, pane, entry.path, true)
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
	return kind, []string{entry.name, size, i18n.FormatDate(formatLocale, entry.modified, i18n.DateOptions{Skeleton: "MMMdjm"}), entry.permissions, entry.owner}
}

func (a *app) filePaneMenu(c *ui.Context, session *fileSession, pane *filePaneState, selection []fileEntry) []uikit.MenuEntry {
	label, icon := locales.T("messageUploadSelectedItems"), uikit.IconUpload
	if pane.remote {
		label, icon = locales.T("messageDownloadSelectedItems"), uikit.IconDownload
	}
	writable := fileWritable(pane, pane.path)
	entries := []uikit.MenuEntry{
		{ID: "transfer", Label: label, Icon: icon, Disabled: len(selection) == 0, OnChoose: func() {
			target := session.remote
			if pane.remote {
				target = session.local
				a.files.localOpen = true
			}
			a.requestFileTransfer(c, fileDrag{session: session, remote: pane.remote, entries: selection}, target, target.path)
		}},
		{ID: "transfer-divider", Separator: true},
		{ID: "mkdir", Label: locales.T("messageNewFolder"), Icon: uikit.IconFolder, Disabled: !writable, OnChoose: func() {
			a.files.dialog = &fileActionDialog{session: session, pane: pane, kind: "mkdir", name: locales.T("messageNewFolder")}
		}},
		{ID: "rename", Label: locales.T("messageRename"), Icon: uikit.IconEdit, Disabled: len(selection) != 1 || !writable, OnChoose: func() {
			a.files.dialog = &fileActionDialog{session: session, pane: pane, kind: "rename", name: selection[0].name, original: selection[0].name}
		}},
		{ID: "copy-path", Label: locales.T("messageCopyPath"), Icon: uikit.IconCopy, Disabled: len(selection) != 1, OnChoose: func() { mygo.Clipboard.WriteText(selection[0].path) }},
	}
	if !pane.remote {
		entries = append(entries, uikit.MenuEntry{ID: "local-divider", Separator: true},
			uikit.MenuEntry{
				ID: "local-reveal", Label: locales.T("messageShowInFileManager"), Icon: uikit.IconFolder,
				Disabled: len(selection) != 1, OnChoose: func() { mygo.Shell.ShowItemInFolder(selection[0].path) },
			})
	}
	entries = append(entries, uikit.MenuEntry{ID: "danger-divider", Separator: true},
		uikit.MenuEntry{ID: "delete", Label: locales.T("messageDeleteSelectedItems"), Icon: uikit.IconTrash, Danger: true, Disabled: len(selection) == 0 || !writable, OnChoose: func() {
			a.files.dialog = &fileActionDialog{session: session, pane: pane, kind: "delete"}
		}})
	return entries
}

func (a *app) filePaneKeys(c *ui.Context, card ui.Element, session *fileSession, pane *filePaneState) {
	if card.Shortcut(0, ui.KeyTab) && a.files.localOpen {
		target := session.local
		if !pane.remote {
			target = session.remote
		}
		a.files.activeRemote = target.remote
		target.focus.Focus()
	}
	navMod := ui.Alt
	if runtime.GOOS == "darwin" {
		navMod = ui.Cmd
	}
	if card.Shortcut(navMod, ui.KeyLeft) {
		back := func() { a.fileHistory(c, session, pane, -1) }
		if !a.deferWorkspaceDragAction(back) {
			back()
		}
	}
	if card.Shortcut(navMod, ui.KeyRight) {
		forward := func() { a.fileHistory(c, session, pane, 1) }
		if !a.deferWorkspaceDragAction(forward) {
			forward()
		}
	}
}

func (a *app) fileStatus(c *ui.Context, session *fileSession, pane *filePaneState, compact bool) {
	t := theme.Current()
	selection := pane.selection()
	var total int64
	for _, entry := range selection {
		total += entry.size
	}
	count := uikit.FormatSelection(len(pane.directories[pane.path]), len(selection), total)
	items := []string{}
	source := ""
	if !compact || !pane.remote {
		source = locales.T("messageThisComputer")
		if pane.remote {
			h := session.endpoint
			source = h.user + "@" + h.name
		}
	}
	showProtocol := pane.remote && !compact
	if !showProtocol {
		items = append(items, count)
	}
	footer := uikit.FilePaneFooter(c, uikit.FooterProps{
		LeadingSVG: map[bool]*ui.SVG{true: lockIcon, false: fileLaptopIcon}[pane.remote],
		Source:     source, Items: items, NoDividers: true,
	}).FontSize(t.Font.Size.Footnote)
	footer.Children(func() {
		if showProtocol {
			protocol := "SFTP"
			if session.endpoint.protocol == "ftp" {
				protocol = "FTP"
			}
			uikit.ProtocolBadge(c, protocol)
			uikit.Text(c, count, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).
				FontSize(t.Font.Size.Footnote).TextColor(uikit.Color(t.Color.Text.Secondary)).SingleLine().MinWidth(0)
		}
		ui.Spacer(c)
	})
}

func (a *app) fileDropTarget(c *ui.Context, element ui.Element, session *fileSession, pane *filePaneState, directory string, decorate bool) string {
	if a.files.drag != nil && a.files.drag.cancelRequested() {
		return ""
	}
	t := theme.Current()
	drag, over := ui.DragOver[fileDrag](element)
	external := pane.remote && element.FileDragOver()
	valid := over && drag.remote != pane.remote && drag.session == session
	writable := fileWritable(pane, directory)
	if source, dropped := ui.Drop[fileDrag](element); dropped && source.session == session {
		a.requestFileTransfer(c, source, pane, directory)
	}
	if pane.remote {
		if paths := element.DroppedFiles(); len(paths) > 0 {
			a.uploadFinderPaths(c, session, paths, directory)
		}
	}
	if !(valid || external) || !decorate {
		return ""
	}
	if !writable {
		uikit.Tip(c, element, locales.T("messageThisDirectoryIsNotWritable"))
		return ""
	}
	element.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if directory == pane.path {
			uikit.DrawDropIndicator(p, r, uikit.DropIndicatorProps{Background: uikit.Color(t.Color.Accent.Tint035),
				Border: uikit.Color(t.Color.Accent.Indicator), Radius: t.Radius.Card, BorderWidth: t.Size.FocusRing})
		} else {
			uikit.DrawDropIndicator(p, r, uikit.DropIndicatorProps{Background: uikit.Color(t.Color.Accent.Tint06),
				Border: uikit.Color(t.Color.Accent.Indicator), Radius: t.Radius.ControlSm, BorderWidth: t.Size.FocusRing})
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
			uikit.DropHint(c, label, t.Size.StatusBar+12)
		})
		return ""
	}
	return directory
}

func (a *app) chooseUpload(c *ui.Context, session *fileSession) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: a.window, Title: locales.T("messageChooseFilesToUpload"), Multiple: true,
		Message: locales.T("messageUploadToTheCurrentRemoteDirectory"),
	})
	if err != nil {
		uikit.Toast(
			c,
			uikit.ToastProps{ID: locales.T("messageUnableToOpenFilePicker") + err.Error(), Tone: uikit.ToneDanger, Title: locales.Key("messageUnableToOpenFilePicker2"), Detail: locales.ErrorText(err)},
		)
		return
	}
	a.uploadFinderPaths(c, session, paths, session.remote.path)
}

func (a *app) uploadFinderPaths(c *ui.Context, session *fileSession, paths []string, target string) {
	entries := []fileEntry{}
	for _, source := range paths {
		info, err := os.Lstat(source)
		if err != nil {
			uikit.Toast(
				c,
				uikit.ToastProps{ID: locales.T("messageUnableToReadFileInformation") + err.Error(), Tone: uikit.ToneDanger, Title: locales.Key("messageUnableToReadFileInformation2"), Detail: locales.ErrorText(err)},
			)
			return
		}
		entries = append(entries, fileEntry{
			name: filepath.Base(source), path: source, size: info.Size(), dir: info.IsDir(),
			modified: info.ModTime(), permissions: info.Mode().Perm().String(), owner: locales.T("messageThisComputer"),
		})
	}
	a.requestFileTransfer(c, fileDrag{session: session, entries: entries}, session.remote, target)
}

func (a *app) fileScrollEdge(c *ui.Context, height float32, bottom bool) {
	background := uikit.CardSurfaceBg(c, theme.Current())
	edge := uikit.EdgeTop
	if bottom {
		edge = uikit.EdgeBottom
	}
	uikit.ScrollFade(c, edge, uikit.ScrollFadeProps{
		Height: height, Background: background,
		Translucent: a.translucencyEnabled(c),
	})
}
