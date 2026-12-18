package contract

import (
	"slices"
	"strings"
	"unicode/utf8"
)

type RDPOptions struct {
	DisplayOptions
	Security         string `json:"security,omitempty"`
	LegacyTLS        bool   `json:"legacyTLS,omitempty"`
	Domain           string `json:"domain,omitempty"`
	DPI              int    `json:"dpi,omitempty"`
	PhysicalKeyboard bool   `json:"physicalKeyboard,omitempty"`
}

func (r RDPOptions) Valid() bool {
	return r.DisplayOptions.Valid() && slices.Contains([]string{"", "nla", "tls"}, r.Security) && len(r.Domain) <= 255 && utf8.ValidString(r.Domain) && !strings.ContainsAny(r.Domain, "\r\n\x00") && slices.Contains([]int{0, 100, 125, 150, 175, 200}, r.DPI)
}

// RDPConfig deliberately excludes password, route, profile and vault handles.
type RDPConfig struct {
	Host, User    string
	Width, Height int
	Settings      RDPOptions
}
