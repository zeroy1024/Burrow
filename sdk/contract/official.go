package contract

import (
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/sdk/errcode"
)

var (
	ErrProtocol = errcode.New("pluginProtocol")
	ErrStopped  = errcode.New("pluginStopped")
	ErrBusy     = errcode.New("pluginBusy")
)

const (
	WireGuard  = "wireguard"
	EasyTier   = "easytier"
	ZeroTier   = "zerotier"
	Tailscale  = "tailscale"
	JumpServer = "jumpserver"
	RDP        = "rdp"
	VNC        = "vnc"
)

var ids = []string{WireGuard, EasyTier, ZeroTier, Tailscale, JumpServer, RDP, VNC}

func OfficialIDs() []string { return slices.Clone(ids) }
func Known(id string) bool  { return slices.Contains(ids, id) }
func Name(id string) string {
	switch id {
	case WireGuard:
		return "WireGuard"
	case EasyTier:
		return "EasyTier"
	case ZeroTier:
		return "ZeroTier"
	case Tailscale:
		return "Tailscale"
	case JumpServer:
		return "JumpServer"
	case RDP:
		return "RDP"
	case VNC:
		return "VNC"
	}
	return ""
}
func Capability(id string) string {
	switch id {
	case WireGuard, EasyTier, ZeroTier, Tailscale:
		return "gateway." + id
	case JumpServer:
		return "asset.jumpserver"
	case RDP, VNC:
		return "desktop." + id
	}
	return ""
}

// NativeProvider binds a worker handshake to a signed provider declaration.
type NativeProvider struct {
	ManifestVersion int `json:"manifestVersion"`
	API             int `json:"api"`
	Provider
}

func OfficialProvider(id string) NativeProvider {
	if !Known(id) {
		return NativeProvider{}
	}
	kind, _, _ := strings.Cut(Capability(id), ".")
	return NativeProvider{ManifestVersion: 2, API: API, Provider: Provider{ID: id, Type: kind, Title: Name(id)}}
}
func OfficialManifest(id, version string) Manifest {
	p := OfficialProvider(id)
	return Manifest{ManifestVersion: p.ManifestVersion, API: p.API, ID: id, Name: p.Title, Version: version, Runtime: "native", Permissions: Permissions{Native: OfficialAccess(id)}, Providers: []Provider{p.Provider}}
}
func (m Manifest) NativeProvider() *NativeProvider {
	if len(m.Providers) != 1 {
		return nil
	}
	return &NativeProvider{ManifestVersion: m.ManifestVersion, API: m.API, Provider: m.Providers[0]}
}

func (m Manifest) ValidOfficial(id, version string) bool {
	expected := OfficialManifest(id, version)
	return Known(id) && m.ID == id && m.Version == version && m.Name == expected.Name && m.Runtime == expected.Runtime &&
		m.ManifestVersion == expected.ManifestVersion && m.API == expected.API && slices.Equal(m.Providers, expected.Providers) && (m.Permissions == expected.Permissions || m.Permissions == (Permissions{}))
}
