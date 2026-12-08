package gatewayview

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

func BenchmarkGatewayRouteFlow(b *testing.B) {
	var builds int
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		uikit.Install(c)
		ui.Row(c).Fill().Padding(12).AlignItems(ui.Center).Children(func() {
			gatewayRouteLink(c, theme.Current(), "WireGuard", gatewayLinkFlow, false)
		})
	}, 260, 60)
	tt.SetScale(2)

	b.ReportAllocs()
	builds = 0
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Advance(300 * time.Millisecond)
	}
	b.ReportMetric(float64(builds)/float64(b.N), "builds/op")
}
