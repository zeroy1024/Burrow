package shell

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

type sshPromptUIState struct {
	activeID string
	modal    uikit.ModalController
	secret   string
	open     bool
}

func (s *Shell) hasSSHPrompt() bool {
	return s.promptQueue != nil && s.promptQueue.Len() > 0
}

func (s *Shell) onConnPromptChange() {
	w := s.windowAtomic.Load()
	if w == nil {
		return
	}
	w.Update(func() {
		if s.hasSSHPrompt() && !w.IsVisible() {
			s.showMainWindow()
		}
		w.Invalidate()
	})
}

func (s *Shell) renderSSHPromptModal(c *ui.Context) {
	if s.promptQueue == nil {
		return
	}
	pending := s.promptQueue.Pending()
	if len(pending) == 0 {
		if s.promptUI.activeID != "" {
			s.promptUI.secret = ""
			s.promptUI.activeID = ""
			s.promptUI.open = false
		}
		return
	}
	p := pending[0]
	if s.promptUI.activeID != p.ID {
		s.promptUI.activeID = p.ID
		s.promptUI.secret = ""
		s.promptUI.open = true
		s.promptUI.modal = uikit.ModalController{}
	}
	var address string
	var title locales.Text
	var detail locales.Text
	var fingerprint, keyType string
	var echo bool
	isHostKey := p.HostKey != nil
	if isHostKey {
		address = p.HostKey.Hostname
		title = locales.FromText(p.HostKey.Title)
		if title.Empty() {
			title = locales.Key("messageTrustTheServerSHostKey")
		}
		fingerprint, keyType = p.HostKey.Fingerprint, p.HostKey.KeyType
	} else {
		address = p.Auth.Address
		title = locales.FromText(p.Auth.Title)
		if title.Empty() {
			title = locales.Key("messageEnterSshPassword")
		}
		echo = p.Auth.Echo
		parts := make([]string, 0, 3)
		if text := locales.FromText(p.Auth.Detail).String(); text != "" {
			parts = append(parts, text)
		}
		if p.Auth.Instruction != "" {
			parts = append(parts, p.Auth.Instruction)
		}
		if p.Auth.Question != "" {
			parts = append(parts, p.Auth.Question)
		}
		if len(parts) > 0 {
			detail = locales.Raw(strings.Join(parts, "\n"))
		}
	}

	t := theme.Current()
	canSave := isHostKey && p.HostKey.Certificate && p.HostKey.CanSaveCertificate
	width := t.Size.HostDialogWidth
	if canSave {
		width = max(width, 400)
	}
	answer := func(accepted, save bool) {
		if isHostKey {
			if accepted {
				p.RespondHostKey(coreapp.HostKeyDecision{Trusted: true, SaveCertificate: save})
			} else {
				p.Cancel()
			}
		} else {
			secret := s.promptUI.secret
			s.promptUI.secret = ""
			if accepted {
				p.RespondAuth(coreapp.AuthPromptReply{Accepted: true, Secret: secret})
			} else {
				p.Cancel()
			}
		}
		s.promptUI.modal.Close()
	}
	result := uikit.Modal(c.Key("ssh-prompt").Key(p.ID), &s.promptUI.open, uikit.ModalProps{
		Controller: &s.promptUI.modal,
		Title:      title.String(),
		Compact:    true,
		Width:      width,
		Motion:     s.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, address, uikit.TextProps{Style: uikit.TextSmall})
		if isHostKey {
			help := locales.T("messageThisIsYourFirstConnectionToThisServerVerifyTheHostKeyFingerprint")
			if p.HostKey.Certificate {
				help = locales.T("desktopVerifyOnce")
				if canSave {
					help = locales.T("desktopVerifySave")
					if p.HostKey.CertificateDraft {
						help = locales.T("desktopVerifyDraft")
					}
				}
			}
			uikit.Text(c, help, uikit.TextProps{Style: uikit.TextSmall})
			uikit.Text(c, fmt.Sprintf("%s\n%s", keyType, fingerprint), uikit.TextProps{Style: uikit.TextMono}).Selectable()
		} else {
			if echo {
				uikit.Input(c, &s.promptUI.secret, uikit.InputProps{Label: title.String(), Mono: true}).FillWidth().AutoFocus()
			} else {
				uikit.PasswordInput(c, &s.promptUI.secret, uikit.InputProps{Label: title.String(), Mono: true}).Input.FillWidth().AutoFocus()
			}
			d := detail.String()
			if d == "" {
				d = locales.T("messageUsedOnlyForThisConnectionAndNotSavedInTheConfiguration")
			}
			uikit.Text(c, d, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		}
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			label := locales.T("messageConnect")
			if canSave {
				uikit.Button(c, locales.T("desktopTrustOnce"), uikit.ButtonProps{}).OnClick(func() { answer(true, false) })
				label = locales.T("desktopTrustSave")
			} else if isHostKey {
				label = locales.T("messageTrustAndConnect")
			}
			uikit.Button(c, label, uikit.ButtonProps{Variant: uikit.ButtonPrimary}).OnClick(func() { answer(true, canSave) })
		})
	})
	if result.Submit && !(isHostKey && p.HostKey.Certificate) {
		answer(true, false)
	}
	if !s.promptUI.open {
		p.Cancel()
		s.promptUI.secret = ""
		s.promptUI.activeID = ""
		if s.promptQueue.Len() > 0 {
			c.Invalidate()
		}
	}
}

func (s *Shell) renderQuitConfirmModal(c *ui.Context) {
	if !s.quitConfirmOpen {
		return
	}
	t := theme.Current()
	open := true
	confirmed := false
	result := uikit.Modal(c.Key("quit-confirm"), &open, uikit.ModalProps{
		Controller: &s.quitConfirmModal,
		Title:      locales.T("messageQuitApp"),
		Compact:    true,
		Width:      t.Size.GroupDialogWidth,
		Motion:     s.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, locales.T("messageCloseActiveConnection"), uikit.TextProps{})
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			confirmed = uikit.Button(c, locales.T("messageQuitApp"), uikit.ButtonProps{Variant: uikit.ButtonDanger}).Clicked()
		})
	})
	if confirmed || result.Submit {
		s.quitConfirmOpen = false
		s.quitConfirmModal.Close()
		s.invokeQuit()
		return
	}
	if result.Dismissed || !open {
		s.quitConfirmOpen = false
	}
}

func (s *Shell) renderTerminalErrorModal(c *ui.Context) {
	if s.terminalErrorAlert == nil {
		return
	}
	t := theme.Current()
	open := true
	errText := locales.ErrorText(s.terminalErrorAlert).String()
	result := uikit.Modal(c.Key("terminal-error"), &open, uikit.ModalProps{
		Controller: &s.terminalErrorModal,
		Title:      locales.T("messageTerminalSettings"),
		Compact:    true,
		Width:      t.Size.GroupDialogWidth,
		Motion:     s.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Banner(c, errText, uikit.BannerProps{
			Tone: uikit.ToneDanger,
			Icon: uikit.IconSVG(uikit.IconAlertCircle),
		})
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonClose"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).OnClick(parts.RequestDismiss)
		})
	})
	if result.Dismissed || !open {
		s.terminalErrorAlert = nil
	}
}
