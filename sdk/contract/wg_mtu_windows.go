//go:build windows

package contract

// MaxWireGuardMTU matches wireguard-go's device.MaxContentSize on Windows.
const MaxWireGuardMTU = 1984
