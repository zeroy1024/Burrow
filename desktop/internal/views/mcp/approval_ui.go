package mcpview

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app/mcpadmin"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

func (v *View) queueVisible() bool {
	return v.state.approvalQueue && v.inMCPSection() && v.ActiveTab() == TabApprovals
}

func (v *View) RevealApprovals() {
	v.clearComparison()
	v.state.approvalID = ""
	v.state.approvalQueue = true
	if v.deps.Host != nil {
		v.deps.Host.SwitchSection(host.SectionMCP)
	}
	v.SetTab(TabApprovals)
}

func reviewTitle(req mcpadmin.PendingApproval) string {
	if req.Tool == "" {
		return locales.T("messageCommandExecution")
	}
	return mcpActionName(req.Tool)
}

func reviewEndpoint(conn mcpadmin.Connection) string {
	if conn.Host == "" {
		return conn.Name
	}
	target := conn.Host
	if conn.Port > 0 {
		target = net.JoinHostPort(conn.Host, strconv.Itoa(conn.Port))
	}
	if conn.User != "" {
		target = conn.User + "@" + target
	}
	return target
}

func reviewClock(c *ui.Context, expires time.Time) bool {
	if expires.IsZero() {
		return false
	}
	remaining := time.Until(expires)
	seconds := max(0, int((remaining+time.Second-1)/time.Second))
	if remaining > 0 {
		c.After(remaining - time.Duration(seconds-1)*time.Second)
	}
	tone := uikit.ToneSecondary
	if seconds <= 15 {
		tone = uikit.ToneDanger
	}
	clock := fmt.Sprintf("%02d:%02d", seconds/60, seconds%60)
	uikit.Text(c, fmt.Sprintf(locales.T("mcpReviewEnds"), clock), uikit.TextProps{Style: uikit.TextBodyStrong, Tone: tone}).FontFeatures("tnum").SingleLine()
	return remaining <= 0
}

func (v *View) approvalsTab(c *ui.Context) {
	pending := v.state.pendingApprovals
	if len(pending) == 0 {
		uikit.EmptyState(c, uikit.EmptyProps{IconName: uikit.IconShield, Title: locales.T("mcpQueueNone")}).Root.Grow(1)
		return
	}
	size := v.theme().Size
	uikit.TableViewport(c, &v.state.queueScroll, uikit.TableViewportProps{Label: locales.T("mcpQueue"), MinWidth: size.McpApprovalMinWidth, PaddingY: theme.SpaceSM}, func() {
		ui.Column(c).FillWidth().Gap(theme.SpaceSM).Children(func() {
			for _, req := range pending {
				ui.Row(c).Key(req.ID).FillWidth().Padding(theme.SpaceMD, theme.SpaceLG).Gap(theme.SpaceMD).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Width(size.McpApprovalKeyWidth).Gap(theme.SpaceXS).Children(func() {
						uikit.Text(c, req.KeyName, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
						uikit.Text(c, reviewEndpoint(req.Connection), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…")
					})
					ui.Column(c).Grow(1).MinWidth(0).Gap(theme.SpaceXS).Children(func() {
						uikit.Text(c, reviewTitle(req)+"  ·  "+req.Connection.Name, uikit.TextProps{Style: uikit.TextBodyStrong}).SingleLine().Ellipsis("…")
						summary := req.Command
						if summary == "" {
							summary = req.Path
						}
						uikit.Text(c, summary, uikit.TextProps{Style: uikit.TextMono, Tone: uikit.ToneSecondary}).SingleLine().Ellipsis("…")
					})
					expired := reviewClock(c, req.ExpiresAt)
					if uikit.Button(c, locales.T("mcpReview"), uikit.ButtonProps{Disabled: expired}).Clicked() {
						v.state.approvalQueue = false
						v.state.approvalID = req.ID
						v.state.approvalScroll = ui.ScrollState{}
					}
				})
			}
		})
	})
}

func approveText(req mcpadmin.PendingApproval) string {
	switch req.Action {
	case "read":
		return locales.T("mcpReviewRead")
	case "create":
		return locales.T("mcpReviewCreate")
	case "write":
		return locales.T("mcpReviewWrite")
	case "browse":
		return locales.T("mcpReviewBrowse")
	}
	return locales.T("mcpApproveOnce")
}

func (v *View) renderApprovalModal(c *ui.Context) {
	if v.queueVisible() {
		return
	}
	pending := v.state.pendingApprovals
	if len(pending) == 0 {
		return
	}
	index := slices.IndexFunc(pending, func(p mcpadmin.PendingApproval) bool { return p.ID == v.state.approvalID })
	if index < 0 {
		// Never let a click on a disappearing request land on its successor.
		v.clearComparison()
		index = 0
		v.state.approvalID = pending[index].ID
		v.state.approvalScroll = ui.ScrollState{}
	}
	req := pending[index]
	title := reviewTitle(req)
	subtitle := req.Connection.Name
	if req.KeyName != "" && subtitle != "" {
		subtitle = req.KeyName + "  →  " + subtitle
	} else if req.KeyName != "" {
		subtitle = req.KeyName
	}
	var approved, denied, queue bool
	open := true
	props := uikit.ModalProps{Title: title, Subtitle: subtitle, Icon: uikit.IconSVG(uikit.IconShield), Width: v.theme().Size.McpKeyModal, Motion: v.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Children(func() {
				var expired bool
				ui.Column(c).MinWidth(0).Shrink(1).Gap(theme.SpaceXS).Children(func() {
					expired = reviewClock(c, req.ExpiresAt)
					uikit.Text(c, locales.T("mcpReviewClosed"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
				})
				ui.Spacer(c)
				label := fmt.Sprintf("%s  %d / %d", locales.T("mcpQueueOpen"), index+1, len(pending))
				queue = uikit.Button(c, label, uikit.ButtonProps{Variant: uikit.ButtonPlain, Size: uikit.SizeSm}).Clicked()
				denied = uikit.Button(c, locales.T("mcpPolicyDeny"), uikit.ButtonProps{}).Clicked()
				anchor := ui.Box(c).Key("ready-"+req.ID).Absolute().Size(0, 0).PassThrough()
				start := ui.Local(anchor, "approval-ready", func() time.Time { return c.Now().Add(300 * time.Millisecond) })
				if c.Now().Before(*start) {
					c.After(start.Sub(c.Now()))
				}
				approved = uikit.Button(c.Key(req.ID), approveText(req), uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: expired || c.Now().Before(*start)}).Clicked()
			})
		},
	}
	result := uikit.Modal(c.Key("mcp-approval-modal").Key(req.ID), &open, props, func(parts uikit.ModalParts) {
		parts.ScrollBody("mcp-approval-details", &v.state.approvalScroll, title, func() {
			uikit.ModalBody(c).Gap(theme.SpaceSM).Children(func() {
				if endpoint := reviewEndpoint(req.Connection); endpoint != "" {
					tone := uikit.ToneNeutral
					if strings.EqualFold(req.Connection.User, "root") {
						tone = uikit.ToneDanger
					}
					ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.SpaceSM).Children(func() {
						uikit.Text(c, locales.T("mcpReviewTarget"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
						uikit.Text(c, endpoint, uikit.TextProps{Style: uikit.TextBodyStrong, Mono: true, Tone: tone}).MinWidth(0).Shrink(1)
					})
				}
				if req.Command != "" {
					v.commandPreview(c, req.Command)
				} else {
					v.approvalFiles(c, req)
				}
				if req.Policies != "" {
					uikit.Banner(c, req.Policies, uikit.BannerProps{Tone: uikit.ToneWarning, Icon: uikit.IconSVG(uikit.IconShield)})
				}
			})
		})
	})
	switch {
	case denied || result.Dismissed || !open:
		v.decideApproval(req.ID, false)
	case queue:
		v.RevealApprovals()
	case approved:
		v.decideApproval(req.ID, true)
	}
}

func (v *View) approvalFiles(c *ui.Context, req mcpadmin.PendingApproval) {
	local, remote := locales.T("messageLocalPath"), locales.T("messageRemotePath")
	side := remote
	if req.Side == "local" {
		side = local
	}
	action := mcpFileActionName(req.Action)
	if req.LocalPath != "" && req.RemotePath != "" {
		from, to := local, remote
		src, dst := req.LocalPath, req.RemotePath
		if req.Side == "local" {
			src = req.Path
		} else {
			dst = req.Path
		}
		if req.Tool == "files_download" {
			from, to = to, from
			src, dst = dst, src
		}
		task := req.OperationID
		if req.TaskID != 0 {
			task = fmt.Sprintf(locales.T("mcpReviewTask"), req.TaskID)
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(theme.SpaceSM).Children(func() {
			uikit.Badge(c, side+" · "+action, uikit.BadgeProps{Tone: uikit.ToneAccent})
			uikit.Text(c, task, uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).Shrink(1).SingleLine().Ellipsis("…")
			ui.Spacer(c)
			uikit.Text(c, fmt.Sprintf(locales.T("mcpReviewStep"), req.ApprovedSteps), uikit.TextProps{Style: uikit.TextFootnote})
		})
		v.copyableCode(c.Key("source"), from, src)
		v.copyableCode(c.Key("destination"), "↓  "+to, dst)
		uikit.Text(c, locales.T("mcpApprovalScope"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
	} else {
		v.copyableCode(c.Key("approval-path"), action+" · "+side, req.Path)
	}
	if req.ActualPath != "" && req.ActualPath != req.Path {
		v.copyableCode(c.Key("approval-actual"), locales.T("mcpActualPath")+" · "+side, req.ActualPath)
	}
	if req.Conflict != "" {
		label := map[string]string{"overwrite": locales.T("messageOverwrite"), "skip": locales.T("messageSkip"), "rename": locales.T("messageRename"), "error": locales.T("mcpReviewConflict")}[req.Conflict]
		tone := uikit.ToneSecondary
		if req.Conflict == "overwrite" {
			tone = uikit.ToneDanger
		}
		uikit.Text(c, locales.T("messageNameConflicts")+" · "+label, uikit.TextProps{Style: uikit.TextBodyStrong, Tone: tone})
	}
	if req.Tool == "files_write" {
		if req.Action == "write" {
			uikit.Banner(c, locales.T("mcpReviewReplace"), uikit.BannerProps{Tone: uikit.ToneWarning})
			v.comparisonView(c, req)
		}
		v.copyableCode(c.Key("approval-text"), fmt.Sprintf(locales.T("mcpWritePreview"), len(req.Text)), req.Text)
	}
}

type fileComparison struct {
	cancel          context.CancelFunc
	loading, failed bool
	diff            *uikit.TextDiff
}

func (v *View) clearComparison() {
	if data := v.state.comparison; data != nil {
		data.cancel()
		v.state.comparison = nil
	}
}

func (v *View) comparisonView(c *ui.Context, req mcpadmin.PendingApproval) {
	ctrl := v.deps.MCP
	if ctrl == nil {
		return
	}
	current := v.state.comparison
	if len(req.Text) > mcpadmin.MaxComparisonBytes || current != nil && current.failed {
		uikit.Text(c, locales.T("mcpCompareUnavailable"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		return
	}
	if current == nil {
		if uikit.Button(c, locales.T("mcpCompare"), uikit.ButtonProps{Size: uikit.SizeSm}).Clicked() {
			ctx, cancel := context.WithTimeout(v.ctx(), 10*time.Second)
			data := &fileComparison{loading: true, cancel: cancel}
			v.state.comparison = data
			v.goWorker(func() {
				defer cancel()
				old, err := ctrl.ReadApprovalOriginal(ctx, req.ID)
				var diff *uikit.TextDiff
				if err == nil && old != req.Text {
					diff = uikit.NewTextDiff(old, req.Text)
				}
				v.runOnUI(func() {
					if v.state.comparison != data || v.state.approvalID != req.ID {
						return
					}
					data.loading = false
					data.failed = err != nil
					data.diff = diff
					v.notifyDirty()
				})
			})
		}
		return
	}
	if current.loading {
		uikit.Text(c, locales.T("mcpCompareLoading"), uikit.TextProps{Tone: uikit.ToneSecondary})
		return
	}
	switch {
	case current.diff == nil:
		uikit.Text(c, locales.T("mcpCompareEqual"), uikit.TextProps{Tone: uikit.ToneSecondary})
	case current.diff.LineEndingsOnly:
		uikit.Text(c, locales.T("mcpCompareLineEndings"), uikit.TextProps{Tone: uikit.ToneWarning})
	default:
		uikit.Text(c, locales.T("mcpCompareNote"), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary})
		current.diff.View(c.Key(req.ID)).FillWidth().Height(v.theme().Size.McpDiffHeight).Shrink(0)
	}
}
