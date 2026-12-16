package fileclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/unicode/norm"
)

// ErrStageAbsent is returned only for a confirmed missing leaf in a verified parent.
var ErrStageAbsent = errors.New("verified staging object does not exist")

// ErrPendingStageFile identifies the verified empty slot from an interrupted exclusive create.
var ErrPendingStageFile = errors.New("verified empty pending SFTP staging file")

var ErrNotDirectory = errors.New("not a directory")

// ErrResumeUnsupported indicates the remote server rejected resuming at a non-zero offset.
var ErrResumeUnsupported = errors.New("server does not support transfer resume")

type Entry struct {
	Name        string
	Size        int64
	Directory   bool
	Symlink     bool
	Modified    time.Time
	Permissions string
	Owner       string
	Mode        fs.FileMode
	ModeKnown   bool
	// ListStatKnown marks a listed regular file with a known size and mtime.
	ListStatKnown bool `json:"-"`
}

// These optional capabilities keep transport clients and existing adapters
// usable without making mutation or symlink traversal part of ordinary Stat.
type PermissionSetter interface {
	Chmod(context.Context, string, fs.FileMode) error
}

// PermissionPreserver copies and verifies native access rules when Unix mode
// bits cannot describe them. The source is the existing target, the destination
// is the completed staging file, and both must be ordinary files.
type PermissionPreserver interface {
	PreservePermissions(ctx context.Context, source, destination string) error
}

// PrivateStageWriter restricts a staging file to 0600 before returning a writer.
// Creation is exclusive inside a verified private directory; an existing file may be a legacy part.
// created reports confirmed creation even when a later permission check fails,
// so callers can track their own file without claiming an EXCL conflict's file.
type PrivateStageWriter interface {
	OpenPrivateWrite(ctx context.Context, name string, offset int64, truncate, create bool) (stream io.WriteCloser, created bool, err error)
}

// ExclusiveWriter creates a brand-new regular file atomically (O_CREAT|O_EXCL),
// failing with fs.ErrExist if any entry already exists at name without following symlinks.
type ExclusiveWriter interface {
	OpenCreateExclusive(ctx context.Context, name string) (io.WriteCloser, error)
}

// PrivateDirectoryMaker creates a new empty directory and verifies 0700 before
// callers may write into it. created remains true after a permission failure,
// allowing cleanup of this call's directory without taking over existing paths.
type PrivateDirectoryMaker interface {
	MkdirPrivate(ctx context.Context, name string) (created bool, err error)
}

// StageDirectoryUse determines which children a journaled directory may contain.
type StageDirectoryUse uint8

const (
	StageEmpty StageDirectoryUse = iota
	StageWithContent
	StageCreatePending
	StageCancelPending
	StageRemoveEmpty
)

// PrivateStageDirectory verifies the trust boundary before resuming or cleaning a staged upload.
// A pending exclusive create can reclaim the empty reserved slot, never other contents.
type PrivateStageDirectory interface {
	PrivateDirectoryMaker
	CheckPrivateDirectory(ctx context.Context, name string, use StageDirectoryUse) error
	// finalMode is the previously verified mode of a fully staged legacy overwrite.
	CheckLegacyStage(ctx context.Context, name string, finalMode fs.FileMode) error
	PreserveStageGroup(ctx context.Context, stage, destination string) error
}

type DirectoryResolver interface {
	ResolveDirectory(context.Context, string) (string, error)
}

// CanonicalDirectoryResolver resolves filesystem aliases, rather than merely
// returning a server's logical working directory (for example FTP PWD).
type CanonicalDirectoryResolver interface {
	ResolveCanonicalDirectory(context.Context, string) (string, error)
}

type TreeRemover interface {
	RemoveTree(context.Context, string) error
}

// FileIdentity reports whether two paths name the same existing filesystem object.
type FileIdentity interface {
	SameFile(context.Context, string, string) (bool, error)
}

type FilesystemStats struct {
	Total, Free, Reserved uint64
}

// FilesystemStatter is optional; it does not run remote utility programs.
type FilesystemStatter interface {
	StatFilesystem(context.Context, string) (FilesystemStats, error)
}

type RenameOptions struct {
	NoReplace bool
}

type Client interface {
	InitialPath(context.Context) (string, error)
	ReadDir(context.Context, string) ([]Entry, error)
	// Stat describes the entry itself, without following a symbolic link.
	Stat(context.Context, string) (Entry, error)
	OpenRead(context.Context, string, int64) (io.ReadCloser, error)
	OpenWrite(context.Context, string, int64, bool) (io.WriteCloser, error)
	Mkdir(context.Context, string) error
	// NoReplace is atomic for Local and standard SFTP. FTP has no conditional
	// rename command; its adapter checks the target before RNFR/RNTO instead.
	Rename(context.Context, string, string, ...RenameOptions) error
	Remove(context.Context, string, bool) error
	Done() <-chan struct{}
	Close() error
}

// A server's directory entry is one path component, never a path supplied by
// that server. This also keeps recursive downloads inside their chosen target.
func validEntryName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

func validRemotePath(name string) error {
	if name == "" || strings.ContainsRune(name, '\x00') {
		return fs.ErrInvalid
	}
	return nil
}

func sameRenameSpelling(first, second string) bool {
	return strings.EqualFold(norm.NFC.String(first), norm.NFC.String(second))
}

// filenameCodec transforms path names only; file contents remain byte streams.
type filenameCodec struct {
	name     string
	encoding encoding.Encoding
}

func newFilenameCodec(name string) (filenameCodec, error) {
	codec := filenameCodec{name: name}
	switch name {
	case "", "UTF-8":
		codec.name = "UTF-8"
	case "GBK":
		codec.encoding = simplifiedchinese.GBK
	case "GB18030":
		codec.encoding = simplifiedchinese.GB18030
	case "Big5":
		codec.encoding = traditionalchinese.Big5
	case "Shift_JIS":
		codec.encoding = japanese.ShiftJIS
	case "EUC-KR":
		codec.encoding = korean.EUCKR
	case "ISO-8859-1":
		codec.encoding = charmap.ISO8859_1
	default:
		return filenameCodec{}, fmt.Errorf("unsupported filename encoding %q", name)
	}
	return codec, nil
}

func (c filenameCodec) encode(name string) (string, error) {
	if !utf8.ValidString(name) {
		return "", fmt.Errorf("filename is not valid UTF-8")
	}
	if c.encoding == nil {
		return name, nil
	}
	encoded, err := c.encoding.NewEncoder().String(name)
	if err != nil {
		return "", fmt.Errorf("encode filename as %s: %w", c.name, err)
	}
	// Enforce round-trip bijectivity symmetrically with decode: x/text encoders
	// can map distinct runes (e.g. GB18030 PUA U+E6B6 -> 8339c635 -> U+F6CA)
	// onto another rune's canonical wire bytes.
	decoded, err := c.encoding.NewDecoder().String(encoded)
	if err != nil || decoded != name {
		return "", fmt.Errorf("filename is not a canonical %s name", c.name)
	}
	return encoded, nil
}

func (c filenameCodec) decode(name string) (string, error) {
	if c.encoding == nil {
		if !utf8.ValidString(name) {
			return "", fmt.Errorf("filename is not valid UTF-8")
		}
		return name, nil
	}
	decoded, err := c.encoding.NewDecoder().String(name)
	if err != nil {
		return "", fmt.Errorf("decode %s filename: %w", c.name, err)
	}
	// Enforce round-trip bijectivity: x/text decoders silently emit U+FFFD on
	// invalid bytes and map multiple legacy byte sequences to the same rune,
	// which would cause subsequent operations to target the wrong remote file.
	encoded, err := c.encoding.NewEncoder().String(decoded)
	if err != nil || encoded != name {
		return "", fmt.Errorf("filename is not a canonical %s name", c.name)
	}
	return decoded, nil
}
