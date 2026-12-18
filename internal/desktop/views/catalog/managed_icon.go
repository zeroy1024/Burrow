package catalogview

import (
	"strings"

	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

// Only trust display hints from Core. Host names, addresses and connection
// protocols do not identify an operating system.
func managedDeviceIcon(d asset.Device) (string, uikit.SiderDevice) {
	category := strings.ToLower(strings.TrimSpace(d.Category))
	platform := strings.ToLower(strings.TrimSpace(d.Platform))
	kind := strings.ToLower(strings.TrimSpace(d.Type))
	skin := strings.ToLower(strings.TrimSpace(d.IconSkin))
	switch category {
	case "device":
		return "", networkDeviceIcon(platform, kind)
	case "database":
		return "", uikit.SiderDatabase
	case "cloud":
		return "", uikit.SiderCloud
	case "web":
		return "", uikit.SiderWeb
	case "ds":
		return "", uikit.SiderSFTP
	}
	if category == "" {
		switch kind {
		case "router", "switch", "firewall", "cisco", "huawei", "juniper", "h3c", "tp_link":
			return "", networkDeviceIcon(platform, kind)
		}
		if skin == "switch" || skin == "router" || skin == "firewall" {
			return "", networkDeviceIcon(platform, skin)
		}
	}
	// A macOS platform can have type unix. A distribution-specific
	// platform similarly takes precedence over the generic linux type.
	if skin == "macos" && (kind == "unix" || kind == "linux") && managedSystemName(platform) == "" {
		return profile.SystemNameByIndex(profile.SystemMacOS), uikit.SiderServer
	}
	for _, hint := range []string{platform, kind, skin} {
		if name := managedSystemName(hint); name != "" {
			return name, uikit.SiderServer
		}
	}
	return "", uikit.SiderServer
}

func networkDeviceIcon(platform, kind string) uikit.SiderDevice {
	for _, hint := range []string{platform, kind} {
		if i := strings.IndexAny(hint, " -_"); i > 0 {
			hint = hint[:i]
		}
		switch hint {
		case "firewall":
			return uikit.SiderFirewall
		case "router":
			return uikit.SiderRouter
		case "switch":
			return uikit.SiderSwitch
		}
	}
	return uikit.SiderSwitch
}

func managedSystemName(hint string) string {
	if hint == "" {
		return ""
	}
	switch hint {
	case "darwin", "mac os", "osx":
		return profile.SystemNameByIndex(profile.SystemMacOS)
	case "rhel":
		return profile.SystemNameByIndex(profile.SystemRedHat)
	case "rocky":
		return profile.SystemNameByIndex(profile.SystemRockyLinux)
	}
	for i := 0; i < profile.SystemCount; i++ {
		name := profile.SystemNameByIndex(i)
		if len(hint) < len(name) || !strings.EqualFold(hint[:len(name)], name) {
			continue
		}
		if len(hint) == len(name) || strings.ContainsRune(" -_0123456789", rune(hint[len(name)])) {
			return name
		}
	}
	return ""
}
