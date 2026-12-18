// Package mesh provides the native EasyTier and ZeroTier adapters.
package mesh

import (
	"net/netip"

	"github.com/zeroy1024/Burrow/sdk/contract"
	"github.com/zeroy1024/Burrow/sdk/errcode"
)

type Identity = contract.Identity
type Status = contract.Status

func target(network, addr string) (netip.AddrPort, error) {
	ap, e := netip.ParseAddrPort(addr)
	if e != nil || ap.Port() == 0 || ap.Addr().Zone() != "" || network == "tcp4" && !ap.Addr().Is4() || network == "tcp6" && !ap.Addr().Is6() {
		return netip.AddrPort{}, errcode.New("meshIPRequired")
	}
	return ap, nil
}
