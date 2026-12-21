package app

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/localfs"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

var ErrNotDirectory = fileclient.ErrNotDirectory

func IsFTP(protocol string) bool {
	return strings.EqualFold(protocol, "ftp") || strings.EqualFold(protocol, "ftps")
}

func FileEndpoint(ep profile.Endpoint) profile.Endpoint {
	ep = profile.CloneEndpoint(ep)
	switch strings.ToLower(ep.Protocol) {
	case "", "ssh":
		ep.Protocol = "sftp"
	case "ftps":
		ep.Protocol = "ftp"
		if ep.Files == nil {
			ep.Files = &profile.FileOptions{Encoding: "UTF-8"}
		}
		if ep.Files.FTPTLS == "" || ep.Files.FTPTLS == "none" {
			ep.Files.FTPTLS = "explicit"
		}
	}
	profile.InitializeEndpoint(&ep)
	return ep
}

func (a *App) FileHost(id string) (profile.Endpoint, string, bool) {
	rec, ok := a.Host(id)
	if !ok || !profile.SupportsFiles(rec.Endpoint.Protocol) {
		return profile.Endpoint{}, "", false
	}
	if rec.Scope() != ScopeFiles {
		return FileEndpoint(rec.Endpoint), "", true
	}
	return rec.Endpoint, rec.ID, true
}

type FileGroup struct {
	ID        string
	Endpoint  profile.Endpoint
	PlanError error
}

func (a *App) NewFileGroup(ep profile.Endpoint) *FileGroup {
	frozen, err := a.catalog.FreezeGatewayRoute(ep)
	return &FileGroup{ID: fmt.Sprintf("files:%d", a.nextFiles.Add(1)), Endpoint: frozen, PlanError: err}
}

// PrepareFiles captures the route for a browser and the transfers it creates.
// FTP uses a separate control connection per browser instead of an SSH group.
func (a *App) PrepareFiles(ep profile.Endpoint, group *FileGroup) (profile.Endpoint, *FileGroup, error) {
	if !profile.SupportsFiles(strings.ToLower(ep.Protocol)) {
		return profile.Endpoint{}, nil, errcode.New("messageInvalidTransferSessionProtocol")
	}
	ep = FileEndpoint(ep)
	if IsFTP(ep.Protocol) {
		frozen, err := a.catalog.FreezeGatewayRoute(ep)
		return frozen, nil, err
	}
	if group == nil {
		group = a.NewFileGroup(ep)
	}
	if group.PlanError == nil {
		ep.GatewayRoute = group.Endpoint.GatewayRoute
	}
	return ep, group, group.PlanError
}

func (a *App) ReconnectFiles(ctx context.Context, current profile.Endpoint, temporary bool, previous *FileGroup) (profile.Endpoint, string, *FileGroup, error) {
	ep, id, _ := a.LatestEndpoint(current, temporary)
	ep, group, err := a.PrepareFiles(ep, nil)
	if err == nil && group != nil && previous != nil && previous.PlanError == nil {
		spec := connEndpointSpec(previous.ID, ep, temporary, "")
		groupID, planErr := a.conn.ReconnectGroup(ctx, conn.ScopeTerminal, previous.ID, spec)
		switch {
		case planErr != nil:
			group.PlanError, err = planErr, planErr
		case groupID == previous.ID:
			group = previous
			ep.GatewayRoute = previous.Endpoint.GatewayRoute
		case groupID != "":
			group.ID = groupID
		}
	}
	return ep, id, group, err
}

// FileBrowser binds all paths and operations to one local or remote client.
type FileBrowser struct {
	client  fileclient.Client
	remote  bool
	initial string
}

func LocalFiles() *FileBrowser { return &FileBrowser{client: fileclient.NewLocal()} }

func (a *App) OpenFiles(ctx context.Context, session TransferSession, password string) (*FileBrowser, error) {
	if err := a.checkBusinessReady(); err != nil {
		return nil, err
	}
	ep, err := a.catalog.FreezeGatewayRoute(FileEndpoint(session.Endpoint))
	if err != nil {
		return nil, err
	}
	groupID := session.ConnectionID
	if groupID == "" && IsFTP(ep.Protocol) {
		groupID = session.RestoreID
	}
	spec := connEndpointSpec(groupID, ep, session.Temporary, password)
	spec.GatewayScope = session.GatewayScope
	client, err := a.conn.OpenFiles(ctx, conn.ScopeTerminal, spec)
	if err != nil {
		return nil, err
	}
	initial, err := client.InitialPath(ctx)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return &FileBrowser{client: client, remote: true, initial: initial}, nil
}

func (b *FileBrowser) InitialPath() string   { return b.initial }
func (b *FileBrowser) Close() error          { return b.client.Close() }
func (b *FileBrowser) Done() <-chan struct{} { return b.client.Done() }

type FileEntry = fileclient.Entry

type FileItem struct {
	Path string
	fileclient.Entry
}

// LocalDrivesPath is the virtual root location used on Windows to list
// available local drive letters (e.g. C:\, D:\) in the local file pane.
const LocalDrivesPath = "computer://"

func (b *FileBrowser) List(ctx context.Context, location string, followLink bool) (string, []FileItem, error) {
	if !b.remote && location == LocalDrivesPath {
		if hasLocalDrives() {
			drives, err := listLocalDrives(ctx)
			if err != nil {
				return LocalDrivesPath, nil, err
			}
			return LocalDrivesPath, drives, nil
		}
		location = string(filepath.Separator)
	}
	var err error
	if b.remote {
		location = remoteFileLocation(b.initial, location)
	} else {
		location, err = localFileLocation(location)
	}
	if err != nil {
		return "", nil, err
	}
	if followLink {
		resolver, ok := b.client.(fileclient.DirectoryResolver)
		if !ok {
			return "", nil, errcode.New("messageThisFileConnectionCannotResolveDirectoryLinks")
		}
		location, err = resolver.ResolveDirectory(ctx, location)
		if err != nil {
			return "", nil, err
		}
	}
	entries, err := b.client.ReadDir(ctx, location)
	if err != nil {
		return location, nil, err
	}
	files := make([]FileItem, len(entries))
	for i, entry := range entries {
		files[i] = FileItem{Path: transfer.Join(b.remote, location, entry.Name), Entry: entry}
	}
	return location, files, nil
}

func validFileEntry(remote bool, name string) bool {
	if !remote {
		return localfs.ValidName(name)
	}
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

func CheckFileName(remote bool, name string) error {
	if strings.TrimSpace(name) == "" || !validFileEntry(remote, name) {
		return errcode.New("messageEnterAValidNameWithoutAndDoNotUseOr")
	}
	return nil
}

type FileAction struct {
	Kind, Directory, Name string
	Selected              []FileItem
}

func (b *FileBrowser) Apply(ctx context.Context, action FileAction) (string, error) {
	if action.Kind != "delete" {
		if err := CheckFileName(b.remote, action.Name); err != nil {
			return "", err
		}
	}
	// A stale selection must never rename or remove an item in a different directory.
	if action.Kind == "rename" || action.Kind == "delete" {
		for _, item := range action.Selected {
			if !validFileEntry(b.remote, item.Name) || item.Path != transfer.Join(b.remote, action.Directory, item.Name) {
				return "", errcode.New("messageTheSelectedItemNoLongerExistsRefreshTheDirectory")
			}
		}
	}
	reveal := transfer.Join(b.remote, action.Directory, action.Name)
	switch action.Kind {
	case "mkdir":
		return reveal, b.client.Mkdir(ctx, reveal)
	case "rename":
		if len(action.Selected) != 1 {
			return "", errcode.New("messageTheSelectedItemNoLongerExistsRefreshTheDirectory")
		}
		if action.Selected[0].Path == reveal {
			return reveal, nil
		}
		return reveal, b.client.Rename(ctx, action.Selected[0].Path, reveal, fileclient.RenameOptions{NoReplace: true})
	case "delete":
		if len(action.Selected) == 0 {
			return "", errcode.New("messageNoItemsSelectedForDeletion")
		}
		for index, entry := range action.Selected {
			if err := removeFileTree(ctx, b.client, entry.Path, 0); err != nil {
				return "", errcode.Errorf("messageDeletedItems", index, len(action.Selected), entry.Name, err)
			}
		}
		return "", nil
	default:
		return "", errcode.Errorf("messageUnsupportedFileOperation", action.Kind)
	}
}

// Lstat is repeated at every level: links are unlinked, never traversed.
// A malicious server cannot turn a recursive deletion into a parent traversal.
func removeFileTree(ctx context.Context, client fileclient.Client, location string, depth int) error {
	if remover, ok := client.(fileclient.TreeRemover); ok {
		return remover.RemoveTree(ctx, location)
	}
	if depth > 256 {
		return errcode.New("messageDirectoryNestingIsTooDeepDeletionStopped")
	}
	entry, err := client.Stat(ctx, location)
	if err != nil {
		return err
	}
	if entry.Directory && !entry.Symlink {
		entries, err := client.ReadDir(ctx, location)
		if err != nil {
			return err
		}
		for _, child := range entries {
			if !validFileEntry(true, child.Name) {
				return errcode.New("messageTheServerReturnedAnInvalidDirectoryEntry")
			}
			if err := removeFileTree(ctx, client, path.Join(location, child.Name), depth+1); err != nil {
				return err
			}
		}
	}
	return client.Remove(ctx, location, entry.Directory && !entry.Symlink)
}

func remoteFileLocation(initial, location string) string {
	if location == "" || location == "~" {
		return path.Clean(initial)
	}
	if strings.HasPrefix(location, "~/") {
		return path.Join(initial, location[2:])
	}
	if !path.IsAbs(location) {
		return path.Join(initial, location)
	}
	return path.Clean(location)
}

func localFileLocation(location string) (string, error) {
	if location == "~" || strings.HasPrefix(location, "~/") || strings.HasPrefix(location, "~"+string(filepath.Separator)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		rest := strings.TrimPrefix(location, "~")
		rest = strings.TrimPrefix(rest, "/")
		rest = strings.TrimPrefix(rest, string(filepath.Separator))
		location = filepath.Join(home, rest)
	}
	if location == "" {
		return "", errcode.New("messageDirectoryCannotBeEmpty")
	}
	return filepath.Abs(location)
}

func InspectLocalFiles(ctx context.Context, paths []string) ([]FileItem, error) {
	items := make([]FileItem, 0, len(paths))
	for _, source := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := os.Lstat(source)
		if err != nil {
			return nil, err
		}
		items = append(items, FileItem{Path: source, Entry: fileclient.Entry{
			Name: filepath.Base(source), Size: info.Size(), Directory: info.IsDir(),
			Symlink: info.Mode()&os.ModeSymlink != 0, Modified: info.ModTime(), Permissions: info.Mode().Perm().String(),
		}})
	}
	return items, nil
}

func drivesFromBitmask(mask uint32) []FileItem {
	drives := make([]FileItem, 0, 4)
	for i := range 26 {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := fmt.Sprintf("%c:\\", 'A'+i)
		drives = append(drives, FileItem{
			Path:  root,
			Entry: fileclient.Entry{Name: root, Directory: true},
		})
	}
	return drives
}

func LocalTransferLocation(task TransferTask) (string, error) {
	location, err := localFileLocation(transfer.Join(false, task.TargetPath, task.Entry.Name))
	if err != nil {
		return "", err
	}
	_, err = os.Lstat(location)
	return location, err
}
