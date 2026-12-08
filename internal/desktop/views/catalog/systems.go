package catalogview

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
)

type systemMeta struct {
	name string
	ids  []string
}

var systemMetas = [profile.SystemCount]systemMeta{
	profile.SystemUbuntu:        {name: "Ubuntu", ids: []string{"ubuntu"}},
	profile.SystemDebian:        {name: "Debian", ids: []string{"debian"}},
	profile.SystemCentOS:        {name: "CentOS", ids: []string{"centos"}},
	profile.SystemAlpine:        {name: "Alpine", ids: []string{"alpine"}},
	profile.SystemFedora:        {name: "Fedora", ids: []string{"fedora"}},
	profile.SystemLinux:         {name: "Linux"},
	profile.SystemArch:          {name: "Arch", ids: []string{"arch"}},
	profile.SystemMacOS:         {name: "macOS", ids: []string{"macos"}},
	profile.SystemWindows:       {name: "Windows", ids: []string{"windows"}},
	profile.SystemRedHat:        {name: "Red Hat", ids: []string{"rhel"}},
	profile.SystemRockyLinux:    {name: "Rocky Linux", ids: []string{"rocky"}},
	profile.SystemAlmaLinux:     {name: "AlmaLinux", ids: []string{"almalinux"}},
	profile.SystemOpenSUSE:      {name: "openSUSE", ids: []string{"opensuse", "opensuse-leap", "opensuse-tumbleweed", "opensuse-slowroll", "opensuse-microos"}},
	profile.SystemKali:          {name: "Kali", ids: []string{"kali"}},
	profile.SystemLinuxMint:     {name: "Linux Mint", ids: []string{"linuxmint"}},
	profile.SystemRaspberryPiOS: {name: "Raspberry Pi OS", ids: []string{"raspbian"}},
	profile.SystemDeepin:        {name: "deepin", ids: []string{"deepin"}},
	profile.SystemFreeBSD:       {name: "FreeBSD", ids: []string{"freebsd"}},
}

func systemDisplayNameByIndex(idx int) string {
	if idx < 0 || idx >= len(systemMetas) {
		return systemMetas[profile.SystemLinux].name
	}
	return systemMetas[idx].name
}

func factsSystemName(f hostinfo.Facts) string {
	switch f.Platform {
	case hostinfo.Darwin:
		return systemMetas[profile.SystemMacOS].name
	case hostinfo.Windows:
		return systemMetas[profile.SystemWindows].name
	}
	for _, meta := range systemMetas {
		if slices.Contains(meta.ids, f.OSID) {
			return meta.name
		}
	}
	return systemMetas[profile.SystemLinux].name
}

func platformDisplayName(p hostinfo.Platform) string {
	switch p {
	case hostinfo.Linux, hostinfo.Darwin, hostinfo.Windows:
		return p.DisplayName()
	default:
		return locales.T("messageOtherSystem")
	}
}

func sshEndpointPlatform(ep profile.Endpoint) hostinfo.Platform {
	if ep.SSH == nil {
		return ""
	}
	return hostinfo.Platform(ep.SSH.Platform)
}

func (v *View) savedHostFacts(ep profile.Endpoint) *hostinfo.Facts {
	if ep.Protocol != "" && ep.Protocol != "ssh" {
		return nil
	}
	route, err := v.catalogSvc().CaptureGatewayRoute(ep)
	if err != nil {
		return nil
	}
	facts, ok := v.catalogSvc().HostFactsByKey(svccatalog.HostFactsKey(route, ep))
	if !ok {
		return nil
	}
	return &facts
}

func (v *View) hostSystem(ep profile.Endpoint) (logoName string, description string) {
	if ep.Protocol != "" && ep.Protocol != "ssh" {
		return systemDisplayNameByIndex(ep.OS), ep.System
	}
	facts := v.savedHostFacts(ep)
	if platform := sshEndpointPlatform(ep); platform != "" && (facts == nil || facts.Platform != platform) {
		return factsSystemName(hostinfo.Facts{Platform: platform}), platformDisplayName(platform)
	}
	if facts != nil {
		return factsSystemName(*facts), facts.OSName
	}
	return systemMetas[profile.SystemLinux].name, ""
}

// draftSystemName prefers detected facts that agree with a pinned platform.
func (v *View) draftSystemName(d *hostDraft) (string, bool) {
	facts := v.draftHostFacts(d)
	if platform := hostinfo.Platform(d.platform); platform != "" && (facts == nil || facts.Platform != platform) {
		return factsSystemName(hostinfo.Facts{Platform: platform}), true
	}
	if facts == nil {
		return "", false
	}
	return factsSystemName(*facts), true
}

func (v *View) draftHostFacts(d *hostDraft) *hostinfo.Facts {
	if d.files {
		return nil
	}
	ep := v.draftEndpoint(d)
	route, err := v.catalogSvc().CaptureGatewayRoute(ep)
	if err != nil {
		return nil
	}
	key := svccatalog.HostFactsKey(route, ep)
	if result := d.testResult; result != nil && result.Err == nil && result.HostFacts != nil {
		facts := *result.HostFacts
		return &facts
	}
	if facts, ok := v.catalogSvc().HostFactsByKey(key); ok {
		return &facts
	}
	return nil
}

func gatewayKindLabel(kind string) string {
	switch kind {
	case "wireguard":
		return "WireGuard"
	case "ssh":
		return "SSH"
	default:
		return "SOCKS5"
	}
}

func (v *View) hostGatewayOptions(d *hostDraft) []uikit.Option[string] {
	snap := v.syncSnapshot()
	options := []uikit.Option[string]{
		{Value: "", Label: locales.T("messageUseAppDefault")},
		{Value: svccatalog.DirectGateway, Label: locales.T("messageDirect")},
	}
	for _, g := range snap.Gateways {
		option := uikit.Option[string]{Value: g.ID, Label: g.Name, Detail: gatewayKindLabel(g.Kind)}
		if d.editing {
			if rec, ok := v.hostByID(d.id); ok {
				var loop *svccatalog.GatewayLoopError
				if err := v.catalogSvc().CheckHostGatewaySelection(rec.ID, g.ID); errors.As(err, &loop) {
					option.Detail = locales.T("messageRoutesThroughThisHost")
					option.Disabled = true
				}
			}
		}
		options = append(options, option)
	}
	return options
}

func abbreviateFingerprint(value string) string {
	if len(value) <= 24 {
		return value
	}
	return value[:16] + "…" + value[len(value)-4:]
}

type connectionTestResult struct {
	Summary     locales.Text
	Detail      locales.Text
	Fingerprint string
	Elapsed     time.Duration
	Err         error
	NewHost     bool
	HostFacts   *hostinfo.Facts
}

func connectionTestFromConn(res svcconn.ConnectionTestResult) connectionTestResult {
	return connectionTestResult{
		Summary:     locales.FromText(res.Summary),
		Detail:      locales.FromText(res.Detail),
		Fingerprint: res.Fingerprint,
		Elapsed:     res.Elapsed,
		Err:         res.Err,
		NewHost:     res.NewHost,
		HostFacts:   res.HostFacts,
	}
}

var defaultCatalogShortcuts = map[string]string{
	"session.new": "Cmd+N",
	"host.search": "Cmd+F",
}

func (v *View) shortcutBinding(id string) string {
	if v.deps.ShortcutBinding != nil {
		return v.deps.ShortcutBinding(id)
	}
	snap := v.syncSnapshot()
	if binding, ok := snap.Preferences.Keymap[id]; ok {
		return binding
	}
	return defaultCatalogShortcuts[id]
}

var shortcutKeys = map[string]ui.Key{
	"Enter": ui.KeyEnter, "Space": ui.KeySpace, "Tab": ui.KeyTab, "Backspace": ui.KeyBackspace, "Delete": ui.KeyDelete,
	"Left": ui.KeyLeft, "Right": ui.KeyRight, "Up": ui.KeyUp, "Down": ui.KeyDown,
	"[": ui.KeyBracketLeft, "]": ui.KeyBracketRight, "\\": ui.KeyBackslash, ",": ui.KeyComma, ".": ui.KeyPeriod, "/": ui.KeySlash,
	"-": ui.KeyMinus, "=": ui.KeyEqual, ";": ui.KeySemicolon, "'": ui.KeyQuote, "`": ui.KeyBackquote,
	"0": ui.Key0, "1": ui.Key1, "2": ui.Key2, "3": ui.Key3, "4": ui.Key4, "5": ui.Key5, "6": ui.Key6, "7": ui.Key7, "8": ui.Key8, "9": ui.Key9,
	"A": ui.KeyA, "B": ui.KeyB, "C": ui.KeyC, "D": ui.KeyD, "E": ui.KeyE, "F": ui.KeyF, "G": ui.KeyG, "H": ui.KeyH, "I": ui.KeyI, "J": ui.KeyJ, "K": ui.KeyK, "L": ui.KeyL, "M": ui.KeyM, "N": ui.KeyN, "O": ui.KeyO, "P": ui.KeyP, "Q": ui.KeyQ, "R": ui.KeyR, "S": ui.KeyS, "T": ui.KeyT, "U": ui.KeyU, "V": ui.KeyV, "W": ui.KeyW, "X": ui.KeyX, "Y": ui.KeyY, "Z": ui.KeyZ,
	"F1": ui.KeyF1, "F2": ui.KeyF2, "F3": ui.KeyF3, "F4": ui.KeyF4, "F5": ui.KeyF5, "F6": ui.KeyF6, "F7": ui.KeyF7, "F8": ui.KeyF8, "F9": ui.KeyF9, "F10": ui.KeyF10, "F11": ui.KeyF11, "F12": ui.KeyF12,
}

func bindingToKey(binding string) (ui.Modifiers, ui.Key, bool) {
	if strings.TrimSpace(binding) == "" {
		return 0, 0, false
	}
	parts := strings.Split(binding, "+")
	var mods ui.Modifiers
	for _, part := range parts[:len(parts)-1] {
		switch part {
		case "Cmd":
			mods |= ui.Cmd
		case "Ctrl":
			mods |= ui.Ctrl
		case "Alt":
			mods |= ui.Alt
		case "Shift":
			mods |= ui.Shift
		case "Super":
			mods |= ui.Super
		default:
			return 0, 0, false
		}
	}
	key, ok := shortcutKeys[parts[len(parts)-1]]
	return mods, key, ok
}
