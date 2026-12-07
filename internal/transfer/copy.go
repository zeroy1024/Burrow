package transfer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"math"
	"net"
	"net/textproto"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/fileclient"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/localfs"
)

func (job *Job) Execute(ctx context.Context, run *Run,
	source, target fileclient.Client, locks *Locks,
) error {
	if job.Root == nil {
		if !ValidPaths(job.SourcePath, job.TargetPath) {
			return locales.Err("messageTransferPathEncodingInvalid")
		}
		sourcePath, err := transferAbsolute(ctx, source, job.SourceRemote, job.SourcePath)
		if err != nil {
			return err
		}
		targetPath, err := transferAbsolute(ctx, target, !job.SourceRemote, job.TargetPath)
		if err != nil {
			return err
		}
		if !SafeName(job.Name) {
			return locales.Err("messageTheFilenameCannotBeSafelyUsedInTheDestinationPath")
		}
		root, err := buildTransferManifest(ctx, source, job.SourceRemote, sourcePath)
		if err != nil {
			return err
		}
		root.Entry.Name = Base(job.SourceRemote, sourcePath)
		job.Root, job.Total, job.SourcePath, job.TargetPath = root, root.Total, sourcePath, targetPath
	}
	run.Total.Store(job.Total)
	run.Bytes.Store(job.DoneBytes)
	var nextRelease uint64
	activeReleases := make(map[uint64]func())
	defer func() {
		for _, release := range activeReleases {
			release()
		}
	}()
	reserve := func(name string, directory bool) (func(), error) {
		if job.Root.Entry.Directory && job.Root.Destination != "" {
			root, candidate := job.Root.Destination, name
			if job.DestinationKey == "local" {
				root, candidate = localPathKey(root), localPathKey(candidate)
			}
			// The root reservation already excludes other jobs from its subtree.
			if transferWithin(root, candidate) {
				return func() {}, nil
			}
		}
		release, err := locks.acquire(ctx, job.DestinationKey, name, directory, job)
		if err != nil {
			return nil, err
		}
		id := nextRelease
		nextRelease++
		activeReleases[id] = release
		return sync.OnceFunc(func() {
			delete(activeReleases, id)
			release()
		}), nil
	}
	if job.Root.Destination != "" {
		if _, err := reserve(job.Root.Destination, job.Root.Entry.Directory); err != nil {
			return err
		}
	}
	if err := reconcileTransferCommits(ctx, target, job, job.Root, run); err != nil {
		return err
	}
	run.localCompleted = make(map[string][]string)
	run.targetRemote = !job.SourceRemote
	if err := verifyCompletedTransfers(ctx, target, job.Root, run); err != nil {
		return err
	}
	if run.Journal != nil {
		if err := run.Journal(); err != nil {
			return err
		}
	}
	if err := job.copyNode(ctx, run, source, target, job.Root,
		Join(!job.SourceRemote, job.TargetPath, job.Name), reserve); err != nil {
		return err
	}
	return cleanupTransferDirectories(ctx, target, job, job.Root)
}

func buildTransferManifest(ctx context.Context, client fileclient.Client, remote bool, source string) (*Node, error) {
	return buildTransferManifestAt(ctx, client, remote, source, 0)
}

func buildTransferManifestAt(ctx context.Context, client fileclient.Client, remote bool, source string, depth int) (*Node, error) {
	if depth > 256 {
		return nil, locales.Err("messageDirectoryNestingIsTooDeepTransferStopped")
	}
	entry, err := client.Stat(ctx, source)
	if err != nil {
		return nil, err
	}
	if entry.Symlink {
		return nil, locales.Errf("messageSymbolicLinksAreNotFollowedRecursively", source)
	}
	if entry.ModeKnown && !entry.Directory && !entry.Mode.IsRegular() {
		return nil, locales.Errf("messageTransferringSpecialFilesIsNotSupported", source)
	}
	if entry.Size < 0 {
		return nil, locales.Errf("messageInvalidFileSize", source)
	}
	node := &Node{Source: source, Entry: entry}
	if !entry.Directory {
		node.Total = entry.Size
		return node, nil
	}
	entries, err := client.ReadDir(ctx, source)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, child := range entries {
		if !SafeName(child.Name) || seen[child.Name] {
			return nil, locales.Err("messageTheDirectoryResponseContainsInvalidOrDuplicateFilenames")
		}
		seen[child.Name] = true
		nested, err := buildTransferManifestAt(ctx, client, remote, Join(remote, source, child.Name), depth+1)
		if err != nil {
			return nil, err
		}
		// The checked directory component determines the destination name; a
		// protocol Stat response must not replace it with another server path.
		nested.Entry.Name = child.Name
		if nested.Total > math.MaxInt64-node.Total {
			return nil, locales.Err("messageTheTotalTransferSizeExceedsTheSupportedRange")
		}
		node.Total += nested.Total
		node.Children = append(node.Children, nested)
	}
	return node, nil
}

func (job *Job) copyNode(ctx context.Context, run *Run,
	source, target fileclient.Client, node *Node, proposed string, reserve func(string, bool) (func(), error),
) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if node.Done || node.Skipped {
		return nil
	}
	if job.MCPFinish != nil {
		defer func() { result = errors.Join(result, job.MCPFinish(context.WithoutCancel(ctx), node, result)) }()
	}
	if job.MCPCheck != nil {
		if err := job.MCPCheck(ctx, source, target, node, proposed); err != nil {
			return err
		}
	}
	fresh, err := source.Stat(ctx, node.Source)
	if err != nil {
		return err
	}
	if fresh.ModeKnown && !fresh.Directory && !fresh.Mode.IsRegular() && !fresh.Symlink {
		return locales.Errf("messageTransferringSpecialFilesIsNotSupported", node.Source)
	}
	if fresh.Symlink || fresh.Directory != node.Entry.Directory || (!fresh.Directory && !sameTransferEntry(fresh, node.Entry)) {
		return locales.Errf("messageTheSourceFileChangedDuringTransfer", node.Source)
	}
	destRelease, err := job.prepareDestination(ctx, run, source, target, node, proposed, reserve)
	if err != nil || node.Skipped {
		return err
	}
	if node.Entry.Directory {
		if err := run.journalNode(node); err != nil {
			return err
		}
		for _, child := range node.Children {
			if err := job.copyNode(ctx, run, source, target, child,
				Join(!job.SourceRemote, node.Destination, child.Entry.Name), reserve); err != nil {
				return err
			}
		}
		node.Done = true
		run.rememberLocalDestination(node.Destination)
		return run.journalNode(node)
	}
	privateWriter, err := prepareStaging(ctx, target, job, node, run)
	if err != nil {
		return err
	}
	if node.Checkpoint == nil {
		empty := sha256.Sum256(nil)
		node.Checkpoint = &Checkpoint{Offset: 0, Digest: hex.EncodeToString(empty[:])}
	}
	if err := run.journalNode(node); err != nil {
		return err
	}
	resume, err := prepareTransferResume(ctx, target, node)
	if err != nil {
		return err
	}
	offset := resume.offset
	run.Bytes.Store(job.DoneBytes + offset)
	input, err := source.OpenRead(ctx, node.Source, 0)
	if err != nil {
		return err
	}
	if offset > 0 {
		prefix := sha256.New()
		if _, err := io.CopyN(prefix, input, offset); err != nil {
			return errors.Join(err, input.Close())
		}
		if hex.EncodeToString(prefix.Sum(nil)) != node.Checkpoint.Digest {
			return errors.Join(locales.Errf("messageTheSourceFileChangedDuringTransfer", node.Source), input.Close())
		}
	}
	var copied int64
	var copyErr, outputErr error
	if offset < node.Entry.Size || !resume.exists {
		node.Partial = nil
		var output io.WriteCloser
		if privateWriter != nil {
			output, _, err = privateWriter.OpenPrivateWrite(ctx, node.Temporary, offset, offset == 0, false)
		} else {
			output, err = target.OpenWrite(ctx, node.Temporary, offset, offset == 0)
		}
		if err != nil && offset > 0 && errors.Is(err, fileclient.ErrResumeUnsupported) {
			if closeErr := input.Close(); closeErr != nil {
				return errors.Join(err, closeErr)
			}
			offset = 0
			resume.offset = 0
			resume.hash = sha256.New()
			node.Checkpoint = nil
			run.Bytes.Store(job.DoneBytes)
			input, err = source.OpenRead(ctx, node.Source, 0)
			if err != nil {
				return err
			}
			if privateWriter != nil {
				output, _, err = privateWriter.OpenPrivateWrite(ctx, node.Temporary, 0, true, false)
			} else {
				output, err = target.OpenWrite(ctx, node.Temporary, 0, true)
			}
		}
		if err != nil {
			return errors.Join(err, input.Close())
		}
		writer := transferCountingWriter{
			writer: output, bytes: &run.Bytes, written: &run.Written,
			hash: resume.hash, offset: offset, node: node,
			journal: run.journalNode, lastJournal: time.Now(), journalOffset: offset,
		}
		reader := io.LimitReader(input, node.Entry.Size-offset)
		copied, copyErr = io.CopyBuffer(&writer, reader, make([]byte, 64<<10))
		outputErr = output.Close()
	}
	if copyErr == nil && copied == node.Entry.Size-offset {
		var extra [1]byte
		if _, err := io.ReadFull(input, extra[:]); err == nil {
			copyErr = locales.Errf("messageTheSourceFileSizeChangedDuringTransfer", node.Source)
		} else if !errors.Is(err, io.EOF) {
			copyErr = err
		}
	} else if copyErr == nil {
		copyErr = locales.Errf("messageTheSourceFileSizeChangedDuringTransfer", node.Source)
	}
	if err := errors.Join(copyErr, outputErr, input.Close()); err != nil {
		return err
	}
	digest := hex.EncodeToString(resume.hash.Sum(nil))
	fresh, err = source.Stat(ctx, node.Source)
	if err != nil {
		return err
	}
	if !sameTransferEntry(fresh, node.Entry) || node.Digest != "" && node.Digest != digest {
		return locales.Errf("messageTheSourceFileChangedDuringTransfer", node.Source)
	}
	written, err := target.Stat(ctx, node.Temporary)
	if err != nil {
		return err
	}
	if written.Symlink || written.Directory || written.Size != node.Entry.Size ||
		written.ModeKnown && !written.Mode.IsRegular() {
		return locales.Errf("messageTheDestinationTemporaryFileSizeDoesNotMatch", node.Temporary)
	}
	node.Staged, node.Partial, node.Digest = &written, &written, digest
	for {
		current, err := target.Stat(ctx, node.Destination)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if errors.Is(err, fs.ErrNotExist) {
			// Approval belonged to the previous inode. A later arrival must win
			// an exclusive commit and get its own conflict/permission decision.
			node.Approved = nil
		}
		if err == nil && (node.Approved == nil || !sameTransferEntry(current, *node.Approved)) {
			destination, approved, newRelease, skip, err := job.chooseDestination(ctx, run, target,
				node.Destination, node.Entry, reserve)
			if err != nil {
				return err
			}
			if skip {
				if destRelease != nil {
					destRelease()
				}
				if err := discardTransferStage(ctx, target, job, node); err != nil {
					return err
				}
				node.Skipped = true
				job.Total -= node.Total
				run.Total.Store(job.Total)
				run.Bytes.Store(job.DoneBytes)
				return run.journalNode(node)
			}
			if !job.SourceRemote && node.StageDirectory == "" && privateWriter == nil && approved != nil && approved.Mode.Perm()&0044 != 0044 {
				newRelease()
				return locales.Err("messageThePreviousTemporaryFileIsOutsideThePrivateDirectoryTheRestrictedDestinationCannot")
			}
			if destRelease != nil {
				destRelease()
			}
			destRelease = newRelease
			node.Destination, node.Approved = destination, approved
			if node == job.Root && run.DestinationChanged != nil {
				run.DestinationChanged(job.SourceRemote, destination)
			}
			continue // Refresh metadata if conflict handling selected another name.
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := run.checkLocalDestination(ctx, target, node.Destination); err != nil {
			return err
		}
		if job.MCPCheck != nil {
			if err := job.MCPCheck(ctx, source, target, node, node.Destination); err != nil {
				return err
			}
		}
		if err == nil && current.ModeKnown && current.Mode.Perm()&0600 != 0600 {
			// Persist the completed stage baseline before Chmod strips owner
			// read/write bits so a crash before Commit cannot retry OpenWrite on
			// an unwritable staging file.
			if err := run.journalNode(node); err != nil {
				return err
			}
		}
		if err := preserveTransferPermissions(ctx, target, node, current, err == nil); err != nil {
			return err
		}
		node.Committing = true
		if err := run.journalNode(node); err != nil {
			return err
		}
		noReplace := node.Approved == nil
		err = target.Rename(ctx, node.Temporary, node.Destination, fileclient.RenameOptions{NoReplace: noReplace})
		if err == nil {
			markTransferCommitted(job, node, run)
			run.rememberLocalDestination(node.Destination)
			return run.journalNode(node)
		}
		if noReplace && errors.Is(err, fs.ErrExist) {
			node.Committing = false
			continue // The exclusive commit lost a race; ask about the real target.
		}
		if !uncertainTransferCommit(ctx, target, err) {
			node.Committing = false
			return locales.Errf("messageUnableToCommitTransferredFile", err)
		}
		return locales.Errf("messageTheCommitResultIsUncertainRetryingWillVerifyTheStagedFileAndDestination", err)
	}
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
		node.Staged, node.Partial, node.Checkpoint, node.Digest = nil, nil, nil, ""
		node.Checkpoint = &Checkpoint{Digest: hex.EncodeToString(resume.hash.Sum(nil))}
		return resume, nil
	}
	if err != nil {
		return resume, err
	}
	resume.exists = true
	if partial.Symlink || partial.Directory || partial.Size < 0 || partial.Size > node.Entry.Size ||
		partial.ModeKnown && !partial.Mode.IsRegular() {
		return resume, locales.Errf("messageInvalidTemporaryFileState", node.Temporary)
	}
	if checkpoint := node.Checkpoint; checkpoint != nil && checkpoint.Offset > partial.Size {
		// A failed network write may have acknowledged more bytes than the server
		// retained. None of that prefix is trusted; rewrite this owned part fully.
		node.Staged, node.Partial, node.Digest = nil, nil, ""
		node.Checkpoint = &Checkpoint{Digest: hex.EncodeToString(resume.hash.Sum(nil))}
		return resume, nil
	}
	if node.Staged != nil && !sameTransferEntry(partial, *node.Staged) {
		return resume, locales.Errf("messageTheVerifiedTemporaryFileHasChanged", node.Temporary)
	}
	if node.Partial != nil && !sameTransferEntry(partial, *node.Partial) {
		return resume, locales.Errf("messageTheRecordedPartialFileHasChanged", node.Temporary)
	}
	checkpoint := node.Checkpoint
	if checkpoint == nil {
		if partial.Size != 0 {
			return resume, locales.Err("messageTheStagedFileHasNoVerifiableCheckpoint")
		}
		checkpoint = &Checkpoint{Digest: hex.EncodeToString(resume.hash.Sum(nil))}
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
	} else if checkpoint.Digest != hex.EncodeToString(resume.hash.Sum(nil)) {
		return resume, locales.Err("messageInvalidTransferPrefixCheckpoint")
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
			return nil, partial, locales.Errf("messageThePartialFileChangedDuringVerification", name)
		}
		partial, mayGrow = fresh, false
	}
}

func readTransferPrefix(ctx context.Context, target fileclient.Client, name string, checkpoint *Checkpoint, limit int64) (hash.Hash, int64, error) {
	input, err := target.OpenRead(ctx, name, 0)
	if err != nil {
		return nil, 0, locales.Errf("messageUnableToVerifyTheTransferredPortionItWasNotReused", name, err)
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
		return nil, 0, locales.Errf("messageTheTransferredContentHasChangedItWasNotReused", name)
	}
	if tail > limit-checkpoint.Offset {
		return nil, 0, locales.Errf("messageThePartialFileChangedDuringVerification", name)
	}
	return h, prefix + tail, nil
}

func preserveTransferPermissions(ctx context.Context, target fileclient.Client, node *Node, current fileclient.Entry, exists bool) error {
	if !exists {
		// A new target keeps its client's creation policy. Requiring chmod here
		// would reject otherwise valid uploads to FTP servers without SITE CHMOD.
		return nil
	}
	if preserver, ok := target.(fileclient.PermissionPreserver); ok {
		if err := preserver.PreservePermissions(ctx, node.Destination, node.Temporary); err != nil {
			return locales.Errf("messageUnableToPreserveDestinationPermissionsFileNotCommitted", node.Destination, err)
		}
		staged, err := target.Stat(ctx, node.Temporary)
		if err != nil {
			return err
		}
		if staged.Symlink || staged.Directory || staged.Size != node.Entry.Size {
			return locales.Errf("messageTheStagedFileHasChangedFileNotCommitted", node.Temporary)
		}
		node.Staged, node.Partial = &staged, &staged
		return nil
	}
	if !current.ModeKnown {
		return locales.Errf("messageUnableToVerifyTheExistingDestinationSPermissionsOverwritingBlocked", node.Destination)
	}
	if !current.Mode.IsRegular() {
		return locales.Errf("messageTheDestinationIsNotARegularFileOverwritingBlocked", node.Destination)
	}
	mask := fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky
	mode := current.Mode & mask
	setter, ok := target.(fileclient.PermissionSetter)
	if !ok {
		return locales.Errf("messageTheDestinationDoesNotSupportPreservingFilePermissionsFileNotCommitted", node.Destination)
	}
	stager, isSFTP := target.(fileclient.PrivateStageDirectory)
	verifyOwner := isSFTP && current.Mode.Perm()&0044 != 0044
	refreshStage := func() {
		statCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if latest, statErr := target.Stat(statCtx, node.Temporary); statErr == nil &&
			!latest.Symlink && !latest.Directory && latest.Size == node.Entry.Size {
			node.Staged, node.Partial = &latest, &latest
		}
	}
	if verifyOwner {
		if err := stager.PreserveStageGroup(ctx, node.Temporary, node.Destination); err != nil {
			return locales.Errf("messageUnableToPreserveDestinationPermissionsFileNotCommitted", node.Destination, err)
		}
	}
	if err := setter.Chmod(ctx, node.Temporary, mode); err != nil {
		if verifyOwner {
			refreshStage()
		}
		return locales.Errf("messageUnableToPreserveDestinationPermissionsFileNotCommitted", node.Destination, err)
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
		node.Staged, node.Partial = &updated, &updated
	}
	staged, err := target.Stat(ctx, node.Temporary)
	if err != nil {
		refreshStage()
		return err
	}
	if staged.Symlink || staged.Directory || staged.Size != node.Entry.Size ||
		!staged.ModeKnown || staged.Mode&mask != mode || verifyOwner && staged.Owner != current.Owner {
		return locales.Errf("messageUnableToVerifyStagedFilePermissionsFileNotCommitted", node.Temporary)
	}
	node.Staged, node.Partial = &staged, &staged
	return nil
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
	hash := sha256.New()
	count, copyErr := io.CopyBuffer(hash, transferSizedReader(input, size), make([]byte, 64<<10))
	closeErr := input.Close()
	if copyErr != nil || closeErr != nil {
		return "", errors.Join(copyErr, closeErr)
	}
	if count != size {
		return "", locales.Errf("messageTheVerificationFileSizeHasChanged", name)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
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

func markTransferCommitted(job *Job, node *Node, run *Run) {
	delete(job.Temporary, node.Temporary)
	node.Temporary, node.Done, node.Committing = "", true, false
	node.Partial, node.Checkpoint = nil, nil
	job.DoneBytes += node.Entry.Size
	run.Bytes.Store(job.DoneBytes)
}

func discardTransferStage(ctx context.Context, target fileclient.Client, job *Job, node *Node) error {
	absent, err := prepareStageCleanup(ctx, target, node)
	if err != nil {
		return err
	}
	if node.Temporary != "" {
		if !absent[node.Temporary] {
			if err := target.Remove(ctx, node.Temporary, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		job.forgetTemporary(node, node.Temporary)
	}
	if node.StageDirectory != "" {
		if !absent[node.StageDirectory] {
			if err := target.Remove(ctx, node.StageDirectory, true); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		delete(job.Temporary, node.StageDirectory)
		node.StageDirectory = ""
		node.StageSetupFailed = false
	}
	return nil
}

func verifyCompletedTransfers(ctx context.Context, target fileclient.Client, node *Node, run *Run) error {
	if node.Skipped {
		return nil
	}
	if node.Done {
		entry, err := target.Stat(ctx, node.Destination)
		if err != nil {
			return locales.Errf("messageTheCompletedDestinationHasChangedQueueItAgain", node.Destination, err)
		}
		if entry.Symlink || entry.Directory != node.Entry.Directory ||
			!entry.Directory && (entry.Size != node.Entry.Size || entry.ModeKnown && !entry.Mode.IsRegular()) {
			return locales.Errf("messageTheCompletedDestinationTypeOrSizeHasChangedQueueItAgain", node.Destination)
		}
		// Skip redundant full-file network re-hashing for already-committed files
		// whose remote/local stat metadata still matches the staged baseline.
		if !entry.Directory && node.Digest != "" && !matchesCommittedStat(node, entry) {
			digest, err := hashTransferFile(ctx, target, node.Destination, node.Entry.Size)
			if err != nil && !matchesUnreadableDestination(node, entry, err) {
				return locales.Errf("messageTheCompletedDestinationHasChangedQueueItAgain", node.Destination, err)
			}
			if err == nil && digest != node.Digest {
				return locales.Errf("messageTheCompletedDestinationHasChangedQueueItAgain", node.Destination, locales.Err("messageTheDestinationContentsDoNotMatch"))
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

func matchesCommittedStat(node *Node, entry fileclient.Entry) bool {
	return node.Staged != nil && !node.Staged.Modified.IsZero() &&
		entry.ModeKnown == node.Staged.ModeKnown && entry.Owner == node.Staged.Owner &&
		sameTransferEntry(entry, *node.Staged)
}

func matchesUnreadableDestination(node *Node, entry fileclient.Entry, err error) bool {
	// An overwrite can deliberately preserve a write-only target. In that case
	// only the committed metadata is available to the same user on retry.
	return errors.Is(err, fs.ErrPermission) && node.Approved != nil && node.Staged != nil &&
		node.Approved.ModeKnown && node.Approved.Mode.Perm()&0400 == 0 &&
		node.Staged.ModeKnown && entry.ModeKnown && entry.Mode == node.Staged.Mode &&
		entry.Owner != "" && entry.Owner == node.Staged.Owner && sameTransferEntry(entry, *node.Staged)
}

func reconcileTransferCommits(ctx context.Context, target fileclient.Client, job *Job, node *Node, run *Run) error {
	if node.Committing {
		if err := recoverTransferCommit(ctx, target, job, node, run); err != nil {
			return err
		}
	}
	for _, child := range node.Children {
		if err := reconcileTransferCommits(ctx, target, job, child, run); err != nil {
			return err
		}
	}
	return nil
}

func recoverTransferCommit(ctx context.Context, target fileclient.Client, job *Job, node *Node, run *Run) error {
	uncertain := func(err error) error {
		return locales.Errf("messageTheCommitResultIsStillUncertainVerifyItThenRetryOrCancelAnd", node.Destination, err)
	}
	var partial fileclient.Entry
	var partialErr error
	if node.StageDirectory != "" {
		err := checkStageDirectory(ctx, target, node)
		if errors.Is(err, fileclient.ErrStageAbsent) {
			partialErr = fs.ErrNotExist
		} else if err != nil {
			return uncertain(err)
		}
	}
	if partialErr == nil {
		partial, partialErr = target.Stat(ctx, node.Temporary)
	}
	if partialErr != nil && !errors.Is(partialErr, fs.ErrNotExist) {
		return uncertain(partialErr)
	}
	partialExists := partialErr == nil
	if partialExists && (partial.Symlink || partial.Directory || partial.Size < 0 || partial.Size > node.Entry.Size) {
		return uncertain(locales.Err("messageTheStagedFileTypeOrSizeHasChanged"))
	}
	_, isPrivateStage := target.(fileclient.PrivateStageDirectory)
	identity, isLocalIdentity := target.(fileclient.FileIdentity)
	if (isPrivateStage || isLocalIdentity) && partialExists && stageNeedsReadAccess(node) && partial.Mode == 0600 {
		if isPrivateStage && node.StageDirectory == "" {
			if err := checkLegacyStage(ctx, target, node); err != nil {
				return uncertain(err)
			}
		}
		if !matchesStageBaseline(node, partial) {
			return uncertain(locales.Err("messageTheVerifiedStagedFileHasChanged"))
		}
		recordPrivateStageMode(node)
	}
	if partialExists && node.Staged != nil && !sameTransferEntry(partial, *node.Staged) {
		return uncertain(locales.Err("messageTheVerifiedStagedFileHasChanged"))
	}
	entry, targetErr := target.Stat(ctx, node.Destination)
	if errors.Is(targetErr, fs.ErrNotExist) {
		if partialExists {
			node.Committing = false
			return nil // The owned bytes remain staged; no final target exists.
		}
		return uncertain(locales.Err("messageNeitherTheStagedFileNorTheDestinationExists"))
	}
	if targetErr != nil {
		return uncertain(targetErr)
	}
	if entry.Symlink || entry.Directory || entry.Size != node.Entry.Size ||
		entry.ModeKnown && !entry.Mode.IsRegular() {
		if partialExists {
			node.Committing = false
			return nil
		}
		return uncertain(locales.Err("messageTheDestinationTypeOrSizeDoesNotMatch"))
	}
	if node.Digest == "" {
		return uncertain(locales.Err("messageTheCommitCheckpointIsMissingItsDigest"))
	}
	if partialExists && node.Approved == nil {
		if isLocalIdentity {
			same, err := identity.SameFile(ctx, node.Temporary, node.Destination)
			if err != nil {
				return uncertain(err)
			}
			if !same {
				// Distinct inode means the NoReplace commit did not succeed; let
				// normal conflict handling decide instead of adopting an unrelated file.
				node.Committing = false
				return nil
			}
		} else if isPrivateStage {
			// SFTP rename consumes the stage on success; a surviving stage proves
			// the destination was not replaced by this commit.
			node.Committing = false
			return nil
		}
	}
	if (isPrivateStage || isLocalIdentity) && partialExists && node.Approved != nil && entry.ModeKnown && entry.Mode.Perm()&0400 == 0 && sameTransferEntry(entry, *node.Approved) && entry.Owner == node.Approved.Owner {
		// A successful SFTP or local rename consumes the stage. A surviving stage and
		// the approved write-only target can retry without reading the original.
		node.Committing = false
		return nil
	}
	digest, err := hashTransferFile(ctx, target, node.Destination, node.Entry.Size)
	if err != nil {
		if !partialExists && matchesUnreadableDestination(node, entry, err) {
			markTransferCommitted(job, node, run)
			return nil
		}
		return uncertain(locales.Errf("messageUnableToReadBackTheDestinationForVerification", err))
	}
	fresh, err := target.Stat(ctx, node.Destination)
	if err != nil {
		return uncertain(err)
	}
	if !sameTransferEntry(fresh, entry) {
		return uncertain(locales.Err("messageTheDestinationChangedDuringVerification"))
	}
	if digest != node.Digest {
		if partialExists {
			node.Committing = false
			return nil
		}
		return uncertain(locales.Err("messageTheDestinationContentsDoNotMatch"))
	}
	if partialExists {
		absent, err := prepareStageCleanup(ctx, target, node)
		if err != nil {
			return uncertain(err)
		}
		if !absent[node.Temporary] {
			if err := target.Remove(ctx, node.Temporary, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return uncertain(locales.Errf("messageDestinationContentsVerifiedButTheStagedCopyCouldNotBeCleanedUp", err))
			}
		}
	}
	markTransferCommitted(job, node, run)
	return nil
}

func (job *Job) prepareDestination(ctx context.Context, run *Run,
	source, target fileclient.Client, node *Node, proposed string, reserve func(string, bool) (func(), error),
) (func(), error) {
	var mkdirConflicts map[string]error
	for {
		destination, approved := node.Destination, node.Approved
		choosing := destination == ""
		var release func()
		if choosing {
			var skip bool
			var err error
			destination, approved, release, skip, err = job.chooseDestination(ctx, run, target, proposed, node.Entry, reserve)
			if err != nil {
				return nil, err
			}
			if skip {
				node.Skipped = true
				job.Total -= node.Total
				run.Total.Store(job.Total)
				return nil, run.journalNode(node)
			}
		} else {
			var err error
			release, err = reserve(destination, node.Entry.Directory)
			if err != nil {
				return nil, err
			}
		}
		if job.MCPCheck != nil && (destination != proposed || len(mkdirConflicts) != 0 && approved != nil) {
			if err := job.MCPCheck(ctx, source, target, node, destination); err != nil {
				release()
				return nil, err
			}
		}
		if err := run.checkLocalDestination(ctx, target, destination); err != nil {
			release()
			return nil, err
		}
		if node.Entry.Directory {
			if choosing && approved == nil {
				// A directory can appear after Stat. Record the destination only
				// once Mkdir confirms this attempt created it.
				if err := mkdirConflicts[destination]; err != nil {
					release()
					return nil, err // The server reported contradictory metadata for this candidate.
				}
				if err := target.Mkdir(ctx, destination); err != nil {
					// Some servers return a generic failure for an existing path.
					if _, statErr := target.Stat(ctx, destination); statErr == nil {
						if mkdirConflicts == nil {
							mkdirConflicts = make(map[string]error)
						}
						mkdirConflicts[destination] = err
						release()
						continue
					}
					release()
					return nil, err
				}
			} else if err := ensureTransferDirectory(ctx, target, destination); err != nil {
				release()
				return nil, err
			}
		}
		if choosing {
			node.Destination, node.Approved = destination, approved
			if node == job.Root && run.DestinationChanged != nil {
				run.DestinationChanged(job.SourceRemote, destination)
			}
		}
		return release, nil
	}
}

func ensureTransferDirectory(ctx context.Context, target fileclient.Client, name string) error {
	entry, err := target.Stat(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return target.Mkdir(ctx, name)
	}
	if err == nil && (!entry.Directory || entry.Symlink) {
		return locales.Errf("messageTheDestinationIsNotARegularDirectory", name)
	}
	return err
}

func (job *Job) chooseDestination(ctx context.Context, run *Run,
	target fileclient.Client, proposed string, source fileclient.Entry, reserve func(string, bool) (func(), error),
) (string, *fileclient.Entry, func(), bool, error) {
	remote := !job.SourceRemote
	parent, original := Dir(remote, proposed), Base(remote, proposed)
	candidate, index := proposed, 2
	for {
		release, err := reserve(candidate, source.Directory)
		if err != nil {
			return "", nil, nil, false, err
		}
		existing, err := target.Stat(ctx, candidate)
		if errors.Is(err, fs.ErrNotExist) {
			return candidate, nil, release, false, nil
		}
		if err != nil {
			release()
			return "", nil, nil, false, err
		}
		choice := int(job.Batch.Policy.Load())
		if choice == 0 && job.MCPFailConflict {
			release()
			return "", nil, nil, false, fs.ErrExist
		}
		if choice == 0 {
			answer, err := run.ResolveConflict(ctx, Dir(remote, candidate),
				fileclient.Entry{Name: Base(remote, candidate), Size: source.Size, Directory: source.Directory})
			if err != nil {
				release()
				return "", nil, nil, false, err
			}
			choice = answer
		}
		switch choice {
		case 1:
			if existing.Symlink || existing.Directory != source.Directory ||
				!existing.Directory && existing.ModeKnown && !existing.Mode.IsRegular() {
				release()
				return "", nil, nil, false, locales.Errf("messageTheDestinationHasADifferentTypeOrIsASymbolicLinkChooseKeep", candidate)
			}
			return candidate, &existing, release, false, nil
		case 2:
			release()
			return "", nil, nil, true, nil
		case 3:
			release()
			for {
				name := transferDuplicateName(original, index, source.Directory)
				index++
				candidate = Join(remote, parent, name)
				releaseCandidate, err := reserve(candidate, source.Directory)
				if err != nil {
					return "", nil, nil, false, err
				}
				_, err = target.Stat(ctx, candidate)
				if errors.Is(err, fs.ErrNotExist) {
					return candidate, nil, releaseCandidate, false, nil
				}
				releaseCandidate()
				if err != nil {
					return "", nil, nil, false, err
				}
			}
		default:
			release()
			return "", nil, nil, false, ErrConflictCanceled
		}
	}
}

func transferDuplicateName(name string, index int, directory bool) string {
	ext := ""
	if !directory && !strings.HasPrefix(name, ".") {
		ext = path.Ext(name)
	}
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), index, ext)
}

func validTransferDestinationName(source, target string, directory bool) bool {
	if !SafeName(target) {
		return false
	}
	if source == target {
		return true
	}
	ext := ""
	if !directory && !strings.HasPrefix(source, ".") {
		ext = path.Ext(source)
	}
	if !strings.HasSuffix(target, ext) {
		return false
	}
	base := strings.TrimSuffix(source, ext)
	stem := strings.TrimSuffix(target, ext)
	if !strings.HasPrefix(stem, base) {
		return false
	}
	suffix := strings.TrimPrefix(stem, base)
	if suffix == "" {
		return false
	}
	for suffix != "" {
		if !strings.HasPrefix(suffix, " (") {
			return false
		}
		digits, rest, ok := strings.Cut(suffix[2:], ")")
		index, err := strconv.Atoi(digits)
		if !ok || err != nil || index < 2 || strconv.Itoa(index) != digits {
			return false
		}
		suffix = rest
	}
	return true
}

func sameTransferEntry(left, right fileclient.Entry) bool {
	modeMatches := !left.ModeKnown || !right.ModeKnown ||
		left.Mode.Perm() == right.Mode.Perm() && left.Mode.Type() == right.Mode.Type()
	return left.Size == right.Size && left.Directory == right.Directory && left.Symlink == right.Symlink &&
		left.Modified.Equal(right.Modified) && modeMatches
}

func SafeName(name string) bool {
	return utf8.ValidString(name) && localfs.ValidName(name)
}

func ValidPaths(source, target string) bool {
	return source != "" && target != "" && utf8.ValidString(source) && utf8.ValidString(target) &&
		!strings.ContainsRune(source, '\x00') && !strings.ContainsRune(target, '\x00')
}

func (run *Run) completedKey(name string) string {
	if run.targetRemote {
		return remotePathKey(name)
	}
	return localPathKey(name)
}

func (run *Run) rememberLocalDestination(name string) {
	if run.localCompleted != nil {
		key := run.completedKey(name)
		run.localCompleted[key] = append(run.localCompleted[key], name)
	}
}

func (run *Run) checkLocalDestination(ctx context.Context, target fileclient.Client, name string) error {
	if run.localCompleted == nil {
		return nil
	}
	identity, canCompare := target.(fileclient.FileIdentity)
	for _, finished := range run.localCompleted[run.completedKey(name)] {
		same := finished == name
		if !same && canCompare {
			var err error
			same, err = identity.SameFile(ctx, name, finished)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		} else if !same && run.targetRemote {
			// On case-insensitive remote servers (macOS/Windows), Stat(name)
			// succeeds after finished was written while ReadDir has no exact
			// match for Base(name).
			if _, err := target.Stat(ctx, name); err == nil {
				entries, readErr := target.ReadDir(ctx, Dir(true, name))
				if readErr != nil {
					return readErr
				}
				base := Base(true, name)
				exact := false
				for _, entry := range entries {
					if entry.Name == base {
						exact = true
						break
					}
				}
				same = !exact
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		if same {
			return locales.Errf("messageTransferDestinationAlreadyUsed", name)
		}
	}
	return nil
}

func Join(remote bool, parent, name string) string {
	if remote {
		return path.Join(parent, name)
	}
	return filepath.Join(parent, name)
}

func Dir(remote bool, name string) string {
	if remote {
		return path.Dir(name)
	}
	return filepath.Dir(name)
}

func Base(remote bool, name string) string {
	if remote {
		return path.Base(name)
	}
	return filepath.Base(name)
}

func transferAbsolute(ctx context.Context, client fileclient.Client, remote bool, name string) (string, error) {
	if remote {
		if path.IsAbs(name) {
			return path.Clean(name), nil
		}
		home, err := client.InitialPath(ctx)
		if err != nil {
			return "", err
		}
		if name == "~" {
			return path.Clean(home), nil
		}
		return path.Join(home, strings.TrimPrefix(name, "~/")), nil
	}
	if name == "~" || strings.HasPrefix(name, "~/") || strings.HasPrefix(name, "~"+string(filepath.Separator)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		rest := strings.TrimPrefix(name, "~")
		rest = strings.TrimPrefix(rest, "/")
		rest = strings.TrimPrefix(rest, string(filepath.Separator))
		name = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(name) {
		return "", fs.ErrInvalid
	}
	return filepath.Clean(name), nil
}

func prepareStaging(ctx context.Context, target fileclient.Client, job *Job, node *Node, run *Run) (fileclient.PrivateStageWriter, error) {
	maker, canMakeDirectory := target.(fileclient.PrivateDirectoryMaker)
	writer, _ := target.(fileclient.PrivateStageWriter)
	private := node.StageDirectory != ""
	if !job.SourceRemote && node.Approved != nil {
		if !node.Approved.ModeKnown {
			return nil, locales.Errf("messageUnableToVerifyTheExistingDestinationSPermissionsOverwritingBlocked", node.Destination)
		}
		private = private || node.Approved.Mode.Perm()&0044 != 0044
	}
	if !private {
		writer = nil
	} else if !canMakeDirectory {
		return nil, locales.Errf("messageThisConnectionCannotSafelyCreateAPrivateTemporaryFileBeforeUploadingOverwritingThe", node.Destination)
	}

	if node.StageDirectory != "" {
		err := checkStageDirectory(ctx, target, node)
		switch {
		case errors.Is(err, fileclient.ErrStageAbsent):
			dir, part := node.StageDirectory, node.Temporary
			if part != "" {
				job.forgetTemporary(node, part)
			}
			job.forgetTemporary(node, dir)
		case errors.Is(err, fileclient.ErrPendingStageFile):
			if err := target.Remove(ctx, Join(true, node.StageDirectory, "content"), false); err != nil {
				return nil, err
			}
		case err != nil:
			return nil, err
		}
	}

	if private && node.Temporary != "" {
		if writer == nil && node.StageDirectory == "" {
			return nil, locales.Err("messageThePreviousTemporaryFileIsOutsideThePrivateDirectoryTheRestrictedDestinationCannot")
		}
		if writer != nil {
			if node.StageDirectory == "" {
				err := checkLegacyStage(ctx, target, node)
				if err == nil && stagedAtFinalMode(node) && !stageNeedsReadAccess(node) {
					// The next step reads back the full checkpoint. Reuse a verified
					// finished part without reopening it for writes or changing its mode.
					return writer, nil
				}
				if err == nil && stageNeedsReadAccess(node) {
					if err := restoreStageRead(ctx, target, node); err != nil {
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
				return writer, output.Close()
			}
			if !errors.Is(err, fileclient.ErrStageAbsent) {
				return nil, err
			}
			job.forgetTemporary(node, node.Temporary)
		}
	}
	if node.Temporary != "" {
		if stageNeedsReadAccess(node) {
			if err := restoreStageRead(ctx, target, node); err != nil {
				return nil, err
			}
		}
		return writer, nil
	}
	for node.StageDirectory == "" {
		var suffix [16]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return nil, err
		}
		name := ".burrow-" + hex.EncodeToString(suffix[:]) + ".part"
		temporary := Join(!job.SourceRemote, Dir(!job.SourceRemote, node.Destination), name)
		if temporary == node.Destination {
			continue
		}
		if private {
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
				return nil, err
			}
		} else {
			if _, err := target.Stat(ctx, temporary); err == nil {
				continue
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			node.Temporary = temporary
			job.Temporary[temporary] = struct{}{}
			return nil, nil
		}
	}
	if node.StageSetupFailed {
		node.StageSetupFailed = false
		if err := run.journalNode(node); err != nil {
			return nil, err
		}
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
		return writer, file.Close()
	}
	node.Temporary = name
	job.Temporary[name] = struct{}{}
	return nil, nil
}

func checkStageDirectory(ctx context.Context, target fileclient.Client, node *Node) error {
	if node.StageDirectory == "" {
		return nil
	}
	if checker, ok := target.(fileclient.PrivateStageDirectory); ok {
		use := fileclient.StageWithContent
		if node.Temporary == "" {
			use = fileclient.StageCreatePending
			if node.StageSetupFailed {
				use = fileclient.StageEmpty
			}
		}
		return checker.CheckPrivateDirectory(ctx, node.StageDirectory, use)
	}
	entry, err := target.Stat(ctx, node.StageDirectory)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fileclient.ErrStageAbsent
		}
		return err
	}
	if !entry.Directory || entry.Symlink || !entry.ModeKnown || entry.Mode.Perm() != 0700 {
		return locales.Err("messagePrivateStagingDirectoryPermissionsChangedUploadWillNotContinue")
	}
	return nil
}

// A recovered commit may already have applied the approved destination's permissions.
func stagedAtFinalMode(node *Node) bool {
	return node.Staged != nil && node.Approved != nil && node.Checkpoint != nil &&
		node.Checkpoint.Offset == node.Entry.Size && node.Digest != "" &&
		node.Checkpoint.Digest == node.Digest && node.Staged.ModeKnown && node.Staged.Mode == node.Approved.Mode
}

func stageNeedsReadAccess(node *Node) bool {
	return stagedAtFinalMode(node) && node.Staged.Mode&0400 == 0
}

func recordPrivateStageMode(node *Node) {
	for _, baseline := range []*fileclient.Entry{node.Staged, node.Partial} {
		if baseline != nil {
			baseline.Mode, baseline.ModeKnown = 0600, true
		}
	}
}

func checkLegacyStage(ctx context.Context, target fileclient.Client, node *Node) error {
	checker, ok := target.(fileclient.PrivateStageDirectory)
	if !ok {
		return nil
	}
	var finalMode fs.FileMode
	if stagedAtFinalMode(node) {
		finalMode = node.Staged.Mode
	}
	if err := checker.CheckLegacyStage(ctx, node.Temporary, finalMode); err != nil {
		return err
	}
	if node.Staged == nil && node.Partial == nil {
		return nil
	}
	entry, err := target.Stat(ctx, node.Temporary)
	if err != nil {
		return err
	}
	if !matchesStageBaseline(node, entry) {
		return locales.Errf("messageTheRecordedPartialFileHasChanged", node.Temporary)
	}
	return nil
}

func matchesStageBaseline(node *Node, entry fileclient.Entry) bool {
	for _, baseline := range []*fileclient.Entry{node.Staged, node.Partial} {
		if baseline == nil {
			continue
		}
		expected := *baseline
		if stageNeedsReadAccess(node) && entry.Mode == 0600 {
			expected.Mode = 0600
		}
		if !sameTransferEntry(entry, expected) || entry.Owner != baseline.Owner {
			return false
		}
	}
	return true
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

func Cleanup(ctx context.Context, target fileclient.Client, job *Job) error {
	absent, err := prepareStageCleanup(ctx, target, job.Root)
	if err != nil {
		return err
	}
	var failures []error
	names := make([]string, 0, len(job.Temporary))
	for name := range job.Temporary {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	for _, name := range names {
		if !absent[name] {
			entry, err := target.Stat(ctx, name)
			if err == nil {
				privateDirectory := transferPrivateDirectory(job.Root, name)
				if entry.Symlink || entry.Directory != privateDirectory {
					err = locales.Err("messageTheTemporaryFileWasReplacedDeletionBlocked")
				} else {
					err = target.Remove(ctx, name, privateDirectory)
				}
			} else if errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
			if err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", name, err))
				continue
			}
		}
		job.forgetTemporary(job.Root, name)
	}
	return errors.Join(failures...)
}

// Validate the whole manifest before removing any pending empty create slots.
func prepareStageCleanup(ctx context.Context, target fileclient.Client, node *Node) (map[string]bool, error) {
	absent := make(map[string]bool)
	var pending []string
	if err := checkCleanupStages(ctx, target, node, absent, &pending); err != nil {
		return nil, err
	}
	for _, slot := range pending {
		if err := target.Remove(ctx, slot, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return absent, nil
}

func checkCleanupStages(ctx context.Context, target fileclient.Client, node *Node, absent map[string]bool, pending *[]string) error {
	checker, ok := target.(fileclient.PrivateStageDirectory)
	if !ok || node == nil {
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
		err = checker.CheckPrivateDirectory(ctx, node.StageDirectory, use)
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
		err = checkLegacyStage(ctx, target, node)
		if errors.Is(err, fileclient.ErrStageAbsent) {
			absent[node.Temporary] = true
			err = nil
		}

	}
	if err == nil && node.Temporary != "" && !absent[node.Temporary] && (node.StageDirectory != "" || node.Approved != nil && node.Approved.Mode.Perm()&0044 != 0044) {
		entry, statErr := target.Stat(ctx, node.Temporary)
		switch {
		case errors.Is(statErr, fs.ErrNotExist):
			absent[node.Temporary] = true
		case statErr != nil:
			err = statErr
		case !matchesStageBaseline(node, entry):
			err = locales.Err("messageTheTemporaryFileWasReplacedDeletionBlocked")
		case node.Checkpoint != nil && node.Checkpoint.Offset > 0:
			if entry.Size < node.Checkpoint.Offset {
				err = locales.Err("messageTheTemporaryFileWasReplacedDeletionBlocked")
			} else {
				if stageNeedsReadAccess(node) {
					err = restoreStageRead(ctx, target, node)
					entry.Mode = 0600
				}
				if err == nil {
					_, _, err = verifiedTransferPrefix(ctx, target, node.Temporary, entry, node.Checkpoint, entry.Size)
				}
			}
		case node.Checkpoint != nil && node.Checkpoint.Offset == 0:
			empty := sha256.Sum256(nil)
			if node.Checkpoint.Digest != hex.EncodeToString(empty[:]) {
				err = locales.Err("messageInvalidTransferPrefixCheckpoint")
			} else if entry.Symlink || entry.Directory || entry.Size < 0 || entry.Size > node.Entry.Size || entry.ModeKnown && !entry.Mode.IsRegular() {
				err = locales.Err("messageTheTemporaryFileWasReplacedDeletionBlocked")
			}
		case entry.Size != 0:
			err = locales.Err("messageTheStagedFileHasNoVerifiableCheckpoint")
		}
	}
	if err != nil {
		return err
	}
	for _, child := range node.Children {
		if err := checkCleanupStages(ctx, target, child, absent, pending); err != nil {
			return err
		}
	}
	return nil
}

func (job *Job) forgetTemporary(node *Node, name string) {
	delete(job.Temporary, name)
	clearTransferTemporary(node, name)
}

func clearTransferTemporary(node *Node, name string) {
	if node == nil {
		return
	}
	if node.StageDirectory == name {
		node.StageDirectory = ""
		node.StageSetupFailed = false
	}
	if node.Temporary == name {
		node.Temporary = ""
		node.Staged, node.Digest = nil, ""
		node.Partial, node.Checkpoint = nil, nil
		node.Committing = false
	}
	for _, child := range node.Children {
		clearTransferTemporary(child, name)
	}
}

func transferPrivateDirectory(node *Node, name string) bool {
	if node == nil {
		return false
	}
	if node.StageDirectory == name {
		return true
	}
	for _, child := range node.Children {
		if transferPrivateDirectory(child, name) {
			return true
		}
	}
	return false
}

func cleanupTransferDirectories(ctx context.Context, target fileclient.Client, job *Job, node *Node) error {
	for _, child := range node.Children {
		if err := cleanupTransferDirectories(ctx, target, job, child); err != nil {
			return err
		}
	}
	name := node.StageDirectory
	if _, owned := job.Temporary[name]; !owned {
		return nil
	}
	entry, err := target.Stat(ctx, name)
	if err == nil {
		if !entry.Directory || entry.Symlink {
			return locales.Err("messageThePrivateStagingDirectoryWasReplacedCleanupBlocked")
		}
		if checker, ok := target.(fileclient.PrivateStageDirectory); ok {
			if err := checker.CheckPrivateDirectory(ctx, name, fileclient.StageRemoveEmpty); err != nil {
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
