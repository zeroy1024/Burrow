package profile

import (
	"strings"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/sdk/contract"
)

type DisplayOptions = contract.DisplayOptions
type VNCOptions = contract.VNCOptions
type RDPOptions = contract.RDPOptions

func IsSSH(protocol string) bool { return protocol == "" || protocol == "ssh" }

// SupportsFiles is the explicit local SSH/FTP allowlist shared by file,
// transfer and MCP adapters. Managed targets are never local endpoints.
func SupportsFiles(protocol string) bool {
	return IsSSH(protocol) || protocol == "sftp" || protocol == "ftp" || protocol == "ftps"
}

func IsDesktop(protocol string) bool { return protocol == "rdp" || protocol == "vnc" }
func IsRemote(protocol string) bool {
	return IsSSH(protocol) || IsDesktop(protocol)
}

func (ep Endpoint) Display() DisplayOptions {
	if ep.Protocol == "vnc" && ep.VNC != nil {
		return ep.VNC.DisplayOptions
	}
	if ep.Protocol == "rdp" && ep.RDP != nil {
		return ep.RDP.DisplayOptions
	}
	return DisplayOptions{}
}

func ValidFingerprint(pin string) bool { return contract.ValidFingerprint(pin) }
func ValidDesktopUser(protocol, security, user string) bool {
	if !IsDesktop(protocol) || len(user) > 4096 || strings.ContainsAny(user, "\r\n\x00") || !utf8.ValidString(user) {
		return false
	}
	if protocol == "rdp" || security == "x509-plain" {
		return strings.TrimSpace(user) != ""
	}
	return user == ""
}

func (ep Endpoint) ValidDesktopUser() bool {
	security := ""
	if ep.Protocol == "vnc" && ep.VNC != nil {
		security = ep.VNC.Security
	}
	return ValidDesktopUser(ep.Protocol, security, ep.User)
}

func (c Config) validateDesktop(protocol string) error {
	bad := errcode.New("remoteInvalidOptions")
	if !IsDesktop(protocol) {
		if c.VNC != nil || c.RDP != nil {
			return bad
		}
		return nil
	}
	if c.SSH != nil || c.Files != nil || c.KeyID != "" || c.LegacyAlgorithms || c.Auth != "password" {
		return bad
	}
	if protocol == "rdp" {
		r := c.RDP
		if r == nil || c.VNC != nil || !r.Valid() {
			return bad
		}
		return nil
	}
	v := c.VNC
	if v == nil || c.RDP != nil || !v.Valid() {
		return bad
	}
	if v.Security == "none" && (c.PasswordSaved || c.PasswordRevision != "") {
		return bad
	}
	return nil
}
