package fileclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"time"

	"github.com/pkg/sftp"
)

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

func (c *sftpClient) OpenPrivateWrite(
	ctx context.Context, name string, offset int64, truncate, create bool,
) (io.WriteCloser, bool, error) {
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
