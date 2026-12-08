package desktop

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

const (
	updateRepository = desktophost.UpdateRepository
	updateGitHub     = desktophost.UpdateGitHub
)

// applyUpdatePreferences makes later checks use the current channel, proxy
// and mirror. A check already under way keeps the source it started with.
func (a *app) applyUpdatePreferences() {
	desktophost.ConfigureUpdater(desktophost.UpdateConfig{
		Prereleases:    a.prefs.UpdateChannel == "preview",
		SystemProxy:    a.prefs.UpdateSystemProxy,
		Mirror:         a.prefs.UpdateMirror,
		Ready:          a.updateReadyCh,
		AppCtx:         a.ctx,
		IsReady:        a.updatesAllowed,
		UnavailableErr: errAppUnavailable,
	})
}

func (a *app) updateSettings(c *ui.Context) {
	t := theme.Current()
	a.settingsGroup(c, "UpdateTitle", locales.T("updateTitle"), "", []settingField{
		{"UpdateCheck", locales.T("updateCheck"), fmt.Sprintf(locales.T("updateCurrentVersion"), appVersion()), "", func() {
			uikit.Button(c, locales.T("updateCheck"), uikit.ButtonProps{}).OnClick(desktophost.CheckForUpdates)
		}},
		{"UpdateAutomatic", locales.T("updateAutomatic"), locales.T("updateAutomaticDetail"), "", func() {
			automatic := desktophost.AutomaticUpdateChecks()
			if uikit.Switch(c, &automatic, uikit.ToggleProps{
				Label: locales.T("updateAutomatic"), Motion: a.motion(c),
			}).Size(t.Size.SwitchWidth, t.Size.SwitchHeight).Label(locales.T("updateAutomatic")).Changed() {
				desktophost.SetAutomaticUpdateChecks(automatic)
			}
		}},
		{"UpdateChannel", locales.T("updateChannel"), locales.T("updateChannelDetail"), "", func() {
			values := []string{"stable", "preview"}
			a.settingsSegment(c, "update-channel", locales.T("updateChannel"),
				[]string{locales.T("updateChannelStable"), locales.T("updateChannelPreview")},
				slices.Index(values, a.prefs.UpdateChannel), func(index int) {
					a.prefs.UpdateChannel = values[index]
					a.updatePreferencesChanged()
				})
		}},
		{"UpdateSystemProxy", locales.T("updateSystemProxy"), locales.T("updateSystemProxyDetail"), "", func() {
			if uikit.Switch(c, &a.prefs.UpdateSystemProxy, uikit.ToggleProps{
				Label: locales.T("updateSystemProxy"), Motion: a.motion(c),
			}).Size(t.Size.SwitchWidth, t.Size.SwitchHeight).Label(locales.T("updateSystemProxy")).Changed() {
				a.updatePreferencesChanged()
			}
		}},
		{"UpdateMirror", locales.T("updateMirror"), locales.T("updateMirrorDetail"), "", func() {
			if !a.settingsUI.updateMirrorLoaded {
				a.settingsUI.updateMirrorDraft = a.prefs.UpdateMirror
				a.settingsUI.updateMirrorLoaded = true
			}
			ui.Column(c).Gap(4).Width(t.Size.SettingsSelect).Children(func() {
				input := uikit.Input(c, &a.settingsUI.updateMirrorDraft, uikit.InputProps{
					Mono: true, Label: locales.T("updateMirror"), Placeholder: "https://", DeferStyle: true,
				}).FillWidth()
				_, err := desktophost.ValidateUpdateMirror(a.settingsUI.updateMirrorDraft)
				errText := ""
				if err != nil {
					errText = locales.ErrorText(err).String()
				}
				uikit.StyleFormControl(input, errText)
				if errText != "" {
					uikit.FieldMessage(c, errText, uikit.FieldMessageProps{Tone: uikit.ToneDanger})
				} else if input.Changed() {
					_ = a.commitUpdateMirrorDraft(a.settingsUI.updateMirrorDraft)
				}
			})
		}},
	})
}

func (a *app) commitUpdateMirrorDraft(raw string) error {
	mirror, err := desktophost.ValidateUpdateMirror(raw)
	if err != nil {
		return err
	}
	if mirror != a.prefs.UpdateMirror {
		a.prefs.UpdateMirror = mirror
		a.updatePreferencesChanged()
	}
	return nil
}

func (a *app) updatePreferencesChanged() {
	a.applyUpdatePreferences()
	a.preferencesChanged()
}
