package host

import (
	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

// RDPTLSGuide belongs to a single connection attempt or site test.
type RDPTLSGuide struct {
	open, jump bool
	reset      bool
	address    string
}

func NewRDPTLSGuide(err error, address string) *RDPTLSGuide {
	reset := errcode.IsCode(err, "rdpTLSReset")
	if !reset && !errcode.IsCode(err, "rdpLegacyTLSRequired") {
		return nil
	}
	return &RDPTLSGuide{open: true, reset: reset, address: address}
}

func (g *RDPTLSGuide) Open() bool { return g != nil && g.open }

func (g *RDPTLSGuide) Title() string {
	if g.reset {
		return locales.T("rdpTLSResetTitle")
	}
	return locales.T("rdpTLSMismatch")
}

// Render returns true only after the guide has finished closing, so focus
// and scrolling can move to the setting without an intervening overlay.
func (g *RDPTLSGuide) Render(c *ui.Context, motion uikit.MotionMode) bool {
	if !g.Open() {
		return false
	}
	dialog := uikit.Modal(c.Key(g), &g.open, uikit.ModalProps{
		Compact: true, Width: 380, Title: g.Title(), Motion: motion,
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, g.address, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).SingleLine()
		detail := locales.T("rdpTLSGuideBody")
		if g.reset {
			detail = locales.T("rdpTLSResetGuide")
		}
		uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextSmall})
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			uikit.Button(c, locales.T("rdpTLSSettings"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).OnClick(func() {
				g.jump = true
				parts.Close()
			})
		})
	})
	return dialog.Dismissed && g.jump
}
