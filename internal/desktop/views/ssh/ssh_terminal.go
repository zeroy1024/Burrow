package sshview

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	nativeterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
)

type sshFontCache struct {
	revision   uint64
	family     []string
	size       float32
	lineHeight float32
	font       nativeterm.Font
	valid      bool
}

type sshColorsKey struct {
	revision    uint64
	appTheme    *theme.Theme
	termCurrent *termtheme.Scheme
	bgSource    termtheme.BackgroundSource
	termScheme  string
}

type sshTerminal struct {
	view   *vt.Terminal
	colors nativeterm.Theme
	font   nativeterm.Font
	cursor termtheme.CursorShape
	blink  bool
}

// The emulator consumes saved history before reading any new remote output.
type sshTerminalConn struct {
	app.ShellStream
	reader   io.Reader
	activity func()
	resized  func(int, int)
}

func (c *sshTerminalConn) Policy() *remote.Policy {
	if stream, ok := c.ShellStream.(interface{ Policy() *remote.Policy }); ok {
		return stream.Policy()
	}
	return nil
}

func (c *sshTerminalConn) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	if n > 0 {
		c.activity()
	}
	return n, err
}

func (c *sshTerminalConn) Resize(columns, rows int) error {
	if err := c.ShellStream.Resize(columns, rows); err != nil {
		return err
	}
	c.resized(columns, rows)
	return nil
}

// Explicit disconnect clears the active attempt before the stream exits. The old view can
// still show its reconnect hint until a replacement attempt takes ownership.
func (session *remoteSession) acceptsExit(run *paneRuntime, view *vt.Terminal) bool {
	return !session.closing && session.terminal != nil && session.terminal.view == view && (session.runtime == nil || session.runtime == run)
}

func (v *View) attachTerminal(session *remoteSession, run *paneRuntime) {
	var history []byte
	previous := session.terminal
	if previous != nil {
		history = previous.view.History()
	} else {
		for _, line := range session.output {
			for _, span := range line {
				history = append(history, span.Text...)
			}
			history = append(history, '\r', '\n')
		}
	}
	stream := run.Stream()
	var outputPending atomic.Bool
	transport := &sshTerminalConn{
		ShellStream: stream,
		reader:      io.MultiReader(bytes.NewReader(history), stream),
		activity: func() {
			// Collapse bursts of output into one UI notification per pending frame.
			if !outputPending.CompareAndSwap(false, true) {
				return
			}
			v.runOnUI(func() {
				outputPending.Store(false)
				if session.owns(run) && !v.sshSessionFocused(session) {
					session.hasNewOutput = true
				}
			})
		},
		resized: func(columns, rows int) {
			v.runOnUI(func() {
				if session.owns(run) {
					session.columns, session.rows = columns, rows
				}
			})
		},
	}
	prefs := v.terminalPrefs
	blink := prefs.CursorBlink
	columns, rows := stream.Size()
	var view *vt.Terminal
	view, err := vt.New(nativeterm.Options{
		Conn:             transport,
		Font:             v.sshFont(),
		Theme:            v.sshColors(session),
		Cursor:           nativeterm.CursorStyle(prefs.CursorShape),
		NoBlink:          !blink,
		Transparent:      true,
		NoClipboardWrite: true,
		ClipboardRead:    nativeterm.ClipboardDeny,
		OnBell: func() {
			v.runOnUI(func() {
				if session.owns(run) && !v.sshSessionFocused(session) {
					session.hasBell = true
				}
			})
		},
		OnExit: func(int) {
			err := stream.Wait()
			v.runOnUI(func() {
				defer run.Close()
				if !session.acceptsExit(run, view) {
					return
				}
				if paneErr := view.Err(); paneErr != nil {
					err = paneErr
				}
				// The terminal has just written [Disconnected]; a message, if any, follows it.
				afterMessage := false
				if session.owns(run) && session.state != connectionFailed {
					session.state = disconnected
					if err != nil {
						session.state, afterMessage = connectionFailed, true
						showSSHMessage(session, locales.T("messageSshSessionEnded")+err.Error())
					}
				}
				if session.awaitingConnect() {
					showReconnectHint(session, !afterMessage)
				}
				v.notifyDirty()
			})
		},
		// A finished shell takes no input, so Enter starts a new one in place.
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			if key != ui.KeyEnter || mods != 0 || !session.awaitingConnect() {
				return false
			}
			v.connectSession(session)
			return true
		},
	}, columns, rows, v.invalidate)
	if err != nil {

		run.Close()
		session.state = connectionFailed
		showSSHMessage(session, locales.T("messageUnableToStartTerminal")+err.Error())
		showReconnectHint(session, false)
		v.notifyDirty()
		return
	}
	view.SetOnWriteDrop(func() {
		v.runOnUI(func() {
			if !session.owns(run) || session.terminal == nil || session.terminal.view != view {
				return
			}
			if v.deps.Host != nil {
				v.deps.Host.ShowToast(host.Toast{
					ID:         "terminal-input-dropped",
					TitleText:  locales.Key("messageTerminalInputDropped"),
					DetailText: locales.Key("messageTerminalInputDroppedDetail"),
					Tone:       uikit.ToneWarning,
				})
			}
		})
	})
	session.columns, session.rows = columns, rows
	session.terminal = &sshTerminal{
		view:   view,
		colors: *v.sshColors(session),
		font:   v.sshFont(),
		cursor: prefs.CursorShape,
		blink:  blink,
	}
	if previous != nil {
		previous.view.Close()
	}
	session.focusPending = v.sshSessionFocused(session)
	session.output, session.state = nil, connected
	if v.sshSessionFocused(session) {
		session.focus.Focus()
	}
	v.notifyDirty()
}

func (v *View) sshSessionFocused(session *remoteSession) bool {
	tab := v.currentTab()
	return v.isActiveSection() && tab != nil && tab.Focused == session
}

func (v *View) sshFont() nativeterm.Font {
	p := v.terminalPrefs
	cache := &v.fontCache
	if cache.valid && cache.revision == v.terminalRevision &&
		cache.size == p.FontSize && cache.lineHeight == p.LineHeight &&
		slices.Equal(cache.family, p.FontFamily) {
		return cache.font
	}
	font := ui.Font{Family: strings.Join(p.FontFamily, ", "), Size: p.FontSize}
	m := font.Metrics()
	lineHeight := float32(1)
	if sum := m.Ascent + m.Descent + m.LineGap; sum > 0 {
		lineHeight = p.LineHeight / sum
	}
	resolved := nativeterm.Font{
		Family:     font.Family,
		Size:       p.FontSize,
		LineHeight: lineHeight,
	}
	*cache = sshFontCache{
		revision:   v.terminalRevision,
		family:     slices.Clone(p.FontFamily),
		size:       p.FontSize,
		lineHeight: p.LineHeight,
		font:       resolved,
		valid:      true,
	}
	return resolved
}

func (v *View) sshColors(session *remoteSession) *nativeterm.Theme {
	termScheme := ""
	if session != nil && session.endpoint.SSH != nil {
		termScheme = session.endpoint.SSH.TermScheme
	}
	p := v.terminalPrefs
	key := sshColorsKey{
		revision:    v.terminalRevision,
		appTheme:    v.tokens(),
		termCurrent: termtheme.Current(),
		bgSource:    p.Background,
		termScheme:  termScheme,
	}
	if cached, ok := v.colorCache[key]; ok {
		cp := cached
		return &cp
	}
	s := v.sessionScheme(session)
	resolved := uikit.ResolveTerminalColors(s, p.Background, true)
	colors := nativeterm.Theme{
		Foreground:    uikit.Color(s.Foreground),
		Background:    uikit.Color(resolved.Background),
		Cursor:        uikit.Color(s.Cursor),
		CursorText:    uikit.Color(s.CursorText),
		Selection:     uikit.Color(s.SelectionBg),
		SelectionText: uikit.Color(s.SelectionFg),
	}
	for i, value := range s.ANSI {
		colors.Palette[i] = uikit.Color(value)
	}
	if v.colorCache == nil {
		v.colorCache = make(map[sshColorsKey]nativeterm.Theme)
	} else if len(v.colorCache) >= 32 {
		clear(v.colorCache)
	}
	v.colorCache[key] = colors
	cp := colors
	return &cp
}

func (v *View) syncSSHTerminal(session *remoteSession) {
	live := session.terminal
	colors, font := v.sshColors(session), v.sshFont()
	if *colors != live.colors {
		live.view.SetTheme(colors)
		live.colors = *colors
	}
	if font.Family != live.font.Family || font.Size != live.font.Size || font.LineHeight != live.font.LineHeight {
		live.view.SetFont(font)
		live.font = font
	}
	shape, blink := v.terminalPrefs.CursorShape, v.terminalPrefs.CursorBlink
	if shape != live.cursor || blink != live.blink {
		live.view.SetCursor(nativeterm.CursorStyle(shape), blink)
		live.cursor, live.blink = shape, blink
	}
}

// sshTerminalView supplies the native text surface; its caller retains the pane
// geometry, clipping, opacity and chrome.
func (v *View) sshTerminalView(c *ui.Context, session *remoteSession, header, footer, side float32, background ui.Color) (ui.Element, func(*ui.Painter, ui.Rect)) {
	output, overlay := vt.LayeredView(c, session.terminal.view, header, footer, side, background, v.reduceMotion(c))
	output.Bind(&session.focus).Label(session.endpoint.Name + locales.T("messageSshTerminal"))
	if session.focusPending {
		if v.sshSessionFocused(session) {
			output.Focus()
		}
		session.focusPending = false
	}
	if output.Focused() {
		if tab := v.currentTab(); tab != nil && tab.Focused != session && (tab.Focused == nil || !tab.Focused.focusPending) {
			tab.Focused = session
			session.hasNewOutput, session.hasBell = false, false
			c.AnimationFrame()
		}
	}
	return output, overlay
}

func sanitizeSSHMessage(message string) string {
	message = strings.ReplaceAll(message, "\r\n", "\n")
	var b strings.Builder
	b.Grow(len(message))
	for len(message) > 0 {
		r, size := utf8.DecodeRuneInString(message)
		raw := message[0]
		message = message[size:]
		if r == utf8.RuneError && size == 1 {
			if raw < 0x20 || raw == 0x7f || (raw >= 0x80 && raw <= 0x9f) {
				continue
			}
			b.WriteRune(utf8.RuneError)
			continue
		}
		switch {
		case r == '\n':
			b.WriteByte('\n')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func showSSHMessage(session *remoteSession, message string) {
	clean := sanitizeSSHMessage(message)
	if session.terminal != nil {
		feed := strings.ReplaceAll(clean, "\n", "\r\n")
		session.terminal.view.Feed([]byte("\r\n\x1b[0m" + feed + "\r\n"))
		return
	}
	appendSessionLines(session, vt.TextLine{{Text: clean}})
}

// terminalRunning reports whether the session's terminal still reads its connection.
func terminalRunning(session *remoteSession) bool {
	if session == nil || session.terminal == nil {
		return false
	}
	select {
	case <-session.terminal.view.Done():
		return false
	default:
		return true
	}
}

// showReconnectHint ends an ended terminal's output with a prompt-like hint,
// leaving the cursor after it. A running terminal gets it from its OnExit,
// after [Disconnected]; a pane without a terminal draws it (reconnectHint).
// newLine starts it on a line of its own, for when the cursor is not at the
// start of one.
func showReconnectHint(session *remoteSession, newLine bool) {
	if session == nil || session.terminal == nil || terminalRunning(session) {
		return
	}
	hint := "\x1b[0;2m" + locales.T("messagePressEnterToReconnect") + "\x1b[0m"
	if newLine {
		hint = "\r\n" + hint
	}
	session.terminal.view.Feed([]byte(hint))
}

func releaseSession(session *remoteSession) {
	if session == nil {
		return
	}
	stopSession(session)
	if session.terminal != nil {
		session.terminal.view.Close()
		session.terminal = nil
	}
}
