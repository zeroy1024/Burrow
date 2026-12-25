// Package mcp implements Burrow's desktop-only MCP server adapter over
// core/app/agenttools. It handles loopback HTTP transport, bearer key auth,
// coarse capability/approval gating, synchronous local file transfers, and
// lightweight live output preview without depending on any UI packages.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/app/agenttools"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

// Controller is the narrow management interface implemented by *Service and
// consumed by desktop/internal/shell and desktop/internal/views/mcp.
type Controller interface {
	DataRevision() uint64
	RuntimeStatus() (Config, bool, time.Time)
	StatusSnapshot() StatusSnapshot
	ConnectionsSnapshot() []Connection
	RefreshConnections(ctx context.Context) ([]Connection, error)
	GrantTemplates() []GrantTemplate
	Configure(ctx context.Context, cfg Config) error
	ReadAdminData(ctx context.Context, q AuditQuery) (AdminData, error)
	SaveKeyEdit(ctx context.Context, edit KeyEdit) (string, string, error)
	SetKeyState(ctx context.Context, id, state string) error
	PruneAudit(ctx context.Context, days int) error
	CallCountSince(ctx context.Context, since time.Time) (int, error)
	CallHistory(ctx context.Context, start time.Time, bucket time.Duration, count int) ([]CallBucket, error)
	SetInteractiveApproverAttached(attached bool)
	ApprovalCount() int
	ApprovalRevision() uint64
	PendingApprovals() []PendingApproval
	DecideApproval(id string, allow bool) bool
	RunningCount() int
	LiveRevision() uint64
	LiveSnapshot() (uint64, []LiveEntry)
	LiveEntry(opID string) (LiveEntry, bool)
	Close() error
}

// ClientConfigJSON renders the standard MCP client configuration snippet for
// connecting to Burrow at host:port.
func ClientConfigJSON(address string) string {
	doc := map[string]any{
		"mcpServers": map[string]any{
			"burrow": map[string]any{
				"url": "http://" + address + "/mcp",
				"headers": map[string]string{
					"Authorization": "Bearer <YOUR_SECRET_KEY>",
				},
			},
		},
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return ""
	}
	return string(data)
}

const (
	ApprovalAuto          = app.MCPApprovalAuto
	ApprovalWritesAndExec = app.MCPApprovalWritesAndExec
	ApprovalAll           = app.MCPApprovalAll
	LocalUserKeyName      = app.LocalUserKeyName
	AuditPageSize         = 20
)

var (
	ErrAppUnavailable = errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")
	ErrServiceClosed  = errors.New("MCP service is closed")
	ErrApprovalDenied = errors.New("operation denied")
	ErrApprovalCancel = errors.New("operation approval canceled")
	ErrNoApprover     = errors.New("no interactive approver is attached")
	ErrAuthBusy       = errors.New("Too many concurrent authentication requests")
	ErrAuthLimited    = errors.New("Too many failed authentication attempts")
	ErrUnauthorized   = errors.New("Unauthorized")
	ErrRequestsBusy   = errors.New("Too many concurrent MCP requests")
)

type (
	Connection = agenttools.Connection
	Grant      = app.MCPGrant
	Operation  = app.MCPOperation
	CallBucket = app.MCPCallBucket
)

// Config holds persisted MCP listener and log retention settings.
type Config struct {
	Enabled       bool   `json:"enabled"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	RetentionDays int    `json:"retention_days"`
	AutoPrune     bool   `json:"auto_prune,omitempty"`
}

func DefaultConfig() Config {
	return Config{Host: "127.0.0.1", Port: 7801, RetentionDays: 30}
}

func ValidPort(port int) bool          { return port >= 1 && port <= 65535 }
func ValidRetentionDays(days int) bool { return days >= 1 && days <= 3650 }

func (cfg Config) ValidSettings() bool {
	return cfg.Host != "" && ValidPort(cfg.Port) && ValidRetentionDays(cfg.RetentionDays)
}

// Key is the non-secret management view of a saved MCP access key.
type Key struct {
	ID           string
	Name         string
	Prefix       string
	State        string
	ApprovalMode string
	CreatedAt    time.Time
	LastUsedAt   time.Time
	Grants       []Grant
	UploadDirs   []string
	DownloadDirs []string
}

// StatusSnapshot is an immutable summary of MCP service health and counters.
type StatusSnapshot struct {
	Rev              uint64
	Config           Config
	Running          bool
	Accepting        bool
	StartedAt        time.Time
	LastError        string
	ConnectionCount  int
	PendingApprovals int
	RunningOps       int
}

// GrantTemplate describes one merged display connection entry for key editing.
type GrantTemplate struct {
	ConnectionID   string
	EndpointDigest string
	Name           string
	Protocol       string
	Endpoint       string
	SupportsFiles  bool
	SupportsSSH    bool
	Sources        []Grant
}

// KeyGrant is the editable per-connection permission entry inside KeyEdit.
type KeyGrant struct {
	EndpointDigest string
	ConnectionID   string
	Name           string
	Protocol       string
	Endpoint       string
	Warning        errcode.Text
	SupportsFiles  bool
	SupportsSSH    bool
	AllowRead      bool
	AllowWrite     bool
	AllowExec      bool
	// ApprovalMode is "", "auto", "writes_and_exec", or "all". Empty inherits key default.
	ApprovalMode string
	Sources      []Grant
}

func (g *KeyGrant) updatePermissions() {
	g.AllowRead, g.AllowWrite, g.AllowExec = false, false, false
	for _, s := range g.Sources {
		g.AllowRead = g.AllowRead || s.Read
		g.AllowWrite = g.AllowWrite || s.Write
		g.AllowExec = g.AllowExec || s.Exec
	}
}

func (g *KeyGrant) SetPermission(capability string, enabled bool) {
	for i := range g.Sources {
		if enabled && i != 0 {
			continue
		}
		switch capability {
		case "read":
			g.Sources[i].Read = enabled
		case "write":
			g.Sources[i].Write = enabled
		case "exec":
			g.Sources[i].Exec = enabled
		}
	}
	g.updatePermissions()
}

func (g *KeyGrant) SetApprovalMode(mode string) {
	if mode != "" && !app.ValidMCPApprovalMode(mode) {
		mode = ""
	}
	g.ApprovalMode = mode
	for i := range g.Sources {
		g.Sources[i].ApprovalMode = mode
	}
}

func (g *KeyGrant) LoadPermissions(grants []Grant) {
	legacyFiles := false
	for i := range g.Sources {
		source := &g.Sources[i]
		for _, grant := range grants {
			if grant.ConnectionID != source.ConnectionID {
				continue
			}
			if grant.EndpointDigest != source.EndpointDigest {
				g.Warning = errcode.Key("messageConnectionDetailsChangedAndThePreviousGrantIsInvalidSelectPermissionsAgainAnd")
				continue
			}
			source.Read, source.Write, source.Exec = grant.Read, grant.Write, grant.Exec
			source.ApprovalMode = grant.ApprovalMode
			if g.ApprovalMode == "" && grant.ApprovalMode != "" {
				g.ApprovalMode = grant.ApprovalMode
			}
			legacyFiles = legacyFiles || (i > 0 && (grant.Read || grant.Write))
		}
	}
	if legacyFiles && g.Warning.Empty() {
		g.Warning = errcode.Key("messageShownAsOneConnectionExistingFileGrantsRetainTheOriginalSftpSettingsNew")
	}
	g.updatePermissions()
}

// KeyEdit captures UI form fields when creating or updating an access key.
type KeyEdit struct {
	ID           string
	Name         string
	ApprovalMode string
	UploadDirs   []string
	DownloadDirs []string
	Grants       []KeyGrant
}

// AuditQuery filters the unified operation log table.
type AuditQuery struct {
	Page         int
	KeyID        string
	ConnectionID string
	Action       string
	Result       string
	Period       string
}

// OperationPage is one filtered page of logged operations plus daily stats.
type OperationPage struct {
	Operations  []Operation
	Filtered    int
	Total       int
	TodayCalls  int
	TodayIssues int
}

// AdminData bundles all management data needed to render the MCP view.
type AdminData struct {
	Connections []Connection
	Keys        []Key
	Page        OperationPage
}

// ConnectionFilterIDs includes merged SFTP profiles grouped under an SSH ID.
func ConnectionFilterIDs(connections []Connection, id string) []string {
	if id == "" || id == "all" {
		return nil
	}
	ids := []string{id}
	for _, c := range connections {
		if c.CanonicalID == id {
			ids = append(ids, c.ID)
		}
	}
	return ids
}

// ListenerHost validates listener host syntax before checking loopback policy.
func ListenerHost(input string) (string, errcode.Code) {
	host := strings.TrimSpace(input)
	address, err := url.Parse("http://" + net.JoinHostPort(host, "1"))
	switch {
	case host == "":
		return "", errcode.Code("messageEnterAListeningHost")
	case err != nil || address.Hostname() != host:
		return "", errcode.Code("messageEnterOnlyAnIpAddressOrHostnameWithoutASchemePathOrPort")
	case strings.Contains(host, ":") && net.ParseIP(host) == nil:
		return "", errcode.Code("messageEnterAValidIpv6AddressOrAHostnameWithoutAPort")
	}
	return host, ""
}

// CanonicalLoopbackHost normalizes loopback addresses and rejects non-loopback hosts.
func CanonicalLoopbackHost(host string) string {
	host = strings.TrimSpace(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	if strings.EqualFold(host, "localhost") {
		return "localhost"
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Zone() != "" || !addr.IsLoopback() {
		return ""
	}
	return addr.Unmap().String()
}

// LocalPath validates and cleans an absolute local filesystem path.
func LocalPath(p string) (string, error) {
	if p == "" || len(p) > agenttools.MaxPathBytes || strings.ContainsRune(p, 0) {
		return "", &agenttools.Error{Code: "invalid_argument", Text: errcode.Key("messageLocalPathCannotBeEmpty")}
	}
	if !filepath.IsAbs(p) {
		return "", &agenttools.Error{Code: "invalid_argument", Text: errcode.Key("messageLocalPathMustBeAbsolute")}
	}
	clean := filepath.Clean(p)
	if runtime.GOOS == "windows" && strings.HasPrefix(clean, `\\`) {
		return "", &agenttools.Error{Code: "invalid_argument", Text: errcode.Key("messageLocalPathMustBeAbsolute")}
	}
	return clean, nil
}

func canonicalLocal(name string) (string, error) {
	name, err := LocalPath(name)
	if err != nil {
		return "", err
	}
	var suffix []string
	for {
		resolved, err := filepath.EvalSymlinks(name)
		if err == nil {
			slices.Reverse(suffix)
			return filepath.Join(append([]string{resolved}, suffix...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(name) == name {
			return "", err
		}
		suffix = append(suffix, filepath.Base(name))
		name = filepath.Dir(name)
	}
}

func localWithin(root, name string) bool {
	rel, err := filepath.Rel(root, name)
	return err == nil && filepath.IsLocal(rel)
}

func localRelToRoot(dir, root string, rootInfo os.FileInfo, name string) (string, bool) {
	if rel, err := filepath.Rel(root, name); err == nil && filepath.IsLocal(rel) {
		return rel, true
	}
	if rel, err := filepath.Rel(dir, name); err == nil && filepath.IsLocal(rel) {
		return rel, true
	}
	var tail []string
	cur := name
	for {
		info, err := os.Lstat(cur)
		if err == nil && info.Mode()&os.ModeSymlink == 0 && os.SameFile(info, rootInfo) {
			slices.Reverse(tail)
			if len(tail) == 0 {
				return ".", true
			}
			return filepath.Join(tail...), true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func ensureNoLocalSymlinks(root, rel string) error {
	if rel == "" || rel == "." {
		return nil
	}
	cur := root
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return &agenttools.Error{Code: "path_unverifiable", Text: errcode.Key("messageLocalTransferPathsCannotTraverseSymbolicLinks")}
		}
	}
	return nil
}

// AuthorizeLocal checks that name resides inside one of the key's allowlisted
// local directories without traversing symbolic links.
func AuthorizeLocal(dirs []string, name string) (string, error) {
	name, err := LocalPath(name)
	if err != nil {
		return "", err
	}
	actual, err := canonicalLocal(name)
	if err != nil {
		return "", err
	}
	var fallbackErr error
	for _, dir := range dirs {
		root, err := canonicalLocal(dir)
		if err != nil {
			if localWithin(dir, name) && fallbackErr == nil {
				fallbackErr = err
			}
			continue
		}
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			if (localWithin(dir, name) || localWithin(root, actual)) && fallbackErr == nil {
				if err != nil {
					fallbackErr = err
				} else {
					fallbackErr = &agenttools.Error{Code: "path_unverifiable", Text: errcode.Key("messageTheLocalPathIsOutsideThisKeySAuthorizedDirectories")}
				}
			}
			continue
		}
		if !localWithin(root, actual) {
			continue
		}
		rel, ok := localRelToRoot(dir, root, info, name)
		if !ok {
			return "", &agenttools.Error{Code: "path_unverifiable", Text: errcode.Key("messageLocalTransferPathsCannotTraverseSymbolicLinks")}
		}
		if err := ensureNoLocalSymlinks(root, rel); err != nil {
			return "", err
		}
		return actual, nil
	}
	if fallbackErr != nil {
		return "", fallbackErr
	}
	return "", &agenttools.Error{Code: "permission_denied", Text: errcode.Key("messageTheLocalPathIsOutsideThisKeySAuthorizedDirectories")}
}
