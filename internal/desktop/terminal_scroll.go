package desktop

import (
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

type scrollbarState = uikit.ScrollbarState

type terminalScrollState struct {
	offset ui.ScrollState
	scrollbarState
}

func terminalScrollbar(c *ui.Context, frame, output ui.Element, state *terminalScrollState, surface *theme.Theme, input func(ui.InputEvent) bool) {
	uikit.Scrollbars(c, frame, output, &state.offset, uikit.ScrollbarProps{
		Label: locales.MessageTerminalScrollbar(), State: &state.scrollbarState,
		Top: surface.C.Pane.HeaderHeight, Bottom: surface.C.StatusBar.HeightPane,
		Color: uikit.Color(surface.C.Scrollbar.Color), Input: input,
	})
}
