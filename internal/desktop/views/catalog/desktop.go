package catalogview

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

func hostSubtitle(ep profile.Endpoint) string {
	if ep.Protocol == "vnc" {
		return "VNC · " + ep.Host
	}
	return ep.User + "@" + ep.Host
}

func (d *hostDraft) desktop() bool { return d.protocol == "VNC" || d.protocol == "RDP" }

func (d *hostDraft) revealLegacyTLS() {
	d.advanced, d.advancedRevealInstant = true, true
	d.guideLegacyTLS = !d.rdp.LegacyTLS
	d.revealField = "legacyTLS"
}

// OpenRDPSettings reuses the existing editor. For a temporary connection
// carry over only the editable settings, never the one-time password.
func (v *View) OpenRDPSettings(ep profile.Endpoint, temporary bool) {
	if ep.Protocol != "rdp" || v.ActiveModal() != "" {
		return
	}
	if temporary {
		in := app.EditSiteInput(app.HostRecord{Endpoint: ep}, nil)
		in.Temporary = true
		v.openSiteDraft(in, nil)
	} else {
		rec, ok := v.hostByID(ep.ID)
		if !ok || rec.Endpoint.Protocol != "rdp" {
			return
		}
		v.openSiteDraft(app.EditSiteInput(rec, v.syncSnapshot().Groups), &rec)
	}
	v.state(app.ScopeSSH).draft.revealLegacyTLS()
	v.notifyDirty()
}

func (d *hostDraft) displayOptions() *profile.DisplayOptions {
	if d.protocol == "VNC" {
		return &d.vnc.DisplayOptions
	}
	return &d.rdp.DisplayOptions
}

func (v *View) remoteProtocolPicker(c *ui.Context, d *hostDraft) {
	protocols := []string{"SSH"}
	for _, name := range []string{"RDP", "VNC"} {
		if d.protocol == name || v.deps.App == nil || v.deps.PluginEnabled(strings.ToLower(name)) {
			protocols = append(protocols, name)
		}
	}
	if len(protocols) == 1 {
		return
	}
	selected := max(0, slices.Index(protocols, d.protocol))
	before := selected
	ui.Column(c).FillWidth().Shrink(0).Padding(0, 24, 8, 24).Children(func() {
		uikit.Segmented(c.Key("remote-protocol"), &selected, uikit.SegmentItems(protocols), uikit.SegmentedProps{Motion: v.motion(c), Label: locales.T("messageProtocol"), Fill: true})
	})
	if selected != before {
		v.setModalAdvancedOpen(strings.ToLower(d.protocol), d.advanced)
		d.changeProtocol(protocols[selected])
		d.advanced = v.modalAdvancedOpen(strings.ToLower(d.protocol)) || d.hasAdvanced()
	}
}

func (v *View) desktopCredentials(c *ui.Context, scope app.Scope, d *hostDraft) {
	if d.protocol == "VNC" {
		detail := ""
		if d.vnc.Security == "" || d.vnc.Security == "password" {
			detail = locales.T("vncRisk")
		}
		if d.vnc.Security == "none" {
			detail = locales.T("vncNoAuthRisk")
		}
		v.sessionField(c, d, "security", locales.T("vncSecurityLabel"), detail, func() ui.Element {
			selected := d.vnc.Security
			if selected == "password" {
				selected = ""
			}
			input := uikit.Select(c.Key("security"), &selected, []uikit.Option[string]{
				{Value: "", Label: locales.T("vncSecurityPassword")},
				{Value: "x509-vnc", Label: "VeNCrypt · X509Vnc"},
				{Value: "x509-plain", Label: "VeNCrypt · X509Plain"},
				{Value: "none", Label: locales.T("vncSecurityNone")},
			}, uikit.SelectProps{Label: locales.T("vncSecurityLabel"), Motion: v.motion(c)})
			if input.Changed() {
				d.vnc.Security = selected
				// Do not reuse an account password as an eight-byte VNC key
				// or implicitly carry a saved credential across a TLS downgrade.
				d.password, d.passwordSaved, d.passwordChanged, d.credentialSource = "", false, true, nil
				if !strings.HasPrefix(selected, "x509-") {
					d.vnc.CertificateSHA256 = ""
				}
				d.changed("security")
			}
			return input
		})
		if d.vnc.Security != "x509-plain" {
			return
		}
	}
	v.sessionField(c, d, "user", locales.T("messageUsername"), "", func() ui.Element {
		return v.sessionInput(c, scope, d, "user", locales.T("messageUsername"), &d.user, true)
	})
	if d.protocol == "RDP" {
		detail := ""
		if d.rdp.Security == "tls" {
			detail = locales.T("rdpTLSWarning")
		}
		v.sessionField(c, d, "security", locales.T("vncSecurityLabel"), detail, func() ui.Element {
			if d.rdp.Security == "nla" {
				d.rdp.Security = ""
			}
			input := uikit.Select(c.Key("security"), &d.rdp.Security, []uikit.Option[string]{
				{Value: "", Label: "NLA · CredSSP"}, {Value: "tls", Label: locales.T("rdpTLSOnly")},
			}, uikit.SelectProps{Label: locales.T("vncSecurityLabel"), Motion: v.motion(c)})
			if input.Changed() {
				d.changed("security")
			}
			return input
		})
		v.sessionField(c, d, "domain", locales.T("remoteDomain"), "", func() ui.Element {
			return v.sessionInput(c, scope, d, "domain", locales.T("remoteDomain"), &d.rdp.Domain, true).Placeholder(locales.T("remoteOptional"))
		})
	}
}

func (v *View) desktopAdvanced(c *ui.Context, d *hostDraft) {
	display := d.displayOptions()
	uikit.FormSection(c, "", func() {
		selectOption := func(key, label string, value *string, options []uikit.Option[string]) {
			v.sessionField(c, d, key, label, "", func() ui.Element {
				input := uikit.Select(c.Key(key), value, options, uikit.SelectProps{Label: label, Motion: v.motion(c)})
				if input.Changed() {
					d.changed(key)
				}
				return input
			})
		}
		if d.protocol == "RDP" {
			label := locales.T("rdpLegacyTLS")
			row := uikit.FormRow(c, label, uikit.FormRowProps{Key: "legacyTLS"}, func() ui.Element {
				sw := uikit.Switch(c.Key("legacyTLS"), &d.rdp.LegacyTLS, uikit.ToggleProps{Label: label, Motion: v.motion(c)})
				if sw.Changed() {
					d.changed("legacyTLS")
				}
				return sw
			})
			row.Body.Basis(0).Children(func() {
				if d.guideLegacyTLS {
					uikit.FieldMessage(c, locales.T("rdpLegacyTLSGuide"), uikit.FieldMessageProps{Tone: uikit.ToneWarning})
				} else {
					uikit.FieldMessage(c, locales.T("rdpLegacyTLSHelp"), uikit.FieldMessageProps{})
				}
			})
			uikit.RevealRing(c, row.Root, d.revealField == "legacyTLS", v.motion(c))
			d.applyReveal("legacyTLS", row.Root)
		}
		if d.protocol == "RDP" || strings.HasPrefix(d.vnc.Security, "x509-") {
			v.sessionField(c, d, "certificate", locales.T("desktopFingerprint"), "", func() ui.Element {
				return v.sessionInput(c, app.ScopeSSH, d, "certificate", locales.T("desktopFingerprint"), &display.CertificateSHA256, true).Placeholder(locales.T("desktopFingerprintHint"))
			})
		}
		mode := display.Mode
		if mode == "fit" {
			mode = ""
		}
		selectOption("mode", locales.T("remoteScale"), &mode, []uikit.Option[string]{
			{Value: "", Label: locales.T("remoteFit")}, {Value: "auto", Label: locales.T("remoteAuto")},
			{Value: "fixed", Label: locales.T("remoteFixed")}, {Value: "actual", Label: locales.T("remoteActual")},
		})
		display.Mode = mode
		if mode == "fixed" {
			if display.Width == 0 {
				display.Width, display.Height = 1920, 1080
			}
			v.sessionField(c, d, "resolution", locales.T("remoteResolution"), "", func() ui.Element {
				var options []uikit.Option[[2]int]
				for _, size := range [][2]int{{1024, 768}, {1280, 720}, {1440, 900}, {1600, 900}, {1920, 1080}, {2560, 1440}, {3840, 2160}} {
					options = append(options, uikit.Option[[2]int]{Value: size, Label: fmt.Sprintf("%d × %d", size[0], size[1])})
				}
				size := [2]int{display.Width, display.Height}
				input := uikit.Select(c.Key("resolution"), &size, options, uikit.SelectProps{Label: locales.T("remoteResolution"), Motion: v.motion(c)})
				if input.Changed() {
					display.Width, display.Height = size[0], size[1]
					d.changed("resolution")
				}
				return input
			})
		} else {
			display.Width, display.Height = 0, 0
		}
		if d.protocol == "VNC" {
			selectOption("encoding", locales.T("vncEncoding"), &d.vnc.Encoding, []uikit.Option[string]{
				{Value: "", Label: locales.T("vncAuto")}, {Value: "tight", Label: "Tight"}, {Value: "zrle", Label: "ZRLE"}, {Value: "hextile", Label: "Hextile"}, {Value: "raw", Label: "Raw"},
			})
		} else {
			v.sessionField(c, d, "physicalKeys", locales.T("rdpPhysicalKeys"), locales.T("rdpPhysicalKeysHint"), func() ui.Element {
				sw := uikit.Switch(c.Key("physicalKeys"), &d.rdp.PhysicalKeyboard, uikit.ToggleProps{Label: locales.T("rdpPhysicalKeys"), Motion: v.motion(c)})
				if sw.Changed() {
					d.changed("physicalKeys")
				}
				return sw
			})
			v.sessionField(c, d, "dpi", locales.T("remoteDPI"), "", func() ui.Element {
				options := []uikit.Option[int]{{Value: 0, Label: locales.T("vncAuto")}}
				for _, dpi := range []int{100, 125, 150, 175, 200} {
					options = append(options, uikit.Option[int]{Value: dpi, Label: fmt.Sprintf("%d%%", dpi)})
				}
				input := uikit.Select(c.Key("dpi"), &d.rdp.DPI, options, uikit.SelectProps{Label: locales.T("remoteDPI"), Motion: v.motion(c)})
				if input.Changed() {
					d.changed("dpi")
				}
				return input
			})
		}
		selectOption("clipboard", locales.T("remoteClipboard"), &display.Clipboard, []uikit.Option[string]{
			{Value: "", Label: locales.T("remoteOff")}, {Value: "copy", Label: locales.T("remoteCopy")}, {Value: "paste", Label: locales.T("remotePaste")}, {Value: "both", Label: locales.T("remoteBoth")},
		})
		v.sessionField(c, d, "view-only", locales.T("remoteReadOnly"), "", func() ui.Element {
			sw := uikit.Switch(c.Key("view-only"), &display.ReadOnly, uikit.ToggleProps{Label: locales.T("remoteReadOnly"), Motion: v.motion(c)})
			if sw.Changed() {
				d.changed("view-only")
			}
			return sw
		})
	})
}
