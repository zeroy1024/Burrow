package mcpview

import (
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

// Highlight the original bytes, including separators and quoting. Never
// reconstruct a command from parsed words or use presentation for execution.
var commandTokens = regexp.MustCompile(`'[^']*'|"(?:[^"\\]|\\.)*"|\$[[:alnum:]_]+|[;&|<>]+|[^\s;&|<>'"$]+`)

func commandSpans(command string) []ui.Span {
	var spans []ui.Span
	pos := 0
	executable := true
	for _, m := range commandTokens.FindAllStringIndex(command, -1) {
		space := command[pos:m[0]]
		if space != "" {
			spans = append(spans, ui.Span{Text: space})
			if strings.Contains(space, "\n") {
				executable = true
			}
		}
		token := command[m[0]:m[1]]
		tone := uikit.ToneNeutral
		switch token[0] {
		case ';', '&', '|', '<', '>':
			tone = uikit.ToneDanger
			executable = true
		case '\'', '"':
			tone = uikit.ToneSuccess
			executable = false
		case '$', '-':
			tone = uikit.ToneWarning
		default:
			if executable {
				tone = uikit.ToneAccent
			}
			executable = false
		}
		spans = append(spans, ui.Span{Text: token, Color: uikit.ToneColor(tone)})
		pos = m[1]
	}
	if pos < len(command) {
		spans = append(spans, ui.Span{Text: command[pos:]})
	}
	return spans
}

func (v *View) commandPreview(c *ui.Context, command string) {
	if len(command) > 8192 {
		v.copyableCode(c.Key("mcp-approval-command"), locales.T("messageOriginalCommand"), command)
		return
	}
	t := v.theme()
	root := ui.Column(c).FillWidth().Gap(6)
	raw := ui.Local(root, "raw-command", func() bool { return false })
	root.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			uikit.Text(c, locales.T("messageOriginalCommand"), uikit.TextProps{Style: uikit.TextLabel})
			ui.Spacer(c)
			toggle := locales.T("mcpShowRaw")
			if *raw {
				toggle = locales.T("mcpShowSyntax")
			}
			if uikit.Button(c, toggle, uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm}).Clicked() {
				*raw = !*raw
			}
			if uikit.IconButton(c, uikit.IconCopy, uikit.IconButtonProps{Key: "copy-command", Label: locales.T("commonCopy"), Size: uikit.SizeSm}).Clicked() {
				v.copyText(command)
			}
		})
		if *raw {
			ui.TextAreaBase(c, &command).ReadOnly(true).Label(locales.T("messageOriginalCommand")).Lines(2, 12).FillWidth().Font(t.Font.Family.Mono).Padding(10).Background(uikit.Color(t.Color.Surface.Sunken))
			return
		}
		ui.Box(c).FillWidth().Padding(12).Radius(t.Radius.ControlSm).Background(uikit.Color(t.Color.Surface.Sunken)).Children(func() {
			ui.RichText(c, commandSpans(command)...).Font(t.Font.Family.Mono).FontSize(t.Font.Size.Body).FillWidth().Selectable()
		})
	})
}
