package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/textproto"
	"slices"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
)

// stageCommitter orchestrates staging, permission preservation, atomic rename commit,
// uncertain-commit recovery, and cleanup for a Job against a protocol-isolated stageBackend.
type stageCommitter struct {
	target  fileclient.Client
	job     *Job
	backend stageBackend
}

func newStageCommitter(target fileclient.Client, job *Job) *stageCommitter {
	return &stageCommitter{
		target:  target,
		job:     job,
		backend: newStageBackend(target),
	}
}

func (c *stageCommitter) PrepareStage(ctx context.Context, node *Node, run *Run) (stageHandle, error) {
	return c.backend.Prepare(ctx, c.job, node, run)
}

// CommitStaged executes one commit step for a node in PhaseStaged, handling
// late destination arrivals, permission preservation, and the PhaseStaged ->
// PhaseCommitting -> PhaseDone transition. When done is false and err is nil,
// the node remains in PhaseStaged for another commit attempt.
func (c *stageCommitter) CommitStaged(
	ctx context.Context, run *Run, source fileclient.Client, node *Node,
	handle stageHandle, destRelease func(), reserve func(string, bool) (func(), error),
) (bool, func(), error) {
	current, err := c.target.Stat(ctx, node.Destination)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, destRelease, err
	}
	exists := err == nil
	if !exists {
		// Approval belonged to the previous inode. A later arrival must win
		// an exclusive commit and get its own conflict/permission decision.
		node.Approved = nil
	}
	if exists && (node.Approved == nil || !sameTransferEntry(current, *node.Approved)) {
		destination, approved, newRelease, skip, err := c.job.chooseDestination(ctx, run, c.target,
			node.Destination, node.Entry, reserve)
		if err != nil {
			return false, destRelease, err
		}
		if skip {
			if destRelease != nil {
				destRelease()
			}
			if err := c.DiscardStage(ctx, node); err != nil {
				return false, nil, err
			}
			node.markSkipped(c.job, run)
			return true, nil, run.journalNode(node)
		}
		if err := checkRestrictedOverwrite(c.job, node, handle, approved); err != nil {
			newRelease()
			return false, destRelease, err
		}
		if destRelease != nil {
			destRelease()
		}
		destRelease = newRelease
		node.Destination, node.Approved = destination, approved
		if node == c.job.Root && run.DestinationChanged != nil {
			run.DestinationChanged(c.job.SourceRemote, destination)
		}
		return false, destRelease, nil // Refresh metadata if conflict handling selected another name.
	}
	if err := ctx.Err(); err != nil {
		return false, destRelease, err
	}
	if err := run.checkLocalDestination(ctx, c.target, node.Destination); err != nil {
		return false, destRelease, err
	}
	if c.job.MCPCheck != nil {
		if err := c.job.MCPCheck(ctx, source, c.target, node, node.Destination); err != nil {
			return false, destRelease, err
		}
	}
	_, preserveACL := c.target.(fileclient.PermissionPreserver)
	if exists && (preserveACL || current.ModeKnown && current.Mode.Perm()&0600 != 0600) {
		// Persist the staged checkpoint before copying permissions can remove
		// read or write access, including on clients that report ACLs instead of modes.
		if err := run.journalNode(node); err != nil {
			return false, destRelease, err
		}
	}
	if err := c.backend.PreservePermissions(ctx, node, current, exists); err != nil {
		return false, destRelease, err
	}
	node.beginCommit()
	if err := run.journalNode(node); err != nil {
		return false, destRelease, err
	}
	noReplace := node.Approved == nil
	err = c.target.Rename(ctx, node.Temporary, node.Destination, fileclient.RenameOptions{NoReplace: noReplace})
	if err == nil {
		node.markCommitted(c.job, run)
		run.rememberLocalDestination(node.Destination)
		return true, destRelease, run.journalNode(node)
	}
	if noReplace && errors.Is(err, fs.ErrExist) {
		node.abortCommit()
		return false, destRelease, nil // The exclusive commit lost a race; ask about the real target.
	}
	if !uncertainTransferCommit(ctx, c.target, err) {
		node.abortCommit()
		return false, destRelease, errcode.Wrap("messageUnableToCommitTransferredFile", err)
	}
	return false, destRelease, errcode.Wrap("messageTheCommitResultIsUncertainRetryingWillVerifyTheStagedFileAndDestination", err)
}

// RecoverCommit reconciles a node stuck in PhaseCommitting after an uncertain
// rename, transitioning it cleanly to PhaseDone or rolling it back to PhaseStaged.
func (c *stageCommitter) RecoverCommit(ctx context.Context, node *Node, run *Run) error {
	uncertain := func(err error) error {
		return errcode.Errorf("messageTheCommitResultIsStillUncertainVerifyItThenRetryOrCancelAnd", node.Destination, err)
	}
	partial, partialExists, err := c.backend.CheckRecoverStage(ctx, node)
	if err != nil {
		return uncertain(err)
	}
	if partialExists && node.Staged != nil && !sameTransferEntry(partial, *node.Staged) {
		return uncertain(errcode.New("messageTheVerifiedStagedFileHasChanged"))
	}
	entry, targetErr := c.target.Stat(ctx, node.Destination)
	if errors.Is(targetErr, fs.ErrNotExist) {
		if partialExists {
			node.abortCommit()
			return nil // The owned bytes remain staged; no final target exists.
		}
		return uncertain(errcode.New("messageNeitherTheStagedFileNorTheDestinationExists"))
	}
	if targetErr != nil {
		return uncertain(targetErr)
	}
	if entry.Symlink || entry.Directory || entry.Size != node.Entry.Size ||
		entry.ModeKnown && !entry.Mode.IsRegular() {
		if partialExists {
			node.abortCommit()
			return nil
		}
		return uncertain(errcode.New("messageTheDestinationTypeOrSizeDoesNotMatch"))
	}
	if node.Digest == "" {
		return uncertain(errcode.New("messageTheCommitCheckpointIsMissingItsDigest"))
	}
	if partialExists {
		retryFromStaged, err := c.backend.ReconcileSurvivingStage(ctx, node, partial, entry)
		if err != nil {
			return uncertain(err)
		}
		if retryFromStaged {
			node.abortCommit()
			return nil
		}
	}
	digest, err := hashTransferFile(ctx, c.target, node.Destination, node.Entry.Size)
	if err != nil {
		if !partialExists && matchesUnreadableDestination(node, entry, err) {
			node.markCommitted(c.job, run)
			return nil
		}
		return uncertain(errcode.Wrap("messageUnableToReadBackTheDestinationForVerification", err))
	}
	fresh, err := c.target.Stat(ctx, node.Destination)
	if err != nil {
		return uncertain(err)
	}
	if !sameTransferEntry(fresh, entry) {
		return uncertain(errcode.New("messageTheDestinationChangedDuringVerification"))
	}
	if digest != node.Digest {
		if partialExists {
			node.abortCommit()
			return nil
		}
		return uncertain(errcode.New("messageTheDestinationContentsDoNotMatch"))
	}
	if partialExists {
		absent, err := c.backend.PrepareCleanup(ctx, node)
		if err != nil {
			return uncertain(err)
		}
		if !absent[node.Temporary] {
			if err := c.target.Remove(ctx, node.Temporary, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return uncertain(errcode.Wrap("messageDestinationContentsVerifiedButTheStagedCopyCouldNotBeCleanedUp", err))
			}
		}
	}
	node.markCommitted(c.job, run)
	return nil
}

func (c *stageCommitter) DiscardStage(ctx context.Context, node *Node) error {
	absent, err := c.backend.PrepareCleanup(ctx, node)
	if err != nil {
		return err
	}
	if node.Temporary != "" {
		if !absent[node.Temporary] {
			if err := c.target.Remove(ctx, node.Temporary, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		c.job.forgetTemporary(node, node.Temporary)
	}
	if node.StageDirectory != "" {
		if !absent[node.StageDirectory] {
			if err := c.target.Remove(ctx, node.StageDirectory, true); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		delete(c.job.Temporary, node.StageDirectory)
		node.StageDirectory = ""
		node.StageSetupFailed = false
	}
	return nil
}

func (c *stageCommitter) CleanupJob(ctx context.Context) error {
	absent, err := c.backend.PrepareCleanup(ctx, c.job.Root)
	if err != nil {
		return err
	}
	var failures []error
	names := make([]string, 0, len(c.job.Temporary))
	for name := range c.job.Temporary {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	for _, name := range names {
		if !absent[name] {
			entry, err := c.target.Stat(ctx, name)
			if err == nil {
				privateDirectory := transferPrivateDirectory(c.job.Root, name)
				if entry.Symlink || entry.Directory != privateDirectory {
					err = errcode.New("messageTheTemporaryFileWasReplacedDeletionBlocked")
				} else {
					err = c.target.Remove(ctx, name, privateDirectory)
				}
			} else if errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
			if err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", name, err))
				continue
			}
		}
		c.job.forgetTemporary(c.job.Root, name)
	}
	return errors.Join(failures...)
}

func (c *stageCommitter) CleanupDirectories(ctx context.Context, node *Node) error {
	for _, child := range node.Children {
		if err := c.CleanupDirectories(ctx, child); err != nil {
			return err
		}
	}
	return c.backend.CleanupStageDirectory(ctx, c.job, node)
}

func uncertainTransferCommit(ctx context.Context, target fileclient.Client, err error) bool {
	if ctx.Err() != nil || errors.Is(err, fs.ErrClosed) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var network net.Error
	var protocol textproto.ProtocolError
	if errors.As(err, &network) || errors.As(err, &protocol) {
		return true
	}
	select {
	case <-target.Done():
		return true
	default:
		return false
	}
}

func reconcileTransferCommits(ctx context.Context, committer *stageCommitter, node *Node, run *Run) error {
	if node.Phase() == PhaseCommitting {
		if err := committer.RecoverCommit(ctx, node, run); err != nil {
			return err
		}
	}
	for _, child := range node.Children {
		if err := reconcileTransferCommits(ctx, committer, child, run); err != nil {
			return err
		}
	}
	return nil
}

func recoverTransferCommit(ctx context.Context, target fileclient.Client, job *Job, node *Node, run *Run) error {
	return newStageCommitter(target, job).RecoverCommit(ctx, node, run)
}

func discardTransferStage(ctx context.Context, target fileclient.Client, job *Job, node *Node) error {
	return newStageCommitter(target, job).DiscardStage(ctx, node)
}

func Cleanup(ctx context.Context, target fileclient.Client, job *Job) error {
	return newStageCommitter(target, job).CleanupJob(ctx)
}

func verifyCompletedTransfers(ctx context.Context, target fileclient.Client, node *Node, run *Run) error {
	switch node.Phase() {
	case PhaseSkipped:
		return nil
	case PhaseDone:
		entry, err := target.Stat(ctx, node.Destination)
		if err != nil {
			return errcode.Errorf("messageTheCompletedDestinationHasChangedQueueItAgain", node.Destination, err)
		}
		if entry.Symlink || entry.Directory != node.Entry.Directory ||
			!entry.Directory && (entry.Size != node.Entry.Size || entry.ModeKnown && !entry.Mode.IsRegular()) {
			return errcode.Errorf("messageTheCompletedDestinationTypeOrSizeHasChangedQueueItAgain", node.Destination)
		}
		// Skip redundant full-file network re-hashing for already-committed files
		// whose remote/local stat metadata still matches the staged baseline.
		if !entry.Directory && node.Digest != "" && !matchesCommittedStat(node, entry) {
			digest, err := hashTransferFile(ctx, target, node.Destination, node.Entry.Size)
			if err != nil && !matchesUnreadableDestination(node, entry, err) {
				return errcode.Errorf("messageTheCompletedDestinationHasChangedQueueItAgain", node.Destination, err)
			}
			if err == nil && digest != node.Digest {
				return errcode.Errorf("messageTheCompletedDestinationHasChangedQueueItAgain", node.Destination, errcode.New("messageTheDestinationContentsDoNotMatch"))
			}
		}
		if err := run.checkLocalDestination(ctx, target, node.Destination); err != nil {
			return err
		}
		run.rememberLocalDestination(node.Destination)
	}
	for _, child := range node.Children {
		if err := verifyCompletedTransfers(ctx, target, child, run); err != nil {
			return err
		}
	}
	return nil
}
