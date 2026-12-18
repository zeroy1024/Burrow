package sshview

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

// Display fields only. A managed pane never enters an SSH connection group,
// host catalog, gateway chain, or local credential lookup.
func managedDisplay(item asset.Choice) profile.Endpoint {
	return profile.Endpoint{Protocol: "jumpserver", Name: item.Name, Host: item.Address, User: item.Account}
}
func managedPlaceholder(ref asset.Ref) string {
	return "JumpServer · " + strings.ToUpper(ref.Protocol) + " · " + ref.AssetID[:min(8, len(ref.AssetID))]
}

func (v *View) newManagedSession(ref asset.Ref, label profile.Endpoint) *remoteSession {
	if label.Name == "" {
		label.Name = managedPlaceholder(ref)
	}
	s := v.newDisconnectedSession("", managedDisplay(asset.Choice{Name: label.Name, Address: label.Host, Account: label.User}), false, nil)
	s.managed = &ref
	return s
}

// Managed terminal scrollback, labels and previews belong to one login.
// Keep only the reference and pane geometry when the source signs out.
func (v *View) clearSignedOutPane(s *remoteSession) {
	select {
	case <-s.managedDone:
	default:
		return
	}
	s.managedDone = nil
	releaseSession(s)
	if v.drag != nil && v.drag.session == s {
		v.drag.capture = nil
	}
	v.clearTerminalPreviews()
	s.endpoint = managedDisplay(asset.Choice{Name: managedPlaceholder(*s.managed)})
	s.transcript, s.output = nil, nil
	s.state = disconnected
	s.markViewed()
	showSSHMessage(s, locales.T("jmsSignInRequired"))
	s.focusPending = v.sshSessionFocused(s)
}

func (s *remoteSession) reopenTarget() closedWorkspaceTab {
	return closedWorkspaceTab{managed: s.managed, host: s.host, endpoint: profile.CloneEndpoint(s.endpoint), temporary: s.temporary, connection: s.connection}
}
func (v *View) recreate(t closedWorkspaceTab) *remoteSession {
	if t.managed != nil {
		return v.newManagedSession(*t.managed, t.endpoint)
	}
	return v.newDisconnectedSession(t.host, t.endpoint, t.temporary, t.connection)
}
func (v *View) OpenManaged(target asset.Choice) {
	if target.Ref.Validate() != nil {
		return
	}
	s := v.newManagedSession(target.Ref, managedDisplay(target))
	v.nextTab++
	v.tabs.Items = append(v.tabs.Items, &workspaceTab{id: v.nextTab, paneTab: workspace.NewTab(s)})
	v.activateTab(len(v.tabs.Items) - 1)
	v.startSession(s, false)
}

func (v *View) startManaged(s *remoteSession, run *paneRuntime) {
	ref := *s.managed
	if ref.Protocol != "ssh" {
		v.openFailed(s, run, errcode.New("remoteUnsupported"))
		return
	}
	cols, rows := v.initialTerminalSize(s)
	prompt := v.managedPrompt(s, run)
	showSSHMessage(s, locales.T("messageConnectingTo")+s.endpoint.Name+"…")
	v.openTerminal(s, run, func(ctx context.Context) (terminalHandle, error) {
		h, err := v.deps.App.OpenManagedTerminal(ctx, ref, cols, rows, prompt, v.invalidate)
		if err != nil {
			return nil, err
		}
		return h, nil
	})
}

func (s *remoteSession) policy() *remote.Policy {
	if s.runtime == nil {
		return nil
	}
	if s.desktop != nil {
		return s.desktop.session.Policy()
	}
	if stream, ok := s.runtime.Stream().(interface{ Policy() *remote.Policy }); ok {
		return stream.Policy()
	}
	return nil
}
func (s *remoteSession) managedStatus() string {
	text := "JumpServer · " + strings.ToUpper(s.managed.Protocol)
	state := s.policy().State()
	if state.Expired {
		text = locales.T("jmsExpired")
	} else if state.Paused {
		text = locales.T("jmsPaused")
	} else if s.state == connecting && s.runtime != nil && s.runtime.awaitingApproval {
		text = locales.T("jmsWaiting")
	}
	return text
}
func (v *View) managedActions(c *ui.Context, s *remoteSession) {
	if policy := s.policy(); policy != nil && policy.State().Active() {
		enabled := policy.State().Clipboard
		before := enabled
		uikit.IconButton(c, uikit.IconSVG(uikit.IconCopy), uikit.IconButtonProps{Label: locales.T("jmsClipboard"), On: &enabled, Variant: uikit.IconOnWindow})
		if before != enabled {
			policy.EnableClipboard(enabled)
			if !enabled && s.desktop != nil {
				s.desktop.session.Display().SetClipboard("")
			}
		}
	}
}

type challenge struct {
	ctx context.Context
	asset.Challenge
	target, value string
	reply         chan string
	open          bool
	submit        bool
	modal         uikit.ModalController
}

func (v *View) managedPrompt(s *remoteSession, run *paneRuntime) app.ManagedPrompt {
	return func(ctx context.Context, request asset.Challenge) (string, error) {
		q := &challenge{ctx: ctx, Challenge: request, reply: make(chan string, 1), open: true}
		if len(q.Methods) > 0 {
			q.value = q.Methods[0].Value
		}
		v.runOnUI(func() {
			if !s.owns(run) || ctx.Err() != nil {
				return
			}
			q.target = s.endpoint.Name
			run.awaitingApproval = q.Step == "review"
			v.challenges = append(v.challenges, q)
			v.invalidate()
		})
		select {
		case <-ctx.Done():
			v.invalidate()
			return "", ctx.Err()
		case answer, ok := <-q.reply:
			if !ok {
				return "", context.Canceled
			}
			return answer, nil
		}
	}
}

func (q *challenge) valid() bool {
	switch q.Step {
	case "review":
		return true
	case "reason":
		return strings.TrimSpace(q.value) != "" && utf8.RuneCountInString(q.value) <= 4096
	case "mfa":
		return strings.TrimSpace(q.value) != "" && len(q.value) <= 1024
	case "method":
		for _, m := range q.Methods {
			if m.Value == q.value {
				return true
			}
		}
	}
	return false
}

func (v *View) renderChallenge(c *ui.Context) {
	for len(v.challenges) > 0 && v.challenges[0].ctx.Err() != nil {
		v.challenges[0].value = ""
		v.challenges[0] = nil
		v.challenges = v.challenges[1:]
	}
	if len(v.challenges) == 0 {
		return
	}
	q := v.challenges[0]
	label := locales.T("jmsReview")
	switch q.Step {
	case "method":
		label = locales.T("jmsChooseMFA")
	case "mfa":
		label = locales.T("jmsCode") + " · " + q.Method
	case "reason":
		label = locales.T("jmsReason")
	case "review":
		if len(q.Reviewers) != 0 {
			label += "\n" + fmt.Sprintf(locales.T("jmsReviewers"), strings.Join(q.Reviewers, ", "))
		}
	}
	submit := false
	r := uikit.Modal(c.Key(q), &q.open, uikit.ModalProps{Title: "JumpServer · " + q.target, Controller: &q.modal, Width: v.tokens().Size.GroupDialogWidth, Compact: true, Motion: v.motion(c)}, func(parts uikit.ModalParts) {
		uikit.Text(c, label, uikit.TextProps{Style: uikit.TextSmall})
		action := locales.T("jmsContinue")
		if q.Step == "method" {
			options := make([]uikit.Option[string], len(q.Methods))
			for i, m := range q.Methods {
				options[i] = uikit.Option[string]{Value: m.Value, Label: m.Label}
			}
			uikit.Select(c, &q.value, options, uikit.SelectProps{Label: label, Motion: v.motion(c)})
			for _, m := range q.Methods {
				if m.Value == q.value && m.Send {
					action = locales.T("jmsSendCode")
				}
			}
		}
		if q.Step == "mfa" {
			uikit.PasswordInput(c, &q.value, uikit.InputProps{Label: label}).Input.AutoFocus()
		}
		if q.Step == "reason" {
			uikit.Input(c, &q.value, uikit.InputProps{Label: label}).AutoFocus()
		}
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			submit = uikit.Button(c, action, uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: !q.valid()}).Clicked()
		})
	})
	if !r.Closing && (submit || r.Submit && q.Step != "method") && q.valid() {
		q.submit = true
		q.modal.Close()
	}
	if r.Dismissed {
		if q.submit {
			q.reply <- q.value
		}
		close(q.reply)
		q.value = ""
		v.challenges[0] = nil
		v.challenges = v.challenges[1:]
		c.Invalidate()
	}
}
