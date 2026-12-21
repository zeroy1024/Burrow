package profile

import (
	"encoding/hex"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

type DisplayOptions struct {
	CertificateSHA256 string `json:"certificateSHA256,omitempty"`
	Mode              string `json:"mode,omitempty"`
	Width             int    `json:"width,omitempty"`
	Height            int    `json:"height,omitempty"`
	ReadOnly          bool   `json:"readOnly,omitempty"`
	Clipboard         string `json:"clipboard,omitempty"`
}

type VNCOptions struct {
	DisplayOptions
	Security string `json:"security,omitempty"`
	Encoding string `json:"encoding,omitempty"`
}

type RDPOptions struct {
	DisplayOptions
	Security         string `json:"security,omitempty"`
	LegacyTLS        bool   `json:"legacyTLS,omitempty"`
	Domain           string `json:"domain,omitempty"`
	DPI              int    `json:"dpi,omitempty"`
	PhysicalKeyboard bool   `json:"physicalKeyboard,omitempty"`
}

func ValidFingerprint(pin string) bool {
	if pin == "" {
		return true
	}
	if len(pin) == 95 {
		for i := 2; i < len(pin); i += 3 {
			if pin[i] != ':' {
				return false
			}
		}
		pin = strings.ReplaceAll(pin, ":", "")
	}
	if len(pin) != 64 {
		return false
	}
	_, err := hex.DecodeString(pin)
	return err == nil
}

func (d DisplayOptions) Valid() bool {
	if !ValidFingerprint(d.CertificateSHA256) {
		return false
	}
	if !slices.Contains([]string{"", "fit", "actual", "auto", "fixed"}, d.Mode) || !slices.Contains([]string{"", "off", "copy", "paste", "both"}, d.Clipboard) {
		return false
	}
	if d.Mode != "fixed" {
		return d.Width == 0 && d.Height == 0
	}
	return d.Width >= 320 && d.Height >= 200 && d.Width <= 8192 && d.Height <= 8192 && d.Width*d.Height <= 16<<20
}

func (v VNCOptions) Valid() bool {
	return v.DisplayOptions.Valid() && slices.Contains([]string{"", "password", "x509-vnc", "x509-plain", "none"}, v.Security) &&
		(v.CertificateSHA256 == "" || strings.HasPrefix(v.Security, "x509-")) &&
		slices.Contains([]string{"", "auto", "tight", "zrle", "hextile", "raw"}, v.Encoding)
}

func (r RDPOptions) Valid() bool {
	return r.DisplayOptions.Valid() && slices.Contains([]string{"", "nla", "tls"}, r.Security) && len(r.Domain) <= 255 && utf8.ValidString(r.Domain) && !strings.ContainsAny(r.Domain, "\r\n\x00") && slices.Contains([]int{0, 100, 125, 150, 175, 200}, r.DPI)
}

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
