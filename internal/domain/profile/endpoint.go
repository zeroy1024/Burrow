package profile

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"time"
)

// NewID generates a random RFC 4122 v4 UUID string.
func NewID() string {
	var data [16]byte
	if _, err := rand.Read(data[:]); err != nil {
		panic(err)
	}
	data[6], data[8] = data[6]&15|64, data[8]&63|128
	h := hex.EncodeToString(data[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// CloneEndpoint returns a deep copy of ep, including SSH options, file options,
// and any captured gateway route hops.
func CloneEndpoint(ep Endpoint) Endpoint {
	if ep.RDP != nil {
		copy := *ep.RDP
		ep.RDP = &copy
	}
	if ep.VNC != nil {
		copy := *ep.VNC
		ep.VNC = &copy
	}
	if ep.SSH != nil {
		cp := *ep.SSH
		cp.Env = slices.Clone(ep.SSH.Env)
		cp.Forwards = slices.Clone(ep.SSH.Forwards)
		ep.SSH = &cp
	}
	if ep.Files != nil {
		cp := *ep.Files
		ep.Files = &cp
	}
	if ep.GatewayRoute != nil {
		route := CloneGatewayHops(*ep.GatewayRoute)
		ep.GatewayRoute = &route
	}
	return ep
}

func CloneGatewayHops(hops []GatewayHop) []GatewayHop {
	if hops == nil {
		return nil
	}
	out := make([]GatewayHop, len(hops))
	for i, hop := range hops {
		out[i] = cloneGatewayHop(hop)
	}
	return out
}

func cloneGatewayHop(hop GatewayHop) GatewayHop {
	if hop.SSH != nil {
		cp := CloneEndpoint(*hop.SSH)
		hop.SSH = &cp
	}
	if hop.SOCKS != nil {
		cp := *hop.SOCKS
		hop.SOCKS = &cp
	}
	if hop.Mesh != nil {
		hop.Mesh = hop.Mesh.Clone()
	}
	if hop.WG != nil {
		cp := hop.WG.Clone()
		hop.WG = &cp
	}
	return hop
}

// InitializeEndpoint fills required defaults for the selected protocol.
func InitializeEndpoint(ep *Endpoint) {
	if ep.System == "" {
		ep.OS = SystemLinux
	}
	if ep.ID == "" {
		ep.ID = NewID()
	}
	if ep.Auth == "" {
		ep.Auth = "password"
	}
	if ep.CreatedAt.IsZero() {
		ep.CreatedAt = time.Now().UTC()
	}
	if ep.Protocol != "vnc" {
		ep.VNC = nil
	}
	if ep.Protocol != "rdp" {
		ep.RDP = nil
	}
	if IsDesktop(ep.Protocol) {
		ep.SSH, ep.Files = nil, nil
		if ep.Protocol == "rdp" {
			if ep.RDP == nil {
				ep.RDP = &RDPOptions{}
			}
			if ep.System == "" {
				ep.OS = SystemWindows
			}
		} else if ep.VNC == nil {
			ep.VNC = &VNCOptions{}
		}
		return
	}
	if ep.Protocol == "" || ep.Protocol == "ssh" {
		ep.Protocol = ""
		if ep.SSH == nil {
			ep.SSH = &SSHOptions{KeepAlive: 30}
		}
		ep.Files = nil
	} else {
		ep.SSH = nil
		if ep.Files == nil {
			ep.Files = &FileOptions{Encoding: "UTF-8"}
		}
		if ep.Protocol == "ftp" {
			if ep.Files.FTPMode == "" {
				ep.Files.FTPMode = "passive"
			}
			if ep.Files.FTPTLS == "" {
				ep.Files.FTPTLS = "explicit"
			}
		}
	}
}
