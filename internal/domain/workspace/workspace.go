package workspace

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

const MaxPanes = 4

// Keep writing V2 until a pane needs a new representation.
const RemoteVersion = 3

// Layout is a split tree. A leaf owns one session and a branch owns two children.
type Layout[T any] struct {
	Session *T         `json:"session,omitempty"`
	First   *Layout[T] `json:"first,omitempty"`
	Second  *Layout[T] `json:"second,omitempty"`
	Stacked bool       `json:"stacked,omitempty"`
	Ratio   float32    `json:"ratio,omitempty"`
}

type Tab[T any] struct {
	Root      *Layout[T]
	Focused   *T
	Maximized bool
}

type Side uint8

const (
	Center Side = iota
	Left
	Right
	Top
	Bottom
)

func (n *Layout[T]) Insert(session *T, zone Side) {
	if n == nil || n.Session == nil || session == nil {
		return
	}
	old := &Layout[T]{Session: n.Session}
	added := &Layout[T]{Session: session}
	n.Session, n.Stacked, n.Ratio = nil, zone == Top || zone == Bottom, .5
	n.First, n.Second = old, added
	if zone == Left || zone == Top {
		n.First, n.Second = added, old
	}
}

func (n *Layout[T]) Count() int {
	if n == nil {
		return 0
	}
	if n.Session != nil {
		return 1
	}
	return n.First.Count() + n.Second.Count()
}

func (n *Layout[T]) FirstSession() *T {
	if n == nil {
		return nil
	}
	if n.Session != nil {
		return n.Session
	}
	if first := n.First.FirstSession(); first != nil {
		return first
	}
	return n.Second.FirstSession()
}

func (n *Layout[T]) Sessions() []*T {
	if n == nil {
		return nil
	}
	if n.Session != nil {
		return []*T{n.Session}
	}
	return append(n.First.Sessions(), n.Second.Sessions()...)
}

func (n *Layout[T]) Find(session *T) *Layout[T] {
	if n == nil {
		return nil
	}
	if n.Session != nil {
		if n.Session == session {
			return n
		}
		return nil
	}
	if found := n.First.Find(session); found != nil {
		return found
	}
	return n.Second.Find(session)
}

func (n *Layout[T]) Remove(session *T) *Layout[T] {
	if n == nil {
		return nil
	}
	if n.Session != nil {
		if n.Session == session {
			return nil
		}
		return n
	}
	n.First, n.Second = n.First.Remove(session), n.Second.Remove(session)
	if n.First == nil {
		return n.Second
	}
	if n.Second == nil {
		return n.First
	}
	return n
}

func NewTab[T any](pane *T) Tab[T] {
	return Tab[T]{Root: &Layout[T]{Session: pane}, Focused: pane}
}

type Section int

const (
	SSH Section = iota
	Files
	Settings
	MCP
	Gateways
)

func (s Section) HasCatalog() bool {
	return s == SSH || s == Files
}

type Snapshot struct {
	Version     int          `json:"version,omitempty"`
	Tabs        []SavedTab   `json:"tabs,omitempty"`
	FileTabs    []FileTab    `json:"fileTabs,omitempty"`
	Connections []Connection `json:"connections,omitempty"`
	Section     Section      `json:"section"`
	ActiveSSH   int          `json:"activeSSH"`
	ActiveFile  int          `json:"activeFile"`
}

type Connection struct {
	EndpointRef string           `json:"endpointRef,omitempty"`
	ID          int              `json:"id"`
	Endpoint    profile.Endpoint `json:"endpoint,omitzero"`
}

type SavedTab struct {
	Root      *Layout[Session] `json:"root"`
	Focused   int              `json:"focused"`
	Maximized bool             `json:"maximized,omitempty"`
}

type Session struct {
	Managed     *asset.Ref       `json:"managed,omitempty"`
	EndpointRef string           `json:"endpointRef,omitempty"`
	ProfileID   string           `json:"profileId,omitempty"`
	Endpoint    profile.Endpoint `json:"endpoint,omitzero"`
	Temporary   bool             `json:"temporary,omitempty"`
	Connection  int              `json:"connection,omitempty"`
}

type FileTab struct {
	ID         string  `json:"id,omitempty"`
	Session    Session `json:"session"`
	LocalPath  string  `json:"localPath"`
	RemotePath string  `json:"remotePath"`
}

func mapLayout[A, B any](n *Layout[A], pane func(*A) *B) *Layout[B] {
	if n == nil {
		return nil
	}
	if n.Session != nil {
		return &Layout[B]{Session: pane(n.Session)}
	}
	return &Layout[B]{First: mapLayout(n.First, pane), Second: mapLayout(n.Second, pane), Stacked: n.Stacked, Ratio: n.Ratio}
}

func SaveTab[T any](tab Tab[T], save func(*T) *Session) SavedTab {
	focused := slices.Index(tab.Root.Sessions(), tab.Focused)
	if focused < 0 {
		focused = 0
	}
	return SavedTab{Root: mapLayout(tab.Root, save), Focused: focused, Maximized: tab.Maximized && tab.Root.Count() > 1}
}

// RestoreTab expects a snapshot that passed Validate.
func RestoreTab[T any](saved SavedTab, open func(*Session) *T) Tab[T] {
	root := mapLayout(saved.Root, open)
	return Tab[T]{Root: root, Focused: root.Sessions()[saved.Focused], Maximized: saved.Maximized && root.Count() > 1}
}

func (saved *Snapshot) Validate(keyIDs map[string]bool) error {
	if saved == nil {
		return nil
	}
	if saved.Version != 2 && saved.Version != RemoteVersion {
		return errors.New("unsupported workspace version")
	}
	switch saved.Section {
	case SSH, Files, MCP, Gateways:
	default:
		return errors.New("invalid workspace section")
	}
	sshCount, fileCount := len(saved.Tabs), len(saved.FileTabs)
	if saved.ActiveSSH < 0 || saved.ActiveSSH >= max(1, sshCount) || saved.ActiveFile < 0 || saved.ActiveFile >= max(1, fileCount) {
		return errors.New("invalid active workspace tab")
	}
	validate := func(stored Session, files bool) error {
		if stored.Managed != nil {
			if files || saved.Version != RemoteVersion || stored.Temporary || stored.EndpointRef != "" || stored.ProfileID != "" || stored.Connection != 0 || stored.Endpoint != (profile.Endpoint{}) {
				return errors.New("managed session has local fields or incompatible workspace")
			}
			return stored.Managed.Validate()
		}
		h := stored.Endpoint
		if stored.Connection < 0 || strings.TrimSpace(h.Name) == "" || !profile.ValidHost(h.Host) ||
			strings.ContainsAny(h.Host+h.User, "\r\n\x00") ||
			h.Port < 1 || h.Port > 65535 || h.OS < 0 || h.OS >= profile.SystemCount {
			return errors.New("invalid saved workspace endpoint")
		}
		protocol := h.Protocol
		if protocol == "ssh" {
			protocol = ""
		}
		if files && protocol != "sftp" && protocol != "ftp" || !files && protocol != "" && !(saved.Version == RemoteVersion && profile.IsDesktop(protocol) && stored.Connection == 0) {
			return errors.New("workspace endpoint protocol does not match its view")
		}
		if stored.ProfileID != "" && stored.ProfileID != h.ID {
			return errors.New("workspace profile id differs from its endpoint")
		}
		if profile.IsDesktop(protocol) && !h.ValidDesktopUser() {
			return errors.New("invalid desktop user")
		}
		if err := h.Config.Validate(protocol, keyIDs); err != nil {
			return err
		}
		return nil
	}
	connections := map[int]bool{}
	connectionRoutes := map[int]*[]profile.GatewayHop{}
	for _, connection := range saved.Connections {
		if connection.ID <= 0 || connections[connection.ID] {
			return errors.New("invalid or duplicate workspace connection id")
		}
		connections[connection.ID] = true
		connectionRoutes[connection.ID] = connection.Endpoint.GatewayRoute
		files := connection.Endpoint.Protocol == "sftp"
		if connection.Endpoint.Protocol == "ftp" {
			return errors.New("FTP cannot use a shared SSH connection")
		}
		if profile.IsDesktop(connection.Endpoint.Protocol) {
			return errors.New("desktop cannot use a shared SSH connection")
		}
		if err := validate(Session{Endpoint: connection.Endpoint, Temporary: true}, files); err != nil {
			return err
		}
	}
	validateConnection := func(stored Session) error {
		if stored.Connection > 0 && !connections[stored.Connection] {
			return errors.New("workspace session references an unknown connection")
		}
		if stored.Connection > 0 {
			if stored.Endpoint.GatewayRoute != nil {
				if err := profile.ValidateRoute(*stored.Endpoint.GatewayRoute); err != nil {
					return err
				}
			}
			if !profile.SameRoute(stored.Endpoint.GatewayRoute, connectionRoutes[stored.Connection]) {
				return errors.New("workspace session gateway route differs from its connection")
			}
		}
		if stored.Endpoint.Protocol == "ftp" && stored.Connection != 0 {
			return errors.New("FTP workspace has an SSH connection reference")
		}
		return nil
	}
	for _, tab := range saved.Tabs {
		leaves, nodes := 0, 0
		var walk func(*Layout[Session]) error
		walk = func(node *Layout[Session]) error {
			nodes++
			if node == nil || nodes > 2*MaxPanes-1 {
				return errors.New("invalid workspace layout tree")
			}
			if node.Session != nil {
				if node.First != nil || node.Second != nil {
					return errors.New("workspace leaf contains child layouts")
				}
				leaves++
				if err := validateConnection(*node.Session); err != nil {
					return err
				}
				return validate(*node.Session, false)
			}
			if !(node.Ratio > 0 && node.Ratio < 1) {
				return errors.New("invalid workspace split ratio")
			}
			if err := walk(node.First); err != nil {
				return err
			}
			return walk(node.Second)
		}
		if err := walk(tab.Root); err != nil {
			return err
		}
		if leaves > MaxPanes || tab.Focused < 0 || tab.Focused >= leaves {
			return errors.New("invalid workspace focus or pane count")
		}
	}
	fileIDs := map[string]bool{}
	for _, file := range saved.FileTabs {
		if saved.Version >= 2 && file.ID == "" {
			return errors.New("missing file workspace identity")
		}
		if file.ID != "" {
			if strings.TrimSpace(file.ID) != file.ID || fileIDs[file.ID] {
				return errors.New("invalid or duplicate file workspace identity")
			}
			fileIDs[file.ID] = true
		}
		if err := validateConnection(file.Session); err != nil {
			return err
		}
		if err := validate(file.Session, true); err != nil {
			return fmt.Errorf("file workspace: %w", err)
		}
		if strings.ContainsAny(file.LocalPath+file.RemotePath, "\x00") {
			return errors.New("workspace path contains NUL")
		}
	}
	return nil
}

type Tabs[T any] struct {
	Items  []*T
	Active int
}

func (t *Tabs[T]) Current() *T {
	if t.Active < 0 || t.Active >= len(t.Items) {
		return nil
	}
	return t.Items[t.Active]
}

func (t *Tabs[T]) Remove(index int) {
	if index < 0 || index >= len(t.Items) {
		return
	}
	t.Items = slices.Delete(t.Items, index, index+1)
	switch {
	case len(t.Items) == 0:
		t.Active = 0
	case index < t.Active:
		t.Active--
	case t.Active >= len(t.Items):
		t.Active = len(t.Items) - 1
	}
}

func (t *Tabs[T]) Move(from, to int) {
	if from < 0 || from >= len(t.Items) || to < 0 || to >= len(t.Items) || from == to {
		return
	}
	active, item := t.Current(), t.Items[from]
	t.Items = slices.Delete(t.Items, from, from+1)
	t.Items = slices.Insert(t.Items, to, item)
	if idx := slices.Index(t.Items, active); idx >= 0 {
		t.Active = idx
	} else {
		t.Active = 0
	}
}

func (t *Tabs[T]) RestoreOrder(order []*T) {
	if len(t.Items) == 0 {
		t.Active = 0
		return
	}
	active := t.Current()
	live := make(map[*T]bool, len(t.Items))
	for _, item := range t.Items {
		live[item] = true
	}
	next := make([]*T, 0, len(t.Items))
	seen := make(map[*T]bool, len(t.Items))
	for _, item := range order {
		if live[item] && !seen[item] {
			next = append(next, item)
			seen[item] = true
		}
	}
	for _, item := range t.Items {
		if !seen[item] {
			next = append(next, item)
			seen[item] = true
		}
	}
	t.Items = next
	if idx := slices.Index(t.Items, active); idx >= 0 {
		t.Active = idx
	} else {
		t.Active = 0
	}
}
