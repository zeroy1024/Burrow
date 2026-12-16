package profile

import (
	"encoding/hex"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

// MeshConfig contains only public route data. The node identity, login state
// and network credentials live in the vault, never in a captured route.
type MeshConfig struct {
	NetworkName        string `json:"networkName,omitempty"`
	IPv4               string `json:"ipv4,omitempty"`
	Peers              string `json:"peers,omitempty"`
	NetworkID          string `json:"networkId,omitempty"`
	Hostname           string `json:"hostname,omitempty"`
	ControlURL         string `json:"controlUrl,omitempty"`
	SecretSaved        bool   `json:"secretSaved,omitempty"`
	CredentialRevision string `json:"credentialRevision"`
}

func IsMesh(kind string) bool {
	return kind == "easytier" || kind == "zerotier" || kind == "tailscale"
}

func (m MeshConfig) Clone() *MeshConfig { return &m }

func (m *MeshConfig) Normalize() {
	m.NetworkName = strings.TrimSpace(m.NetworkName)
	m.NetworkID = strings.ToLower(strings.TrimSpace(m.NetworkID))
	m.Hostname = strings.ToLower(strings.TrimSpace(m.Hostname))
	m.ControlURL = strings.TrimRight(strings.TrimSpace(m.ControlURL), "/")
	m.IPv4 = strings.TrimSpace(m.IPv4)
	m.Peers = strings.Join(strings.FieldsFunc(m.Peers, func(r rune) bool { return unicode.IsSpace(r) || r == ',' }), " ")
}

func (m MeshConfig) Validate(kind string) error {
	if m.CredentialRevision == "" {
		return errcode.New("meshCredentialChanged")
	}
	normalized := m
	normalized.Normalize()
	if m != normalized || (kind != "easytier" && (m.NetworkName != "" || m.IPv4 != "" || m.Peers != "")) ||
		(kind != "zerotier" && m.NetworkID != "") || (kind != "tailscale" && (m.Hostname != "" || m.ControlURL != "")) {
		return errcode.New("meshInvalidConfig")
	}
	switch kind {
	case "easytier":
		if m.NetworkName == "" || len(m.NetworkName) > 128 || strings.IndexFunc(m.NetworkName, unicode.IsControl) >= 0 {
			return errcode.New("meshNetworkNameRequired")
		}
		if m.IPv4 != "" {
			p, e := netip.ParsePrefix(m.IPv4)
			if e != nil || !p.Addr().Is4() || !p.Addr().IsGlobalUnicast() || p.Bits() == 0 {
				return errcode.New("meshInvalidIPv4")
			}
		}
		peers := strings.Fields(m.Peers)
		if len(peers) == 0 || len(peers) > 64 {
			return errcode.New("meshInvalidPeers")
		}
		for _, addr := range peers {
			u, e := url.Parse(addr)
			if e != nil || u.Scheme != "tcp" && u.Scheme != "udp" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
				return errcode.New("meshInvalidPeers")
			}
			if port, e := strconv.ParseUint(u.Port(), 10, 16); e != nil || port == 0 {
				return errcode.New("meshInvalidPeers")
			}
		}
	case "zerotier":
		if _, e := hex.DecodeString(m.NetworkID); e != nil || len(m.NetworkID) != 16 || m.NetworkID == "0000000000000000" || m.SecretSaved {
			return errcode.New("meshInvalidNetworkID")
		}
	case "tailscale":
		if m.ControlURL != "" {
			u, e := url.Parse(m.ControlURL)
			if e != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Scheme != "https" && !(u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost")) {
				return errcode.New("meshInvalidControl")
			}
			if u.Port() != "" {
				if p, e := strconv.ParseUint(u.Port(), 10, 16); e != nil || p == 0 {
					return errcode.New("meshInvalidControl")
				}
			}
		}
		if len(m.Hostname) > 63 || strings.HasPrefix(m.Hostname, "-") || strings.HasSuffix(m.Hostname, "-") || strings.IndexFunc(m.Hostname, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') }) >= 0 {
			return errcode.New("meshInvalidHostname")
		}
	default:
		return errcode.New("messageUnknownGatewayType")
	}
	return nil
}
