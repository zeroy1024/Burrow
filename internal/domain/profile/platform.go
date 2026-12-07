package profile

type Platform string

const (
	PlatformLinux   Platform = "linux"
	PlatformDarwin  Platform = "darwin"
	PlatformWindows Platform = "windows"
	// PlatformOther is a recognized but unsupported system, such as FreeBSD.
	PlatformOther Platform = "other"
)

// PlatformOverrides lists the platforms a user can pin for a connection.
var PlatformOverrides = []Platform{PlatformLinux, PlatformDarwin, PlatformWindows}

func (p Platform) DisplayName() string {
	switch p {
	case PlatformLinux:
		return "Linux"
	case PlatformDarwin:
		return "macOS"
	case PlatformWindows:
		return "Windows"
	default:
		return "Other"
	}
}

func (p Platform) Known() bool {
	return p == PlatformLinux || p == PlatformDarwin || p == PlatformWindows || p == PlatformOther
}
