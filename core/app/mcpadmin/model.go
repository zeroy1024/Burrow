// Package mcpadmin defines the management commands and immutable data shared
// between clients and the optional MCP controller. It has no listener or UI.
package mcpadmin

import (
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/shellcmd"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

const MaxComparisonBytes = 128 << 10
const LocalUserKeyName = store.LocalUserKeyName

var ErrAppUnavailable = errcode.New("messageTheAppIsLockedOrItsUnlockSettingsAreBeingUpdatedTryAgain")

type (
	Grant        = store.MCPGrant
	Policy       = store.MCPPolicy
	AuditPayload = store.MCPAuditPayload
	Operation    = store.MCPOperation
	CallBucket   = store.MCPCallBucket
	Task         = store.MCPTask
	CommandRule  = store.MCPCommandRule
	FileRule     = store.MCPFileRule
	FileEvent    = store.MCPFileEvent
)

// Key is the management view of a saved key. Only creation returns a secret.
type Key struct {
	ID, Name, Prefix, State  string
	CreatedAt, LastUsedAt    time.Time
	Grants                   []Grant
	UploadDirs, DownloadDirs []string
}

type Connection struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	// OS is the SSH host's pinned or last detected platform (linux, darwin,
	// windows or other); empty until detected.
	OS string `json:"os,omitempty"`
	// OSName, Arch and Shell come from the last facts collected for that
	// platform; Shell is set for Windows hosts.
	OSName   string `json:"os_name,omitempty"`
	Arch     string `json:"arch,omitempty"`
	Shell    string `json:"shell,omitempty"`
	Identity string `json:"-"`
	// CanonicalID groups equivalent SSH/SFTP profiles for display. Grants,
	// policies and accepted work retain the actual source ID and identity.
	CanonicalID string `json:"-"`
	// CaseSensitive and CanonicalPaths record probed remote filesystem
	// capabilities when known; nil preserves conservative OS-based defaults.
	CaseSensitive  *bool `json:"case_sensitive,omitempty"`
	CanonicalPaths *bool `json:"canonical_paths,omitempty"`
}

func DefaultConfig() Config {
	return Config{Host: "127.0.0.1", Port: 7801, RetentionDays: 30}
}

type Config struct {
	Enabled       bool   `json:"enabled"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	RetentionDays int    `json:"retention_days"`
	AutoPrune     bool   `json:"auto_prune,omitempty"`
}

func ValidPort(port int) bool { return port >= 1 && port <= 65535 }

func ValidRetentionDays(days int) bool { return days >= 1 && days <= 3650 }

func (cfg Config) ValidSettings() bool {
	return cfg.Host != "" && ValidPort(cfg.Port) && ValidRetentionDays(cfg.RetentionDays)
}

// ActivityPhase is the stage of a tool call that an Activity reports.
type ActivityPhase int

const (
	ActivityStarted ActivityPhase = iota
	ActivityOutput
	ActivityFinished
)

// Activity describes an authorized tool call on a connection as it happens,
// for a live view beside the audit. Calls rejected before their connection is
// authorized are only audited. Request and error text have the caller's own
// key redacted as in the audit; command output is passed as received.
type Activity struct {
	Phase          ActivityPhase
	OperationID    string
	KeyID, KeyName string
	Connection     Connection
	Tool           string
	At             time.Time
	// Started: the request.
	Command, Path, LocalPath string
	// Output: one chunk of an ssh_exec stream.
	Stderr bool
	Data   []byte
	// Finished: the audit status, or "queued" for an accepted transfer.
	Status   string
	ExitCode *int
	Error    string
}

type ApprovalDetails struct {
	TaskID        int    `json:"taskId,omitempty"`
	ApprovedSteps int    `json:"approvedSteps,omitempty"`
	Tool          string `json:"tool,omitempty"`
	Side          string `json:"side,omitempty"`
	Action        string `json:"action,omitempty"`
	Path          string `json:"path,omitempty"`
	ActualPath    string `json:"actualPath,omitempty"`
	LocalPath     string `json:"localPath,omitempty"`
	RemotePath    string `json:"remotePath,omitempty"`
	Conflict      string `json:"conflict,omitempty"`
	Policies      string `json:"policies,omitempty"`
	Text          string `json:"-"` // Only the local reviewer sees the proposed file contents.
}

func (c Connection) DisplayID() string {
	if c.CanonicalID != "" {
		return c.CanonicalID
	}
	return c.ID
}

// ConnectionFilterIDs includes SFTP profiles displayed under the same SSH connection.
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

func (c Connection) Supports(capability string) bool {
	switch capability {
	case "exec":
		return c.Protocol == "ssh"
	case "read", "write":
		return c.Protocol == "ssh" || c.Protocol == "sftp" || c.Protocol == "ftp" || c.Protocol == "ftps"
	}
	return false
}

// StatusSnapshot is a pure-value, immutable point-in-time summary of the MCP
// subsystem suitable for Desktop UI, mobile/Pad clients, and FFI boundaries.
type StatusSnapshot struct {
	Rev              uint64    `json:"rev"`
	Config           Config    `json:"config"`
	Running          bool      `json:"running"`
	Accepting        bool      `json:"accepting"`
	StartedAt        time.Time `json:"startedAt,omitempty"`
	LastError        string    `json:"lastError,omitempty"`
	ConnectionCount  int       `json:"connectionCount"`
	PendingApprovals int       `json:"pendingApprovals"`
	RunningOps       int       `json:"runningOps"`
	UnreadSessions   int       `json:"unreadSessions"`
	IdleSessions     int       `json:"idleSessions"`
	QueuedTasks      int       `json:"queuedTasks"`
	PausedTasks      int       `json:"pausedTasks"`
}

// GrantTemplate describes one merged display connection entry available for
// assigning key permissions, preserving underlying SSH/SFTP source grant IDs.
type GrantTemplate struct {
	ConnectionID   string           `json:"connectionId"`
	EndpointDigest string           `json:"endpointDigest"`
	Name           string           `json:"name"`
	Protocol       string           `json:"protocol"`
	Endpoint       string           `json:"endpoint"`
	SupportsFiles  bool             `json:"supportsFiles"`
	SupportsSSH    bool             `json:"supportsSsh"`
	Sources        []store.MCPGrant `json:"sources"`
}

// OperationPage holds a filtered page of audit operations along with summary
// counters and associated file-event and task rows.
type OperationPage struct {
	Operations       []store.MCPOperation  `json:"operations"`
	Filtered         int                   `json:"filtered"`
	Total            int                   `json:"total"`
	TodayCalls       int                   `json:"todayCalls"`
	TodayIntercepted int                   `json:"todayIntercepted"`
	Tasks            map[int]store.MCPTask `json:"tasks,omitempty"`
}

// OperationDetail holds full audit details for one operation, including its
// latest file summary, optional transfer task, and optional captured payload.
type OperationDetail struct {
	Operation  store.MCPOperation     `json:"operation"`
	Files      []store.MCPFileEvent   `json:"files,omitempty"`
	FileTotal  int                    `json:"fileTotal"`
	FileStates map[string]int         `json:"fileStates,omitempty"`
	Task       *store.MCPTask         `json:"task,omitempty"`
	Payload    *store.MCPAuditPayload `json:"payload,omitempty"`
}

// ActivityLine is one sanitized UTF-8 output line preserving SGR styling escape
// sequences while stripping unsafe control/OSC sequences.
type ActivityLine struct {
	Text   string `json:"text"`
	Stderr bool   `json:"stderr,omitempty"`
}

// ActivityResult records how an operation finished (or queued/progressed for
// background MCP transfers).
type ActivityResult struct {
	Status      string        `json:"status"`
	Detail      string        `json:"detail,omitempty"`
	CleanDetail string        `json:"cleanDetail,omitempty"`
	ExitCode    *int          `json:"exitCode,omitempty"`
	Elapsed     time.Duration `json:"elapsed"`
	At          time.Time     `json:"at"`
}

// ActivityOperationSnapshot is an immutable pure-value view of one MCP tool
// invocation inside a live AI session.
type ActivityOperationSnapshot struct {
	OperationID   string           `json:"operationId"`
	Tool          string           `json:"tool"`
	Command       string           `json:"command,omitempty"`
	Path          string           `json:"path,omitempty"`
	LocalPath     string           `json:"localPath,omitempty"`
	RequestText   string           `json:"requestText"`
	StartedAt     time.Time        `json:"startedAt"`
	Running       bool             `json:"running"`
	Queued        bool             `json:"queued,omitempty"`
	Lines         []ActivityLine   `json:"lines,omitempty"`
	PendingStdout string           `json:"pendingStdout,omitempty"`
	PendingStderr string           `json:"pendingStderr,omitempty"`
	OutputBytes   int              `json:"outputBytes"`
	DroppedLines  int              `json:"droppedLines,omitempty"`
	Results       []ActivityResult `json:"results,omitempty"`
}

// ActivitySessionSnapshot is an immutable pure-value view of one (key,
// display-connection) live AI session.
type ActivitySessionSnapshot struct {
	ID           string                      `json:"id"`
	Seq          uint64                      `json:"seq"`
	KeyID        string                      `json:"keyId"`
	KeyName      string                      `json:"keyName"`
	ConnectionID string                      `json:"connectionId"`
	Connection   Connection                  `json:"connection"`
	LastAt       time.Time                   `json:"lastAt"`
	Unread       bool                        `json:"unread"`
	RunningCount int                         `json:"runningCount"`
	Operations   []ActivityOperationSnapshot `json:"operations"`
}

// ActivityCounts is a lightweight, zero-allocation summary of live AI activity
// for navigation badges, titlebar indicators, and tab counters without copying
// session output lines.
type ActivityCounts struct {
	Rev      uint64 `json:"rev"`
	Sessions int    `json:"sessions"`
	Running  int    `json:"running"`
	Unread   int    `json:"unread"`
	Idle     int    `json:"idle"`
}

// ActivitySnapshot is an immutable, deep-copied snapshot of the bounded live
// AI activity feed, sorted latest-active session first.
type ActivitySnapshot struct {
	Rev              uint64                    `json:"rev"`
	TotalOutputBytes int                       `json:"totalOutputBytes"`
	RunningCount     int                       `json:"runningCount"`
	UnreadCount      int                       `json:"unreadCount"`
	IdleCount        int                       `json:"idleCount"`
	Sessions         []ActivitySessionSnapshot `json:"sessions"`
}

// PendingApproval is an immutable, pure-value snapshot DTO representing one
// queued operation, safe for UI rendering and FFI layers.
type PendingApproval struct {
	ApprovalDetails
	ID           string               `json:"id"`
	OperationID  string               `json:"operationId"`
	KeyID        string               `json:"keyId"`
	KeyName      string               `json:"keyName"`
	ConnectionID string               `json:"connectionId"`
	Connection   Connection           `json:"connection"`
	Command      string               `json:"command"`
	Uncertain    []shellcmd.Uncertain `json:"uncertain,omitempty"`
	RequestedAt  time.Time            `json:"requestedAt"`
	ExpiresAt    time.Time            `json:"expiresAt,omitempty"`
}

// PolicyProbe evaluates one action against saved grants and rules without
// opening a transport, queuing an approval or writing an operation.
type PolicyProbe struct {
	KeyID, ConnectionID, Side, Action, Value string
}

type PolicyPreview struct {
	Effect string
	Hits   []store.MCPHit
}
