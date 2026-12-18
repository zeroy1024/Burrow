package profile

import (
	"strings"
	"testing"
)

func TestDesktopDefaultsAndClone(t *testing.T) {
	for _, proto := range []string{"rdp", "vnc"} {
		ep := Endpoint{Protocol: proto, Config: Config{SSH: &SSHOptions{}, Files: &FileOptions{}}}
		if proto == "rdp" {
			ep.User = "user"
		}
		InitializeEndpoint(&ep)
		if err := ep.Config.Validate(proto, nil); err != nil || !ep.ValidDesktopUser() || ep.Auth != "password" || ep.SSH != nil || ep.Files != nil || SupportsFiles(proto) || !IsRemote(proto) {
			t.Fatal(proto, err)
		}
		clone := CloneEndpoint(ep)
		if proto == "rdp" {
			if ep.OS != SystemWindows || ep.VNC != nil {
				t.Fatal("bad RDP defaults")
			}
			clone.RDP.ReadOnly = true
		} else {
			if ep.RDP != nil {
				t.Fatal("bad VNC defaults")
			}
			clone.VNC.ReadOnly = true
		}
		if ep.Display().ReadOnly || !clone.Display().ReadOnly {
			t.Fatal("shared display options")
		}
		for _, invalid := range []func(*Config){
			func(c *Config) { c.SSH = &SSHOptions{} }, func(c *Config) { c.Files = &FileOptions{} },
			func(c *Config) { c.Auth = "agent" }, func(c *Config) { c.LegacyAlgorithms = true },
			func(c *Config) { c.KeyID = "key" }, func(c *Config) { c.RDP = &RDPOptions{}; c.VNC = &VNCOptions{} },
		} {
			bad := CloneEndpoint(ep)
			invalid(&bad.Config)
			if bad.Config.Validate(proto, nil) == nil {
				t.Fatal("accepted mixed endpoint")
			}
		}
		if ep.Config.Validate("ssh", nil) == nil {
			t.Fatal("desktop options leaked into SSH")
		}
	}
	if IsRemote("jumpserver") || SupportsFiles("jumpserver") || IsSSH("vnc") || !IsSSH("") || !IsSSH("ssh") {
		t.Fatal("protocol allowlists")
	}
}

func TestDesktopOptionValidation(t *testing.T) {
	for _, pin := range []string{"", strings.Repeat("ab", 32), strings.Repeat("FE:", 31) + "FE"} {
		if !ValidFingerprint(pin) {
			t.Fatal("valid fingerprint rejected")
		}
	}
	for _, pin := range []string{"bad", strings.Repeat("ZZ", 32), strings.Repeat("ff", 33), strings.Repeat("ab", 32) + ":", strings.Repeat(":", 31) + strings.Repeat("cc", 32)} {
		if ValidFingerprint(pin) {
			t.Fatal("invalid fingerprint accepted")
		}
	}
	for _, bad := range []DisplayOptions{{Mode: "unknown"}, {Mode: "fit", Width: 1920}, {Mode: "fixed", Width: 8192, Height: 8192}, {Mode: "fixed", Width: 319, Height: 200}, {Clipboard: "allow"}, {CertificateSHA256: "xx"}} {
		if bad.Valid() {
			t.Fatal(bad)
		}
	}
	if !(DisplayOptions{Mode: "fixed", Width: 3840, Height: 2160, Clipboard: "copy"}).Valid() {
		t.Fatal("invalid 4K")
	}
	if (VNCOptions{Encoding: "unsupported"}).Valid() || (VNCOptions{Security: "plain"}).Valid() || (VNCOptions{DisplayOptions: DisplayOptions{CertificateSHA256: strings.Repeat("ff", 32)}}).Valid() {
		t.Fatal("bad VNC")
	}
	if (RDPOptions{Domain: "a\rb"}).Valid() || (RDPOptions{DPI: 50}).Valid() || (RDPOptions{Security: "rdp"}).Valid() {
		t.Fatal("bad RDP")
	}
	if ValidDesktopUser("rdp", "", " ") || ValidDesktopUser("vnc", "none", "me") || ValidDesktopUser("vnc", "x509-plain", "") || !ValidDesktopUser("rdp", "", "LAB\\user") {
		t.Fatal("invalid user")
	}
	if (Config{ID: "x", Auth: "password", PasswordSaved: true, VNC: &VNCOptions{Security: "none"}}).Validate("vnc", nil) == nil {
		t.Fatal("password with no authentication")
	}
}
