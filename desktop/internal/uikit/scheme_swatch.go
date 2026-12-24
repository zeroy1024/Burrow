package uikit

import (
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/termtheme"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

func SchemeOptions(c *ui.Context, t *theme.Theme, names []string) []Option[string] {
	options := make([]Option[string], 0, len(names))
	for _, name := range names {
		scheme, ok := termtheme.Lookup(name)
		if !ok {
			continue
		}
		bg := Color(scheme.Background)
		options = append(options, Option[string]{Value: name, Label: name, Leading: func() {
			schemeSwatch(c, t, bg)
		}})
	}
	return options
}

func schemeSwatch(c *ui.Context, t *theme.Theme, bg ui.Color) ui.Element {
	swatch := ui.Box(c).Size(t.Size.IconSm, t.Size.IconSm).Shrink(0).Radius(t.Radius.Chip).PassThrough()
	return SurfaceBorder(swatch, bg, t.Size.Hairline, Color(t.Color.Border.Field))
}

// SchemePairSwatch keeps the follow-system preview the same width as a single scheme.
func SchemePairSwatch(c *ui.Context, t *theme.Theme, light, dark *termtheme.Scheme) {
	swatch := schemeSwatch(c, t, Color(light.Background))
	if light.Background != dark.Background {
		swatch.Column().Clip().AlignItems(ui.End).Children(func() {
			ui.Box(c).FillHeight().WidthPercent(50).Background(Color(dark.Background)).PassThrough()
		})
	}
}
