package contract

import "github.com/zeroy1024/Burrow/core/domain/profile"

// RDPConfig deliberately excludes password, route, profile and vault handles.
type RDPConfig struct {
	Host, User    string
	Width, Height int
	Settings      profile.RDPOptions
}
