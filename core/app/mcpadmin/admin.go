package mcpadmin

import (
	"context"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/shellcmd"
)

// Controller exposes only client operations. Listener, approval queue,
// activity buffers and database access stay with the MCP implementation.
type Controller interface {
	RuntimeStatus() (Config, bool, time.Time)
	StatusSnapshot() StatusSnapshot
	Configure(context.Context, Config) error
	DataRevision() uint64
	RefreshConnections(context.Context) ([]Connection, error)
	ConnectionsSnapshot() []Connection
	GrantTemplates() []GrantTemplate
	ReadAdminData(context.Context, AuditQuery) (Data, error)
	SaveKeyEdit(context.Context, KeyEdit) (id, newSecret string, err error)
	SetKeyState(context.Context, string, string) error
	SavePolicyEdit(context.Context, Policy) error
	SetPolicyEnabled(context.Context, string, bool) error
	DeletePolicy(context.Context, string) error
	PreviewPolicy(context.Context, PolicyProbe) (PolicyPreview, error)
	PruneAudit(context.Context, int) error
	ControlTask(context.Context, int, string) error
	QueuedTasksForKey(string) int
	FirstPausedOperation() string

	CallCountSince(context.Context, time.Time) (int, error)
	CallHistory(context.Context, time.Time, time.Duration, int) ([]CallBucket, error)
	DetachApprover()
	ApprovalCount() int
	ApprovalRevision() uint64
	PendingApprovals() []PendingApproval
	DecideApproval(string, bool) bool
	ReadApprovalOriginal(context.Context, string) (string, error)

	ActivityRevision() uint64
	ActivityCounts() ActivityCounts
	ActivitySnapshot() ActivitySnapshot
	MarkRead(string)
	MarkAllRead()
	ClearSession(string) bool
	PruneIdleSessions() int
}

const AuditPageSize = 20

// AuditQuery holds client selections. The controller resolves grouped
// connections, status categories, and time periods against one snapshot.
type AuditQuery struct {
	Page                                    int
	KeyID, ConnectionID, PolicyID, DetailID string
	Action, Result, Approval, Period        string
}

type Data struct {
	Connections   []Connection
	Keys          []Key
	Policies      []Policy
	Page          OperationPage
	Detail        *OperationDetail
	DetailMissing bool
}

type KeyGrant struct {
	EndpointDigest, ConnectionID, Name, Protocol, Endpoint string
	Warning                                                errcode.Text
	SupportsFiles, SupportsSSH                             bool
	AllowRead, AllowWrite, AllowExec                       bool
	Sources                                                []Grant
}

func (g *KeyGrant) updatePermissions() {
	g.AllowRead, g.AllowWrite, g.AllowExec = false, false, false
	for _, s := range g.Sources {
		g.AllowRead, g.AllowWrite, g.AllowExec = g.AllowRead || s.Read, g.AllowWrite || s.Write, g.AllowExec || s.Exec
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
			legacyFiles = legacyFiles || i > 0 && (grant.Read || grant.Write)
		}
	}
	if legacyFiles && g.Warning.Empty() {
		g.Warning = errcode.Key("messageShownAsOneConnectionExistingFileGrantsRetainTheOriginalSftpSettingsNew")
	}
	g.updatePermissions()
}

type KeyEdit struct {
	ID, Name                 string
	UploadDirs, DownloadDirs []string
	Grants                   []KeyGrant
}

func CheckPolicyName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errcode.New("messageEnterAPolicyName")
	}
	if len(name) > 200 {
		return errcode.New("messageThePolicyNameIsTooLongUseNoMoreThanBytes")
	}
	return nil
}

func PreparePolicy(p Policy) Policy {
	p.Version++
	p.AllConnections = len(p.ConnectionIDs) == 0
	p.AllKeys = len(p.KeyIDs) == 0
	p.CommandRules = slices.Clone(p.CommandRules)
	for i, r := range p.CommandRules {
		if r.Mode != "command" {
			p.CommandRules[i].IgnoreCase = false
		}
	}
	return p
}

func CheckCommandRule(mode, pattern string, ignoreCase bool) error {
	if strings.TrimSpace(pattern) == "" {
		return nil
	}
	switch mode {
	case "regex":
		if _, err := regexp.Compile(pattern); err != nil {
			return errcode.Wrap("messageInvalidRegularExpression", err)
		}
	case "command":
		_, err := shellcmd.ParseRule(pattern, ignoreCase)
		return err
	}
	return nil
}

// ListenerHost validates the syntax before the controller checks the local-only listener policy.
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
