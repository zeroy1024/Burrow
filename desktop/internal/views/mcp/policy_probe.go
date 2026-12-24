package mcpview

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type policyProbeForm struct {
	input    mcpadmin.PolicyProbe
	category int
	scroll   ui.ScrollState
	busy     bool
	err      error
	result   *mcpadmin.PolicyPreview
}

func (v *View) openProbe() {
	form := &policyProbeForm{}
	if v.state.policyCategorySeg == 2 {
		form.category = 1
	}
	v.state.probe = form
}

func (v *View) runProbe(form *policyProbeForm) {
	ctrl := v.deps.MCP
	input := form.input
	form.busy = true
	form.err, form.result = nil, nil
	ctx := v.ctx()
	v.goWorker(func() {
		result, err := ctrl.PreviewPolicy(ctx, input)
		v.runOnUI(func() {
			if v.state.probe != form {
				return
			}
			form.busy = false
			if form.input == input {
				form.result, form.err = &result, err
			}
			v.notifyDirty()
		})
	})
}

func (v *View) probeModal(c *ui.Context) {
	form := v.state.probe
	if form == nil {
		return
	}
	p := &form.input
	before := *p
	open, run := true, false
	title := locales.T("mcpDryRun")
	props := uikit.ModalProps{Title: title, Subtitle: locales.T("mcpDryHint"), Icon: uikit.IconSVG(uikit.IconShield), Width: v.theme().Size.McpKeyModal, Motion: v.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Children(func() {
				ui.Spacer(c)
				disabled := v.deps.MCP == nil || p.KeyID == "" || p.ConnectionID == "" || strings.TrimSpace(p.Value) == "" || form.busy
				run = uikit.Button(c, locales.T("mcpTry"), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: disabled, Loading: form.busy}).Clicked()
			})
		}}
	dialog := uikit.Modal(c.Key("policy-probe"), &open, props, func(parts uikit.ModalParts) {
		parts.ScrollBody("policy-probe-body", &form.scroll, title, func() {
			uikit.ModalBody(c).Children(func() {
				choose := func(id, label string, value *string, options []uikit.Option[string]) {
					if !slices.ContainsFunc(options, func(opt uikit.Option[string]) bool { return opt.Value == *value }) {
						*value = ""
						if len(options) > 0 {
							*value = options[0].Value
						}
					}
					uikit.FormRow(c, label, uikit.FormRowProps{Align: uikit.RowAlignCenter}, func() ui.Element {
						return uikit.Select(c.Key(id), value, options, uikit.SelectProps{Label: label, Placeholder: label, Disabled: len(options) == 0, Motion: v.motion(c)})
					})
				}
				prev := form.category
				uikit.Segmented(c, &form.category, uikit.SegmentItems([]string{locales.T("messageCommandPolicy"), locales.T("messageFilePolicy")}), uikit.SegmentedProps{Label: locales.T("messagePolicyCategory"), Motion: v.motion(c)})
				if form.category != prev {
					p.Value = ""
				}
				choose("probe-key", locales.T("messageKeyName"), &p.KeyID, v.keyOptions(false))
				choose("probe-connection", locales.T("messageTargetConnection"), &p.ConnectionID, v.connectionOptions(form.category, false))
				label := locales.T("messageOriginalCommand")
				if form.category == 0 {
					p.Action, p.Side = "exec", ""
				} else {
					choose("probe-side", locales.T("mcpPathSide"), &p.Side, []uikit.Option[string]{{Value: "remote", Label: locales.T("mcpRemoteTarget")}, {Value: "local", Label: locales.T("mcpLocalMachine")}})
					var actions []uikit.Option[string]
					for _, a := range uikit.DefaultFilePolicyActions() {
						if !a.Deferred {
							actions = append(actions, uikit.Option[string]{Value: a.ID, Label: a.Label})
						}
					}
					choose("probe-action", locales.T("messageActionType"), &p.Action, actions)
					label = locales.T("messageRemotePath")
					hint := locales.T("mcpDryRemote")
					if p.Side == "local" {
						label = locales.T("messageLocalPath")
						hint = locales.T("mcpDryLocal")
					}
					uikit.Text(c, hint, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
				}
				uikit.Input(c.Key(form.category), &p.Value, uikit.InputProps{Label: label, Placeholder: label, Mono: true}).FillWidth()
				if *p != before {
					form.result, form.err = nil, nil
				}
				if form.err != nil {
					uikit.Banner(c, locales.T("mcpDryBlocked")+" · "+locales.ErrorText(form.err).String(), uikit.BannerProps{Tone: uikit.ToneDanger})
				} else if result := form.result; result != nil {
					effect, tone := policyEffect(result.Effect)
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.SpaceSM).Children(func() {
						uikit.Text(c, locales.T("mcpPreviewResult"), uikit.TextProps{Style: uikit.TextBodyStrong})
						uikit.Badge(c, effect, uikit.BadgeProps{Tone: tone, Dot: true})
						ui.Spacer(c)
						uikit.Text(c, locales.T("mcpGrantOK"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSuccess})
					})
					if len(result.Hits) == 0 {
						uikit.Text(c, locales.T("mcpNoMatches"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
					}
					for _, hit := range result.Hits {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.SpaceSM).Children(func() {
							effect, tone := policyEffect(hit.Effect)
							uikit.Badge(c, effect, uikit.BadgeProps{Tone: tone})
							uikit.Text(c, fmt.Sprintf("%s · v%d", hit.Name, hit.Version), uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…").Shrink(1)
							uikit.Text(c, hit.Rule, uikit.TextProps{Style: uikit.TextMono, Tone: uikit.ToneSecondary}).MinWidth(0).Grow(1)
						})
					}
				}
			})
		})
	})
	if !open || dialog.Dismissed {
		v.state.probe = nil
		return
	}
	if run {
		v.runProbe(form)
	}
}
