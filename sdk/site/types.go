// Package site hosts a managed asset source and its independent streams.
package site

import (
	"context"
	"net"

	"github.com/zeroy1024/Burrow/sdk/asset"
	"github.com/zeroy1024/Burrow/sdk/desktop"
)

type Challenge = func(context.Context, asset.Challenge) (string, error)
type Dial = func(context.Context, string, string) (net.Conn, error)
type Factory func(context.Context, asset.Source, Dial) (Session, error)

// Session owns all panes for one authenticated site. SignOut must cancel
// pending opens and close all streams before signaling completion.
type Session interface {
	Login(context.Context, string, Challenge) error
	SignOut(bool) <-chan error
	WhenClosed(func())
	Released() <-chan error
	Active() bool
	Identity() asset.Identity
	Browse(context.Context, string, asset.Query) (asset.Page, error)
	Choices(context.Context, string, string) ([]asset.Choice, error)
	Terminal(context.Context, asset.Ref, int, int, Challenge, func()) (Terminal, error)
	Desktop(context.Context, asset.Ref, int, int, Challenge, func()) (Desktop, error)
}
type Terminal struct {
	TerminalDriver
	Choice asset.Choice
	Wait   func() error
}
type Desktop struct {
	desktop.DesktopDriver
	Choice  asset.Choice
	Context context.Context
	Policy  *desktop.Policy
	Stats   desktop.Stats
}
type SiteLogin struct {
	Source   asset.Source
	Password string
	Prompt   uint64
}
type SitePrompt struct {
	ID        uint64
	Challenge asset.Challenge
}
type SiteRequest struct {
	Org, Target   string
	Query         asset.Query
	Ref           asset.Ref
	Width, Height int
	Prompt        uint64
}

// Device is deliberately absent from the persisted catalog and external JSON.
type SitePage struct {
	Page    asset.Page
	Devices []asset.Device
}
type SiteChoice struct {
	Choice asset.Choice
	Device asset.Device
}
type SiteStream struct {
	SiteChoice
	Terminal desktop.Authorization
	Desktop  desktop.DesktopInfo
}
