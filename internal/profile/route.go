package profile

import (
	"encoding/json"
	"fmt"
	"strings"
)

func RouteIdentity(route []GatewayHop, scope string, sshStep func(int) (Endpoint, string, string)) string {
	var identity strings.Builder
	fmt.Fprintf(&identity, "%q\n", scope)
	sshIndex := 0
	for _, hop := range route {
		fmt.Fprintf(&identity, "%q %q\n", hop.ID, hop.Kind)
		switch hop.Kind {
		case "wireguard":
			if hop.WG != nil {
				data, _ := json.Marshal(hop.WG)
				fmt.Fprintf(&identity, "%s\n", data)
			}
		case "socks5":
			if hop.SOCKS != nil {
				s := hop.SOCKS
				fmt.Fprintf(&identity, "%q %d %q %t %q\n", s.Address, s.Port, s.Username, s.PasswordSaved, s.PasswordRevision)
			}
		case "ssh":
			var h Endpoint
			var secretID, fingerprint string
			if sshStep != nil {
				h, secretID, fingerprint = sshStep(sshIndex)
			} else if hop.SSH != nil {
				h = *hop.SSH
			}
			sshIndex++
			keepalive, healthCheck := 0, 0
			if h.SSH != nil {
				keepalive = h.SSH.KeepAlive
				healthCheck = h.SSH.HealthCheck
			}
			fmt.Fprintf(&identity, "%q %q %d %q %q %q %t %q %d %d %q %q\n",
				h.ID, h.Host, h.Port, h.User, h.Auth, h.KeyID,
				h.PasswordSaved, h.PasswordRevision, keepalive, healthCheck, secretID, fingerprint)
		}
	}
	return identity.String()
}

func SameRoute(left, right *[]GatewayHop) bool {
	if (left == nil) != (right == nil) {
		return false
	}
	if left == nil {
		return true
	}
	identity := func(route []GatewayHop) string {
		var steps []*Endpoint
		for _, hop := range route {
			if hop.Kind == "ssh" {
				steps = append(steps, hop.SSH)
			}
		}
		return RouteIdentity(route, "", func(i int) (Endpoint, string, string) {
			if i < 0 || i >= len(steps) || steps[i] == nil {
				return Endpoint{}, "", ""
			}
			return *steps[i], "", ""
		})
	}
	return identity(*left) == identity(*right)
}
