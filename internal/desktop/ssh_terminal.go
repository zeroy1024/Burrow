package desktop

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/design/termtheme"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/locales"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	"github.com/zeroy1024/Burrow/internal/terminalpane"
	"github.com/zeroy1024/Burrow/internal/uikit"

	nativeterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

type sshTerminal struct {
	view    *terminalpane.Terminal
	colors  nativeterm.Theme
	font    nativeterm.Font
	cursor  termtheme.CursorShape
	blink   bool
	capture terminalCaptureFrame
}

// The emulator consumes saved history before reading any new remote output.
type sshTerminalConn struct {
	svcconn.ShellStream
	reader   io.Reader
	activity func()
	resized  func(int, int)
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

func (a *app) attachSSH(session *remoteSession, run *sshRuntime) {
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
	var outputPending atomic.Bool
	transport := &sshTerminalConn{
		ShellStream: run.Stream(),
		reader:      io.MultiReader(bytes.NewReader(history), run.Stream()),
		activity: func() {
			// Collapse bursts of output into one UI notification per pending frame.
			if !outputPending.CompareAndSwap(false, true) {
				return
			}
			a.window.Update(func() {
				outputPending.Store(false)
				if session.ssh == run && run.Context().Err() == nil && !a.sshSessionFocused(session) {
					session.hasNewOutput = true
				}
			})
		},
		resized: func(columns, rows int) {
			a.window.Update(func() {
				if session.ssh == run && run.Context().Err() == nil {
					session.columns, session.rows = columns, rows
				}
			})
		},
	}
	prefs := a.terminal.prefs
	blink := prefs.CursorBlink
	columns, rows := run.Stream().Size()
	var view *terminalpane.Terminal
	view, err := terminalpane.New(nativeterm.Options{
		Conn: transport, Font: a.sshFont(), Theme: a.sshColors(session),
		Cursor: nativeterm.CursorStyle(prefs.CursorShape), NoBlink: !blink,
		Transparent:      true,
		NoClipboardWrite: true, ClipboardRead: nativeterm.ClipboardDeny,
		OnBell: func() {
			a.window.Update(func() {
				if session.ssh == run && run.Context().Err() == nil && !a.sshSessionFocused(session) {
					session.hasBell = true
				}
			})
		},
		OnExit: func(int) {
			err := run.Stream().Wait()
			a.window.Update(func() {
				run.detachServices()
				if session.terminal == nil || session.terminal.view != view {
					return
				}
				if paneErr := view.Err(); paneErr != nil {
					err = paneErr
				}
				// The terminal has just written [Disconnected]; a message, if any, follows it.
				afterMessage := false
				if session.ssh == run && run.Context().Err() == nil && session.state != connectionFailed {
					session.state = disconnected
					if err != nil {
						session.state, afterMessage = connectionFailed, true
						showSSHMessage(session, locales.T("messageSshSessionEnded")+err.Error())
					}
				}
				if session.awaitingConnect() {
					showReconnectHint(session, !afterMessage)
				}
			})
		},
		// A finished shell takes no input, so Enter starts a new one in place.
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			if key != ui.KeyEnter || mods != 0 || !session.awaitingConnect() {
				return false
			}
			a.connectSession(session)
			return true
		},
	}, columns, rows, a.window.Invalidate)
	if err != nil {
		run.detachServices()
		run.Close()
		session.state = connectionFailed
		showSSHMessage(session, locales.T("messageUnableToStartTerminal")+err.Error())
		showReconnectHint(session, false)
		return
	}
	session.columns, session.rows = columns, rows
	session.terminal = &sshTerminal{
		view: view, colors: *a.sshColors(session), font: a.sshFont(),
		cursor: prefs.CursorShape, blink: blink,
	}
	if previous != nil {
		previous.view.Close()
	}
	session.focusPending = a.sshSessionFocused(session)
	session.output, session.state = nil, connected
	a.startSSHHostFacts(session.connection)
	run.monitor = a.attachMonitor(session.connection, run.Services(), run.Runner())
	a.attachForwards(session, run.Services())
	if a.sshSessionFocused(session) {
		session.focus.Focus()
	}
}

func (a *app) sshSessionFocused(session *remoteSession) bool {
	tab := a.currentTab()
	return a.activeSection() == sectionSSH && tab != nil && tab.Focused == session
}

func (a *app) sshFont() nativeterm.Font {
	p := a.terminal.prefs
	cache := &a.terminal.fontCache
	if cache.valid && cache.revision == a.terminal.revision &&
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
		Family: font.Family, Size: p.FontSize,
		LineHeight: lineHeight,
	}
	*cache = sshFontCache{
		revision:   a.terminal.revision,
		family:     slices.Clone(p.FontFamily),
		size:       p.FontSize,
		lineHeight: p.LineHeight,
		font:       resolved,
		valid:      true,
	}
	return resolved
}

func (a *app) sshColors(session *remoteSession) *nativeterm.Theme {
	termScheme := ""
	if session != nil && session.config.SSH != nil {
		termScheme = session.config.SSH.TermScheme
	}
	p := a.terminal.prefs
	key := sshColorsKey{
		revision:    a.terminal.revision,
		appTheme:    theme.Current(),
		termCurrent: termtheme.Current(),
		bgSource:    p.Background,
		termScheme:  termScheme,
	}
	if cached, ok := a.terminal.colorCache[key]; ok {
		copy := cached
		return &copy
	}
	s := a.sessionScheme(session)
	resolved := uikit.ResolveTerminalColors(s, p.Background, true)
	colors := nativeterm.Theme{
		Foreground: uikit.Color(s.Foreground),
		Background: uikit.Color(resolved.Background),
		Cursor:     uikit.Color(s.Cursor), CursorText: uikit.Color(s.CursorText),
		Selection: uikit.Color(s.SelectionBg), SelectionText: uikit.Color(s.SelectionFg),
	}
	for i, value := range s.ANSI {
		colors.Palette[i] = uikit.Color(value)
	}
	if a.terminal.colorCache == nil {
		a.terminal.colorCache = make(map[sshColorsKey]nativeterm.Theme)
	} else if len(a.terminal.colorCache) >= 32 {
		clear(a.terminal.colorCache)
	}
	a.terminal.colorCache[key] = colors
	copy := colors
	return &copy
}

func (a *app) syncSSHTerminal(session *remoteSession) {
	live := session.terminal
	colors, font := a.sshColors(session), a.sshFont()
	if *colors != live.colors {
		live.view.SetTheme(colors)
		live.colors = *colors
	}
	if font.Family != live.font.Family || font.Size != live.font.Size || font.LineHeight != live.font.LineHeight {
		live.view.SetFont(font)
		live.font = font
	}
	shape, blink := a.terminal.prefs.CursorShape, a.terminal.prefs.CursorBlink
	if shape != live.cursor || blink != live.blink {
		live.view.SetCursor(nativeterm.CursorStyle(shape), blink)
		live.cursor, live.blink = shape, blink
	}
}

// sshTerminalView supplies the native text surface; its caller retains the pane
// geometry, clipping, opacity and chrome already used by the prototype.
func (a *app) sshTerminalView(c *ui.Context, session *remoteSession, header, footer, side float32, background ui.Color) ui.Element {
	output := terminalpane.ViewOnBackground(c, session.terminal.view, header, footer, side, background, a.reduceMotion(c)).
		Bind(&session.focus).Label(session.endpoint.name + locales.T("messageSshTerminal"))
	if session.focusPending {
		if a.sshSessionFocused(session) {
			output.Focus()
		}
		session.focusPending = false
	}
	if output.Focused() {
		tab := a.currentTab()
		if tab.Focused != session && !tab.Focused.focusPending {
			tab.Focused = session
			session.hasNewOutput, session.hasBell = false, false
			c.AnimationFrame()
		}
	}
	return output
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
	if session.terminal == nil {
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
	if session.terminal == nil || terminalRunning(session) {
		return
	}
	hint := "\x1b[0;2m" + locales.T("messagePressEnterToReconnect") + "\x1b[0m"
	if newLine {
		hint = "\r\n" + hint
	}
	session.terminal.view.Feed([]byte(hint))
}

func releaseSSH(session *remoteSession) {
	stopSSH(session)
	if session.terminal != nil {
		session.terminal.view.Close()
		session.terminal = nil
	}
}
