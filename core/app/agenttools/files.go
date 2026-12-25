package agenttools

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
)

const (
	DefaultMaxTransferBytes int64 = 100 << 20 // 100 MiB
	DefaultTransferTimeout        = 5 * time.Minute
)

// FileEntry is the public, protocol-agnostic metadata returned for remote files.
type FileEntry struct {
	Name        string      `json:"name"`
	Size        int64       `json:"size"`
	Directory   bool        `json:"directory"`
	Symlink     bool        `json:"symlink"`
	Modified    time.Time   `json:"modified"`
	Permissions string      `json:"permissions,omitempty"`
	Owner       string      `json:"owner,omitempty"`
	Mode        fs.FileMode `json:"mode,omitempty"`
	ModeKnown   bool        `json:"mode_known,omitempty"`
}

func toFileEntry(e fileclient.Entry) FileEntry {
	return FileEntry{
		Name:        e.Name,
		Size:        e.Size,
		Directory:   e.Directory,
		Symlink:     e.Symlink,
		Modified:    e.Modified,
		Permissions: e.Permissions,
		Owner:       e.Owner,
		Mode:        e.Mode,
		ModeKnown:   e.ModeKnown,
	}
}

// CleanRemotePath validates and normalizes an absolute POSIX remote path
// without allowing backslashes, NUL bytes, or dot segments.
func CleanRemotePath(p string) (string, error) {
	if p == "" || len(p) > MaxPathBytes || strings.ContainsRune(p, 0) || strings.ContainsRune(p, '\\') {
		return "", fail("invalid_argument", errcode.New("messageTheCommandPathOrTextExceedsLimitsOrContainsInvalidCharacters"))
	}
	if !path.IsAbs(p) {
		return "", fail("invalid_argument", errcode.New("messageRemotePathMustBeAbsolute"))
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return "", fail("invalid_argument", errcode.New("messageTheCommandPathOrTextExceedsLimitsOrContainsInvalidCharacters"))
		}
	}
	return path.Clean(p), nil
}

// ListFilesInput configures one remote directory listing.
type ListFilesInput struct {
	ConnectionID string
	Path         string
	Offset       int
	Limit        int
}

// ListFilesOutput returns a bounded, sorted slice of remote directory entries.
type ListFilesOutput struct {
	Entries []FileEntry `json:"entries"`
	Total   int         `json:"total"`
	HasMore bool        `json:"has_more"`
}

// ListFiles lists a remote directory without traversing symlinks.
func (r *Runtime) ListFiles(ctx context.Context, scope Scope, gate Gate, in ListFilesInput) (out ListFilesOutput, retErr error) {
	cleanPath, err := CleanRemotePath(in.Path)
	if err != nil {
		return out, err
	}
	if in.Offset < 0 || in.Offset > 1000000 || in.Limit < 0 || in.Limit > MaxListLimit {
		return out, fail("invalid_argument", errcode.New("messageArgumentsExceedServerLimits"))
	}
	if in.Limit == 0 {
		in.Limit = DefaultListLimit
	}
	c, err := r.authorizeAndGate(ctx, scope, gate, in.ConnectionID, CapabilityRead, ActionRequest{
		Tool:       "files_list",
		Capability: CapabilityRead,
		RemotePath: cleanPath,
	})
	if err != nil {
		return out, err
	}
	client, err := r.OpenFiles(ctx, c)
	if err != nil {
		return out, err
	}
	defer func() { retErr = errors.Join(retErr, client.Close()) }()

	if err := ensureNoRemoteSymlinks(ctx, client, cleanPath, false); err != nil {
		return out, err
	}
	entry, err := client.Stat(ctx, cleanPath)
	if err != nil {
		return out, err
	}
	if entry.Symlink {
		return out, fail("path_unverifiable", errcode.New("messageFileToolsDoNotFollowSymbolicLinks"))
	}
	entries, err := client.ReadDir(ctx, cleanPath)
	if err != nil {
		return out, err
	}
	slices.SortFunc(entries, func(a, b fileclient.Entry) int { return strings.Compare(a.Name, b.Name) })
	from := min(in.Offset, len(entries))
	to := min(from+in.Limit, len(entries))
	page := make([]FileEntry, 0, to-from)
	for _, e := range entries[from:to] {
		page = append(page, toFileEntry(e))
	}
	return ListFilesOutput{
		Entries: page,
		Total:   len(entries),
		HasMore: to < len(entries),
	}, nil
}

// StatFileInput identifies one remote path to stat.
type StatFileInput struct {
	ConnectionID string
	Path         string
}

// StatFileOutput wraps the remote entry metadata.
type StatFileOutput struct {
	Entry FileEntry `json:"entry"`
}

// StatFile inspects remote entry metadata without following the leaf symlink.
func (r *Runtime) StatFile(ctx context.Context, scope Scope, gate Gate, in StatFileInput) (out StatFileOutput, retErr error) {
	cleanPath, err := CleanRemotePath(in.Path)
	if err != nil {
		return out, err
	}
	c, err := r.authorizeAndGate(ctx, scope, gate, in.ConnectionID, CapabilityRead, ActionRequest{
		Tool:       "files_stat",
		Capability: CapabilityRead,
		RemotePath: cleanPath,
	})
	if err != nil {
		return out, err
	}
	client, err := r.OpenFiles(ctx, c)
	if err != nil {
		return out, err
	}
	defer func() { retErr = errors.Join(retErr, client.Close()) }()

	if err := ensureNoRemoteSymlinks(ctx, client, cleanPath, true); err != nil {
		return out, err
	}
	entry, err := client.Stat(ctx, cleanPath)
	if err != nil {
		return out, err
	}
	return StatFileOutput{Entry: toFileEntry(entry)}, nil
}

// ReadFileInput selects a bounded UTF-8 byte range from a remote regular file.
type ReadFileInput struct {
	ConnectionID string
	Path         string
	Offset       int64
	Length       int
}

// ReadFileOutput returns the bounded UTF-8 text range.
type ReadFileOutput struct {
	Text      string `json:"text"`
	Offset    int64  `json:"offset"`
	Bytes     int    `json:"bytes"`
	Truncated bool   `json:"truncated"`
}

// ReadFile reads a bounded UTF-8 text window from a remote regular file.
func (r *Runtime) ReadFile(ctx context.Context, scope Scope, gate Gate, in ReadFileInput) (out ReadFileOutput, retErr error) {
	cleanPath, err := CleanRemotePath(in.Path)
	if err != nil {
		return out, err
	}
	if in.Offset < 0 || in.Length < 0 || in.Length > MaxText {
		return out, fail("invalid_argument", errcode.New("messageArgumentsExceedServerLimits"))
	}
	if in.Length == 0 {
		in.Length = DefaultReadLength
	}
	c, err := r.authorizeAndGate(ctx, scope, gate, in.ConnectionID, CapabilityRead, ActionRequest{
		Tool:       "files_read",
		Capability: CapabilityRead,
		RemotePath: cleanPath,
	})
	if err != nil {
		return out, err
	}
	client, err := r.OpenFiles(ctx, c)
	if err != nil {
		return out, err
	}
	defer func() { retErr = errors.Join(retErr, client.Close()) }()

	if err := ensureNoRemoteSymlinks(ctx, client, cleanPath, false); err != nil {
		return out, err
	}
	entry, err := client.Stat(ctx, cleanPath)
	if err != nil {
		return out, err
	}
	if entry.Symlink {
		return out, fail("path_unverifiable", errcode.New("messageFileToolsDoNotFollowSymbolicLinks"))
	}
	if entry.Directory || (entry.ModeKnown && !entry.Mode.IsRegular()) {
		return out, fail("invalid_argument", errcode.New("messageOnlyRegularTextFilesCanBeRead"))
	}
	reader, err := client.OpenRead(ctx, cleanPath, in.Offset)
	if err != nil {
		return out, err
	}
	readLimit := int64(in.Length) + utf8.UTFMax - 1
	data, readErr := io.ReadAll(io.LimitReader(reader, readLimit))
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return out, err
	}
	data, truncated, err := textWindow(data, in.Length)
	if err != nil {
		return out, err
	}
	// Re-verify authorization before delivering buffered content.
	current, err := r.Resolve(ctx, scope, c.ID, CapabilityRead)
	if err != nil {
		return out, err
	}
	if current.ID != c.ID || current.Identity != c.Identity {
		return out, fail("permission_denied", errcode.New("messageTheConnectionIsUnauthorizedPermissionsAreInsufficientOrTheEndpointIdentityHasChanged"))
	}
	more := in.Offset < entry.Size && int64(len(data)) < entry.Size-in.Offset
	return ReadFileOutput{
		Text:      string(data),
		Offset:    in.Offset,
		Bytes:     len(data),
		Truncated: truncated || more,
	}, nil
}

// WriteFileInput specifies an atomic remote UTF-8 text file write.
type WriteFileInput struct {
	ConnectionID string
	Path         string
	Text         string
	Mode         string // "create" or "replace"
}

// WriteFileOutput summarizes the write outcome.
type WriteFileOutput struct {
	RequestedBytes int    `json:"requested_bytes"`
	Bytes          int    `json:"bytes,omitempty"`
	CommitStatus   string `json:"commit_status"`
}

// WriteFile atomically creates or replaces a remote UTF-8 text file via a
// sibling temp file and rename, without traversing symlinks or touching
// Burrow's desktop transfer queue.
func (r *Runtime) WriteFile(ctx context.Context, scope Scope, gate Gate, in WriteFileInput) (out WriteFileOutput, retErr error) {
	out = WriteFileOutput{
		RequestedBytes: len(in.Text),
		CommitStatus:   "unknown",
	}
	cleanPath, err := CleanRemotePath(in.Path)
	if err != nil {
		return out, err
	}
	if in.Mode != "create" && in.Mode != "replace" {
		return out, fail("invalid_argument", errcode.New("messageWriteModeMustBeCreateOrReplace"))
	}
	if len(in.Text) > MaxText || !utf8.ValidString(in.Text) {
		return out, fail("invalid_argument", errcode.New("messageTheCommandPathOrTextExceedsLimitsOrContainsInvalidCharacters"))
	}
	base := path.Base(cleanPath)
	if cleanPath == "/" || base == "" || base == "." || base == ".." {
		return out, fail("invalid_argument", errcode.New("messageTheCommandPathOrTextExceedsLimitsOrContainsInvalidCharacters"))
	}

	c, err := r.authorizeAndGate(ctx, scope, gate, in.ConnectionID, CapabilityWrite, ActionRequest{
		Tool:       "files_write",
		Capability: CapabilityWrite,
		RemotePath: cleanPath,
		Mode:       in.Mode,
	})
	if err != nil {
		return out, err
	}
	client, err := r.OpenFiles(ctx, c)
	if err != nil {
		return out, err
	}
	defer func() { retErr = errors.Join(retErr, client.Close()) }()

	// Refuse symlink traversal along ancestor directories and leaf.
	if err := ensureNoRemoteSymlinks(ctx, client, cleanPath, false); err != nil {
		return out, err
	}
	existing, statErr := client.Stat(ctx, cleanPath)
	if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return out, statErr
	}
	if statErr == nil {
		if existing.Symlink {
			return out, fail("path_unverifiable", errcode.New("messageFileToolsDoNotFollowSymbolicLinks"))
		}
		if existing.Directory || (existing.ModeKnown && !existing.Mode.IsRegular()) {
			return out, fail("invalid_argument", fs.ErrInvalid)
		}
		if in.Mode == "create" {
			return out, fail("conflict", fs.ErrExist)
		}
	} else if in.Mode == "replace" {
		return out, fail("not_found", fs.ErrNotExist)
	}

	tmpPath := path.Join(path.Dir(cleanPath), ".burrow-agent-"+rand.Text()+".tmp")
	var writer io.WriteCloser
	if excl, ok := client.(fileclient.ExclusiveWriter); ok {
		writer, err = excl.OpenCreateExclusive(ctx, tmpPath)
	} else {
		writer, err = client.OpenWrite(ctx, tmpPath, 0, true)
	}
	if err != nil {
		return out, err
	}

	cleanupTmp := func() {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = client.Remove(cleanCtx, tmpPath, false)
	}

	_, writeErr := io.WriteString(writer, in.Text)
	if err := errors.Join(writeErr, writer.Close()); err != nil {
		cleanupTmp()
		return out, err
	}
	if statErr == nil && existing.ModeKnown {
		if setter, ok := client.(fileclient.PermissionSetter); ok {
			_ = setter.Chmod(ctx, tmpPath, existing.Mode.Perm())
		}
	}
	if err := client.Rename(ctx, tmpPath, cleanPath, fileclient.RenameOptions{NoReplace: in.Mode == "create"}); err != nil {
		cleanupTmp()
		return out, err
	}

	out.Bytes = len(in.Text)
	out.CommitStatus = "committed"
	return out, nil
}

// TransferFileInput configures one synchronous single-file upload or download.
// Callers must enforce local directory allowlists on LocalPath prior to calling.
type TransferFileInput struct {
	ConnectionID string
	RemotePath   string
	LocalPath    string
	Conflict     string // "error", "overwrite", "skip", or "rename"
	MaxBytes     int64
}

// TransferFileOutput reports the outcome of a synchronous file transfer.
type TransferFileOutput struct {
	LocalPath  string `json:"local_path"`
	RemotePath string `json:"remote_path"`
	Bytes      int64  `json:"bytes"`
	Skipped    bool   `json:"skipped,omitempty"`
}

func validateConflictPolicy(conflict string) error {
	switch conflict {
	case "error", "overwrite", "skip", "rename":
		return nil
	default:
		return fail("invalid_argument", errcode.New("messageSpecifyAnErrorOverwriteSkipOrRenameConflictPolicy"))
	}
}

func renameCandidate(name string, index int) string {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	return fmt.Sprintf("%s (%d)%s", stem, index, ext)
}

func copyBounded(ctx context.Context, dst io.Writer, src io.Reader, limit int64) (int64, error) {
	buf := make([]byte, 32*1024)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			written += int64(n)
			if limit > 0 && written > limit {
				return written, fail("invalid_argument", errcode.New("messageArgumentsExceedServerLimits"))
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return written, werr
			}
		}
		if errors.Is(rerr, io.EOF) {
			return written, nil
		}
		if rerr != nil {
			return written, rerr
		}
	}
}

// UploadFile synchronously uploads one regular local file to a remote directory
// or file target under conn.ScopeAgent with atomic temp-file rename commit.
func (r *Runtime) UploadFile(ctx context.Context, scope Scope, gate Gate, in TransferFileInput) (out TransferFileOutput, retErr error) {
	cleanRemote, err := CleanRemotePath(in.RemotePath)
	if err != nil {
		return out, err
	}
	if err := validateConflictPolicy(in.Conflict); err != nil {
		return out, err
	}
	if !filepath.IsAbs(in.LocalPath) {
		return out, fail("invalid_argument", errcode.New("messageLocalPathMustBeAbsolute"))
	}
	maxBytes := in.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxTransferBytes
	}

	info, err := os.Lstat(in.LocalPath)
	if err != nil {
		return out, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return out, fail("invalid_argument", errcode.New("messageOnlyRegularTextFilesCanBeRead"))
	}
	if info.Size() > maxBytes {
		return out, fail("invalid_argument", errcode.New("messageArgumentsExceedServerLimits"))
	}

	c, err := r.authorizeAndGate(ctx, scope, gate, in.ConnectionID, CapabilityWrite, ActionRequest{
		Tool:       "files_upload",
		Capability: CapabilityWrite,
		RemotePath: cleanRemote,
		LocalPath:  in.LocalPath,
		Mode:       in.Conflict,
	})
	if err != nil {
		return out, err
	}

	client, err := r.OpenFiles(ctx, c)
	if err != nil {
		return out, err
	}
	defer func() { retErr = errors.Join(retErr, client.Close()) }()

	if err := ensureNoRemoteSymlinks(ctx, client, cleanRemote, false); err != nil {
		return out, err
	}

	targetPath := cleanRemote
	existing, statErr := client.Stat(ctx, targetPath)
	if statErr == nil && existing.Directory {
		targetPath = path.Join(cleanRemote, filepath.Base(in.LocalPath))
		existing, statErr = client.Stat(ctx, targetPath)
	}
	if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return out, statErr
	}
	if statErr == nil {
		if existing.Symlink {
			return out, fail("path_unverifiable", errcode.New("messageFileToolsDoNotFollowSymbolicLinks"))
		}
		if existing.Directory {
			return out, fail("conflict", fs.ErrExist)
		}
		switch in.Conflict {
		case "error":
			return out, fail("conflict", fs.ErrExist)
		case "skip":
			return TransferFileOutput{LocalPath: in.LocalPath, RemotePath: targetPath, Skipped: true}, nil
		case "rename":
			dir, base := path.Dir(targetPath), path.Base(targetPath)
			found := false
			for i := 2; i <= 1000; i++ {
				cand := path.Join(dir, renameCandidate(base, i))
				if _, err := client.Stat(ctx, cand); errors.Is(err, fs.ErrNotExist) {
					targetPath = cand
					statErr = fs.ErrNotExist
					found = true
					break
				}
			}
			if !found {
				return out, fail("conflict", fs.ErrExist)
			}
		}
	}

	srcFile, err := os.Open(in.LocalPath)
	if err != nil {
		return out, err
	}
	defer srcFile.Close()

	tmpPath := path.Join(path.Dir(targetPath), ".burrow-agent-"+rand.Text()+".tmp")
	var dstWriter io.WriteCloser
	if excl, ok := client.(fileclient.ExclusiveWriter); ok {
		dstWriter, err = excl.OpenCreateExclusive(ctx, tmpPath)
	} else {
		dstWriter, err = client.OpenWrite(ctx, tmpPath, 0, true)
	}
	if err != nil {
		return out, err
	}
	cleanupTmp := func() {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = client.Remove(cleanCtx, tmpPath, false)
	}

	n, copyErr := copyBounded(ctx, dstWriter, srcFile, maxBytes)
	if err := errors.Join(copyErr, dstWriter.Close()); err != nil {
		cleanupTmp()
		return out, err
	}
	if err := client.Rename(ctx, tmpPath, targetPath, fileclient.RenameOptions{NoReplace: in.Conflict != "overwrite"}); err != nil {
		cleanupTmp()
		return out, err
	}
	return TransferFileOutput{LocalPath: in.LocalPath, RemotePath: targetPath, Bytes: n}, nil
}

// DownloadFile synchronously downloads one regular remote file into an
// authorized local directory or file target via atomic sibling temp rename.
func (r *Runtime) DownloadFile(ctx context.Context, scope Scope, gate Gate, in TransferFileInput) (out TransferFileOutput, retErr error) {
	cleanRemote, err := CleanRemotePath(in.RemotePath)
	if err != nil {
		return out, err
	}
	if err := validateConflictPolicy(in.Conflict); err != nil {
		return out, err
	}
	if !filepath.IsAbs(in.LocalPath) {
		return out, fail("invalid_argument", errcode.New("messageLocalPathMustBeAbsolute"))
	}
	maxBytes := in.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxTransferBytes
	}

	c, err := r.authorizeAndGate(ctx, scope, gate, in.ConnectionID, CapabilityRead, ActionRequest{
		Tool:       "files_download",
		Capability: CapabilityRead,
		RemotePath: cleanRemote,
		LocalPath:  in.LocalPath,
		Mode:       in.Conflict,
	})
	if err != nil {
		return out, err
	}

	client, err := r.OpenFiles(ctx, c)
	if err != nil {
		return out, err
	}
	defer func() { retErr = errors.Join(retErr, client.Close()) }()

	if err := ensureNoRemoteSymlinks(ctx, client, cleanRemote, false); err != nil {
		return out, err
	}
	entry, err := client.Stat(ctx, cleanRemote)
	if err != nil {
		return out, err
	}
	if entry.Symlink {
		return out, fail("path_unverifiable", errcode.New("messageFileToolsDoNotFollowSymbolicLinks"))
	}
	if entry.Directory || (entry.ModeKnown && !entry.Mode.IsRegular()) {
		return out, fail("invalid_argument", errcode.New("messageOnlyRegularTextFilesCanBeRead"))
	}
	if entry.Size > maxBytes {
		return out, fail("invalid_argument", errcode.New("messageArgumentsExceedServerLimits"))
	}

	targetPath := in.LocalPath
	if info, err := os.Lstat(targetPath); err == nil && info.IsDir() {
		targetPath = filepath.Join(targetPath, path.Base(cleanRemote))
	}
	if info, err := os.Lstat(targetPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return out, fail("path_unverifiable", errcode.New("messageLocalTransferPathsCannotTraverseSymbolicLinks"))
		}
		if info.IsDir() {
			return out, fail("conflict", fs.ErrExist)
		}
		switch in.Conflict {
		case "error":
			return out, fail("conflict", fs.ErrExist)
		case "skip":
			return TransferFileOutput{LocalPath: targetPath, RemotePath: cleanRemote, Skipped: true}, nil
		case "rename":
			dir, base := filepath.Dir(targetPath), filepath.Base(targetPath)
			found := false
			for i := 2; i <= 1000; i++ {
				cand := filepath.Join(dir, renameCandidate(base, i))
				if _, err := os.Lstat(cand); errors.Is(err, fs.ErrNotExist) {
					targetPath = cand
					found = true
					break
				}
			}
			if !found {
				return out, fail("conflict", fs.ErrExist)
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return out, err
	}

	reader, err := client.OpenRead(ctx, cleanRemote, 0)
	if err != nil {
		return out, err
	}
	defer reader.Close()

	tmpFile, err := os.CreateTemp(filepath.Dir(targetPath), ".burrow-agent-*.tmp")
	if err != nil {
		return out, err
	}
	tmpName := tmpFile.Name()
	cleanupTmp := func() { _ = os.Remove(tmpName) }

	n, copyErr := copyBounded(ctx, tmpFile, reader, maxBytes)
	if err := errors.Join(copyErr, tmpFile.Close()); err != nil {
		cleanupTmp()
		return out, err
	}
	if in.Conflict != "overwrite" {
		if _, err := os.Lstat(targetPath); err == nil {
			cleanupTmp()
			return out, fail("conflict", fs.ErrExist)
		}
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		cleanupTmp()
		return out, err
	}
	return TransferFileOutput{LocalPath: targetPath, RemotePath: cleanRemote, Bytes: n}, nil
}

func (r *Runtime) authorizeAndGate(ctx context.Context, scope Scope, gate Gate, connectionID string, cap Capability, req ActionRequest) (Connection, error) {
	c, err := r.Resolve(ctx, scope, connectionID, cap)
	if err != nil {
		return Connection{}, err
	}
	if gate == nil {
		return c, nil
	}
	req.Connection = c
	if err := gate.Approve(ctx, req); err != nil {
		return Connection{}, err
	}
	// Re-verify authorization and endpoint identity after waiting for approval.
	current, err := r.Resolve(ctx, scope, c.ID, cap)
	if err != nil {
		return Connection{}, err
	}
	if current.ID != c.ID || current.Identity != c.Identity {
		return Connection{}, fail("permission_denied", errcode.New("messageTheConnectionIsUnauthorizedPermissionsAreInsufficientOrTheEndpointIdentityHasChanged"))
	}
	return current, nil
}

// ensureNoRemoteSymlinks checks ancestor directories (and the leaf unless
// allowLeafSymlink is true) so file tools never traverse symbolic links.
func ensureNoRemoteSymlinks(ctx context.Context, client fileclient.Client, cleanPath string, allowLeafSymlink bool) error {
	if cleanPath == "/" {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(cleanPath, "/"), "/")
	cur := ""
	for i, part := range parts {
		cur += "/" + part
		isLeaf := i == len(parts)-1
		if isLeaf && allowLeafSymlink {
			continue
		}
		entry, err := client.Stat(ctx, cur)
		if errors.Is(err, fs.ErrNotExist) {
			if isLeaf {
				return nil
			}
			return err
		}
		if err != nil {
			return err
		}
		if entry.Symlink {
			return fail("path_unverifiable", errcode.New("messageFileToolsDoNotFollowSymbolicLinks"))
		}
	}
	return nil
}

func textWindow(data []byte, length int) ([]byte, bool, error) {
	truncated := len(data) > length
	if truncated {
		end := length
		for end > 0 && !utf8.RuneStart(data[end]) {
			end--
		}
		if end < length {
			r, size := utf8.DecodeRune(data[end:])
			if (r == utf8.RuneError && size == 1) || end+size <= length {
				return nil, false, fail("invalid_argument", errcode.New("messageTheRequestedRangeIsNotValidUtfText"))
			}
			if end == 0 {
				return nil, false, fail("invalid_argument", errcode.New("messageReadLengthTooSmallForUtf8"))
			}
		}
		data = data[:end]
	}
	if !utf8.Valid(data) {
		return nil, false, fail("invalid_argument", errcode.New("messageTheRequestedRangeIsNotValidUtfText"))
	}
	return data, truncated, nil
}
