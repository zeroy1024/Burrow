package profile

import "slices"

// systemInfo describes one recognized operating system or Linux distribution
// used for icon selection and display labels across native clients.
type systemInfo struct {
	Name  string
	OSIDs []string
}

var systemRegistry = [SystemCount]systemInfo{
	SystemUbuntu:        {Name: "Ubuntu", OSIDs: []string{"ubuntu"}},
	SystemDebian:        {Name: "Debian", OSIDs: []string{"debian"}},
	SystemCentOS:        {Name: "CentOS", OSIDs: []string{"centos"}},
	SystemAlpine:        {Name: "Alpine", OSIDs: []string{"alpine"}},
	SystemFedora:        {Name: "Fedora", OSIDs: []string{"fedora"}},
	SystemLinux:         {Name: "Linux"},
	SystemArch:          {Name: "Arch", OSIDs: []string{"arch"}},
	SystemMacOS:         {Name: "macOS", OSIDs: []string{"macos"}},
	SystemWindows:       {Name: "Windows", OSIDs: []string{"windows"}},
	SystemRedHat:        {Name: "Red Hat", OSIDs: []string{"rhel"}},
	SystemRockyLinux:    {Name: "Rocky Linux", OSIDs: []string{"rocky"}},
	SystemAlmaLinux:     {Name: "AlmaLinux", OSIDs: []string{"almalinux"}},
	SystemOpenSUSE:      {Name: "openSUSE", OSIDs: []string{"opensuse", "opensuse-leap", "opensuse-tumbleweed", "opensuse-slowroll", "opensuse-microos"}},
	SystemKali:          {Name: "Kali", OSIDs: []string{"kali"}},
	SystemLinuxMint:     {Name: "Linux Mint", OSIDs: []string{"linuxmint"}},
	SystemRaspberryPiOS: {Name: "Raspberry Pi OS", OSIDs: []string{"raspbian"}},
	SystemDeepin:        {Name: "deepin", OSIDs: []string{"deepin"}},
	SystemFreeBSD:       {Name: "FreeBSD", OSIDs: []string{"freebsd"}},
}

// SystemNameByIndex returns the canonical display/logo name for a System* index,
// falling back to "Linux" for out-of-range indices.
func SystemNameByIndex(idx int) string {
	if idx < 0 || idx >= len(systemRegistry) {
		return systemRegistry[SystemLinux].Name
	}
	return systemRegistry[idx].Name
}

// ResolveSystemName maps a detected remote Platform and /etc/os-release ID
// into its canonical display/logo name.
func ResolveSystemName(platform Platform, osID string) string {
	switch platform {
	case PlatformDarwin:
		return systemRegistry[SystemMacOS].Name
	case PlatformWindows:
		return systemRegistry[SystemWindows].Name
	}
	for _, info := range systemRegistry {
		if slices.Contains(info.OSIDs, osID) {
			return info.Name
		}
	}
	return systemRegistry[SystemLinux].Name
}
