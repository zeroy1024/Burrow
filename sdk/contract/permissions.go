package contract

// OfficialAccess lists the capabilities bound to the signed official provider.
func OfficialAccess(id string) string {
	switch id {
	case WireGuard:
		return "network credentials tunnel temporary"
	case EasyTier, ZeroTier, Tailscale:
		return "network credentials tunnel identity temporary"
	case JumpServer:
		return "route credentials challenge assets terminal display input clipboard temporary"
	case RDP, VNC:
		return "route credentials certificate display input clipboard"
	}
	return ""
}
