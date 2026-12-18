//go:build !windows && !ios

package contract

// MaxWireGuardMTU matches wireguard-go's device.MaxContentSize on default platforms.
const MaxWireGuardMTU = 65503
