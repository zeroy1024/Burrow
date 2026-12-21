package catalogview

import (
	"context"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

type loginChallenge struct {
	asset.Challenge
	value string
	reply chan string
	open  bool
	modal uikit.ModalController
}

func (v *View) loginPrompt(ctx context.Context, request asset.Challenge) (string, error) {
	q := &loginChallenge{Challenge: request, reply: make(chan string, 1), open: true}
	if len(q.Methods) > 0 {
		q.value = q.Methods[0].Value
	}
	v.runOnUI(func() {
		if ctx.Err() != nil {
			return
		}
		if v.managed.loginModal {
			v.managed.loginModal = false
			v.managed.editor.signingIn = false
			v.managed.editor.err = nil
			v.managed.editor.modal.Close()
		}
		if request.Step == "review" {
			v.managed.reviewing = true
		} else {
			v.managed.challenge = q
		}
		v.notifyDirty()
	})
	if request.Step == "review" {
		return "", nil
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case value, ok := <-q.reply:
		if !ok {
			return "", context.Canceled
		}
		return value, nil
	}
}

func (v *View) loginChallengeModal(c *ui.Context) ui.Element {
	q := v.managed.challenge
	if q == nil {
		return ui.Element{}
	}
	submit := false
	result := uikit.Modal(c.Key(q), &q.open, uikit.ModalProps{Title: "JumpServer", Controller: &q.modal, Width: v.tokens().Size.GroupDialogWidth, Compact: true, Motion: v.motion(c)}, func(parts uikit.ModalParts) {
		action := locales.T("jmsContinue")
		if q.Step == "method" {
			label := locales.T("jmsChooseMFA")
			uikit.Text(c, label, uikit.TextProps{})
			var options []uikit.Option[string]
			for _, method := range q.Methods {
				options = append(options, uikit.Option[string]{Value: method.Value, Label: method.Label})
				if q.value == method.Value && method.Send {
					action = locales.T("jmsSendCode")
				}
			}
			uikit.Select(c, &q.value, options, uikit.SelectProps{Label: label, Motion: v.motion(c)})
		} else {
			label := locales.T("jmsCode") + " · " + q.Method
			uikit.Text(c, label, uikit.TextProps{})
			submit = uikit.PasswordInput(c, &q.value, uikit.InputProps{Label: label}).Input.AutoFocus().Submitted()
		}
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			submit = uikit.Button(c, action, uikit.ButtonProps{Variant: uikit.ButtonPrimary, Disabled: q.value == ""}).Clicked() || submit
		})
	})
	if result.Dismissed {
		close(q.reply)
		v.managed.challenge = nil
		q.value = ""
	} else if !result.Closing && (submit || result.Submit) && q.value != "" {
		q.reply <- q.value
		q.value = ""
		v.managed.challenge = nil
	}
	return result.Panel
}
