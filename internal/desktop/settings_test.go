package desktop

import (
	"bytes"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/termtheme"
	"github.com/zeroy1024/Burrow/internal/uikit"
)

func TestTerminalPreviewOutputPreservesWrappedLayout(t *testing.T) {
	prefs := termtheme.DefaultPrefs()
	scheme := termtheme.Current()
	spans := terminalSpans(terminalPreviewOutput(), scheme, prefs, 0, 0)
	for _, width := range []int{85, 155, 480} {
		for _, scale := range []float32{1, 1.25, 2} {
			render := func(view func(*ui.Context)) []byte {
				return ui.Render(func(c *ui.Context) {
					ui.Column(c).FillWidth().Background(uikit.Color(scheme.Background)).
						Font(strings.Join(prefs.FontFamily, ", ")).FontSize(prefs.FontSize).Children(func() { view(c) })
				}, width, 480, scale).Pix
			}
			want := render(func(c *ui.Context) {
				var line []ui.Span
				for _, span := range spans {
					text, end := strings.CutSuffix(span.Text, "\n")
					span.Text = text
					line = append(line, span)
					if end {
						ui.RichText(c, line...).FixedLineHeight(prefs.LineHeight).FillWidth()
						line = nil
					}
				}
				ui.RichText(c, line...).FixedLineHeight(prefs.LineHeight).FillWidth()
			})
			got := render(func(c *ui.Context) {
				ui.RichText(c, spans...).FixedLineHeight(prefs.LineHeight).FillWidth()
			})
			if !bytes.Equal(got, want) {
				t.Fatalf("terminal preview changed at width %d, scale %.2f", width, scale)
			}
		}
	}
}
