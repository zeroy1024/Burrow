package contract

import "github.com/zeroy1024/Burrow/core/domain/profile"

type VNCConfig struct {
	Host, User string
	Settings   profile.VNCOptions
}
