//go:build windows

package profile

// MaxWireGuardMTU matches wireguard-go's device.MaxContentSize on Windows.
const MaxWireGuardMTU = 1984
