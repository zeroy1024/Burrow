// Package plugin describes Burrow's closed set of official capabilities.
// No manifest can register a new ID, capability or another plugin dependency.
package plugin

import (
	"runtime"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/sdk/contract"
)

const Protocol = contract.Protocol
const WireGuard = contract.WireGuard
const EasyTier = contract.EasyTier
const ZeroTier = contract.ZeroTier
const Tailscale = contract.Tailscale
const JumpServer = contract.JumpServer
const RDP = contract.RDP
const VNC = contract.VNC

func IDs() []string               { return contract.OfficialIDs() }
func Name(id string) string       { return contract.Name(id) }
func Known(id string) bool        { return contract.Known(id) }
func Capability(id string) string { return contract.Capability(id) }
func Target() string              { return runtime.GOOS + "-" + runtime.GOARCH }
func Missing(id string) error     { return errcode.Named("pluginMissing", "name", Name(id)) }

var (
	ErrProtocol = contract.ErrProtocol
	ErrStopped  = contract.ErrStopped
	ErrBusy     = contract.ErrBusy
	ErrInvalid  = errcode.New("pluginInvalid")
)

type Identity = contract.Identity
type Status = contract.Status
type Node = contract.Node
type Failure = contract.Failure

func EncodeError(err error) *Failure { return contract.EncodeError(err) }
