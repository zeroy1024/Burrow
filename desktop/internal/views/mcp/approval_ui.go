package mcpview

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	desktopmcp "github.com/zeroy1024/Burrow/desktop/internal/mcp"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

// RevealApprovals ensures the oldest pending confirmation is presented cleanly.
func (v *View) RevealApprovals() {
	v.SyncFromController()
	if len(v.state.pendingApprovals) > 0 && v.state.approvalID == "" {
		v.state.approvalID = v.state.pendingApprovals[0].ID
		v.state.approvalScroll = ui.ScrollState{}
	}
	v.notifyDirty()
}

func (v *View) decideApproval(id string, allow bool) {
	if id == "" || v.deps.MCP == nil {
		return
	}
	// Remove locally before syncing so the user's own decision does not trigger
	// the "request expired / withdrawn" warning toast.
	v.state.pendingApprovals = slices.DeleteFunc(v.state.pendingApprovals, func(p desktopmcp.PendingApproval) bool {
		return p.ID == id
	})
	if v.state.approvalID == id {
		v.state.approvalID = ""
		v.state.approvalScroll = ui.ScrollState{}
	}
	v.deps.MCP.DecideApproval(id, allow)
	v.SyncFromController()
	v.notifyDirty()
}

func reviewTitle(req desktopmcp.PendingApproval) string {
	if name := mcpActionName(req.Tool); name != "" {
		return name
	}
	return locales.T("messageCommandExecution")
}

func reviewEndpoint(conn desktopmcp.Connection) string {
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

func (v *View) renderApprovalModal(c *ui.Context) {
	pending := v.state.pendingApprovals
	if len(pending) == 0 {
		return
	}
	index := slices.IndexFunc(pending, func(p desktopmcp.PendingApproval) bool { return p.ID == v.state.approvalID })
	if index < 0 {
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

	var approved, denied bool
	var cycleDelta int
	open := true
	props := uikit.ModalProps{
		Title:    title,
		Subtitle: subtitle,
		Icon:     uikit.IconSVG(uikit.IconShield),
		Width:    v.theme().Size.McpKeyModal,
		Motion:   v.motion(c),
		Footer: func(parts uikit.ModalParts) {
			uikit.ModalFooter(c).Children(func() {
				var expired bool
				ui.Column(c).MinWidth(0).Shrink(1).Gap(theme.SpaceXS).Children(func() {
					expired = reviewClock(c, req.ExpiresAt)
					uikit.Text(c, locales.T("mcpReviewClosed"), uikit.TextProps{Style: uikit.TextCaption, Tone: uikit.ToneSecondary})
				})
				ui.Spacer(c)
				if len(pending) > 1 {
					ui.Row(c).AlignItems(ui.Center).Gap(theme.SpaceXS).Children(func() {
						if uikit.IconButton(c.Key("prev-req"), uikit.IconArrowLeft, uikit.IconButtonProps{Label: locales.T("mcpPreviousRequest"), Size: uikit.SizeXs}).Clicked() {
							cycleDelta = -1
						}
						uikit.Text(c, fmt.Sprintf("%d / %d", index+1, len(pending)), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).FontFeatures("tnum").SingleLine()
						if uikit.IconButton(c.Key("next-req"), uikit.IconArrowRight, uikit.IconButtonProps{Label: locales.T("mcpNextRequest"), Size: uikit.SizeXs}).Clicked() {
							cycleDelta = 1
						}
					})
				}
				denied = uikit.Button(c, locales.T("mcpPolicyDeny"), uikit.ButtonProps{}).Clicked()
				anchor := ui.Box(c).Key("ready-"+req.ID).Absolute().Size(0, 0).PassThrough()
				start := ui.Local(anchor, "approval-ready", func() time.Time { return c.Now().Add(300 * time.Millisecond) })
				if c.Now().Before(*start) {
					c.After(start.Sub(c.Now()))
				}
				approved = uikit.Button(c.Key(req.ID), locales.T("mcpApproveOnce"), uikit.ButtonProps{
					Variant:  uikit.ButtonPrimary,
					Disabled: expired || c.Now().Before(*start),
				}).Clicked()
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
					v.copyableCode(c.Key("approval-command"), locales.T("messageOriginalCommand"), req.Command)
				} else {
					v.approvalFileSummary(c, req)
				}
			})
		})
	})

	switch {
	case cycleDelta != 0 && len(pending) > 1:
		next := (index + cycleDelta + len(pending)) % len(pending)
		v.state.approvalID = pending[next].ID
		v.state.approvalScroll = ui.ScrollState{}
	case denied || result.Dismissed || !open:
		v.decideApproval(req.ID, false)
	case approved:
		v.decideApproval(req.ID, true)
	}
}

func (v *View) approvalFileSummary(c *ui.Context, req desktopmcp.PendingApproval) {
	local, remote := locales.T("messageLocalPath"), locales.T("messageRemotePath")
	switch {
	case req.LocalPath != "" && req.RemotePath != "":
		if req.Tool == "files_download" {
			v.copyableCode(c.Key("source"), remote, req.RemotePath)
			v.copyableCode(c.Key("destination"), "↓  "+local, req.LocalPath)
		} else {
			v.copyableCode(c.Key("source"), local, req.LocalPath)
			v.copyableCode(c.Key("destination"), "↓  "+remote, req.RemotePath)
		}
	case req.RemotePath != "":
		v.copyableCode(c.Key("approval-remote"), remote, req.RemotePath)
	case req.LocalPath != "":
		v.copyableCode(c.Key("approval-local"), local, req.LocalPath)
	}
	if req.Mode != "" {
		label := map[string]string{
			"overwrite": locales.T("messageOverwrite"),
			"skip":      locales.T("messageSkip"),
			"rename":    locales.T("messageRename"),
			"error":     locales.T("mcpReviewConflict"),
		}[req.Mode]
		if label == "" {
			label = req.Mode
		}
		tone := uikit.ToneSecondary
		if req.Mode == "overwrite" {
			tone = uikit.ToneDanger
		}
		uikit.Text(c, locales.T("messageNameConflicts")+" · "+label, uikit.TextProps{Style: uikit.TextBodyStrong, Tone: tone})
	}
}
