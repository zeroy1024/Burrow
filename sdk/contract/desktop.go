package contract

import (
	"encoding/hex"
	"slices"
	"strings"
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

type VNCConfig struct {
	Host, User string
	Settings   VNCOptions
}

type DesktopProvider = NativeProvider

func VNCProvider() DesktopProvider        { return OfficialProvider(VNC) }
func VNCManifest(version string) Manifest { return OfficialManifest(VNC, version) }

type StreamOffer struct {
	Address string
	Key     [32]byte
}
