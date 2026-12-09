package fileclient

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/textproto"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

const ftpOperationTimeout = 20 * time.Second

type FTPConfig struct {
	DialContext    func(context.Context, string, string) (net.Conn, error)
	Host           string
	Port           int
	User, Password string
	TLSMode        string // "none" (also the empty default), "explicit", or "implicit"
	Mode           string // "passive" (also the empty default), or "active"
	Encoding       string
	// TLSConfig permits a caller to supply a test CA pool. Hostname and
	// certificate verification remain enabled; other fields are not used.
	TLSConfig *tls.Config
}

// The control stream has exactly one owner, including while a data stream is
// open. Callers must Close every OpenRead/OpenWrite result before another command.
// Canceling an active command closes this client; queued cancellation does not.
// Transfer tasks use independent clients so this cannot affect other consumers.
const (
	maxFTPControlReplyBytes = 64 << 10
	maxFTPListingEntries    = 200_000
)

var (
	maxFTPListingBytes         int64 = 64 << 20
	errFTPControlReplyTooLarge       = errors.New("FTP control response exceeds size limit")
)

type boundedFTPConn struct {
	net.Conn
	remaining int64
}

func newBoundedFTPConn(conn net.Conn) *boundedFTPConn {
	return &boundedFTPConn{Conn: conn, remaining: maxFTPControlReplyBytes}
}

func (b *boundedFTPConn) resetLimit() {
	b.remaining = maxFTPControlReplyBytes
}

func (b *boundedFTPConn) Read(p []byte) (int, error) {
	if b.remaining <= 0 {
		_ = b.Conn.Close()
		return 0, errFTPControlReplyTooLarge
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.Conn.Read(p)
	b.remaining -= int64(n)
	return n, err
}

type ftpClient struct {
	dialContext func(context.Context, string, string) (net.Conn, error)
	targetHost  string
	proxied     bool
	ctx         context.Context
	cancel      context.CancelFunc
	stopParent  func() bool
	gate        chan struct{}
	done        chan struct{}
	closeOnce   sync.Once
	closeErr    error
	mu          sync.Mutex
	closed      bool
	sockets     map[net.Conn]struct{}
	listeners   map[net.Listener]struct{}
	control     *textproto.Conn
	controlPipe *boundedFTPConn
	connection  net.Conn
	peer        net.IP
	local       net.IP
	tlsConfig   *tls.Config
	mode        string
	codec       filenameCodec
	mlsd        bool
	home        string
}

type ftpRedactedError struct {
	cause   error
	message string
}

func (e *ftpRedactedError) Error() string { return e.message }

func (e *ftpRedactedError) Unwrap() error { return e.cause }

func DialFTP(ctx context.Context, cfg FTPConfig) (Client, error) {
	if cfg.DialContext != nil && cfg.Mode == "active" {
		return nil, errcode.New("messageActiveFtpDoesNotSupportGatewaysSelectPassiveMode")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.User) == "" {
		return nil, errors.New("FTP host and user must not be empty")
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return nil, errors.New("FTP port must be between 1 and 65535")
	}
	if invalidFTPArgument(cfg.User) || invalidFTPArgument(cfg.Password) {
		return nil, errors.New("FTP credentials must not contain CR, LF, or NUL")
	}
	if cfg.TLSMode == "" {
		cfg.TLSMode = "none"
	}
	if cfg.Mode == "" {
		cfg.Mode = "passive"
	}
	if cfg.TLSMode != "none" && cfg.TLSMode != "explicit" && cfg.TLSMode != "implicit" {
		return nil, errors.New("unsupported FTP TLS mode")
	}
	if cfg.Mode != "passive" && cfg.Mode != "active" {
		return nil, errors.New("unsupported FTP data mode")
	}
	codec, err := newFilenameCodec(cfg.Encoding)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	c := &ftpClient{ctx: lifetime, cancel: cancel, gate: make(chan struct{}, 1), done: make(chan struct{}),
		sockets: make(map[net.Conn]struct{}), listeners: make(map[net.Listener]struct{}), mode: cfg.Mode, codec: codec}
	c.dialContext, c.proxied, c.targetHost = cfg.DialContext, cfg.DialContext != nil, strings.Trim(cfg.Host, "[]")
	if cfg.TLSMode != "none" {
		c.tlsConfig = &tls.Config{ServerName: strings.Trim(cfg.Host, "[]"), MinVersion: tls.VersionTLS12,
			ClientSessionCache: tls.NewLRUClientSessionCache(16)}
		if cfg.TLSConfig != nil {
			if cfg.TLSConfig.InsecureSkipVerify {
				cancel()
				return nil, errors.New("FTP TLS certificate verification cannot be disabled")
			}
			c.tlsConfig.RootCAs = cfg.TLSConfig.RootCAs
		}
	}
	c.mu.Lock()
	c.stopParent = context.AfterFunc(ctx, func() { c.Close() })
	c.mu.Unlock()
	err = c.run(ctx, func(opCtx context.Context) error {
		raw, err := c.dial(opCtx, net.JoinHostPort(strings.Trim(cfg.Host, "[]"), strconv.Itoa(cfg.Port)))
		if err != nil {
			return fmt.Errorf("connect FTP: %w", err)
		}
		if !c.proxied {
			c.peer = raw.RemoteAddr().(*net.TCPAddr).IP
			c.local = raw.LocalAddr().(*net.TCPAddr).IP
		}
		c.connection = raw
		if cfg.TLSMode == "implicit" {
			c.connection, err = c.secure(opCtx, raw)
			if err != nil {
				return fmt.Errorf("initialize FTP TLS: %w", err)
			}
		}
		c.controlPipe = newBoundedFTPConn(c.connection)
		c.control = textproto.NewConn(c.controlPipe)
		if _, _, err := c.control.ReadResponse(220); err != nil {
			return fmt.Errorf("read FTP greeting: %w", err)
		}
		if cfg.TLSMode == "explicit" {
			if _, _, err := c.command(234, "AUTH TLS"); err != nil {
				return fmt.Errorf("request FTP TLS: %w", err)
			}
			c.connection, err = c.secure(opCtx, raw)
			if err != nil {
				return fmt.Errorf("initialize FTP TLS: %w", err)
			}
			c.controlPipe = newBoundedFTPConn(c.connection)
			c.control = textproto.NewConn(c.controlPipe)
		}
		code, _, err := c.command(0, "USER %s", cfg.User)
		if err == nil && code == 331 {
			_, _, err = c.command(230, "PASS %s", cfg.Password)
		} else if err == nil && code != 230 {
			err = &textproto.Error{Code: code, Msg: "FTP authentication rejected"}
		}
		if err != nil {
			return fmt.Errorf("authenticate FTP: %w", err)
		}
		if c.tlsConfig != nil {
			if _, _, err := c.command(200, "PBSZ 0"); err != nil {
				return err
			}
			if _, _, err := c.command(200, "PROT P"); err != nil {
				return err
			}
		}
		if _, _, err := c.command(200, "TYPE I"); err != nil {
			return err
		}
		code, features, err := c.command(0, "FEAT")
		if err != nil {
			return err
		}
		if code == 211 {
			utf8 := false
			requestedFacts := []string{}
			for _, line := range strings.Split(features, "\n") {
				feature := strings.Fields(strings.ToUpper(line))
				if len(feature) == 0 {
					continue
				}
				switch feature[0] {
				case "MLST", "MLSD":
					c.mlsd = true
					if feature[0] == "MLST" && len(feature) > 1 {
						for _, fact := range strings.Split(feature[1], ";") {
							name := strings.TrimSuffix(fact, "*")
							switch name {
							case "TYPE", "SIZE", "MODIFY", "UNIX.MODE", "UNIX.UID", "UNIX.GID", "UNIX.OWNER", "UNIX.GROUP", "UNIX.OWNERNAME", "UNIX.GROUPNAME":
								requestedFacts = append(requestedFacts, strings.ToLower(name))
							}
						}
					}
				case "UTF8", "UTF-8":
					utf8 = true
				}
			}
			if len(requestedFacts) > 0 {
				code, message, err := c.command(0, "OPTS MLST %s;", strings.Join(requestedFacts, ";"))
				if err != nil {
					return err
				}
				if code != 200 && code != 202 && code != 500 && code != 501 && code != 502 && code != 504 {
					return &textproto.Error{Code: code, Msg: message}
				}
			}
			if utf8 {
				if cfg.Encoding == "" || strings.EqualFold(cfg.Encoding, "UTF-8") {
					code, message, err := c.command(0, "OPTS UTF8 ON")
					if err != nil {
						return err
					}
					// pyftpdlib advertises UTF8 but rejects this OPTS argument;
					// other servers report that their UTF8 mode is always on.
					// The advertised UTF8 capability still defines name encoding.
					if code != 200 && code != 202 && code != 501 && code != 504 {
						return &textproto.Error{Code: code, Msg: message}
					}
				} else if _, _, err := c.command(200, "OPTS UTF8 OFF"); err != nil {
					return fmt.Errorf("set FTP filename encoding: %w", err)
				}
			}
		} else if code != 500 && code != 502 {
			return &textproto.Error{Code: code, Msg: features}
		}
		return nil
	})
	if err != nil && cfg.Password != "" {
		message := err.Error()
		redacted := strings.ReplaceAll(message, cfg.Password, "[redacted]")
		if redacted != message {
			// Scrub any echoed password even from unwrapped *textproto.Error copies.
			var cause error
			var reply *textproto.Error
			if errors.As(err, &reply) {
				cause = &textproto.Error{
					Code: reply.Code,
					Msg:  strings.ReplaceAll(reply.Msg, cfg.Password, "[redacted]"),
				}
			}
			err = &ftpRedactedError{cause: cause, message: redacted}
		}
	}
	cfg.Password = ""
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func invalidFTPArgument(value string) bool { return strings.ContainsAny(value, "\r\n\x00") }

func (c *ftpClient) wirePath(name string) (string, error) {
	if err := validRemotePath(name); err != nil {
		return "", err
	}
	if invalidFTPArgument(name) {
		return "", errors.New("FTP path must not contain CR, LF, or NUL")
	}
	wire, err := c.codec.encode(name)
	if err == nil && invalidFTPArgument(wire) {
		err = errors.New("encoded FTP path contains a command delimiter")
	}
	return wire, err
}

func (c *ftpClient) addSocket(connection net.Conn) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		connection.Close()
		return fs.ErrClosed
	}
	c.sockets[connection] = struct{}{}
	return nil
}

func (c *ftpClient) closeSocket(connection net.Conn) error {
	err := connection.Close()
	c.mu.Lock()
	delete(c.sockets, connection)
	c.mu.Unlock()
	return err
}

func (c *ftpClient) dial(ctx context.Context, address string) (net.Conn, error) {
	dial := c.dialContext
	if dial == nil {
		dial = (&net.Dialer{Timeout: ftpOperationTimeout}).DialContext
	}
	raw, err := dial(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	if err := c.addSocket(raw); err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := raw.SetDeadline(deadline); err != nil {
			c.closeSocket(raw)
			return nil, err
		}
	}
	return raw, nil
}

func (c *ftpClient) secure(ctx context.Context, connection net.Conn) (net.Conn, error) {
	secure := tls.Client(connection, c.tlsConfig)
	if err := secure.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	return secure, nil
}

// begin holds the control gate until finish, including a returned data stream's
// lifetime. Only setup/metadata receive the fixed timeout, never file bytes.
func (c *ftpClient) begin(ctx context.Context, timed bool) (context.Context, func(error) error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	select {
	case c.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-c.done:
		return nil, nil, fs.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		<-c.gate
		return nil, nil, err
	}
	select {
	case <-c.done:
		<-c.gate
		return nil, nil, fs.ErrClosed
	default:
	}
	opCtx, cancel := context.WithCancel(ctx)
	if timed {
		cancel()
		opCtx, cancel = context.WithTimeout(ctx, ftpOperationTimeout)
	}
	stop := context.AfterFunc(opCtx, func() { c.Close() })
	finish := func(err error) error {
		stop()
		var networkError net.Error
		if opCtx.Err() != nil {
			err = opCtx.Err()
		} else if errors.As(err, &networkError) && networkError.Timeout() {
			if deadline, ok := opCtx.Deadline(); ok && !time.Now().Before(deadline) {
				err = context.DeadlineExceeded
			}
		}
		cancel()
		var protocolError textproto.ProtocolError
		var reply *textproto.Error
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
			errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) ||
			errors.Is(err, errFTPControlReplyTooLarge) ||
			errors.As(err, &networkError) || errors.As(err, &protocolError) ||
			errors.As(err, &reply) && reply.Code == 421 {
			c.Close()
		}
		<-c.gate
		return normalizeFTPError(err)
	}
	if c.connection != nil {
		deadline, _ := opCtx.Deadline()
		if err := c.connection.SetDeadline(deadline); err != nil {
			return nil, nil, finish(err)
		}
	}
	return opCtx, finish, nil
}

func (c *ftpClient) run(ctx context.Context, operation func(context.Context) error) error {
	opCtx, finish, err := c.begin(ctx, true)
	if err != nil {
		return err
	}
	return finish(operation(opCtx))
}

func (c *ftpClient) command(expected int, format string, args ...any) (int, string, error) {
	if c.controlPipe != nil {
		c.controlPipe.resetLimit()
	}
	if err := c.control.PrintfLine(format, args...); err != nil {
		return 0, "", err
	}
	return c.control.ReadResponse(expected)
}

func normalizeFTPError(err error) error {
	var reply *textproto.Error
	if !errors.As(err, &reply) {
		return err
	}
	message := strings.ToLower(reply.Msg)
	if reply.Code == 550 {
		switch {
		case strings.Contains(message, "no such"),
			strings.Contains(message, "not found"),
			strings.Contains(message, "does not exist"),
			strings.Contains(message, "cannot find"),
			strings.Contains(message, "could not get file size"),
			strings.Contains(message, "failed to change directory"),
			strings.Contains(message, "cannot be listed"),
			strings.Contains(message, "can't check for file existence"):
			return errors.Join(fs.ErrNotExist, err)
		case strings.Contains(message, "permission"), strings.Contains(message, "denied"), strings.Contains(message, "not allowed"):
			return errors.Join(fs.ErrPermission, err)
		}
	}
	return err
}

func (c *ftpClient) InitialPath(ctx context.Context) (string, error) {
	var directory string
	err := c.run(ctx, func(context.Context) error {
		wire, err := c.initialDirectory()
		if err != nil {
			return err
		}
		directory, err = c.codec.decode(wire)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("read FTP working directory: %w", err)
	}
	return directory, nil
}

func (c *ftpClient) initialDirectory() (string, error) {
	if c.home != "" {
		return c.home, nil
	}
	_, message, err := c.command(257, "PWD")
	if err != nil {
		return "", err
	}
	wire, err := c.parseFTPPWD(message)
	if err != nil {
		return "", err
	}
	c.home = wire
	return wire, nil
}

func (c *ftpClient) parseFTPPWD(message string) (string, error) {
	first := strings.IndexByte(message, '"')
	if first < 0 {
		c.Close()
		return "", errors.New("FTP server returned a malformed PWD response")
	}
	var value strings.Builder
	closed := false
	for index := first + 1; index < len(message); index++ {
		if message[index] == '"' {
			if index+1 < len(message) && message[index+1] == '"' {
				value.WriteByte('"')
				index++
				continue
			}
			closed = true
			break
		}
		value.WriteByte(message[index])
	}
	if !closed {
		c.Close()
		return "", errors.New("FTP server returned a malformed PWD response")
	}
	wire := value.String()
	if wire == "" || invalidFTPArgument(wire) || !path.IsAbs(wire) {
		return "", errors.New("FTP server returned an invalid working directory")
	}
	if _, err := c.codec.decode(wire); err != nil {
		return "", err
	}
	return path.Clean(wire), nil
}

// FTP's CWD is mutable, while SFTP and the file pane interpret relative paths
// against the login directory. Anchor those paths before any CWD can change it.
func (c *ftpClient) absolutePath(wire string) (string, error) {
	home, err := c.initialDirectory()
	if err != nil {
		return "", err
	}
	if path.IsAbs(wire) {
		return path.Clean(wire), nil
	}
	return path.Join(home, wire), nil
}

func (c *ftpClient) ReadDir(ctx context.Context, directory string) ([]Entry, error) {
	wire, err := c.wirePath(directory)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	err = c.run(ctx, func(opCtx context.Context) error {
		var err error
		entries, err = c.readDirectory(opCtx, wire)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read FTP directory: %w", err)
	}
	return entries, nil
}

func (c *ftpClient) readDirectory(ctx context.Context, wire string) ([]Entry, error) {
	wire, err := c.absolutePath(wire)
	if err != nil {
		return nil, err
	}
	if _, _, err := c.command(250, "CWD %s", wire); err != nil {
		return nil, err
	}
	if c.mlsd {
		entries, err := c.readListing(ctx, "MLSD", "", true)
		if err == nil {
			for _, entry := range entries {
				if !validEntryName(entry.Name) || invalidFTPArgument(entry.Name) {
					return nil, errors.New("FTP server returned an invalid entry name")
				}
			}
			known, err := c.completeMLSDSizes(wire, entries)
			if err != nil {
				return nil, err
			}
			if known {
				return entries, nil
			}
			// A missing MLSD size is not evidence of an empty file. LIST supplies
			// its size and NLST preserves the exact spelling used for operations.
		} else if !unsupportedFTPCommand(err) {
			return nil, err
		} else {
			c.mlsd = false
		}
	}
	entries, rawLinks, err := c.readDirectoryListing(ctx)
	if err != nil {
		return nil, err
	}
	names, err := c.listNames(ctx, wire)
	if err != nil {
		var reply *textproto.Error
		if len(entries) == 0 && errors.As(err, &reply) && (reply.Code == 550 || reply.Code == 450) {
			return entries, nil
		}
		return nil, err
	}
	return reconcileFTPNames(entries, rawLinks, names)
}

func (c *ftpClient) readDirectoryListing(ctx context.Context) ([]Entry, []string, error) {
	entries, rawLinks, err := c.readListingRaw(ctx, "LIST", "-a", false)
	if err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) && (unsupportedFTPCommand(err) || reply.Code == 501 || reply.Code == 550 || reply.Code == 450) {
			entries, rawLinks, err = c.readListingRaw(ctx, "LIST", "", false)
		}
	}
	return entries, rawLinks, err
}

func (c *ftpClient) completeMLSDSizes(directory string, entries []Entry) (bool, error) {
	for i := range entries {
		entry := &entries[i]
		if entry.Size >= 0 {
			continue
		}
		name, err := c.wirePath(entry.Name)
		if err != nil {
			return false, err
		}
		code, message, err := c.command(0, "SIZE %s", path.Join(directory, name))
		if err != nil {
			return false, err
		}
		if code != 213 {
			return false, nil
		}
		entry.Size, err = parseFTPSize(strings.TrimSpace(message))
		if err != nil {
			return false, err
		}
	}
	return true, nil
}

func (c *ftpClient) readListing(ctx context.Context, verb, argument string, machine bool) ([]Entry, error) {
	entries, _, err := c.readListingRaw(ctx, verb, argument, machine)
	return entries, err
}

func (c *ftpClient) readListingRaw(ctx context.Context, verb, argument string, machine bool) ([]Entry, []string, error) {
	data, raw, err := c.openData(ctx, verb, argument, 0, false)
	if err != nil {
		return nil, nil, err
	}
	limited := &io.LimitedReader{R: data, N: maxFTPListingBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	entries := []Entry{}
	rawLinks := []string{}
	var parseErr error
	for scanner.Scan() {
		if limited.N == 0 {
			parseErr = errors.New("FTP directory listing exceeds size limit")
			break
		}
		rawLine := scanner.Text()
		line, err := c.codec.decode(rawLine)
		if err != nil {
			parseErr = err
			break
		}
		entry, rawLink, skip, err := parseFTPEntryRaw(line, machine)
		if err != nil {
			parseErr = err
			break
		}
		if skip {
			continue
		}
		if len(entries) >= maxFTPListingEntries {
			parseErr = errors.New("FTP directory listing exceeds entry limit")
			break
		}
		entries = append(entries, entry)
		rawLinks = append(rawLinks, rawLink)
	}
	if parseErr == nil && limited.N == 0 {
		parseErr = errors.New("FTP directory listing exceeds size limit")
	}
	if err := scanner.Err(); err != nil && parseErr == nil {
		parseErr = err
	}
	if parseErr != nil {
		c.closeSocket(raw)
		c.Close()
		return nil, nil, parseErr
	}
	if err := c.finishData(data, raw); err != nil {
		return nil, nil, err
	}
	return entries, rawLinks, nil
}

func unsupportedFTPCommand(err error) bool {
	var reply *textproto.Error
	return errors.As(err, &reply) && (reply.Code == 500 || reply.Code == 502 || reply.Code == 504 || reply.Code == 522)
}

func (c *ftpClient) Stat(ctx context.Context, name string) (Entry, error) {
	wire, err := c.wirePath(name)
	if err != nil {
		return Entry{}, err
	}
	var entry Entry
	err = c.run(ctx, func(opCtx context.Context) error {
		var err error
		wire, err = c.absolutePath(wire)
		if err != nil {
			return err
		}
		entry, err = c.statAbsolute(opCtx, wire)
		return err
	})
	if err != nil {
		return Entry{}, fmt.Errorf("stat FTP entry: %w", err)
	}
	return entry, nil
}

func (c *ftpClient) statAbsolute(opCtx context.Context, wire string) (Entry, error) {
	if wire == "/" {
		_, _, err := c.command(250, "CWD /")
		return Entry{Name: "/", Directory: true}, err
	}
	parent, base := path.Split(wire)
	if parent == "" {
		parent = "."
	}
	entries, err := c.readDirectory(opCtx, parent)
	if err != nil {
		return Entry{}, err
	}
	decoded, err := c.codec.decode(base)
	if err != nil {
		return Entry{}, err
	}
	entry, err := c.directoryEntry(wire, decoded, entries)
	if err != nil {
		return Entry{}, err
	}
	if !entry.ModeKnown && !entry.Directory && !entry.Symlink {
		listed, listErr := c.readListing(opCtx, "LIST", "-a "+wire, false)
		if listErr != nil {
			var reply *textproto.Error
			if unsupportedFTPCommand(listErr) || (errors.As(listErr, &reply) && (reply.Code == 501 || reply.Code == 550 || reply.Code == 450)) {
				return entry, nil
			}
			return Entry{}, listErr
		}
		fullDecoded, _ := c.codec.decode(wire)
		if len(listed) == 1 && !listed[0].Directory && !listed[0].Symlink && listed[0].Size == entry.Size &&
			(listed[0].Name == decoded || listed[0].Name == entry.Name || (fullDecoded != "" && listed[0].Name == fullDecoded)) {
			entry.Mode, entry.ModeKnown = listed[0].Mode, listed[0].ModeKnown
			entry.Permissions, entry.Owner = listed[0].Permissions, listed[0].Owner
		}
	}
	return entry, nil
}

func (c *ftpClient) Mkdir(ctx context.Context, name string) error {
	return c.pathCommand(ctx, name, 257, "MKD")
}

func (c *ftpClient) Remove(ctx context.Context, name string, directory bool) error {
	verb := "DELE"
	if directory {
		verb = "RMD"
	}
	return c.pathCommand(ctx, name, 250, verb)
}

func (c *ftpClient) pathCommand(ctx context.Context, name string, expected int, verb string) error {
	wire, err := c.wirePath(name)
	if err != nil {
		return err
	}
	return c.run(ctx, func(context.Context) error {
		wire, err := c.absolutePath(wire)
		if err != nil {
			return err
		}
		_, _, err = c.command(expected, verb+" %s", wire)
		return err
	})
}

func (c *ftpClient) Rename(ctx context.Context, oldName, newName string, options ...RenameOptions) error {
	oldWire, err := c.wirePath(oldName)
	if err != nil {
		return err
	}
	newWire, err := c.wirePath(newName)
	if err != nil {
		return err
	}
	noReplace := len(options) > 0 && options[0].NoReplace
	// FTP provides no atomic no-replace RNTO variant. Running the preflight
	// and RNFR/RNTO under one control lock prevents CWD/state drift between them.
	return c.run(ctx, func(opCtx context.Context) error {
		oldAbs, err := c.absolutePath(oldWire)
		if err != nil {
			return err
		}
		newAbs, err := c.absolutePath(newWire)
		if err != nil {
			return err
		}
		if noReplace {
			oldDecoded, err := c.codec.decode(path.Base(oldAbs))
			if err != nil {
				return err
			}
			newDecoded, err := c.codec.decode(path.Base(newAbs))
			if err != nil {
				return err
			}
			caseOnly := oldAbs != newAbs && path.Dir(oldAbs) == path.Dir(newAbs) && sameRenameSpelling(oldDecoded, newDecoded)
			if existing, err := c.statAbsolute(opCtx, newAbs); err == nil {
				if !caseOnly || existing.Name != oldDecoded {
					return fs.ErrExist
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if caseOnly {
				temporary := path.Join(path.Dir(oldAbs), ".burrow-rename-"+rand.Text())
				if _, err := c.statAbsolute(opCtx, temporary); err == nil {
					return fs.ErrExist
				} else if !errors.Is(err, fs.ErrNotExist) {
					return err
				}
				if err := c.renameRaw(oldAbs, temporary); err != nil {
					return err
				}
				if err := c.renameRaw(temporary, newAbs); err != nil {
					if rollback := c.renameRaw(temporary, oldAbs); rollback != nil {
						decoded, _ := c.codec.decode(temporary)
						if decoded == "" {
							decoded = temporary
						}
						return fmt.Errorf("FTP rename failed; original remains at %s: %w", decoded, errors.Join(err, rollback))
					}
					return err
				}
				return nil
			}
		}
		return c.renameRaw(oldAbs, newAbs)
	})
}

func (c *ftpClient) renameRaw(oldAbs, newAbs string) error {
	if _, _, err := c.command(350, "RNFR %s", oldAbs); err != nil {
		return err
	}
	_, _, err := c.command(250, "RNTO %s", newAbs)
	return err
}

func (c *ftpClient) OpenRead(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	stream, err := c.open(ctx, name, offset, false, false)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

func (c *ftpClient) OpenWrite(ctx context.Context, name string, offset int64, truncate bool) (io.WriteCloser, error) {
	if truncate && offset != 0 {
		return nil, fmt.Errorf("FTP truncation requires a zero offset: %w", fs.ErrInvalid)
	}
	stream, err := c.open(ctx, name, offset, true, truncate)
	if err != nil {
		return nil, err
	}
	return stream, nil
}

func (c *ftpClient) open(ctx context.Context, name string, offset int64, write, truncate bool) (*ftpStream, error) {
	if offset < 0 {
		return nil, fs.ErrInvalid
	}
	wire, err := c.wirePath(name)
	if err != nil {
		return nil, err
	}
	opCtx, finish, err := c.begin(ctx, false)
	if err != nil {
		return nil, err
	}
	setupCtx, cancel := context.WithTimeout(opCtx, ftpOperationTimeout)
	stopSetup := context.AfterFunc(setupCtx, func() { c.Close() })
	if deadline, ok := setupCtx.Deadline(); ok {
		err = c.connection.SetDeadline(deadline)
	}
	verb := "RETR"
	if write {
		verb = "STOR"
	}
	var data, raw net.Conn
	if err == nil {
		wire, err = c.absolutePath(wire)
	}
	if err == nil {
		data, raw, err = c.openData(setupCtx, verb, wire, offset, write && !truncate)
	}
	stopped := stopSetup()
	setupErr := setupCtx.Err()
	cancel()
	if err == nil && (!stopped || setupErr != nil) {
		err = setupErr
		if err == nil {
			err = context.DeadlineExceeded
		}
	}
	if err != nil {
		if raw != nil {
			c.closeSocket(raw)
		}
		return nil, finish(err)
	}
	deadline, _ := opCtx.Deadline()
	if err = c.connection.SetDeadline(deadline); err == nil {
		err = data.SetDeadline(deadline)
	}
	if err != nil {
		c.closeSocket(raw)
		c.Close()
		return nil, finish(err)
	}
	return &ftpStream{owner: c, data: data, raw: raw, ctx: opCtx, write: write, finish: finish}, nil
}

func (c *ftpClient) openData(ctx context.Context, verb, argument string, offset int64, restart bool) (net.Conn, net.Conn, error) {
	var data, raw net.Conn
	var listener *net.TCPListener
	var err error
	if c.mode == "active" {
		listener, err = c.activeListener(ctx)
		if err != nil {
			return nil, nil, err
		}
		defer c.closeListener(listener)
	} else {
		port, err := c.passivePort()
		if err != nil {
			return nil, nil, err
		}
		host := c.targetHost
		if !c.proxied {
			host = c.peer.String()
		}
		raw, err = c.dial(ctx, net.JoinHostPort(host, strconv.Itoa(port)))
		if err != nil {
			return nil, nil, err
		}
		data = raw
	}
	failed := func(err error) (net.Conn, net.Conn, error) {
		if raw != nil {
			c.closeSocket(raw)
		}
		return nil, nil, err
	}
	restSent := false
	if offset > 0 || restart {
		if _, _, err := c.command(350, "REST %d", offset); err != nil {
			var reply *textproto.Error
			if offset > 0 && verb == "STOR" && errors.As(err, &reply) &&
				(reply.Code == 451 || reply.Code == 500 || reply.Code == 501 || reply.Code == 502 || reply.Code == 504 || reply.Code == 550) {
				err = fmt.Errorf("%w: %w", ErrResumeUnsupported, err)
			}
			return failed(err)
		}
		restSent = true
	}
	format := verb
	args := []any{}
	if argument != "" {
		format += " %s"
		args = append(args, argument)
	}
	code, message, err := c.command(0, format, args...)
	if err != nil {
		return failed(err)
	}
	if code != 125 && code != 150 {
		if restSent && offset > 0 {
			// Clear any server-side restart marker left behind by REST 350 so
			// later transfers on this control connection start from offset 0.
			if _, _, resetErr := c.command(350, "REST 0"); resetErr != nil {
				c.Close()
			}
		}
		return failed(&textproto.Error{Code: code, Msg: message})
	}
	if listener != nil {
		for {
			accepted, err := listener.AcceptTCP()
			if err != nil {
				return failed(err)
			}
			if accepted.RemoteAddr().(*net.TCPAddr).IP.Equal(c.peer) {
				raw = accepted
				break
			}
			accepted.Close()
		}
		if err := c.addSocket(raw); err != nil {
			return failed(err)
		}
		if deadline, ok := ctx.Deadline(); ok {
			if err := raw.SetDeadline(deadline); err != nil {
				return failed(err)
			}
		}
		data = raw
	}
	if c.tlsConfig != nil {
		data, err = c.secure(ctx, raw)
		if err != nil {
			c.Close()
			return failed(err)
		}
	}
	return data, raw, nil
}

func (c *ftpClient) passivePort() (int, error) {
	code, message, err := c.command(0, "EPSV")
	if err != nil {
		return 0, err
	}
	if code == 229 {
		start, end := strings.IndexByte(message, '('), strings.LastIndexByte(message, ')')
		if start < 0 || end <= start+1 {
			return 0, textproto.ProtocolError("malformed FTP EPSV response")
		}
		part := message[start+1 : end]
		pieces := strings.Split(part, part[:1])
		if len(pieces) != 5 || pieces[0] != "" || pieces[1] != "" || pieces[2] != "" || pieces[4] != "" {
			return 0, textproto.ProtocolError("malformed FTP EPSV response")
		}
		return ftpPort(pieces[3])
	}
	if !c.proxied && c.peer.To4() == nil || (code != 500 && code != 502 && code != 522) {
		return 0, &textproto.Error{Code: code, Msg: message}
	}
	_, message, err = c.command(227, "PASV")
	if err != nil {
		return 0, err
	}
	start, end := strings.IndexByte(message, '('), strings.LastIndexByte(message, ')')
	if start < 0 || end <= start {
		return 0, textproto.ProtocolError("malformed FTP PASV response")
	}
	parts := strings.Split(message[start+1:end], ",")
	if len(parts) != 6 {
		return 0, textproto.ProtocolError("malformed FTP PASV response")
	}
	values := make([]int, 6)
	for index, part := range parts {
		value, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || value < 0 || value > 255 {
			return 0, textproto.ProtocolError("malformed FTP PASV response")
		}
		values[index] = value
	}
	// The advertised host is deliberately ignored, including loopback/private
	// addresses: a data connection always goes to the control connection's peer.
	return ftpPort(strconv.Itoa(values[4]*256 + values[5]))
}

func ftpPort(value string) (int, error) {
	port, err := strconv.Atoi(value)
	if err != nil || port < 1 || port > 65535 {
		return 0, textproto.ProtocolError("invalid FTP data port")
	}
	return port, nil
}

func (c *ftpClient) activeListener(ctx context.Context) (*net.TCPListener, error) {
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: c.local})
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		listener.Close()
		return nil, fs.ErrClosed
	}
	c.listeners[listener] = struct{}{}
	c.mu.Unlock()
	if deadline, ok := ctx.Deadline(); ok {
		if err := listener.SetDeadline(deadline); err != nil {
			c.closeListener(listener)
			return nil, err
		}
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if ip := c.local.To4(); ip != nil {
		_, _, err = c.command(200, "PORT %d,%d,%d,%d,%d,%d", ip[0], ip[1], ip[2], ip[3], port/256, port%256)
	} else {
		_, _, err = c.command(200, "EPRT |2|%s|%d|", c.local.String(), port)
	}
	if err != nil {
		c.closeListener(listener)
		return nil, err
	}
	return listener, nil
}

func (c *ftpClient) closeListener(listener net.Listener) {
	listener.Close()
	c.mu.Lock()
	delete(c.listeners, listener)
	c.mu.Unlock()
}

func (c *ftpClient) finishData(data, raw net.Conn) error {
	// TLS Close writes close_notify. Bound that final write as well as the
	// control completion reply, while keeping file-copy time itself unbounded.
	deadline := time.Now().Add(ftpOperationTimeout)
	data.SetWriteDeadline(deadline)
	closeErr := data.Close()
	c.mu.Lock()
	delete(c.sockets, raw)
	c.mu.Unlock()
	if err := c.connection.SetDeadline(deadline); err != nil {
		c.Close()
		return errors.Join(closeErr, err)
	}
	if c.controlPipe != nil {
		c.controlPipe.resetLimit()
	}
	code, message, replyErr := c.control.ReadResponse(0)
	if replyErr == nil && code != 226 && code != 250 {
		replyErr = &textproto.Error{Code: code, Msg: message}
	}
	if replyErr != nil {
		c.Close()
	}
	return errors.Join(closeErr, replyErr)
}

type ftpStream struct {
	owner               *ftpClient
	data                net.Conn
	raw                 net.Conn
	ctx                 context.Context
	write               bool
	finish              func(error) error
	mu                  sync.Mutex
	eof, active, closed bool
	ioErr               error
	once                sync.Once
	err                 error
}

func (s *ftpStream) begin() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.closed {
		return fs.ErrClosed
	}
	s.active = true
	return nil
}

func (s *ftpStream) end(err error) error {
	s.mu.Lock()
	s.active = false
	if errors.Is(err, io.EOF) {
		s.eof = true
	} else if err != nil && s.ioErr == nil {
		s.ioErr = err
	}
	s.mu.Unlock()
	if canceled := s.ctx.Err(); canceled != nil {
		return canceled
	}
	return err
}

func (s *ftpStream) Read(buffer []byte) (int, error) {
	if s.write {
		return 0, fs.ErrInvalid
	}
	if err := s.begin(); err != nil {
		return 0, err
	}
	n, err := s.data.Read(buffer)
	return n, s.end(err)
}

func (s *ftpStream) Write(buffer []byte) (int, error) {
	if !s.write {
		return 0, fs.ErrInvalid
	}
	if err := s.begin(); err != nil {
		return 0, err
	}
	n, err := s.data.Write(buffer)
	return n, s.end(err)
}

func (s *ftpStream) Close() error {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		ioErr := s.ioErr
		abort := s.active || (!s.write && !s.eof) || (s.write && ioErr != nil)
		s.mu.Unlock()
		if abort || s.ctx.Err() != nil {
			s.owner.Close()
			s.owner.closeSocket(s.raw)
			err := s.ctx.Err()
			if err == nil {
				err = ioErr
			}
			s.err = s.finish(err)
			return
		}
		s.err = s.finish(s.owner.finishData(s.data, s.raw))
	})
	return s.err
}

func (c *ftpClient) Done() <-chan struct{} { return c.done }

// Close the raw sockets rather than sending QUIT or a TLS close_notify that
// could wait on the peer. This interrupts active data/control I/O immediately.
func (c *ftpClient) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		sockets := make([]net.Conn, 0, len(c.sockets))
		for socket := range c.sockets {
			sockets = append(sockets, socket)
		}
		listeners := make([]net.Listener, 0, len(c.listeners))
		for listener := range c.listeners {
			listeners = append(listeners, listener)
		}
		stop := c.stopParent
		c.mu.Unlock()
		close(c.done)
		c.cancel()
		if stop != nil {
			stop()
		}
		var failures []error
		for _, socket := range sockets {
			if err := socket.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				failures = append(failures, err)
			}
		}
		for _, listener := range listeners {
			if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				failures = append(failures, err)
			}
		}
		c.closeErr = errors.Join(failures...)
	})
	return c.closeErr
}

func parseFTPEntry(line string, machine bool) (Entry, bool, error) {
	entry, _, skip, err := parseFTPEntryRaw(line, machine)
	return entry, skip, err
}

func parseFTPEntryRaw(line string, machine bool) (Entry, string, bool, error) {
	if strings.TrimSpace(line) == "" {
		return Entry{}, "", true, nil
	}
	var entry Entry
	var rawLink string
	var skip bool
	var err error
	if machine {
		entry, skip, err = parseMLSDEntry(line)
	} else {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "total" {
			_, err := parseFTPSize(fields[1])
			return Entry{}, "", err == nil, err
		}
		if len(fields) > 0 && strings.ContainsAny(fields[0][:1], "-dlpsbc") {
			entry, rawLink, err = parseUnixFTPEntry(line)
		} else {
			entry, err = parseDOSFTPEntry(line)
		}
	}
	if err != nil {
		return Entry{}, "", false, err
	}
	if skip || entry.Name == "." || entry.Name == ".." {
		return Entry{}, "", true, nil
	}
	if entry.Name == "" {
		return Entry{}, "", false, errors.New("FTP listing contains an empty filename")
	}
	return entry, rawLink, false, nil
}

func parseMLSDEntry(line string) (Entry, bool, error) {
	// RFC 3659 terminates the facts section with "; " before the filename,
	// allowing spaces inside fact values such as OS.unix=slink:<target>.
	sep := strings.Index(line, "; ")
	if sep < 0 {
		return Entry{}, false, errors.New("malformed FTP MLSD facts")
	}
	facts, name := line[:sep], line[sep+2:]
	values := map[string]string{}
	for _, fact := range strings.Split(facts, ";") {
		key, value, ok := strings.Cut(fact, "=")
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			return Entry{}, false, errors.New("malformed FTP MLSD fact")
		}
		key = strings.ToLower(key)
		if _, exists := values[key]; exists {
			return Entry{}, false, fmt.Errorf("duplicate FTP MLSD fact %q", key)
		}
		values[key] = value
	}
	entry := Entry{Name: name}
	kind := strings.ToLower(values["type"])
	var specialMode fs.FileMode
	switch {
	case kind == "cdir" || kind == "pdir":
		return Entry{}, true, nil
	case kind == "file":
	case kind == "dir":
		entry.Directory = true
	case kind == "slink" || kind == "symlink" || kind == "os.unix=slink" || kind == "os.unix=symlink":
		entry.Symlink = true
	case strings.HasPrefix(kind, "os.unix=slink:") || strings.HasPrefix(kind, "os.unix=symlink:"):
		entry.Symlink = true
	case kind == "os.unix=fifo":
		specialMode = fs.ModeNamedPipe
	case kind == "os.unix=socket":
		specialMode = fs.ModeSocket
	case kind == "os.unix=blk" || kind == "os.unix=block" || strings.HasPrefix(kind, "os.unix=blk-") || strings.HasPrefix(kind, "os.unix=blk:"):
		specialMode = fs.ModeDevice
	case kind == "os.unix=chr" || kind == "os.unix=char" || strings.HasPrefix(kind, "os.unix=chr-") || strings.HasPrefix(kind, "os.unix=chr:"):
		specialMode = fs.ModeDevice | fs.ModeCharDevice
	default:
		return Entry{}, false, fmt.Errorf("unsupported FTP MLSD entry type %q", values["type"])
	}
	if size, ok := values["size"]; ok {
		var err error
		entry.Size, err = parseFTPSize(size)
		if err != nil {
			return Entry{}, false, err
		}
	} else if kind == "file" {
		entry.Size = -1
	}
	if modified, ok := values["modify"]; ok {
		var err error
		entry.Modified, err = parseMLSDTime(modified)
		if err != nil {
			return Entry{}, false, err
		}
	}
	if value, ok := values["unix.mode"]; ok {
		value = strings.TrimPrefix(strings.ToLower(value), "0o")
		bits, err := strconv.ParseUint(value, 8, 32)
		if err != nil {
			return Entry{}, false, fmt.Errorf("invalid FTP Unix mode: %w", err)
		}
		entry.Mode, entry.ModeKnown = unixFTPMode(uint32(bits))|specialMode, true
		if entry.Directory {
			entry.Mode |= fs.ModeDir
		}
		if entry.Symlink {
			entry.Mode |= fs.ModeSymlink
		}
		entry.Permissions = entry.Mode.String()
	} else if specialMode != 0 {
		entry.Mode, entry.ModeKnown = specialMode, true
	}
	owner, group := values["unix.ownername"], values["unix.groupname"]
	if owner == "" {
		owner = values["unix.uid"]
	}
	if owner == "" {
		owner = values["unix.owner"]
	}
	if group == "" {
		group = values["unix.gid"]
	}
	if group == "" {
		group = values["unix.group"]
	}
	entry.Owner = owner
	if group != "" {
		entry.Owner += ":" + group
	}
	return entry, false, nil
}

func parseMLSDTime(value string) (time.Time, error) {
	if len(value) < 14 || !ftpDigits(value[:14]) {
		return time.Time{}, errors.New("invalid FTP MLSD modification time")
	}
	if len(value) > 14 && (value[14] != '.' || !ftpDigits(value[15:])) {
		return time.Time{}, errors.New("invalid FTP MLSD fractional modification time")
	}
	modified, err := time.Parse("20060102150405", value)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse FTP MLSD modification time: %w", err)
	}
	return modified, nil
}

func parseUnixFTPEntry(line string) (Entry, string, error) {
	fields, name, ok := ftpListingFields(line, 8)
	if !ok {
		return Entry{}, "", errors.New("malformed Unix FTP LIST entry")
	}
	mode := fields[0]
	if len(mode) == 11 && strings.ContainsAny(mode[10:], "+.@") {
		mode = mode[:10]
	}
	if len(mode) != 10 {
		return Entry{}, "", errors.New("invalid Unix FTP LIST mode")
	}
	for _, permission := range mode[1:] {
		if !strings.ContainsRune("rwxstST-", permission) {
			return Entry{}, "", errors.New("invalid Unix FTP LIST permissions")
		}
	}
	if _, err := parseFTPSize(fields[1]); err != nil {
		return Entry{}, "", fmt.Errorf("parse Unix FTP LIST link count: %w", err)
	}
	var size int64
	dateIndex := 5
	if mode[0] == 'b' || mode[0] == 'c' {
		major, minor, found := strings.Cut(fields[4], ",")
		if !found {
			return Entry{}, "", errors.New("invalid Unix FTP LIST device numbers")
		}
		if minor == "" {
			fields, name, ok = ftpListingFields(line, 9)
			if !ok {
				return Entry{}, "", errors.New("malformed Unix FTP LIST device entry")
			}
			minor, dateIndex = fields[5], 6
		}
		if _, err := parseFTPSize(major); err != nil {
			return Entry{}, "", fmt.Errorf("parse Unix FTP LIST device major: %w", err)
		}
		if _, err := parseFTPSize(minor); err != nil {
			return Entry{}, "", fmt.Errorf("parse Unix FTP LIST device minor: %w", err)
		}
	} else {
		var err error
		size, err = parseFTPSize(fields[4])
		if err != nil {
			return Entry{}, "", err
		}
	}
	modified, err := parseUnixFTPTime(fields[dateIndex], fields[dateIndex+1], fields[dateIndex+2])
	if err != nil {
		return Entry{}, "", err
	}
	entry := Entry{Name: name, Size: size, Modified: modified, Permissions: mode, Owner: fields[2] + ":" + fields[3]}
	entry.Mode, entry.ModeKnown = symbolicFTPMode(mode), true
	rawLink := ""
	switch mode[0] {
	case '-':
	case 'd':
		entry.Directory = true
	case 'l':
		entry.Symlink = true
		rawLink = name
		if before, _, found := strings.Cut(entry.Name, " -> "); found {
			entry.Name = before
		}
	case 'p', 's', 'b', 'c':
	default:
		return Entry{}, "", errors.New("unsupported Unix FTP LIST entry type")
	}
	return entry, rawLink, nil
}

func parseUnixFTPTime(month, day, clockOrYear string) (time.Time, error) {
	return parseUnixFTPTimeAt(month, day, clockOrYear, time.Now().UTC())
}

func parseUnixFTPTimeAt(month, day, clockOrYear string, now time.Time) (time.Time, error) {
	if month == "" || day == "" || clockOrYear == "" ||
		strings.ContainsAny(month, " \t\r\n\v\f") ||
		strings.ContainsAny(day, " \t\r\n\v\f") ||
		strings.ContainsAny(clockOrYear, " \t\r\n\v\f") {
		return time.Time{}, errors.New("invalid Unix FTP LIST timestamp")
	}
	if !strings.Contains(clockOrYear, ":") {
		if len(clockOrYear) != 4 || !ftpDigits(clockOrYear) {
			return time.Time{}, errors.New("invalid Unix FTP LIST year")
		}
		value, err := time.Parse("Jan 2 2006", month+" "+day+" "+clockOrYear)
		if err != nil {
			return time.Time{}, fmt.Errorf("parse Unix FTP LIST date: %w", err)
		}
		return value, nil
	}
	// LIST has no timezone or year for recent entries. Infer the closest year
	// within ±6 months and handle Feb 29 when the current year is non-leap.
	layout := "Jan 2 2006 15:04"
	if len(clockOrYear) == 8 {
		layout += ":05"
	}
	years := []int{now.Year()}
	if strings.EqualFold(month, "Feb") && strings.TrimLeft(day, "0") == "29" {
		years = append(years, now.Year()-1, now.Year()+1)
	}
	var value time.Time
	var err error
	for _, year := range years {
		value, err = time.Parse(layout, month+" "+day+" "+strconv.Itoa(year)+" "+clockOrYear)
		if err == nil {
			break
		}
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("parse Unix FTP LIST time: %w", err)
	}
	if value.Year() == now.Year() && !(value.Month() == time.February && value.Day() == 29) {
		if !value.Before(now.AddDate(0, 6, 0)) {
			value = value.AddDate(-1, 0, 0)
		} else if value.Before(now.AddDate(0, -6, 0)) {
			value = value.AddDate(1, 0, 0)
		}
	}
	return value, nil
}

func parseDOSFTPEntry(line string) (Entry, error) {
	fields, name, ok := ftpListingFields(line, 3)
	if !ok {
		return Entry{}, errors.New("unsupported FTP LIST entry format")
	}
	var modified time.Time
	var err error
	for _, layout := range []string{
		"01-02-06 03:04PM", "2006-01-02 15:04",
		"01-02-2006 03:04PM", "01-02-2006 15:04",
	} {
		modified, err = time.Parse(layout, fields[0]+" "+strings.ToUpper(fields[1]))
		if err == nil {
			break
		}
	}
	if err != nil {
		return Entry{}, fmt.Errorf("parse DOS FTP LIST date: %w", err)
	}
	entry := Entry{Name: name, Modified: modified}
	if strings.EqualFold(fields[2], "<DIR>") {
		entry.Directory = true
		return entry, nil
	}
	entry.Size, err = parseFTPSize(fields[2])
	if err != nil {
		return Entry{}, err
	}
	return entry, nil
}

func ftpListingFields(line string, count int) ([]string, string, bool) {
	fields := make([]string, 0, count)
	for len(fields) < count {
		line = strings.TrimLeft(line, " \t")
		end := strings.IndexAny(line, " \t")
		if end < 0 {
			return nil, "", false
		}
		fields = append(fields, line[:end])
		line = line[end:]
	}
	name := line[1:]
	return fields, name, name != ""
}

func parseFTPSize(value string) (int64, error) {
	if !ftpDigits(value) {
		return 0, errors.New("invalid FTP listing size")
	}
	size, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse FTP listing size: %w", err)
	}
	return size, nil
}

func ftpDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func unixFTPMode(bits uint32) fs.FileMode {
	mode := fs.FileMode(bits & 0777)
	if bits&04000 != 0 {
		mode |= fs.ModeSetuid
	}
	if bits&02000 != 0 {
		mode |= fs.ModeSetgid
	}
	if bits&01000 != 0 {
		mode |= fs.ModeSticky
	}
	return mode
}

func symbolicFTPMode(text string) fs.FileMode {
	mode := fs.FileMode(0)
	for i, bit := range []fs.FileMode{0400, 0200, 0100, 0040, 0020, 0010, 0004, 0002, 0001} {
		value := text[i+1]
		if value != '-' && value != 'S' && value != 'T' {
			mode |= bit
		}
	}
	if strings.ContainsAny(text[3:4], "sS") {
		mode |= fs.ModeSetuid
	}
	if strings.ContainsAny(text[6:7], "sS") {
		mode |= fs.ModeSetgid
	}
	if strings.ContainsAny(text[9:10], "tT") {
		mode |= fs.ModeSticky
	}
	switch text[0] {
	case 'd':
		mode |= fs.ModeDir
	case 'l':
		mode |= fs.ModeSymlink
	case 'p':
		mode |= fs.ModeNamedPipe
	case 's':
		mode |= fs.ModeSocket
	case 'b':
		mode |= fs.ModeDevice
	case 'c':
		mode |= fs.ModeDevice | fs.ModeCharDevice
	}
	return mode
}

// LIST's filename column is not standardized. NLST supplies the authoritative
// names so padding can never silently change the path used by an operation.
func (c *ftpClient) listNames(ctx context.Context, directory string) ([]string, error) {
	data, raw, err := c.openData(ctx, "NLST", "-a", 0, false)
	if err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) && (unsupportedFTPCommand(err) || reply.Code == 501 || reply.Code == 550 || reply.Code == 450) {
			// NLST's flags are not standardized. A plain response is accepted
			// only when it accounts for every LIST -a entry below.
			data, raw, err = c.openData(ctx, "NLST", "", 0, false)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("read exact FTP filenames: %w", err)
	}
	limited := &io.LimitedReader{R: data, N: maxFTPListingBytes + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	names := []string{}
	var parseErr error
	for scanner.Scan() {
		if limited.N == 0 {
			parseErr = errors.New("FTP NLST listing exceeds size limit")
			break
		}
		name := scanner.Text()
		prefix := strings.TrimSuffix(directory, "/") + "/"
		if strings.HasPrefix(name, prefix) {
			name = strings.TrimPrefix(name, prefix)
		} else if strings.HasPrefix(name, "./") {
			name = name[2:]
		}
		name, err = c.codec.decode(name)
		if err != nil {
			parseErr = err
			break
		}
		if name == "." || name == ".." {
			continue
		}
		if !validEntryName(name) || invalidFTPArgument(name) {
			parseErr = errors.New("FTP NLST returned an invalid filename")
			break
		}
		if len(names) >= maxFTPListingEntries {
			parseErr = errors.New("FTP NLST listing exceeds entry limit")
			break
		}
		names = append(names, name)
	}
	if parseErr == nil && limited.N == 0 {
		parseErr = errors.New("FTP NLST listing exceeds size limit")
	}
	if parseErr == nil {
		parseErr = scanner.Err()
	}
	if parseErr != nil {
		c.closeSocket(raw)
		c.Close()
		return nil, parseErr
	}
	if err := c.finishData(data, raw); err != nil {
		return nil, err
	}
	return names, nil
}

func reconcileFTPNames(entries []Entry, rawLinks, names []string) ([]Entry, error) {
	remaining := map[string]bool{}
	for _, name := range names {
		if remaining[name] {
			return nil, errors.New("FTP returned duplicate filenames")
		}
		remaining[name] = true
	}
	matched := make([]bool, len(entries))
	// Resolve exact matches before considering symlink arrows or DOS padding.
	for i := range entries {
		if entries[i].ModeKnown && remaining[entries[i].Name] {
			matched[i] = true
			delete(remaining, entries[i].Name)
		}
	}
	// Unix symlink names containing " -> " are split too early by Cut; recover
	// them unambiguously against NLST when only one remaining name prefixes rawLink.
	for i := range entries {
		if matched[i] || !entries[i].Symlink || i >= len(rawLinks) || rawLinks[i] == "" {
			continue
		}
		candidate := ""
		for name := range remaining {
			if !strings.HasPrefix(rawLinks[i], name+" -> ") {
				continue
			}
			if candidate != "" {
				return nil, errors.New("FTP LIST symlink name is ambiguous; refusing to guess an operation path")
			}
			candidate = name
		}
		if candidate != "" {
			entries[i].Name = candidate
			matched[i] = true
			delete(remaining, candidate)
		}
	}
	for i := range entries {
		if matched[i] {
			continue
		}
		candidate := ""
		for name := range remaining {
			if strings.TrimLeft(entries[i].Name, " \t") != strings.TrimLeft(name, " \t") {
				continue
			}
			if candidate != "" {
				return nil, errors.New("FTP LIST filename padding is ambiguous; refusing to guess an operation path")
			}
			candidate = name
		}
		if candidate == "" {
			return nil, errors.New("FTP LIST and NLST filenames differ; refresh the directory")
		}
		entries[i].Name = candidate
		delete(remaining, candidate)
	}
	if len(remaining) != 0 {
		return nil, errors.New("FTP LIST omitted entries present in NLST")
	}
	return entries, nil
}

func (c *ftpClient) directoryEntry(wire, name string, entries []Entry) (Entry, error) {
	var aliases []Entry
	for _, entry := range entries {
		if entry.Name == name {
			return entry, nil
		}
		if sameRenameSpelling(entry.Name, name) {
			aliases = append(aliases, entry)
		}
	}
	if len(aliases) == 0 {
		return Entry{}, fs.ErrNotExist
	}
	// A listing's spelling does not reveal the server filesystem's comparison
	// rules. Query this exact path before treating an equivalent name as absent.
	code, message, err := c.command(0, "MLST %s", wire)
	if err != nil {
		return Entry{}, err
	}
	if unsupportedFTPCommand(&textproto.Error{Code: code, Msg: message}) {
		if len(aliases) != 1 || aliases[0].Symlink {
			return Entry{}, errors.New("FTP server cannot safely resolve this equivalent filename")
		}
		verb, expected := "SIZE", 213
		if aliases[0].Directory {
			verb, expected = "CWD", 250
		}
		code, message, err = c.command(0, verb+" %s", wire)
		if err != nil {
			return Entry{}, err
		}
		if code != expected {
			return Entry{}, normalizeFTPError(&textproto.Error{Code: code, Msg: message})
		}
	} else if code != 250 {
		return Entry{}, normalizeFTPError(&textproto.Error{Code: code, Msg: message})
	}
	if len(aliases) != 1 {
		return Entry{}, errors.New("FTP server returned ambiguous equivalent filenames")
	}
	// Keep the listing's Lstat metadata; SIZE/CWD only confirmed path existence.
	return aliases[0], nil
}

func (c *ftpClient) Chmod(ctx context.Context, name string, mode fs.FileMode) error {
	wire, err := c.wirePath(name)
	if err != nil {
		return err
	}
	bits := uint32(mode.Perm())
	if mode&fs.ModeSetuid != 0 {
		bits |= 04000
	}
	if mode&fs.ModeSetgid != 0 {
		bits |= 02000
	}
	if mode&fs.ModeSticky != 0 {
		bits |= 01000
	}
	return c.run(ctx, func(opCtx context.Context) error {
		wire, err := c.absolutePath(wire)
		if err != nil {
			return err
		}
		if entry, statErr := c.statAbsolute(opCtx, wire); statErr == nil && entry.Symlink {
			return errors.New("FTP chmod refuses symbolic links")
		}
		_, _, err = c.command(200, "SITE CHMOD %04o %s", bits, wire)
		return err
	})
}

func (c *ftpClient) MkdirPrivate(ctx context.Context, name string) (created bool, result error) {
	wire, err := c.wirePath(name)
	if err != nil {
		return false, err
	}
	err = c.run(ctx, func(opCtx context.Context) error {
		var err error
		wire, err = c.absolutePath(wire)
		if err != nil {
			return err
		}
		if _, _, err = c.command(257, "MKD %s", wire); err != nil {
			return err
		}
		created = true
		if _, _, err = c.command(200, "SITE CHMOD 0700 %s", wire); err != nil {
			return fmt.Errorf("restrict FTP staging directory: %w", err)
		}
		parent, base := path.Split(wire)
		entries, err := c.readDirectory(opCtx, parent)
		if err != nil {
			return err
		}
		decoded, err := c.codec.decode(base)
		if err != nil {
			return err
		}
		entry, err := c.directoryEntry(wire, decoded, entries)
		if err != nil {
			return err
		}
		if !entry.ModeKnown {
			// MLSD may omit unix.mode. Reuse the exact-name reconciliation for
			// a parent LIST; a DOS listing still cannot prove private Unix mode.
			if _, _, err := c.command(250, "CWD %s", parent); err != nil {
				return err
			}
			listed, rawLinks, err := c.readDirectoryListing(opCtx)
			if err != nil {
				return err
			}
			names, err := c.listNames(opCtx, parent)
			if err != nil {
				var reply *textproto.Error
				if len(listed) == 0 && errors.As(err, &reply) && (reply.Code == 550 || reply.Code == 450) {
					names = nil
					err = nil
				} else {
					return err
				}
			}
			entries, err = reconcileFTPNames(listed, rawLinks, names)
			if err != nil {
				return err
			}
			entry, err = c.directoryEntry(wire, decoded, entries)
			if err != nil {
				return err
			}
		}
		if !entry.Directory || entry.Symlink || !entry.ModeKnown || entry.Mode.Perm() != 0700 ||
			entry.Mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
			return errors.New("FTP server did not confirm a private 0700 staging directory")
		}
		return nil
	})
	return created, err
}

func (c *ftpClient) ResolveDirectory(ctx context.Context, name string) (string, error) {
	wire, err := c.wirePath(name)
	if err != nil {
		return "", err
	}
	var resolved string
	err = c.run(ctx, func(context.Context) error {
		wire, err := c.absolutePath(wire)
		if err != nil {
			return err
		}
		if _, _, err := c.command(250, "CWD %s", wire); err != nil {
			var reply *textproto.Error
			if errors.As(err, &reply) && reply.Code == 550 {
				if strings.Contains(strings.ToLower(reply.Msg), "not a directory") {
					return ErrNotDirectory
				}
				// Some servers use the same 550 text for files and denied folders.
				// Following SIZE is only for this explicit browse action, never Stat.
				code, message, sizeErr := c.command(0, "SIZE %s", wire)
				if sizeErr != nil {
					return sizeErr
				}
				if code == 213 {
					return ErrNotDirectory
				}
				if code == 421 {
					return &textproto.Error{Code: code, Msg: message}
				}
			}
			return err
		}
		_, message, err := c.command(257, "PWD")
		if err != nil {
			return err
		}
		wire, err = c.parseFTPPWD(message)
		if err != nil {
			return err
		}
		resolved, err = c.codec.decode(wire)
		return err
	})
	return resolved, err
}
