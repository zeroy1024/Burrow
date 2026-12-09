package vt

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/termtheme"
)

func FuzzTextStateParse(f *testing.F) {
	f.Add("hello world\n")
	f.Add("\x1b[1;31merror\x1b[0m\r\n")
	f.Add("\x1b[38;5;208;48;2;10;20;30mcolor\x1b[39;49m\a")
	f.Add("\x1b]8;id=1;https://example.com\x07link\x1b]8;;\x1b\\")
	f.Add("\x1b[999;38;2;300;400;500m\x1b[\x1b]")
	f.Add("\x1b[38;5m\x1b[48;2;1m\x1b")

	scheme, _ := termtheme.Lookup(termtheme.DefaultDark)
	style := TextStyle{Background: ui.Color{R: 0x1e, G: 0x1e, B: 0x2e, A: 0xff}, BoldIsBright: true}

	f.Fuzz(func(t *testing.T, input string) {
		var state TextState
		lines, _ := state.Parse(input)
		_ = TranscriptNeedsOriginalBackground(lines, scheme)
		_ = PlainText(lines)
		for _, line := range lines {
			_ = line.Bytes()
			_ = Spans(line, scheme, style, 0, 4)
			for _, chunk := range line.SplitBytes(16) {
				_ = chunk.Bytes()
			}
		}
	})
}
