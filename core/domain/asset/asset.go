// Package asset describes references to assets managed outside the local catalog.
package asset

import (
	"errors"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

const PageSize = 50

var ErrLogin = errcode.New("jmsSignInRequired")
var ErrAssetUnavailable = errcode.New("jmsAssetUnavailable")

// Source stores site metadata only. Credentials and tokens belong to a single login.
type Source struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Site          string `json:"site"`
	ClientID      string `json:"clientId,omitempty"`
	CallbackPort  int    `json:"callbackPort,omitempty"`
	HTTPSCallback bool   `json:"httpsCallback,omitempty"`
	PasswordSaved bool   `json:"-"`
	Username      string `json:"username,omitempty"`
	Gateway       string `json:"gateway,omitempty"`
	Connector     string `json:"connector,omitempty"`
}

// RedirectURI is the exact OAuth registration. The HTTPS path is served
// by the site's reverse proxy and forwards only to its fixed loopback port.
func (s Source) RedirectURI() string {
	if s.HTTPSCallback {
		return strings.TrimSuffix(s.Site, "/") + "/burrow/auth/callback"
	}
	return "http://127.0.0.1:" + strconv.Itoa(s.CallbackPort) + "/auth/callback"
}

func (s Source) ValidCallback() bool {
	return validSite(s.Site) && s.CallbackPort >= 1024 && s.CallbackPort <= 65535
}

// OAuth is selected by an independent client registration. Older records
// already contain that registration and need no mode migration.
func (s Source) OAuth() bool { return s.ClientID != "" }
func (s Source) Validate() error {
	if s.OAuth() {
		if !ValidID(s.ClientID) || !s.ValidCallback() || s.Username != "" || s.PasswordSaved {
			return errors.New("invalid JumpServer OAuth configuration")
		}
	} else if s.CallbackPort != 0 || s.HTTPSCallback || s.PasswordSaved && s.Username == "" {
		return errors.New("invalid JumpServer password configuration")
	}

	if !ValidID(s.ID) || !validLabel(s.Name) || s.Username != "" && !validLabel(s.Username) {
		return errors.New("invalid JumpServer source")
	}
	if !validSite(s.Site) || s.Connector != "" && !validSite(s.Connector) {
		return errors.New("invalid JumpServer HTTPS URL")
	}
	if s.Gateway != "" && !ValidID(s.Gateway) {
		return errors.New("invalid gateway reference")
	}
	return nil
}

func validSite(value string) bool {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.ContainsAny(value, "?#\\") || u.RawPath != "" || len(value) > 2048 {
		return false
	}
	if strings.HasSuffix(u.Host, ":") || strings.Contains(u.Host, "%") || strings.Contains(u.Path, "//") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 || strings.IndexFunc(u.Path, unicode.IsSpace) >= 0 {
		return false
	}
	if raw := u.Port(); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return false
		}
	}
	base := strings.TrimSuffix(u.Path, "/")
	return (base == "" || base == path.Clean(base)) && !strings.ContainsAny(base, "\x00\r\n\\")
}

// Ref is sufficient to re-resolve a session. No host, bearer, ticket, or
// user-supplied credential may travel with a managed workspace leaf.
type Ref struct {
	SourceID   string `json:"sourceId"`
	IdentityID string `json:"identityId"`
	OrgID      string `json:"orgId"`
	AssetID    string `json:"assetId"`
	AccountID  string `json:"accountId"`
	Protocol   string `json:"protocol"`
}

func ValidID(id string) bool {
	if id == "" || len(id) > 256 || id == "." || id == ".." {
		return false
	}
	for _, c := range id {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func validLabel(s string) bool {
	return s != "" && len(s) <= 256 && utf8.ValidString(s) && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (r Ref) Validate() error {
	if !ValidID(r.SourceID) || !ValidID(r.IdentityID) || !ValidID(r.OrgID) || !ValidID(r.AssetID) || !ValidID(r.AccountID) {
		return errors.New("invalid managed asset reference")
	}
	switch r.Protocol {
	case "ssh", "rdp", "vnc":
		return nil
	default:
		return errors.New("unsupported managed protocol")
	}
}

type Organization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type Identity struct {
	ID            string
	Name          string
	Organizations []Organization
}

// Device describes the server's display hints. Never use them for routing,
// protocol selection or authorization.
type Device struct {
	Category, Type, Platform, IconSkin string
}

type Item struct {
	Device  Device `json:"-"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	OrgID   string `json:"org_id"`
	Active  bool   `json:"is_active"`
}

const AllOrganizations = "00000000-0000-0000-0000-000000000000"

type Directory uint8

const (
	All Directory = iota
	Nodes
	Favorites
	Recent
)

type Node struct {
	Key   string `json:"key"`
	ID    string `json:"id"`
	OrgID string `json:"org_id"`
	Name  string `json:"name"`
	Path  string `json:"full_value"`
	Count int    `json:"assets_amount"`
}
type Query struct {
	Directory Directory
	NodeID    string
	NodeKey   string // Direct children only, without descendant assets.
	Search    string
	Offset    int
}

type Page struct {
	More  bool // Direct tree pages expose a continuation instead of a total.
	Nodes []Node
	Items []Item
	Total int
}
type Choice struct {
	Device  Device `json:"-"`
	Ref     Ref
	Name    string
	Address string
	Account string
}

// Challenge is ephemeral and belongs to one authorization attempt. It never
// carries a connection token, an MFA response, or an asset credential.
type Challenge struct {
	Step      string
	Method    string
	Methods   []MFAMethod
	Reviewers []string
}
type MFAMethod struct {
	Value string
	Label string
	Send  bool `json:"challenge_required"`
}
