package transfer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"io/fs"
	"math"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
)

// stageHandle opens writes against a prepared staging target, hiding whether the
// underlying protocol requires OpenPrivateWrite, atomic O_EXCL creation, or plain OpenWrite.
type stageHandle interface {
	OpenWrite(ctx context.Context, name string, offset int64, truncate, createNew bool) (io.WriteCloser, error)
	IsPrivate() bool
}

// stageBackend isolates protocol-specific staging, permission preservation,
// uncertain-commit recovery probes, and cleanup validation across Local, SFTP, and FTP.
type stageBackend interface {
	Prepare(ctx context.Context, job *Job, node *Node, run *Run) (stageHandle, error)
	PreservePermissions(ctx context.Context, node *Node, current fileclient.Entry, exists bool) error
	CheckRecoverStage(ctx context.Context, node *Node) (fileclient.Entry, bool, error)
	// ReconcileSurvivingStage reports whether a surviving temporary file proves
	// the interrupted rename did not replace destination and should retry from PhaseStaged.
	ReconcileSurvivingStage(ctx context.Context, node *Node, partial, destination fileclient.Entry) (bool, error)
	PrepareCleanup(ctx context.Context, root *Node) (map[string]bool, error)
	CleanupStageDirectory(ctx context.Context, job *Job, node *Node) error
}

func newStageBackend(target fileclient.Client) stageBackend {
	if stager, ok := target.(fileclient.PrivateStageDirectory); ok {
		writer, _ := target.(fileclient.PrivateStageWriter)
		return sftpStageBackend{target: target, stager: stager, writer: writer}
	}
	if identity, ok := target.(fileclient.FileIdentity); ok {
		return localStageBackend{target: target, identity: identity}
	}
	maker, _ := target.(fileclient.PrivateDirectoryMaker)
	return ftpStageBackend{target: target, maker: maker}
}

type plainStageHandle struct {
	target    fileclient.Client
	exclusive bool
}

func (h plainStageHandle) IsPrivate() bool { return false }

func (h plainStageHandle) OpenWrite(ctx context.Context, name string, offset int64, truncate, createNew bool) (io.WriteCloser, error) {
	if h.exclusive && createNew && offset == 0 {
		if ew, ok := h.target.(fileclient.ExclusiveWriter); ok {
			return ew.OpenCreateExclusive(ctx, name)
		}
	}
	return h.target.OpenWrite(ctx, name, offset, truncate)
}

type sftpPrivateStageHandle struct {
	writer fileclient.PrivateStageWriter
}

func (h sftpPrivateStageHandle) IsPrivate() bool { return true }

func (h sftpPrivateStageHandle) OpenWrite(ctx context.Context, name string, offset int64, truncate, _ bool) (io.WriteCloser, error) {
	output, _, err := h.writer.OpenPrivateWrite(ctx, name, offset, truncate, false)
	return output, err
}

// --- Local backend (FileIdentity + OS-rooted atomic rename/exclusive create) ---

type localStageBackend struct {
	target   fileclient.Client
	identity fileclient.FileIdentity
}

func (b localStageBackend) Prepare(ctx context.Context, job *Job, node *Node, _ *Run) (stageHandle, error) {
	private, err := needsPrivateStage(job, node)
	if err != nil {
		return nil, err
	}
	if private {
		return nil, errcode.Errorf("messageThisConnectionCannotSafelyCreateAPrivateTemporaryFileBeforeUploadingOverwritingThe", node.Destination)
	}
	if node.Temporary != "" {
		if stageNeedsReadAccess(node) {
			if err := restoreStageRead(ctx, b.target, node); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
		return plainStageHandle{target: b.target, exclusive: true}, nil
	}
	if err := allocateNonPrivateStage(ctx, b.target, job, node); err != nil {
		return nil, err
	}
	return plainStageHandle{target: b.target, exclusive: true}, nil
}

func (b localStageBackend) PreservePermissions(ctx context.Context, node *Node, current fileclient.Entry, exists bool) error {
	return preservePermissionsCommon(ctx, b.target, node, current, exists, false, nil)
}

func (b localStageBackend) CheckRecoverStage(ctx context.Context, node *Node) (fileclient.Entry, bool, error) {
	partial, exists, err := statRecoverStage(ctx, b.target, node, func() error {
		return checkPlainStageDirectory(ctx, b.target, node)
	})
	if err != nil || !exists {
		return partial, exists, err
	}
	if stageNeedsReadAccess(node) && partial.Mode == 0600 {
		if !matchesStageBaseline(node, partial) {
			return partial, false, errcode.New("messageTheVerifiedStagedFileHasChanged")
		}
		recordPrivateStageMode(node)
	}
	return partial, true, nil
}

func (b localStageBackend) ReconcileSurvivingStage(ctx context.Context, node *Node, _, destination fileclient.Entry) (bool, error) {
	if node.Approved == nil {
		same, err := b.identity.SameFile(ctx, node.Temporary, node.Destination)
		if err != nil {
			return false, err
		}
		if !same {
			// Distinct inode means the NoReplace commit did not succeed; let
			// normal conflict handling decide instead of adopting an unrelated file.
			return true, nil
		}
	}
	if isApprovedWriteOnlyDestination(node, destination) {
		return true, nil
	}
	return false, nil
}

func (b localStageBackend) PrepareCleanup(_ context.Context, _ *Node) (map[string]bool, error) {
	return map[string]bool{}, nil
}

func (b localStageBackend) CleanupStageDirectory(ctx context.Context, job *Job, node *Node) error {
	return cleanupStageDirectoryCommon(ctx, b.target, job, node, nil)
}

// --- SFTP backend (PrivateStageDirectory + PrivateStageWriter + group/owner checks) ---

type sftpStageBackend struct {
	target fileclient.Client
	stager fileclient.PrivateStageDirectory
	writer fileclient.PrivateStageWriter
}

func (b sftpStageBackend) Prepare(ctx context.Context, job *Job, node *Node, run *Run) (stageHandle, error) {
	private, err := needsPrivateStage(job, node)
	if err != nil {
		return nil, err
	}
	writer := b.writer
	if !private {
		writer = nil
	}

	if node.StageDirectory != "" {
		err := b.checkStageDirectory(ctx, node)
		switch {
		case errors.Is(err, fileclient.ErrStageAbsent):
			dir, part := node.StageDirectory, node.Temporary
			if part != "" {
				job.forgetTemporary(node, part)
			}
			job.forgetTemporary(node, dir)
		case errors.Is(err, fileclient.ErrPendingStageFile):
			if err := b.target.Remove(ctx, Join(true, node.StageDirectory, "content"), false); err != nil {
				return nil, err
			}
		case err != nil:
			return nil, err
		}
	}

	if private && node.Temporary != "" {
		if writer == nil && node.StageDirectory == "" {
			return nil, errcode.New("messageThePreviousTemporaryFileIsOutsideThePrivateDirectoryTheRestrictedDestinationCannot")
		}
		if writer != nil {
			if node.StageDirectory == "" {
				err := b.checkLegacyStage(ctx, node)
				if err == nil && stagedAtFinalMode(node) && !stageNeedsReadAccess(node) {
					// The next step reads back the full checkpoint. Reuse a verified
					// finished part without reopening it for writes or changing its mode.
					return sftpPrivateStageHandle{writer: writer}, nil
				}
				if err == nil && stageNeedsReadAccess(node) {
					if err := restoreStageRead(ctx, b.target, node); err != nil {
						return nil, err
					}
				}
				if err != nil && !errors.Is(err, fileclient.ErrStageAbsent) {
					return nil, err
				}
			}
			output, _, err := writer.OpenPrivateWrite(ctx, node.Temporary, 0, false, false)
			if err == nil {
				recordPrivateStageMode(node)
				return sftpPrivateStageHandle{writer: writer}, output.Close()
			}
			if !errors.Is(err, fileclient.ErrStageAbsent) {
				return nil, err
			}
			job.forgetTemporary(node, node.Temporary)
		}
	}
	if node.Temporary != "" {
		if stageNeedsReadAccess(node) {
			if err := restoreStageRead(ctx, b.target, node); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
		return plainStageHandle{target: b.target, exclusive: true}, nil
	}
	if !private {
		if err := allocateNonPrivateStage(ctx, b.target, job, node); err != nil {
			return nil, err
		}
		return plainStageHandle{target: b.target, exclusive: true}, nil
	}
	if err := allocatePrivateStageDirectory(ctx, b.stager, job, node, run); err != nil {
		return nil, err
	}
	name := Join(!job.SourceRemote, node.StageDirectory, "content")
	if writer != nil {
		file, created, err := writer.OpenPrivateWrite(ctx, name, 0, false, true)
		if created {
			node.Temporary = name
			job.Temporary[name] = struct{}{}
		}
		if err != nil {
			return nil, err
		}
		return sftpPrivateStageHandle{writer: writer}, file.Close()
	}
	node.Temporary = name
	job.Temporary[name] = struct{}{}
	return plainStageHandle{target: b.target, exclusive: true}, nil
}

func (b sftpStageBackend) PreservePermissions(ctx context.Context, node *Node, current fileclient.Entry, exists bool) error {
	verifyOwner := current.Mode.Perm()&0044 != 0044
	var preserveGroup func() error
	if verifyOwner {
		preserveGroup = func() error {
			return b.stager.PreserveStageGroup(ctx, node.Temporary, node.Destination)
		}
	}
	return preservePermissionsCommon(ctx, b.target, node, current, exists, verifyOwner, preserveGroup)
}

func (b sftpStageBackend) CheckRecoverStage(ctx context.Context, node *Node) (fileclient.Entry, bool, error) {
	partial, exists, err := statRecoverStage(ctx, b.target, node, func() error {
		return b.checkStageDirectory(ctx, node)
	})
	if err != nil || !exists {
		return partial, exists, err
	}
	if stageNeedsReadAccess(node) && partial.Mode == 0600 {
		if node.StageDirectory == "" {
			if err := b.checkLegacyStage(ctx, node); err != nil {
				return partial, false, err
			}
		}
		if !matchesStageBaseline(node, partial) {
			return partial, false, errcode.New("messageTheVerifiedStagedFileHasChanged")
		}
		recordPrivateStageMode(node)
	}
	return partial, true, nil
}

func (b sftpStageBackend) ReconcileSurvivingStage(_ context.Context, node *Node, _, destination fileclient.Entry) (bool, error) {
	if node.Approved == nil {
		// SFTP rename consumes the stage on success; a surviving stage proves
		// the destination was not replaced by this commit.
		return true, nil
	}
	if isApprovedWriteOnlyDestination(node, destination) {
		return true, nil
	}
	return false, nil
}

// Validate the whole manifest before removing any pending empty create slots.
func (b sftpStageBackend) PrepareCleanup(ctx context.Context, root *Node) (map[string]bool, error) {
	absent := make(map[string]bool)
	var pending []string
	if err := b.checkCleanupStages(ctx, root, absent, &pending); err != nil {
		return nil, err
	}
	for _, slot := range pending {
		if err := b.target.Remove(ctx, slot, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return absent, nil
}

func (b sftpStageBackend) CleanupStageDirectory(ctx context.Context, job *Job, node *Node) error {
	return cleanupStageDirectoryCommon(ctx, b.target, job, node, func(name string) error {
		return b.stager.CheckPrivateDirectory(ctx, name, fileclient.StageRemoveEmpty)
	})
}

func (b sftpStageBackend) checkStageDirectory(ctx context.Context, node *Node) error {
	use := fileclient.StageWithContent
	if node.Temporary == "" {
		use = fileclient.StageCreatePending
		if node.StageSetupFailed {
			use = fileclient.StageEmpty
		}
	}
	return b.stager.CheckPrivateDirectory(ctx, node.StageDirectory, use)
}

func (b sftpStageBackend) checkLegacyStage(ctx context.Context, node *Node) error {
	var finalMode fs.FileMode
	if stagedAtFinalMode(node) {
		finalMode = node.Staged.Mode
	}
	if err := b.stager.CheckLegacyStage(ctx, node.Temporary, finalMode); err != nil {
		return err
	}
	if node.Staged == nil && node.Partial == nil {
		return nil
	}
	entry, err := b.target.Stat(ctx, node.Temporary)
	if err != nil {
		return err
	}
	if !matchesStageBaseline(node, entry) {
		return errcode.Errorf("messageTheRecordedPartialFileHasChanged", node.Temporary)
	}
	return nil
}

func (b sftpStageBackend) checkCleanupStages(ctx context.Context, node *Node, absent map[string]bool, pending *[]string) error {
	if node == nil {
		return nil
	}
	var err error
	switch {
	case node.StageDirectory != "":
		use := fileclient.StageWithContent
		if node.Temporary == "" {
			use = fileclient.StageCancelPending
			if node.Done || node.Skipped || node.StageSetupFailed {
				use = fileclient.StageRemoveEmpty
			}
		}
		err = b.stager.CheckPrivateDirectory(ctx, node.StageDirectory, use)
		if errors.Is(err, fileclient.ErrPendingStageFile) {
			*pending = append(*pending, Join(true, node.StageDirectory, "content"))
			err = nil
		}
		if errors.Is(err, fileclient.ErrStageAbsent) {
			absent[node.StageDirectory] = true
			if node.Temporary != "" {
				absent[node.Temporary] = true
			}
			err = nil
		}
	case node.Temporary != "" && node.Approved != nil && node.Approved.Mode.Perm()&0044 != 0044:
		err = b.checkLegacyStage(ctx, node)
		if errors.Is(err, fileclient.ErrStageAbsent) {
			absent[node.Temporary] = true
			err = nil
		}
	}
	if err == nil && node.Temporary != "" && !absent[node.Temporary] && (node.StageDirectory != "" || node.Approved != nil && node.Approved.Mode.Perm()&0044 != 0044) {
		entry, statErr := b.target.Stat(ctx, node.Temporary)
		switch {
		case errors.Is(statErr, fs.ErrNotExist):
			absent[node.Temporary] = true
		case statErr != nil:
			err = statErr
		case !matchesStageBaseline(node, entry):
			err = errcode.New("messageTheTemporaryFileWasReplacedDeletionBlocked")
		case node.Checkpoint != nil && node.Checkpoint.Offset > 0:
			if entry.Size < node.Checkpoint.Offset {
				err = errcode.New("messageTheTemporaryFileWasReplacedDeletionBlocked")
			} else {
				if stageNeedsReadAccess(node) {
					err = restoreStageRead(ctx, b.target, node)
					entry.Mode = 0600
				}
				if err == nil {
					_, _, err = verifiedTransferPrefix(ctx, b.target, node.Temporary, entry, node.Checkpoint, entry.Size)
				}
			}
		case node.Checkpoint != nil && node.Checkpoint.Offset == 0:
			if node.Checkpoint.Digest != emptySHA256Hex {
				err = errcode.New("messageInvalidTransferPrefixCheckpoint")
			} else if entry.Symlink || entry.Directory || entry.Size < 0 || entry.Size > node.Entry.Size || entry.ModeKnown && !entry.Mode.IsRegular() {
				err = errcode.New("messageTheTemporaryFileWasReplacedDeletionBlocked")
			}
		case entry.Size != 0:
			err = errcode.New("messageTheStagedFileHasNoVerifiableCheckpoint")
		}
	}
	if err != nil {
		return err
	}
	for _, child := range node.Children {
		if err := b.checkCleanupStages(ctx, child, absent, pending); err != nil {
			return err
		}
	}
	return nil
}

// --- FTP / generic backend (best-effort staging and optional PrivateDirectoryMaker) ---

type ftpStageBackend struct {
	target fileclient.Client
	maker  fileclient.PrivateDirectoryMaker
}

func (b ftpStageBackend) Prepare(ctx context.Context, job *Job, node *Node, run *Run) (stageHandle, error) {
	private, err := needsPrivateStage(job, node)
	if err != nil {
		return nil, err
	}
	if private && b.maker == nil {
		return nil, errcode.Errorf("messageThisConnectionCannotSafelyCreateAPrivateTemporaryFileBeforeUploadingOverwritingThe", node.Destination)
	}
	if node.StageDirectory != "" {
		err := checkPlainStageDirectory(ctx, b.target, node)
		switch {
		case errors.Is(err, fileclient.ErrStageAbsent):
			dir, part := node.StageDirectory, node.Temporary
			if part != "" {
				job.forgetTemporary(node, part)
			}
			job.forgetTemporary(node, dir)
		case err != nil:
			return nil, err
		}
	}
	if private && node.Temporary != "" && node.StageDirectory == "" {
		return nil, errcode.New("messageThePreviousTemporaryFileIsOutsideThePrivateDirectoryTheRestrictedDestinationCannot")
	}
	if node.Temporary != "" {
		if stageNeedsReadAccess(node) {
			if err := restoreStageRead(ctx, b.target, node); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
		return plainStageHandle{target: b.target}, nil
	}
	if !private {
		if err := allocateNonPrivateStage(ctx, b.target, job, node); err != nil {
			return nil, err
		}
		return plainStageHandle{target: b.target}, nil
	}
	if err := allocatePrivateStageDirectory(ctx, b.maker, job, node, run); err != nil {
		return nil, err
	}
	name := Join(!job.SourceRemote, node.StageDirectory, "content")
	node.Temporary = name
	job.Temporary[name] = struct{}{}
	return plainStageHandle{target: b.target}, nil
}

func (b ftpStageBackend) PreservePermissions(ctx context.Context, node *Node, current fileclient.Entry, exists bool) error {
	return preservePermissionsCommon(ctx, b.target, node, current, exists, false, nil)
}

func (b ftpStageBackend) CheckRecoverStage(ctx context.Context, node *Node) (fileclient.Entry, bool, error) {
	return statRecoverStage(ctx, b.target, node, func() error {
		return checkPlainStageDirectory(ctx, b.target, node)
	})
}

func (b ftpStageBackend) ReconcileSurvivingStage(_ context.Context, _ *Node, _, _ fileclient.Entry) (bool, error) {
	return false, nil
}

func (b ftpStageBackend) PrepareCleanup(_ context.Context, _ *Node) (map[string]bool, error) {
	return map[string]bool{}, nil
}

func (b ftpStageBackend) CleanupStageDirectory(ctx context.Context, job *Job, node *Node) error {
	return cleanupStageDirectoryCommon(ctx, b.target, job, node, nil)
}

// --- Shared staging, permission, and prefix verification helpers ---

func needsPrivateStage(job *Job, node *Node) (bool, error) {
	private := node.StageDirectory != ""
	if !job.SourceRemote && node.Approved != nil {
		if !node.Approved.ModeKnown {
			return false, errcode.Errorf("messageUnableToVerifyTheExistingDestinationSPermissionsOverwritingBlocked", node.Destination)
		}
		private = private || node.Approved.Mode.Perm()&0044 != 0044
	}
	return private, nil
}

func checkRestrictedOverwrite(job *Job, node *Node, handle stageHandle, approved *fileclient.Entry) error {
	if !job.SourceRemote && node.StageDirectory == "" && !handle.IsPrivate() && approved != nil && approved.Mode.Perm()&0044 != 0044 {
		return errcode.New("messageThePreviousTemporaryFileIsOutsideThePrivateDirectoryTheRestrictedDestinationCannot")
	}
	return nil
}

func isApprovedWriteOnlyDestination(node *Node, destination fileclient.Entry) bool {
	return node.Approved != nil && destination.ModeKnown && destination.Mode.Perm()&0400 == 0 &&
		sameTransferEntry(destination, *node.Approved) && destination.Owner == node.Approved.Owner
}

func randomStageName(remote bool, destination string) (string, error) {
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	name := ".burrow-" + hex.EncodeToString(suffix[:]) + ".part"
	return Join(remote, Dir(remote, destination), name), nil
}

func allocateNonPrivateStage(ctx context.Context, target fileclient.Client, job *Job, node *Node) error {
	for {
		temporary, err := randomStageName(!job.SourceRemote, node.Destination)
		if err != nil {
			return err
		}
		if temporary == node.Destination {
			continue
		}
		if _, err := target.Stat(ctx, temporary); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		node.Temporary = temporary
		job.Temporary[temporary] = struct{}{}
		return nil
	}
}

func allocatePrivateStageDirectory(ctx context.Context, maker fileclient.PrivateDirectoryMaker, job *Job, node *Node, run *Run) error {
	for node.StageDirectory == "" {
		temporary, err := randomStageName(!job.SourceRemote, node.Destination)
		if err != nil {
			return err
		}
		if temporary == node.Destination {
			continue
		}
		created, err := maker.MkdirPrivate(ctx, temporary)
		if created {
			node.StageDirectory = temporary
			node.StageSetupFailed = err != nil
			job.Temporary[temporary] = struct{}{}
			err = errors.Join(err, run.journalNode(node))
		} else if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
	}
	if node.StageSetupFailed {
		node.StageSetupFailed = false
		if err := run.journalNode(node); err != nil {
			return err
		}
	}
	return nil
}

func checkStageDirectory(ctx context.Context, target fileclient.Client, node *Node) error {
	if node.StageDirectory == "" {
		return nil
	}
	if stager, ok := target.(fileclient.PrivateStageDirectory); ok {
		return sftpStageBackend{target: target, stager: stager}.checkStageDirectory(ctx, node)
	}
	return checkPlainStageDirectory(ctx, target, node)
}

func checkPlainStageDirectory(ctx context.Context, target fileclient.Client, node *Node) error {
	entry, err := target.Stat(ctx, node.StageDirectory)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fileclient.ErrStageAbsent
		}
		return err
	}
	if !entry.Directory || entry.Symlink || !entry.ModeKnown ||
		entry.Mode.Perm() != 0700 || entry.Mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return errcode.New("messagePrivateStagingDirectoryPermissionsChangedUploadWillNotContinue")
	}
	return nil
}

func statRecoverStage(ctx context.Context, target fileclient.Client, node *Node, checkDir func() error) (fileclient.Entry, bool, error) {
	var partial fileclient.Entry
	var partialErr error
	if node.StageDirectory != "" {
		err := checkDir()
		if errors.Is(err, fileclient.ErrStageAbsent) {
			partialErr = fs.ErrNotExist
		} else if err != nil {
			return partial, false, err
		}
	}
	if partialErr == nil {
		partial, partialErr = target.Stat(ctx, node.Temporary)
	}
	if partialErr != nil && !errors.Is(partialErr, fs.ErrNotExist) {
		return partial, false, partialErr
	}
	if partialErr != nil {
		return partial, false, nil
	}
	if partial.Symlink || partial.Directory || partial.Size < 0 || partial.Size > node.Entry.Size {
		return partial, false, errcode.New("messageTheStagedFileTypeOrSizeHasChanged")
	}
	return partial, true, nil
}

func preservePermissionsCommon(ctx context.Context, target fileclient.Client, node *Node, current fileclient.Entry, exists, verifyOwner bool, preserveGroup func() error) error {
	if !exists {
		// A new target keeps its client's creation policy. Requiring chmod here
		// would reject otherwise valid uploads to FTP servers without SITE CHMOD.
		return nil
	}
	if preserver, ok := target.(fileclient.PermissionPreserver); ok {
		if err := preserver.PreservePermissions(ctx, node.Destination, node.Temporary); err != nil {
			return errcode.Errorf("messageUnableToPreserveDestinationPermissionsFileNotCommitted", node.Destination, err)
		}
		staged, err := target.Stat(ctx, node.Temporary)
		if err != nil {
			return err
		}
		if staged.Symlink || staged.Directory || staged.Size != node.Entry.Size {
			return errcode.Errorf("messageTheStagedFileHasChangedFileNotCommitted", node.Temporary)
		}
		stagedCopy, partialCopy := staged, staged
		node.Staged, node.Partial = &stagedCopy, &partialCopy
		return nil
	}
	if !current.ModeKnown {
		return errcode.Errorf("messageUnableToVerifyTheExistingDestinationSPermissionsOverwritingBlocked", node.Destination)
	}
	if !current.Mode.IsRegular() {
		return errcode.Errorf("messageTheDestinationIsNotARegularFileOverwritingBlocked", node.Destination)
	}
	mask := fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky
	mode := current.Mode & mask
	setter, ok := target.(fileclient.PermissionSetter)
	if !ok {
		return errcode.Errorf("messageTheDestinationDoesNotSupportPreservingFilePermissionsFileNotCommitted", node.Destination)
	}
	refreshStage := func() {
		statCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if latest, statErr := target.Stat(statCtx, node.Temporary); statErr == nil &&
			!latest.Symlink && !latest.Directory && latest.Size == node.Entry.Size {
			s, p := latest, latest
			node.Staged, node.Partial = &s, &p
		}
	}
	if preserveGroup != nil {
		if err := preserveGroup(); err != nil {
			return errcode.Errorf("messageUnableToPreserveDestinationPermissionsFileNotCommitted", node.Destination, err)
		}
	}
	if err := setter.Chmod(ctx, node.Temporary, mode); err != nil {
		if verifyOwner {
			refreshStage()
		}
		return errcode.Errorf("messageUnableToPreserveDestinationPermissionsFileNotCommitted", node.Destination, err)
	}
	// Record the new permission bits before Stat so a subsequent cancel or drop
	// does not leave node.Staged stuck on the pre-Chmod 0600 baseline.
	if node.Staged != nil {
		updated := *node.Staged
		updated.Mode = (updated.Mode &^ mask) | mode
		updated.ModeKnown = true
		if verifyOwner {
			updated.Owner = current.Owner
		}
		s, p := updated, updated
		node.Staged, node.Partial = &s, &p
	}
	staged, err := target.Stat(ctx, node.Temporary)
	if err != nil {
		refreshStage()
		return err
	}
	if staged.Symlink || staged.Directory || staged.Size != node.Entry.Size ||
		!staged.ModeKnown || staged.Mode&mask != mode || verifyOwner && staged.Owner != current.Owner {
		return errcode.Errorf("messageUnableToVerifyStagedFilePermissionsFileNotCommitted", node.Temporary)
	}
	s, p := staged, staged
	node.Staged, node.Partial = &s, &p
	return nil
}

// Keep the approved destination mode intact; it is reapplied immediately before rename.
func restoreStageRead(ctx context.Context, target fileclient.Client, node *Node) error {
	setter, ok := target.(fileclient.PermissionSetter)
	if !ok {
		return errors.ErrUnsupported
	}
	if err := setter.Chmod(ctx, node.Temporary, 0600); err != nil {
		return err
	}
	recordPrivateStageMode(node)
	return nil
}

func cleanupStageDirectoryCommon(ctx context.Context, target fileclient.Client, job *Job, node *Node, checkEmpty func(string) error) error {
	name := node.StageDirectory
	if _, owned := job.Temporary[name]; !owned {
		return nil
	}
	entry, err := target.Stat(ctx, name)
	if err == nil {
		if !entry.Directory || entry.Symlink {
			return errcode.New("messageThePrivateStagingDirectoryWasReplacedCleanupBlocked")
		}
		if checkEmpty != nil {
			if err := checkEmpty(name); err != nil {
				return err
			}
		}
		if err := target.Remove(ctx, name, true); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	delete(job.Temporary, name)
	node.StageDirectory, node.StageSetupFailed = "", false
	return nil
}

type transferCountingWriter struct {
	journal       func(*Node) error
	lastJournal   time.Time
	journalOffset int64
	writer        io.Writer
	bytes         *atomic.Int64
	written       *atomic.Int64
	hash          hash.Hash
	offset        int64
	node          *Node
}

func (w *transferCountingWriter) Write(buffer []byte) (int, error) {
	n, err := w.writer.Write(buffer)
	w.bytes.Add(int64(n))
	w.written.Add(int64(n))
	if n > 0 {
		w.hash.Write(buffer[:n])
		w.offset += int64(n)
		w.node.Partial = nil
		w.node.Checkpoint = &Checkpoint{Offset: w.offset, Digest: hex.EncodeToString(w.hash.Sum(nil))}
	}
	if n > 0 && err == nil && (time.Since(w.lastJournal) >= time.Second || w.offset-w.journalOffset >= 4<<20) {
		if saveErr := w.journal(w.node); saveErr != nil {
			return n, saveErr
		}
		w.lastJournal, w.journalOffset = time.Now(), w.offset
	}
	return n, err
}

type transferResume struct {
	offset int64
	hash   hash.Hash
	exists bool
}

func prepareTransferResume(ctx context.Context, target fileclient.Client, node *Node) (resume transferResume, err error) {
	resume.hash = sha256.New()
	partial, err := target.Stat(ctx, node.Temporary)
	if errors.Is(err, fs.ErrNotExist) {
		node.resetStaging()
		return resume, nil
	}
	if err != nil {
		return resume, err
	}
	resume.exists = true
	if partial.Symlink || partial.Directory || partial.Size < 0 || partial.Size > node.Entry.Size ||
		partial.ModeKnown && !partial.Mode.IsRegular() {
		return resume, errcode.Errorf("messageInvalidTemporaryFileState", node.Temporary)
	}
	if checkpoint := node.Checkpoint; checkpoint != nil && checkpoint.Offset > partial.Size {
		// A failed network write may have acknowledged more bytes than the server
		// retained. None of that prefix is trusted; rewrite this owned part fully.
		node.resetStaging()
		return resume, nil
	}
	if node.Staged != nil && !sameTransferEntry(partial, *node.Staged) {
		if !stagedMatchesPreCommitChmod(node, partial) {
			return resume, errcode.Errorf("messageTheVerifiedTemporaryFileHasChanged", node.Temporary)
		}
		// A crash occurred after PreservePermissions applied the approved
		// destination mode (e.g. 0200/0400) and before PhaseCommitting was
		// journaled. Restore 0600 so prefix SHA-256 verification can read back
		// and validate the staged bytes before retrying commit.
		if err := restoreStageRead(ctx, target, node); err != nil {
			return resume, err
		}
		partial, err = target.Stat(ctx, node.Temporary)
		if err != nil {
			return resume, err
		}
		if !sameTransferEntry(partial, *node.Staged) {
			return resume, errcode.Errorf("messageTheVerifiedTemporaryFileHasChanged", node.Temporary)
		}
	}
	if node.Partial != nil && !sameTransferEntry(partial, *node.Partial) {
		return resume, errcode.Errorf("messageTheRecordedPartialFileHasChanged", node.Temporary)
	}
	checkpoint := node.Checkpoint
	if checkpoint == nil {
		if partial.Size != 0 {
			return resume, errcode.New("messageTheStagedFileHasNoVerifiableCheckpoint")
		}
		checkpoint = &Checkpoint{Digest: emptySHA256Hex}
	}

	if checkpoint.Offset > 0 {
		limit := partial.Size
		if node.Partial == nil && node.Staged == nil {
			// After a crash the server may still be receiving write buffers
			// that were queued before the process closed its socket.
			limit = node.Entry.Size
		}
		resume.hash, partial, err = verifiedTransferPrefix(ctx, target, node.Temporary, partial, checkpoint, limit)
		if err != nil {
			return resume, err
		}
	} else if checkpoint.Digest != emptySHA256Hex {
		return resume, errcode.New("messageInvalidTransferPrefixCheckpoint")
	}
	resume.offset = checkpoint.Offset
	node.Checkpoint, node.Partial = checkpoint, &partial
	return resume, nil
}

func verifiedTransferPrefix(ctx context.Context, target fileclient.Client, name string, partial fileclient.Entry, checkpoint *Checkpoint, limit int64) (hash.Hash, fileclient.Entry, error) {
	mayGrow := limit > partial.Size
	for {
		h, size, err := readTransferPrefix(ctx, target, name, checkpoint, limit)
		if err != nil {
			return nil, partial, err
		}
		fresh, err := target.Stat(ctx, name)
		if err != nil {
			return nil, partial, err
		}
		if size == partial.Size && sameTransferEntry(fresh, partial) && partial.Owner == fresh.Owner {
			return h, fresh, nil
		}

		// Retry once when only the unconfirmed tail grew. The stored prefix
		// must still match, and the next read must see a stable file.
		baseline := fresh
		baseline.Size, baseline.Modified = partial.Size, partial.Modified
		if !mayGrow || !sameTransferEntry(baseline, partial) || partial.Owner != fresh.Owner ||
			partial.ModeKnown != fresh.ModeKnown || fresh.Size <= partial.Size ||
			size < partial.Size || size > fresh.Size || fresh.Size > limit {
			return nil, partial, errcode.Errorf("messageThePartialFileChangedDuringVerification", name)
		}
		partial, mayGrow = fresh, false
	}
}

func readTransferPrefix(ctx context.Context, target fileclient.Client, name string, checkpoint *Checkpoint, limit int64) (hash.Hash, int64, error) {
	input, err := target.OpenRead(ctx, name, 0)
	if err != nil {
		return nil, 0, errcode.Errorf("messageUnableToVerifyTheTransferredPortionItWasNotReused", name, err)
	}
	h := sha256.New()
	prefix, readErr := io.CopyN(h, input, checkpoint.Offset)
	tail := int64(0)
	if readErr == nil {
		// FTP requires the RETR data stream to reach EOF before its final reply.
		// Unacknowledged trailing bytes are discarded and overwritten on resume.
		tail, readErr = io.Copy(io.Discard, transferSizedReader(input, limit-checkpoint.Offset))
	}
	closeErr := input.Close()
	if readErr != nil || closeErr != nil {
		return nil, 0, errors.Join(readErr, closeErr)
	}
	if hex.EncodeToString(h.Sum(nil)) != checkpoint.Digest {
		return nil, 0, errcode.Errorf("messageTheTransferredContentHasChangedItWasNotReused", name)
	}
	if tail > limit-checkpoint.Offset {
		return nil, 0, errcode.Errorf("messageThePartialFileChangedDuringVerification", name)
	}
	return h, prefix + tail, nil
}

func transferSizedReader(reader io.Reader, size int64) io.Reader {
	if size < math.MaxInt64 {
		return io.LimitReader(reader, size+1)
	}
	return reader
}

func hashTransferFile(ctx context.Context, client fileclient.Client, name string, size int64) (string, error) {
	input, err := client.OpenRead(ctx, name, 0)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	count, copyErr := io.CopyBuffer(h, transferSizedReader(input, size), make([]byte, 64<<10))
	closeErr := input.Close()
	if copyErr != nil || closeErr != nil {
		return "", errors.Join(copyErr, closeErr)
	}
	if count != size {
		return "", errcode.Errorf("messageTheVerificationFileSizeHasChanged", name)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
