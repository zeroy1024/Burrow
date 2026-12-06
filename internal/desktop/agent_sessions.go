package desktop

import (
	"bytes"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/mcpserver"

	"github.com/egoist/mygo/ui"
)

// The record keeps the latest sessions and blocks, and each block its latest output lines.
const (
	agentSessionLimit   = 50
	agentBlockLimit     = 200
	agentLineLimit      = 2000
	agentBlockByteLimit = 512 * 1024
	// agentPendingLimit ends an output line that has no line feed.
	agentPendingLimit = 16 * 1024
	agentStringLimit  = 4 * 1024
)

// agentAllSessionsID selects the merged live activity stream across all AI sessions.
const agentAllSessionsID = "__all__"

// agentView is the read-only record of what one access key does on one
// connection through MCP: one block for each operation. Each call is an
// independent non-PTY operation, so it lives in MCP live sessions rather than
// crowding manual terminal tabs.
type agentView struct {
	id           string
	seq          int
	keyID        string
	keyName      string
	connectionID string
	endpoint     host
	blocks       []*agentBlock
	running      map[string]*agentBlock // by operation ID
	last         time.Time
	scroll       terminalScrollState
	contentWidth float32
	unread       bool
}

// agentBlock is one operation: its request, its output and how it ended.
type agentBlock struct {
	request mcpserver.Activity
	// lines are the finished output lines of both streams, as they arrived.
	lines   []terminalLine
	bytes   int
	streams [2]agentStream
	// dropped counts earlier lines given up to agentLineLimit / agentBlockByteLimit.
	dropped int
	// results has one entry, or for an accepted transfer its queueing and
	// latest task state, replaced when the task is resumed or changes state.
	results []agentResult
	queued  bool
}

// agentStream is stdout or stderr: what of an escape sequence and of a line
// is still to come, and the colors in force.
type agentStream struct {
	filter  agentFilter
	text    terminalTextState
	pending []byte
}

type agentResult struct {
	status, detail string
	exitCode       *int
	elapsed        time.Duration
}

// agentActivity runs on the window thread for every MCP activity, in order.
func (a *app) agentActivity(event mcpserver.Activity) {
	if a.ctx != nil && a.ctx.Err() != nil {
		return
	}
	displayID := event.Connection.DisplayID()
	id := event.KeyID + "\x00" + displayID
	view := a.agents[id]
	if event.Phase == mcpserver.ActivityStarted {
		if view == nil {
			a.nextAgentSeq++
			view = &agentView{
				id:           id,
				seq:          a.nextAgentSeq,
				keyID:        event.KeyID,
				connectionID: displayID,
				running:      map[string]*agentBlock{},
				scroll:       terminalScrollState{offset: ui.ScrollState{Y: math.MaxFloat32}},
			}
			if a.agents == nil {
				a.agents = map[string]*agentView{}
			}
			a.agents[id] = view
		}
		view.last, view.keyID, view.keyName, view.connectionID = event.At, event.KeyID, event.KeyName, displayID
		view.endpoint = agentEndpoint(event.Connection)
		block := &agentBlock{request: event}
		view.running[event.OperationID] = block
		view.blocks = append(view.blocks, block)
		view.trimBlocks()
		a.trimAgentViews()
		a.agentChanged(view)
		return
	}
	if view == nil {
		return
	}
	block := view.running[event.OperationID]
	if block == nil {
		return
	}
	view.last = event.At
	if event.Phase == mcpserver.ActivityOutput {
		stream := 0
		if event.Stderr {
			stream = 1
		}
		block.write(stream, event.Data)
		a.agentChanged(view)
		return
	}
	block.flush()
	block.results = append(block.results, agentResult{
		status: event.Status, detail: event.Error, exitCode: event.ExitCode, elapsed: event.At.Sub(block.request.At),
	})
	if event.Status == "queued" {
		block.queued = true
	} else {
		delete(view.running, event.OperationID)
		view.trimBlocks()
	}
	a.agentChanged(view)
}

// agentTransferChanged updates the retained card even after a failed attempt
// has left running. A retry belongs to the same operation and card.
func (a *app) agentTransferChanged(operationID, status, detail string) {
	for _, view := range a.agents {
		index := slices.IndexFunc(view.blocks, func(block *agentBlock) bool {
			return block.request.OperationID == operationID && block.queued
		})
		if index < 0 {
			continue
		}
		block := view.blocks[index]
		switch status {
		case "queued", "running", "cancel_requested":
			view.running[operationID] = block
		default:
			delete(view.running, operationID)
		}
		view.last = time.Now()
		block.results = block.results[:1]
		if status != "queued" {
			block.results = append(block.results, agentResult{status: status, detail: detail, elapsed: view.last.Sub(block.request.At)})
		}
		view.trimBlocks()
		a.agentChanged(view)
		return
	}
}

func agentEndpoint(connection mcpserver.Connection) host {
	var endpoint host
	if runtime, ok := connection.Runtime.(*fileSession); ok && runtime != nil {
		endpoint = cloneHostEndpoint(runtime.endpoint)
	}
	endpoint.protocol = connection.Protocol
	endpoint.name, endpoint.user, endpoint.address, endpoint.port = connection.Name, connection.User, connection.Host, connection.Port
	return endpoint
}

func (a *app) trimAgentViews() {
	for len(a.agents) > agentSessionLimit {
		var oldest *agentView
		for _, view := range a.agents {
			if len(view.running) > 0 {
				continue
			}
			if oldest == nil || view.last.Before(oldest.last) || (view.last.Equal(oldest.last) && view.seq < oldest.seq) {
				oldest = view
			}
		}
		if oldest == nil {
			return
		}
		delete(a.agents, oldest.id)
		if a.mcp.selectedAgentID == oldest.id {
			a.mcp.selectedAgentID = ""
		}
	}
}

// A burst can exceed the limit while its operations are still running.
func (v *agentView) trimBlocks() {
	excess := len(v.blocks) - agentBlockLimit
	if excess <= 0 {
		return
	}
	v.blocks = slices.DeleteFunc(v.blocks, func(block *agentBlock) bool {
		if excess == 0 || v.running[block.request.OperationID] == block {
			return false
		}
		excess--
		return true
	})
}

// write adds a chunk of one stream: its finished lines join the block, and
// the rest waits for its line feed.
func (b *agentBlock) write(stream int, data []byte) {
	s := &b.streams[stream]
	s.pending = append(s.pending, s.filter.filter(data)...)
	end := bytes.LastIndexByte(s.pending, '\n') + 1
	if end == 0 && len(s.pending) > agentPendingLimit {
		end = len(s.pending)
		// The writer may split a UTF-8 rune across chunks.
		for at := end - 1; at > end-utf8.UTFMax; at-- {
			if utf8.RuneStart(s.pending[at]) {
				if !utf8.FullRune(s.pending[at:]) {
					end = at
				}
				break
			}
		}
	}
	if end == 0 {
		return
	}
	b.add(stream, s.pending[:end])
	s.pending = append(s.pending[:0], s.pending[end:]...)
	if cap(s.pending) > 4*agentPendingLimit && len(s.pending) <= agentPendingLimit {
		s.pending = slices.Clone(s.pending)
	}
}

// flush ends the lines left unfinished when the operation ends.
func (b *agentBlock) flush() {
	for stream := range b.streams {
		if s := &b.streams[stream]; len(s.pending) > 0 {
			b.add(stream, s.pending)
			s.pending = nil
		}
	}
}

func terminalLineBytes(line terminalLine) int {
	n := 0
	for _, span := range line {
		n += len(span.Text)
	}
	return n
}

func splitTerminalLineBytes(line terminalLine, limit int) []terminalLine {
	if limit <= 0 || terminalLineBytes(line) <= limit {
		return []terminalLine{line}
	}
	var out []terminalLine
	var cur terminalLine
	curBytes := 0
	flushLine := func() {
		if len(cur) > 0 {
			out = append(out, cur)
			cur = nil
			curBytes = 0
		}
	}
	for _, span := range line {
		for len(span.Text) > 0 {
			avail := limit - curBytes
			if avail <= 0 {
				flushLine()
				avail = limit
			}
			if len(span.Text) <= avail {
				cur = append(cur, span)
				curBytes += len(span.Text)
				break
			}
			cut := avail
			for cut > 0 && !utf8.RuneStart(span.Text[cut]) {
				cut--
			}
			if cut == 0 {
				if curBytes > 0 {
					flushLine()
					continue
				}
				_, cut = utf8.DecodeRuneInString(span.Text)
			}
			part := span
			part.Text = span.Text[:cut]
			cur = append(cur, part)
			curBytes += cut
			span.Text = span.Text[cut:]
			if curBytes >= limit {
				flushLine()
			}
		}
	}
	flushLine()
	return out
}

func (b *agentBlock) add(stream int, text []byte) {
	lines, _ := b.streams[stream].text.parse(strings.ToValidUTF8(string(text), "\uFFFD"))
	if stream == 1 {
		agentMarkErrors(lines)
	}
	for _, line := range lines {
		for _, chunk := range splitTerminalLineBytes(line, agentPendingLimit) {
			b.lines = append(b.lines, chunk)
			b.bytes += terminalLineBytes(chunk)
		}
	}
	drop := 0
	for len(b.lines)-drop > agentLineLimit || (len(b.lines)-drop > 1 && b.bytes > agentBlockByteLimit) {
		b.bytes -= terminalLineBytes(b.lines[drop])
		drop++
	}
	if drop > 0 {
		// Copy to release the text of the lines given up.
		b.lines, b.dropped = slices.Clone(b.lines[drop:]), b.dropped+drop
	}
}

// tail is the unfinished line of each stream, shown while its rest is awaited.
func (b *agentBlock) tail() []terminalLine {
	var lines []terminalLine
	for stream := range b.streams {
		s := b.streams[stream]
		if len(s.pending) == 0 {
			continue
		}
		// s is a copy: parsing ahead must not move the stream's own colors.
		parsed, _ := s.text.parse(strings.ToValidUTF8(string(s.pending), "\uFFFD"))
		if stream == 1 {
			agentMarkErrors(parsed)
		}
		for _, line := range parsed {
			lines = append(lines, splitTerminalLineBytes(line, agentPendingLimit)...)
		}
	}
	return lines
}

// agentMarkErrors gives stderr text that has no color of its own the palette's red.
func agentMarkErrors(lines []terminalLine) {
	for _, line := range lines {
		for i := range line {
			if line[i].Foreground.kind == terminalDefault {
				line[i].Foreground = terminalIndexed(1)
			}
		}
	}
}

// agentChanged follows new content when the record was scrolled to its end.
func (a *app) agentChanged(view *agentView) {
	if view.scroll.offset.Y >= view.scroll.offset.MaxY {
		view.scroll.offset.Y = math.MaxFloat32
	}
	if a.mcp.agentAllScroll.offset.Y >= a.mcp.agentAllScroll.offset.MaxY {
		a.mcp.agentAllScroll.offset.Y = math.MaxFloat32
	}
	if !a.agentSessionVisible(view) {
		view.unread = true
	}
}

func (a *app) agentSessionVisible(view *agentView) bool {
	if a.activeSection() != sectionMCP || a.mcp.activeTab != mcpTabSessions {
		return false
	}
	if a.mcp.selectedAgentID == agentAllSessionsID {
		return true
	}
	if a.mcp.selectedAgentID == view.id {
		return true
	}
	if a.mcp.selectedAgentID == "" {
		views := a.sortedAgentViews()
		return len(views) > 0 && views[0] == view
	}
	return false
}

func (a *app) sortedAgentViews() []*agentView {
	if len(a.agents) == 0 {
		return nil
	}
	views := make([]*agentView, 0, len(a.agents))
	for _, view := range a.agents {
		views = append(views, view)
	}
	slices.SortFunc(views, func(left, right *agentView) int {
		if order := right.last.Compare(left.last); order != 0 {
			return order
		}
		return left.seq - right.seq
	})
	return views
}

func (a *app) agentRunningCount() int {
	total := 0
	for _, view := range a.agents {
		total += len(view.running)
	}
	return total
}

func (a *app) agentUnreadCount() int {
	total := 0
	for _, view := range a.agents {
		if view.unread {
			total++
		}
	}
	return total
}

func (a *app) agentIdleCount() int {
	total := 0
	for _, view := range a.agents {
		if len(view.running) == 0 {
			total++
		}
	}
	return total
}

// agentViewFor finds the record of an audited operation's key and connection,
// if this run has one.
func (a *app) agentViewFor(keyID, connectionID string) *agentView {
	display := connectionID
	if a.mcpBackend != nil {
		for _, connection := range a.mcpBackend.connections {
			if connection.ID == connectionID {
				display = connection.DisplayID()
				break
			}
		}
	}
	return a.agents[keyID+"\x00"+display]
}

// revealAgentSession switches to the MCP live sessions tab and selects the
// requested session (or keeps/selects the latest session when view is nil).
func (a *app) revealAgentSession(view *agentView) {
	a.agentPopoverOpen = false
	a.switchSection(sectionMCP)
	a.mcp.activeTab = mcpTabSessions
	if view != nil {
		a.mcp.selectedAgentID = view.id
		view.unread = false
		return
	}
	if a.mcp.selectedAgentID == agentAllSessionsID {
		for _, item := range a.agents {
			item.unread = false
		}
		return
	}
	if selected := a.agents[a.mcp.selectedAgentID]; selected != nil {
		selected.unread = false
		return
	}
	if views := a.sortedAgentViews(); len(views) > 0 {
		a.mcp.selectedAgentID = views[0].id
		views[0].unread = false
	}
}

func (a *app) clearAgentSession(view *agentView) bool {
	if view == nil || len(view.running) > 0 {
		return false
	}
	delete(a.agents, view.id)
	if a.mcp.selectedAgentID == view.id {
		a.mcp.selectedAgentID = ""
	}
	return true
}

func (a *app) clearIdleAgentSessions() int {
	removed := 0
	for id, view := range a.agents {
		if len(view.running) > 0 {
			continue
		}
		delete(a.agents, id)
		if a.mcp.selectedAgentID == id {
			a.mcp.selectedAgentID = ""
		}
		removed++
	}
	if len(a.agents) <= 1 && a.mcp.selectedAgentID == agentAllSessionsID {
		a.mcp.selectedAgentID = ""
	}
	return removed
}

// agentText keeps control characters out of request text.
func agentText(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r >= 0x7f && r < 0xa0 {
			return -1
		}
		return r
	}, value)
}

// agentRequestText is what the operation was asked to run, read or write.
func agentRequestText(event mcpserver.Activity) string {
	if event.Tool == "ssh_exec" {
		return agentText(event.Command)
	}
	target := agentText(event.Path)
	if event.LocalPath != "" {
		target += "  ⇄  " + agentText(event.LocalPath)
	}
	return target
}

// agentFilter passes command output on with its colors but nothing else that
// is not text: of the escape sequences only SGR survives, and of the control
// characters only tab, line feed and carriage return. A sequence may be split
// between chunks.
type agentFilter struct {
	state       int
	pending     []byte
	stringBytes int
}

const (
	agentGround = iota
	agentEscape
	agentCSI
	agentString // OSC, DCS, APC, PM and SOS run to BEL or ST
	agentStringEscape
)

func (f *agentFilter) filter(data []byte) []byte {
	out := make([]byte, 0, len(data))
	for _, b := range data {
		switch f.state {
		case agentGround:
			switch {
			case b == 0x1b:
				f.state, f.pending = agentEscape, append(f.pending[:0], b)
			case b == '\n' || b == '\r' || b == '\t' || b >= 0x20 && b != 0x7f:
				out = append(out, b)
			}
		case agentEscape:
			switch b {
			case '[':
				f.state, f.pending = agentCSI, append(f.pending, b)
			case ']', 'P', '_', '^', 'X':
				f.state, f.stringBytes = agentString, 0
			default:
				f.state = agentGround
			}
		case agentCSI:
			switch {
			case b >= 0x40 && b <= 0x7e:
				if b == 'm' {
					out = append(append(out, f.pending...), b)
				}
				f.state = agentGround
			case b == 0x1b:
				f.state, f.pending = agentEscape, append(f.pending[:0], b)
			case len(f.pending) < 64:
				f.pending = append(f.pending, b)
			default:
				f.state = agentGround
			}
		case agentString:
			switch b {
			case 0x07:
				f.state, f.stringBytes = agentGround, 0
			case 0x1b:
				f.stringBytes++
				if f.stringBytes >= agentStringLimit {
					f.state, f.stringBytes = agentGround, 0
				} else {
					f.state = agentStringEscape
				}
			default:
				f.stringBytes++
				if f.stringBytes >= agentStringLimit {
					f.state, f.stringBytes = agentGround, 0
				}
			}
		case agentStringEscape:
			if b == '\\' {
				f.state, f.stringBytes = agentGround, 0
			} else {
				f.stringBytes++
				if f.stringBytes >= agentStringLimit {
					f.state, f.stringBytes = agentGround, 0
				} else if b != 0x1b {
					f.state = agentString
				}
			}
		}
	}
	return out
}
