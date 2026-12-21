package fileclient

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"golang.org/x/crypto/cryptobyte"
	"golang.org/x/crypto/ssh"
)

var ErrSFTPInitPending = errors.New("an SFTP channel is still being initialized")

// A canceled protocol initializer can still be waiting for an SSH channel write.
// Keep one initializer per owner until its worker actually exits; this map does
// not retain a transport lease and does not cache clients or connections.
var sftpInitializers = struct {
	sync.Mutex
	owners map[*sshclient.Connection]chan struct{}
}{owners: make(map[*sshclient.Connection]chan struct{})}

// WaitSFTPReady waits for the current protocol initializer to actually leave
// its worker, including a canceled initializer still blocked in an SSH write.
func WaitSFTPReady(ctx context.Context, owner *sshclient.Connection) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-owner.Done():
			return sshclient.ErrClosed
		default:
		}
		sftpInitializers.Lock()
		done := sftpInitializers.owners[owner]
		sftpInitializers.Unlock()
		if done == nil {
			return nil
		}
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		case <-owner.Done():
			return sshclient.ErrClosed
		}
	}
}

type sftpClient struct {
	client        *sftp.Client
	ownership     *sftpOwnership
	openOwnership func() (*sftpOwnership, error)
	stream        io.ReadWriteCloser
	cancel        context.CancelFunc
	home          string
	done          chan struct{}
	once          sync.Once
	closeErr      error
	readGate      chan struct{}
	codec         filenameCodec
}

type SFTPOptions struct {
	Encoding string
}

// NewSFTP opens a file subsystem on an existing authenticated SSH connection.
// It owns only its subsystem; closing it cannot close a sibling Shell.
func NewSFTP(ctx context.Context, owner *sshclient.Connection, options ...SFTPOptions) (Client, error) {
	return newSFTP(ctx, owner, func(channelCtx context.Context) (io.ReadWriteCloser, error) {
		stream, err := owner.OpenSubsystem(channelCtx, "sftp")
		if err != nil {
			return nil, err
		}
		return stream, nil
	}, options...)
}

// NewMonitorSFTP opens the short-lived subsystem used for root-disk sampling.
func NewMonitorSFTP(ctx context.Context, owner *sshclient.Connection, onYield func()) (Client, error) {
	// The connection already admits one monitor channel. Taking the normal
	// initializer reservation here would make a user wait before it can yield.
	return initSFTP(ctx, owner, false, func(channelCtx context.Context) (io.ReadWriteCloser, error) {
		return owner.OpenMonitorSFTP(channelCtx, onYield)
	})
}

func newSFTP(ctx context.Context, owner *sshclient.Connection, open func(context.Context) (io.ReadWriteCloser, error), options ...SFTPOptions) (Client, error) {
	return initSFTP(ctx, owner, true, open, options...)
}

func initSFTP(ctx context.Context, owner *sshclient.Connection, reserve bool, open func(context.Context) (io.ReadWriteCloser, error), options ...SFTPOptions) (Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var encoding string
	if len(options) > 0 {
		encoding = options[0].Encoding
	}
	codec, err := newFilenameCodec(encoding)
	if err != nil {
		return nil, err
	}
	releaseInitializer := func() {}
	if reserve {
		sftpInitializers.Lock()
		if _, pending := sftpInitializers.owners[owner]; pending {
			sftpInitializers.Unlock()
			return nil, ErrSFTPInitPending
		}
		initializerDone := make(chan struct{})
		sftpInitializers.owners[owner] = initializerDone
		sftpInitializers.Unlock()
		releaseInitializer = sync.OnceFunc(func() {
			sftpInitializers.Lock()
			delete(sftpInitializers.owners, owner)
			close(initializerDone)
			sftpInitializers.Unlock()
		})
	}

	channelCtx, cancelChannel := context.WithCancel(ctx)
	setupCtx, cancelSetup := context.WithTimeout(ctx, 20*time.Second)
	defer cancelSetup()
	stopSetup := context.AfterFunc(setupCtx, cancelChannel)
	defer stopSetup()
	type result struct {
		client *sftp.Client
		stream io.ReadWriteCloser
		home   string
		err    error
	}
	ready := make(chan result)
	go func() {
		defer releaseInitializer()
		stream, err := open(channelCtx)
		var client *sftp.Client
		var home string
		if err == nil {
			client, err = sftp.NewClientPipe(stream, stream)
		}
		if err == nil {
			home, err = client.Getwd()
			if err == nil {
				home, err = codec.decode(home)
			}
			if err == nil && home == "" {
				err = errors.New("SFTP server returned an empty initial directory")
			}
		}
		opened := result{client: client, stream: stream, home: home, err: err}
		select {
		case ready <- opened:
		case <-setupCtx.Done():
			if stream != nil {
				stream.Close()
			}
			cancelChannel()
		}
	}()

	select {
	case opened := <-ready:
		releaseInitializer()
		if err := setupCtx.Err(); err != nil {
			cancelChannel()
			if opened.stream != nil {
				opened.stream.Close()
			}
			return nil, err
		}
		if opened.err != nil {
			cancelChannel()
			if opened.stream != nil {
				opened.stream.Close()
			}
			return nil, fmt.Errorf("initialize SFTP: %w", opened.err)
		}
		// Stop the setup deadline before returning a long-lived subsystem.
		if !stopSetup() {
			cancelChannel()
			opened.stream.Close()
			return nil, setupCtx.Err()
		}
		client := &sftpClient{client: opened.client, stream: opened.stream,
			cancel: cancelChannel, home: opened.home, done: make(chan struct{}), readGate: make(chan struct{}, 1), codec: codec}
		client.openOwnership = func() (*sftpOwnership, error) {
			var stream io.ReadWriteCloser
			for {
				if err := owner.WaitChannelReady(channelCtx); err != nil {
					return nil, err
				}
				var err error
				stream, err = open(channelCtx)
				if errors.Is(err, sshclient.ErrChannelPending) {
					continue
				}
				if err != nil {
					return nil, err
				}
				break
			}
			proof := &sftpOwnership{stream: stream, login: owner.User()}
			if err := proof.initialize(); err != nil {
				return nil, errors.Join(err, stream.Close())
			}
			return proof, nil
		}
		go func() {
			select {
			case <-ctx.Done():
				client.Close()
			case <-client.done:
			}
		}()
		go func() { opened.client.Wait(); client.Close() }()
		return client, nil
	case <-setupCtx.Done():
		cancelChannel()
		return nil, setupCtx.Err()
	}
}

func (c *sftpClient) InitialPath(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	select {
	case <-c.done:
		return "", io.ErrClosedPipe
	default:
		return c.home, nil
	}
}

// Metadata operations are serialized and bounded. Cancellation closes only this
// file subsystem, leaving the owner's other Shell and SFTP channels intact.
func sftpOperation[T any](c *sftpClient, ctx context.Context, operation func() (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	select {
	case c.readGate <- struct{}{}:
		defer func() { <-c.readGate }()
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-c.done:
		return zero, fs.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	select {
	case <-c.done:
		return zero, fs.ErrClosed
	default:
	}
	operationCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	type result struct {
		value T
		err   error
	}
	ready := make(chan result)
	go func() {
		value, err := operation()
		select {
		case ready <- result{value, err}:
		case <-operationCtx.Done():
		case <-c.done:
		}
	}()
	select {
	case completed := <-ready:
		if err := operationCtx.Err(); err != nil {
			c.Close()
			return zero, err
		}
		return completed.value, completed.err
	case <-operationCtx.Done():
		c.Close()
		return zero, operationCtx.Err()
	case <-c.done:
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		return zero, fs.ErrClosed
	}
}

func (c *sftpClient) wirePath(name string) (string, error) {
	if err := validRemotePath(name); err != nil {
		return "", err
	}
	return c.codec.encode(name)
}

func (c *sftpClient) entry(info os.FileInfo, fromListing bool) (Entry, error) {
	if info.Size() < 0 {
		return Entry{}, fmt.Errorf("SFTP entry size exceeds the supported range: %w", fs.ErrInvalid)
	}
	name, err := c.codec.decode(info.Name())
	if err != nil {
		return Entry{}, err
	}
	entry := Entry{Name: name, Size: info.Size(), Directory: info.IsDir(),
		Symlink: info.Mode()&os.ModeSymlink != 0, Modified: info.ModTime(), Permissions: info.Mode().String()}
	if stat, ok := info.Sys().(*sftp.FileStat); ok {
		entry.Owner = strconv.FormatUint(uint64(stat.UID), 10) + ":" + strconv.FormatUint(uint64(stat.GID), 10)
		entry.Mode, entry.ModeKnown = info.Mode(), stat.Mode != 0
		// FileStat omits the wire's attribute-presence flags, so zero sizes
		// and epoch timestamps still need an Lstat before planning.
		entry.ListStatKnown = fromListing && stat.Mode&0o170000 == 0o100000 && stat.Size != 0 && stat.Mtime != 0
	}
	return entry, nil
}

func (c *sftpClient) ReadDir(ctx context.Context, directory string) ([]Entry, error) {
	wire, err := c.wirePath(directory)
	if err != nil {
		return nil, err
	}
	infos, err := sftpOperation(c, ctx, func() ([]os.FileInfo, error) { return c.client.ReadDir(wire) })
	if err != nil {
		return nil, fmt.Errorf("read SFTP directory: %w", err)
	}
	entries := make([]Entry, 0, len(infos))
	for _, info := range infos {
		entry, err := c.entry(info, true)
		if err != nil {
			return nil, err
		}
		if !validEntryName(entry.Name) {
			return nil, errors.New("SFTP server returned an invalid entry name")
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (c *sftpClient) Stat(ctx context.Context, name string) (Entry, error) {
	wire, err := c.wirePath(name)
	if err != nil {
		return Entry{}, err
	}
	info, err := sftpOperation(c, ctx, func() (os.FileInfo, error) { return c.client.Lstat(wire) })
	if err != nil {
		return Entry{}, fmt.Errorf("stat SFTP entry: %w", err)
	}
	return c.entry(info, false)
}

func (c *sftpClient) StatFilesystem(ctx context.Context, name string) (FilesystemStats, error) {
	wire, err := c.wirePath(name)
	if err != nil {
		return FilesystemStats{}, err
	}
	return sftpOperation(c, ctx, func() (FilesystemStats, error) {
		if _, supported := c.client.HasExtension("statvfs" + "@" + "openssh.com"); !supported {
			return FilesystemStats{}, errors.ErrUnsupported
		}
		stat, err := c.client.StatVFS(wire)
		if err != nil {
			return FilesystemStats{}, err
		}
		if stat.Frsize == 0 || stat.Blocks == 0 || stat.Bfree > stat.Blocks || stat.Bavail > stat.Bfree ||
			stat.Blocks > ^uint64(0)/stat.Frsize {
			return FilesystemStats{}, errors.New("SFTP server returned invalid filesystem statistics")
		}
		return FilesystemStats{
			Total: stat.Blocks * stat.Frsize, Free: stat.Bfree * stat.Frsize,
			Reserved: (stat.Bfree - stat.Bavail) * stat.Frsize,
		}, nil
	})
}

func (c *sftpClient) OpenRead(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	stream, err := c.open(ctx, name, offset, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

func (c *sftpClient) OpenWrite(ctx context.Context, name string, offset int64, truncate bool) (io.WriteCloser, error) {
	stream, err := c.openWrite(ctx, name, offset, truncate, false)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

func (c *sftpClient) OpenCreateExclusive(ctx context.Context, name string) (io.WriteCloser, error) {
	stream, err := c.openWrite(ctx, name, 0, false, true)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

func (c *sftpClient) openWrite(ctx context.Context, name string, offset int64, truncate, exclusive bool) (*sftpFileStream, error) {
	if offset < 0 {
		return nil, fs.ErrInvalid
	}
	wire, err := c.wirePath(name)
	if err != nil {
		return nil, err
	}
	file, err := sftpOperation(c, ctx, func() (*sftp.File, error) {
		var existing os.FileInfo
		flags := os.O_WRONLY
		if exclusive {
			flags |= os.O_CREATE | os.O_EXCL
		} else {
			info, statErr := c.client.Lstat(wire)
			if statErr == nil {
				if !sftpRegularFile(info) {
					return nil, fs.ErrInvalid
				}
				existing = info
			} else if errors.Is(statErr, fs.ErrNotExist) {
				flags |= os.O_CREATE | os.O_EXCL
			} else {
				return nil, statErr
			}
		}
		file, err := c.client.OpenFile(wire, flags)
		if err != nil {
			if flags&os.O_EXCL != 0 {
				if _, statErr := c.client.Lstat(wire); statErr == nil {
					return nil, errors.Join(fs.ErrExist, err)
				}
			}
			return nil, err
		}
		opened, err := file.Stat()
		if err != nil {
			closeErr := file.Close()
			if flags&os.O_EXCL != 0 {
				if removeErr := c.client.Remove(wire); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
					closeErr = errors.Join(closeErr, removeErr)
				}
			}
			return nil, errors.Join(err, closeErr)
		}
		if !sftpRegularFile(opened) {
			return nil, errors.Join(fs.ErrInvalid, file.Close())
		}
		if existing != nil {
			// Verify the opened handle still matches the pre-open regular file and
			// the path was not swapped to a symlink before truncating or writing.
			after, err := c.client.Lstat(wire)
			if err != nil {
				return nil, errors.Join(err, file.Close())
			}
			if !sftpRegularFile(after) || !sameSFTPFileInfo(existing, opened) || !sameSFTPFileInfo(existing, after) {
				return nil, errors.Join(fs.ErrInvalid, file.Close())
			}
			if truncate {
				if err := file.Truncate(0); err != nil {
					return nil, errors.Join(err, file.Close())
				}
			}
		}
		if offset != 0 {
			if _, err := file.Seek(offset, io.SeekStart); err != nil {
				return nil, errors.Join(err, file.Close())
			}
		}
		return file, nil
	})
	if err != nil {
		return nil, fmt.Errorf("open SFTP file: %w", err)
	}
	return newSFTPFileStream(c, file, ctx), nil
}

func sftpRegularFile(info os.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	if stat, ok := info.Sys().(*sftp.FileStat); ok && stat.Mode&0o170000 != 0 {
		return stat.Mode&0o170000 == 0o100000
	}
	return true
}

func (c *sftpClient) open(ctx context.Context, name string, offset int64, flags int) (*sftpFileStream, error) {
	if offset < 0 {
		return nil, fs.ErrInvalid
	}
	wire, err := c.wirePath(name)
	if err != nil {
		return nil, err
	}
	file, err := sftpOperation(c, ctx, func() (*sftp.File, error) {
		file, err := c.client.OpenFile(wire, flags)
		if err != nil {
			return nil, err
		}
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			return nil, errors.Join(err, file.Close())
		}
		return file, nil
	})
	if err != nil {
		return nil, fmt.Errorf("open SFTP file: %w", err)
	}
	stream := newSFTPFileStream(c, file, ctx)
	return stream, nil
}

func (c *sftpClient) Mkdir(ctx context.Context, name string) error {
	return c.change(ctx, name, func(wire string) error { return c.client.Mkdir(wire) })
}

func (c *sftpClient) Rename(ctx context.Context, oldName, newName string, options ...RenameOptions) error {
	oldWire, err := c.wirePath(oldName)
	if err != nil {
		return err
	}
	newWire, err := c.wirePath(newName)
	if err != nil {
		return err
	}
	_, err = sftpOperation(c, ctx, func() (struct{}, error) {
		if len(options) > 0 && options[0].NoReplace {
			if oldWire == newWire {
				_, err := c.client.Lstat(oldWire)
				return struct{}{}, err
			}
			oldInfo, oldErr := c.client.Lstat(oldWire)
			if oldErr != nil {
				return struct{}{}, oldErr
			}
			if newInfo, statErr := c.client.Lstat(newWire); statErr == nil {
				if path.Dir(oldName) != path.Dir(newName) ||
					!sameRenameSpelling(path.Base(oldName), path.Base(newName)) ||
					!sameSFTPFileInfo(oldInfo, newInfo) {
					return struct{}{}, fs.ErrExist
				}
				name, err := localRenameTemporary()
				if err != nil {
					return struct{}{}, err
				}
				temporary := path.Join(path.Dir(oldWire), name)
				if err := c.renameNoReplace(oldWire, temporary); err != nil {
					return struct{}{}, err
				}
				err = c.renameNoReplace(temporary, newWire)
				if err != nil {
					rollback := c.renameNoReplace(temporary, oldWire)
					if rollback != nil {
						return struct{}{}, fmt.Errorf("rename failed; original remains at %s: %w", path.Join(path.Dir(oldName), name), errors.Join(err, rollback))
					}
				}
				return struct{}{}, err
			} else if !errors.Is(statErr, fs.ErrNotExist) {
				return struct{}{}, statErr
			}
			return struct{}{}, c.renameNoReplace(oldWire, newWire)
		}
		// OpenSSH's extension supplies replacement semantics needed by the
		// explicit overwrite policy. Standard SFTP rename handles other servers.
		if _, supported := c.client.HasExtension("posix-rename" + "@" + "openssh.com"); supported {
			return struct{}{}, c.client.PosixRename(oldWire, newWire)
		}
		return struct{}{}, c.client.Rename(oldWire, newWire)
	})
	return err
}

func sameSFTPFileInfo(left, right os.FileInfo) bool {
	if left.IsDir() != right.IsDir() || left.Mode().Type() != right.Mode().Type() ||
		left.Size() != right.Size() || !left.ModTime().Equal(right.ModTime()) ||
		left.Mode().Perm() != right.Mode().Perm() {
		return false
	}
	ls, lok := left.Sys().(*sftp.FileStat)
	rs, rok := right.Sys().(*sftp.FileStat)
	if lok && rok {
		return ls.UID == rs.UID && ls.GID == rs.GID && ls.Mode == rs.Mode && ls.Mtime == rs.Mtime
	}
	return lok == rok
}

func (c *sftpClient) renameNoReplace(from, to string) error {
	if _, err := c.client.Lstat(to); err == nil {
		return fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err := c.client.Rename(from, to)
	var status *sftp.StatusError
	if errors.As(err, &status) && (status.Code == 4 || status.Code == 11) {
		if _, statErr := c.client.Lstat(to); statErr == nil {
			return errors.Join(fs.ErrExist, err)
		}
	}
	return err
}

func (c *sftpClient) ResolveDirectory(ctx context.Context, name string) (string, error) {
	wire, err := c.wirePath(name)
	if err != nil {
		return "", err
	}
	return sftpOperation(c, ctx, func() (string, error) {
		info, err := c.client.Stat(wire)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", ErrNotDirectory
		}
		resolved, err := c.client.RealPath(wire)
		if err != nil {
			return "", err
		}
		return c.codec.decode(resolved)
	})
}

func (c *sftpClient) ResolveCanonicalDirectory(ctx context.Context, name string) (string, error) {
	return c.ResolveDirectory(ctx, name)
}

func (c *sftpClient) Chmod(ctx context.Context, name string, mode fs.FileMode) error {
	wire, err := c.wirePath(name)
	if err != nil {
		return err
	}
	_, err = sftpOperation(c, ctx, func() (struct{}, error) {
		info, err := c.client.Lstat(wire)
		if err != nil {
			return struct{}{}, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return struct{}{}, fs.ErrInvalid
		}
		return struct{}{}, c.client.Chmod(wire, mode)
	})
	return err
}

func (c *sftpClient) Remove(ctx context.Context, name string, directory bool) error {
	return c.change(ctx, name, func(wire string) error {
		if directory {
			return c.client.RemoveDirectory(wire)
		}
		return c.client.Remove(wire)
	})
}

func (c *sftpClient) change(ctx context.Context, name string, operation func(string) error) error {
	wire, err := c.wirePath(name)
	if err != nil {
		return err
	}
	_, err = sftpOperation(c, ctx, func() (struct{}, error) { return struct{}{}, operation(wire) })
	return err
}

type sftpIOResult struct {
	n   int
	err error
}

type sftpIORequest struct {
	write bool
	size  int
	reply chan sftpIOResult
}

type sftpFileStream struct {
	owner          *sftpClient
	file           *sftp.File
	ctx            context.Context
	stop           func() bool
	mu             sync.Mutex
	active, closed bool
	once           sync.Once
	err            error
	gate           chan struct{}
	reqs           chan sftpIORequest
	closedCh       chan struct{}
	buf            []byte
}

func newSFTPFileStream(owner *sftpClient, file *sftp.File, ctx context.Context) *sftpFileStream {
	s := &sftpFileStream{
		owner:    owner,
		file:     file,
		ctx:      ctx,
		gate:     make(chan struct{}, 1),
		reqs:     make(chan sftpIORequest),
		closedCh: make(chan struct{}),
	}
	s.gate <- struct{}{}
	// File byte streams have no whole-transfer deadline. Their caller owns the
	// deadline and may interrupt the subsystem without closing a shared transport.
	s.stop = context.AfterFunc(ctx, func() { owner.Close() })
	go s.runWorker()
	return s
}

func (s *sftpFileStream) runWorker() {
	for {
		select {
		case req := <-s.reqs:
			var res sftpIOResult
			if req.write {
				res.n, res.err = s.file.Write(s.buf[:req.size])
			} else {
				res.n, res.err = s.file.Read(s.buf[:req.size])
			}
			req.reply <- res
		case <-s.closedCh:
			return
		}
	}
}

func (s *sftpFileStream) acquireGate() error {
	select {
	case <-s.gate:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	case <-s.owner.done:
		return fs.ErrClosed
	case <-s.closedCh:
		return fs.ErrClosed
	}
}

func (s *sftpFileStream) begin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.closed {
		return fs.ErrClosed
	}
	select {
	case <-s.owner.done:
		return fs.ErrClosed
	default:
	}
	s.active = true
	return nil
}

func (s *sftpFileStream) end(err error) error {
	s.mu.Lock()
	s.active = false
	s.mu.Unlock()
	if canceled := s.ctx.Err(); canceled != nil {
		return canceled
	}
	return err
}

func (s *sftpFileStream) Read(buffer []byte) (int, error)  { return s.transfer(buffer, false) }
func (s *sftpFileStream) Write(buffer []byte) (int, error) { return s.transfer(buffer, true) }

func (s *sftpFileStream) transfer(buffer []byte, write bool) (int, error) {
	if err := s.acquireGate(); err != nil {
		return 0, err
	}
	if err := s.begin(); err != nil {
		s.gate <- struct{}{}
		return 0, err
	}
	if cap(s.buf) < len(buffer) {
		s.buf = make([]byte, len(buffer))
	} else {
		s.buf = s.buf[:len(buffer)]
	}
	if write {
		copy(s.buf, buffer)
	}
	reply := make(chan sftpIOResult, 1)
	select {
	case s.reqs <- sftpIORequest{write: write, size: len(buffer), reply: reply}:
	case <-s.ctx.Done():
		s.owner.Close()
		s.gate <- struct{}{}
		return 0, s.end(s.ctx.Err())
	case <-s.owner.done:
		s.gate <- struct{}{}
		return 0, s.end(fs.ErrClosed)
	case <-s.closedCh:
		s.gate <- struct{}{}
		return 0, s.end(fs.ErrClosed)
	}
	select {
	case completed := <-reply:
		if !write {
			copy(buffer, s.buf[:completed.n])
		}
		s.gate <- struct{}{}
		return completed.n, s.end(completed.err)
	case <-s.ctx.Done():
		s.owner.Close()
		return 0, s.end(s.ctx.Err())
	case <-s.owner.done:
		return 0, s.end(fs.ErrClosed)
	}
}

func (s *sftpFileStream) Close() error {
	s.once.Do(func() {
		s.stop()
		s.mu.Lock()
		s.closed = true
		active := s.active
		s.mu.Unlock()
		close(s.closedCh)
		if active {
			s.owner.Close()
		}
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
		defer cancel()
		_, s.err = sftpOperation(s.owner, closeCtx, func() (struct{}, error) { return struct{}{}, s.file.Close() })
		if s.err != nil && s.ctx.Err() != nil {
			s.owner.Close()
		}
	})
	return s.err
}

func (c *sftpClient) Done() <-chan struct{} { return c.done }

func (c *sftpClient) Close() error {
	c.once.Do(func() {
		close(c.done)
		c.cancel()
		// Closing the pipe lets pkg/sftp's receiver finish itself; its public
		// Close waits for that receiver and can block on a channel write mutex.
		c.closeErr = c.stream.Close()
	})
	return c.closeErr
}

// v1 FileStat discards the attribute-presence flags. Use a serialized,
// read-only SFTP subsystem for the two queries on which staging trust depends.
// Its lifetime is tied to the same SSH connection and cancellation as file I/O.
type sftpOwnership struct {
	stream     io.ReadWriteCloser
	login      string
	requestID  uint32
	uid        uint32
	identified bool
	broken     bool
}

// Only a STATUS reply may confirm absence; an I/O or prerequisite error cannot.
var errOwnershipNoSuchFile = errors.New("SFTP server reports no such file")

const sftpUserNames = "users-groups-by-id" + "@openssh.com"

func (p *sftpOwnership) packet(payload []byte) (byte, cryptobyte.String, error) {
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	frame = append(frame, payload...)
	if n, err := p.stream.Write(frame); err != nil {
		return 0, nil, err
	} else if n != len(frame) {
		return 0, nil, io.ErrShortWrite
	}
	var header [4]byte
	if _, err := io.ReadFull(p.stream, header[:]); err != nil {
		return 0, nil, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size < 1 || size > 256<<10 {
		return 0, nil, errors.New("invalid SFTP ownership reply size")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(p.stream, data); err != nil {
		return 0, nil, err
	}
	return data[0], data[1:], nil
}

func readSFTPString(in *cryptobyte.String, out *cryptobyte.String) bool {
	var size uint32
	if !in.ReadUint32(&size) || uint64(size) > uint64(len(*in)) {
		return false
	}
	*out = (*in)[:size]
	*in = (*in)[size:]
	return true
}

func (p *sftpOwnership) initialize() error {
	kind, reply, err := p.packet([]byte{1, 0, 0, 0, 3}) // SSH_FXP_INIT, version 3
	if err != nil {
		return err
	}
	var version uint32
	if kind != 2 || !reply.ReadUint32(&version) || version != 3 {
		return errors.New("SFTP ownership checks require version 3")
	}
	for !reply.Empty() {
		var name, value cryptobyte.String
		if !readSFTPString(&reply, &name) || !readSFTPString(&reply, &value) {
			return errors.New("invalid SFTP extension list")
		}
		if string(name) == sftpUserNames && string(value) == "1" {
			return nil
		}
	}
	return errors.New("SFTP server cannot map numeric owners to authenticated account names")
}

func (p *sftpOwnership) query(kind, want byte, args []byte) (cryptobyte.String, error) {
	p.requestID++
	req := binary.BigEndian.AppendUint32([]byte{kind}, p.requestID)
	got, reply, err := p.packet(append(req, args...))
	if err != nil {
		p.broken = true
		return nil, err
	}
	var id uint32
	if !reply.ReadUint32(&id) || id != p.requestID {
		p.broken = true
		return nil, errors.New("SFTP ownership reply has the wrong request ID")
	}
	if got == 101 { // SSH_FXP_STATUS
		var status uint32
		if !reply.ReadUint32(&status) {
			p.broken = true
			return nil, errors.New("invalid SFTP status")
		}
		switch status {
		case 2:
			return nil, errOwnershipNoSuchFile
		case 3:
			return nil, fs.ErrPermission
		default:
			return nil, fmt.Errorf("SFTP ownership lookup returned status %d", status)
		}
	}
	if got != want {
		p.broken = true
		return nil, fmt.Errorf("unexpected SFTP ownership reply %d", got)
	}
	return reply, nil
}

type stageAttrs struct {
	sftp.FileStat
	sizeKnown bool
}

func (p *sftpOwnership) stat(name string) (stageAttrs, error) {
	reply, err := p.query(7, 105, ssh.Marshal(struct{ Path string }{name})) // LSTAT, ATTRS
	if err != nil {
		return stageAttrs{}, err
	}
	attrs, err := decodeStageAttrs(reply)
	if err != nil {
		p.broken = true
	}
	return attrs, err
}

func decodeStageAttrs(reply cryptobyte.String) (stageAttrs, error) {
	var flags uint32
	var stat stageAttrs
	if !reply.ReadUint32(&flags) || flags&6 != 6 {
		return stat, errors.New("SFTP server omitted ownership or permission attributes")
	}
	stat.sizeKnown = flags&1 != 0
	if stat.sizeKnown && !reply.ReadUint64(&stat.Size) {
		return stat, errors.New("incomplete SFTP staging size")
	}
	if !reply.ReadUint32(&stat.UID) || !reply.ReadUint32(&stat.GID) || !reply.ReadUint32(&stat.Mode) {
		return stat, errors.New("incomplete SFTP staging attributes")
	}
	// FileStat.FileMode maps unknown wire types to a Go regular file.
	switch stat.Mode & 0o170000 {
	case 0o040000, 0o100000: // POSIX directory or regular file
	default:
		return stat, errors.New("SFTP staging requires a known directory or regular file type")
	}
	return stat, nil
}

// A successful mapping binds a UID to this transport's authenticated login.
// REALPATH(".") can point at a root-owned chroot, independent of the login UID.
func (p *sftpOwnership) identify(candidate uint32) error {
	if p.identified {
		if candidate != p.uid {
			return errors.New("SFTP staging directory is owned by another account")
		}
		return nil
	}
	args := struct {
		Name       string
		UIDs, GIDs []byte
	}{sftpUserNames, binary.BigEndian.AppendUint32(nil, candidate), nil}
	reply, err := p.query(200, 201, ssh.Marshal(args))
	if err != nil {
		return err
	}
	var users, groups, name cryptobyte.String
	if !readSFTPString(&reply, &users) || !readSFTPString(&reply, &groups) || !reply.Empty() || !groups.Empty() || !readSFTPString(&users, &name) || !users.Empty() || len(name) == 0 || string(name) != p.login {
		return errors.New("SFTP server could not confirm the staging owner's authenticated account")
	}
	p.uid, p.identified = candidate, true
	return nil
}

func (c *sftpClient) ownershipSession() (*sftpOwnership, error) {
	if c.ownership != nil && c.ownership.broken {
		_ = c.ownership.stream.Close()
		c.ownership = nil
	}
	if c.ownership == nil {
		proof, err := c.openOwnership()
		if err != nil {
			return nil, fmt.Errorf("cannot establish SFTP ownership: %w", err)
		}
		c.ownership = proof
	}
	return c.ownership, nil
}

func (c *sftpClient) ownershipStat(name string) (stageAttrs, error) {
	ownership, err := c.ownershipSession()
	if err != nil {
		return stageAttrs{}, err
	}
	st, err := ownership.stat(name)
	if err != nil && ownership.broken {
		_ = ownership.stream.Close()
		if c.ownership == ownership {
			c.ownership = nil
		}
	}
	return st, err
}

func (c *sftpClient) ownershipIdentify(uid uint32) error {
	ownership, err := c.ownershipSession()
	if err != nil {
		return err
	}
	if err := ownership.identify(uid); err != nil {
		if ownership.broken {
			_ = ownership.stream.Close()
			if c.ownership == ownership {
				c.ownership = nil
			}
		}
		return err
	}
	return nil
}

// Strict metadata calls run under readGate. A failed prerequisite is never
// reported as absence of the staging object the caller intends to remove.
func (c *sftpClient) stageParentOwner(parent string) (uint32, error) {
	if !path.IsAbs(parent) || path.Clean(parent) != parent {
		return 0, fs.ErrInvalid
	}
	ownership, err := c.ownershipSession()
	if err != nil {
		return 0, err
	}
	first, err := c.ownershipStat(parent)
	if err != nil {
		return 0, fmt.Errorf("cannot verify SFTP staging parent %s: %w", parent, err)
	}
	if err := c.ownershipIdentify(first.UID); err != nil {
		return 0, fmt.Errorf("cannot identify SFTP staging owner: %w", err)
	}
	for dir, stat := parent, first; ; {
		mode := stat.FileMode()
		if !mode.IsDir() || mode.Perm()&0022 != 0 || stat.UID != 0 && stat.UID != ownership.uid {
			return 0, fmt.Errorf("SFTP staging parent is not trusted: %s", dir)
		}
		if dir == "/" {
			return ownership.uid, nil
		}
		dir = path.Dir(dir)
		stat, err = c.ownershipStat(dir)
		if err != nil {
			return 0, fmt.Errorf("cannot verify SFTP staging ancestor %s: %w", dir, err)
		}
	}
}

// Only a negative LSTAT for the requested stage, after parent verification,
// means its remote cleanup is already complete.
func (c *sftpClient) stageObject(wire string) (stageAttrs, error) {
	st, err := c.ownershipStat(wire)
	if err == errOwnershipNoSuchFile {
		return st, ErrStageAbsent
	}
	return st, err
}

func verifyStageFile(info fs.FileInfo, uid uint32, legacy bool) error {
	stat, ok := info.Sys().(*sftp.FileStat)
	if !ok || stat.Mode == 0 || !info.Mode().IsRegular() || stat.UID != uid {
		return errors.New("cannot verify the SFTP staging file owner or type")
	}
	if legacy && info.Mode()&(0077|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return errors.New("legacy SFTP staging file has unexpected permissions")
	}
	return nil
}

func (c *sftpClient) checkPrivateDirectory(wire string, uid uint32, use StageDirectoryUse) error {
	stat, err := c.stageObject(wire)
	if err != nil {
		return err
	}
	if stat.UID != uid || !stat.FileMode().IsDir() {
		return errors.New("cannot verify SFTP staging directory owner or type")
	}
	// RMDIR is itself conditional on emptiness and needs no read permission.
	if use == StageRemoveEmpty || use == StageCancelPending && stat.FileMode() != fs.ModeDir|0700 {
		return nil
	}
	if stat.FileMode() != fs.ModeDir|0700 {
		return errors.New("SFTP staging directory permissions could not be verified")
	}
	entries, err := c.client.ReadDir(wire)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if use == StageEmpty || len(entries) != 1 || entries[0].Name() != "content" {
		return errors.New("SFTP staging directory contains an unrecognized entry")
	}
	name := path.Join(wire, "content")
	child, err := c.ownershipStat(name)
	if err != nil {
		return err
	}
	if child.UID != uid || !child.FileMode().IsRegular() {
		return errors.New("cannot verify the SFTP staging file owner or type")
	}
	if use == StageCreatePending || use == StageCancelPending {
		// Directory ownership was journaled before OPEN; no payload may be
		// written until the next journal records the child. Never adopt its handle.
		if !child.sizeKnown || child.Size != 0 || child.FileMode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
			return errors.New("unrecognized contents in pending SFTP stage")
		}
		return ErrPendingStageFile
	}
	return nil
}

// A private directory can break the destination parent's setgid inheritance.
// Change only the staged file's group, and only while it is still private.
func (c *sftpClient) PreserveStageGroup(ctx context.Context, stage, destination string) error {
	part, err := c.wirePath(stage)
	if err != nil {
		return err
	}
	dst, err := c.wirePath(destination)
	if err != nil {
		return err
	}
	_, err = sftpOperation(c, ctx, func() (struct{}, error) {
		if _, err := c.stageParentOwner(path.Dir(part)); err != nil {
			return struct{}{}, err
		}
		original, err := c.ownershipStat(dst)
		if err != nil {
			return struct{}{}, err
		}
		staged, err := c.ownershipStat(part)
		if err != nil {
			return struct{}{}, err
		}
		if !original.FileMode().IsRegular() || !staged.FileMode().IsRegular() || staged.UID != original.UID || staged.UID != c.ownership.uid {
			return struct{}{}, errors.New("cannot preserve SFTP destination owner")
		}
		if staged.GID != original.GID {
			if err := c.client.Chown(part, -1, int(original.GID)); err != nil {
				return struct{}{}, err
			}
			staged, err = c.ownershipStat(part)
			if err != nil {
				return struct{}{}, err
			}
			if staged.GID != original.GID || staged.UID != original.UID {
				return struct{}{}, errors.New("SFTP server did not preserve destination ownership")
			}
		}
		return struct{}{}, nil
	})
	return err
}

func (c *sftpClient) CheckLegacyStage(ctx context.Context, name string, finalMode fs.FileMode) error {
	wire, err := c.wirePath(name)
	if err != nil {
		return err
	}
	_, err = sftpOperation(c, ctx, func() (struct{}, error) {
		uid, err := c.stageParentOwner(path.Dir(wire))
		if err != nil {
			return struct{}{}, err
		}
		st, err := c.stageObject(wire)
		if err != nil {
			return struct{}{}, err
		}
		mode := st.FileMode()
		if st.UID != uid || st.Mode == 0 || !mode.IsRegular() || mode != finalMode && mode&(0077|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
			return struct{}{}, errors.New("legacy SFTP staging file has unexpected owner, type or permissions")
		}
		return struct{}{}, nil
	})
	return err
}

func (c *sftpClient) CheckPrivateDirectory(ctx context.Context, name string, use StageDirectoryUse) error {
	wire, err := c.wirePath(name)
	if err != nil {
		return err
	}
	_, err = sftpOperation(c, ctx, func() (struct{}, error) {
		uid, err := c.stageParentOwner(path.Dir(wire))
		if err != nil {
			return struct{}{}, err
		}
		return struct{}{}, c.checkPrivateDirectory(wire, uid, use)
	})
	return err
}

func (c *sftpClient) MkdirPrivate(ctx context.Context, name string) (bool, error) {
	wire, err := c.wirePath(name)
	if err != nil {
		return false, err
	}
	return sftpStageOperation(c, ctx, func() (bool, error) {
		uid, err := c.stageParentOwner(path.Dir(wire))
		if err != nil {
			return false, err
		}
		if err := c.client.Mkdir(wire); err != nil {
			if _, statErr := c.client.Lstat(wire); statErr == nil {
				return false, errors.Join(fs.ErrExist, err)
			}
			return false, err
		}
		st, err := c.ownershipStat(wire)
		if err != nil {
			return true, err
		}
		if st.UID != uid || !st.FileMode().IsDir() {
			return true, errors.New("cannot verify the new SFTP staging directory owner or type")
		}
		if st.FileMode() != fs.ModeDir|0700 {
			if err := c.client.Chmod(wire, 0700); err != nil {
				return true, err
			}
		}
		return true, c.checkPrivateDirectory(wire, uid, StageEmpty)
	})
}

// A canceled create may already have been acknowledged. Interrupt the subsystem
// but let the operation return its ownership result for journal and cleanup.
func sftpStageOperation[T any](c *sftpClient, ctx context.Context, operation func() (T, error)) (T, error) {
	var zero T
	select {
	case c.readGate <- struct{}{}:
		defer func() { <-c.readGate }()
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-c.done:
		return zero, fs.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	select {
	case <-c.done:
		return zero, fs.ErrClosed
	default:
	}
	operationCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	stop := context.AfterFunc(operationCtx, func() { c.Close() })
	defer stop()
	value, err := operation()
	return value, errors.Join(err, operationCtx.Err())
}

func (c *sftpClient) OpenPrivateWrite(ctx context.Context, name string, offset int64, truncate, create bool) (io.WriteCloser, bool, error) {
	if offset < 0 || truncate && offset != 0 {
		return nil, false, fs.ErrInvalid
	}
	wire, err := c.wirePath(name)
	if err != nil {
		return nil, false, err
	}
	type openedStage struct {
		file    *sftp.File
		created bool
	}
	operation := func() (openedStage, error) {
		uid, err := c.stageParentOwner(path.Dir(wire))
		if err != nil {
			return openedStage{}, err
		}
		if create && path.Base(wire) != "content" {
			return openedStage{}, fs.ErrInvalid
		}
		if path.Base(wire) == "content" {
			use := StageWithContent
			if create {
				use = StageEmpty
			}
			if err := c.checkPrivateDirectory(path.Dir(wire), uid, use); err != nil {
				return openedStage{}, err
			}
		}
		flags := os.O_WRONLY
		if create {
			flags |= os.O_CREATE | os.O_EXCL
		} else {
			st, err := c.stageObject(wire)
			if err != nil {
				return openedStage{}, err
			}
			mode := st.FileMode()
			if st.UID != uid || st.Mode == 0 || !mode.IsRegular() || path.Base(wire) != "content" && mode&(0077|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
				return openedStage{}, errors.New("cannot verify SFTP staging file permissions or ownership")
			}
			if mode.Perm()&0200 == 0 {
				// A full part may already carry the read-only final target mode.
				// Restore owner access without truncating it before verification.
				if err := c.client.Chmod(wire, 0600); err != nil {
					return openedStage{}, err
				}
			}
		}
		file, err := c.client.OpenFile(wire, flags)
		if err != nil {
			return openedStage{}, err
		}
		result := openedStage{file: file, created: create}
		fail := func(err error) (openedStage, error) {
			result.file = nil
			return result, errors.Join(err, file.Close())
		}
		if create {
			created, err := c.stageObject(wire)
			if err != nil {
				return fail(err)
			}
			if created.UID != uid || !created.FileMode().IsRegular() {
				return fail(errors.New("cannot verify ownership of newly created SFTP stage"))
			}
		}
		info, err := file.Stat()
		if err != nil {
			return fail(err)
		}
		if err := verifyStageFile(info, uid, !create && path.Base(wire) != "content"); err != nil {
			return fail(err)
		}
		if err := file.Chmod(0600); err != nil {
			return fail(err)
		}
		info, err = file.Stat()
		if err != nil {
			return fail(err)
		}
		mask := fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky
		if !info.Mode().IsRegular() || info.Mode()&mask != 0600 {
			return fail(errors.New("SFTP staging file permissions could not be restricted to 0600"))
		}
		if truncate {
			if err := file.Truncate(0); err != nil {
				return fail(err)
			}
		}
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			return fail(err)
		}
		return result, nil
	}
	opened, err := sftpStageOperation(c, ctx, operation)
	if err != nil {
		if opened.file != nil {
			err = errors.Join(err, opened.file.Close())
		}
		return nil, opened.created, fmt.Errorf("open private SFTP staging file: %w", err)
	}
	stream := newSFTPFileStream(c, opened.file, ctx)
	return stream, opened.created, nil
}
