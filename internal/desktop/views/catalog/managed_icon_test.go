package catalogview

import (
	"testing"

	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

func TestManagedDeviceIcon(t *testing.T) {
	server := uikit.SiderServer
	for _, tc := range []struct {
		device   asset.Device
		os       string
		fallback uikit.SiderDevice
	}{
		{asset.Device{Category: "host", Platform: "Ubuntu 24.04", Type: "linux"}, "Ubuntu", server},
		{asset.Device{Category: "host", Platform: "macOS", Type: "unix"}, "macOS", server},
		{asset.Device{Type: "unix", IconSkin: "macos"}, "macOS", server},
		{asset.Device{Platform: "Windows-TLS", Type: "windows"}, "Windows", server},
		{asset.Device{Category: "host", Type: "linux"}, "Linux", server},
		{asset.Device{Category: "device", Platform: "Linux", Type: "cisco"}, "", uikit.SiderSwitch},
		{asset.Device{Category: "device", Type: "router", IconSkin: "switch"}, "", uikit.SiderRouter},
		{asset.Device{Category: "device", Platform: "Firewall-SSH"}, "", uikit.SiderFirewall},
		{asset.Device{IconSkin: "switch"}, "", uikit.SiderSwitch},
		{asset.Device{Category: "database", Platform: "Windows"}, "", uikit.SiderDatabase},
		{asset.Device{Category: "cloud"}, "", uikit.SiderCloud},
		{asset.Device{Category: "ds"}, "", uikit.SiderSFTP},
		{asset.Device{Category: "web"}, "", uikit.SiderWeb},
		{asset.Device{Type: "unknown", IconSkin: "file"}, "", server},
	} {
		if name, icon := managedDeviceIcon(tc.device); name != tc.os || icon != tc.fallback {
			t.Errorf("device %+v: got %q %v, want %q %v", tc.device, name, icon, tc.os, tc.fallback)
		}
	}
}
