// Package extension defines Burrow's closed set of built-in optional
// extensions that remain disabled by default and load lazily when enabled.
package extension

import (
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

// Category groups optional extensions on the Settings → Extensions page.
type Category string

const (
	CategoryNetwork Category = "network"
	CategoryBastion Category = "bastion"
)

const (
	WireGuard  = "wireguard"
	EasyTier   = "easytier"
	ZeroTier   = "zerotier"
	Tailscale  = "tailscale"
	JumpServer = "jumpserver"
)

// Spec describes one built-in optional extension.
type Spec struct {
	ID            string
	Name          string
	Category      Category
	TransportKind string
}

var specs = []Spec{
	{ID: WireGuard, Name: "WireGuard", Category: CategoryNetwork, TransportKind: WireGuard},
	{ID: EasyTier, Name: "EasyTier", Category: CategoryNetwork, TransportKind: EasyTier},
	{ID: ZeroTier, Name: "ZeroTier", Category: CategoryNetwork, TransportKind: ZeroTier},
	{ID: Tailscale, Name: "Tailscale", Category: CategoryNetwork, TransportKind: Tailscale},
	{ID: JumpServer, Name: "JumpServer", Category: CategoryBastion},
}

// ErrInvalid reports an unknown or unsupported extension identifier.
var ErrInvalid = errcode.New("extensionInvalid")

// Specs returns all optional extension specifications in display order.
func Specs() []Spec { return slices.Clone(specs) }

// IDs returns all optional extension identifiers in display order.
func IDs() []string {
	ids := make([]string, len(specs))
	for i, s := range specs {
		ids[i] = s.ID
	}
	return ids
}

// Lookup returns the specification for id, if known.
func Lookup(id string) (Spec, bool) {
	for _, s := range specs {
		if s.ID == id {
			return s, true
		}
	}
	return Spec{}, false
}

// Known reports whether id is a recognized optional extension.
func Known(id string) bool {
	_, ok := Lookup(id)
	return ok
}

// Name returns the display name of extension id, or id if unknown.
func Name(id string) string {
	if s, ok := Lookup(id); ok {
		return s.Name
	}
	return id
}

// ForTransport maps a gateway/transport kind to its optional extension ID.
// Core transports (direct, ssh, socks5) return ("", false).
func ForTransport(kind string) (string, bool) {
	for _, s := range specs {
		if s.TransportKind != "" && s.TransportKind == kind {
			return s.ID, true
		}
	}
	return "", false
}

// DisabledError reports that optional extension id is currently disabled.
func DisabledError(id string) error {
	return errcode.Named("extensionDisabled", "name", Name(id))
}

// DefaultGatewayDisabledError reports that the extension backing the global
// default gateway is disabled; callers must never silently fall back to direct.
func DefaultGatewayDisabledError(id string) error {
	return errcode.Named("extensionDefaultGatewayDisabled", "name", Name(id))
}

// RequiredError reports that multiple optional extensions must be enabled.
func RequiredError(ids []string) error {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		names = append(names, Name(id))
	}
	return errcode.Named("extensionRequired", "names", strings.Join(names, ", "))
}
