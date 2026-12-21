package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
	"github.com/zeroy1024/Burrow/core/internal/infra/localfs"
)

func (job *Job) Execute(ctx context.Context, run *Run,
	source, target fileclient.Client, locks *Locks,
) error {
	if job.Root == nil {
		if !ValidPaths(job.SourcePath, job.TargetPath) {
			return errcode.New("messageTransferPathEncodingInvalid")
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
			return errcode.New("messageTheFilenameCannotBeSafelyUsedInTheDestinationPath")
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
	committer := newStageCommitter(target, job)
	if err := reconcileTransferCommits(ctx, committer, job.Root, run); err != nil {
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
	if err := job.copyNode(ctx, run, source, target, committer, job.Root,
		Join(!job.SourceRemote, job.TargetPath, job.Name), reserve); err != nil {
		return err
	}
	return committer.CleanupDirectories(ctx, job.Root)
}

const maxTransferNodes = 200_000

func buildTransferManifest(ctx context.Context, client fileclient.Client, remote bool, source string) (*Node, error) {
	count := 0
	return buildTransferManifestAt(ctx, client, remote, source, 0, &count, nil)
}

func buildTransferManifestAt(ctx context.Context, client fileclient.Client, remote bool, source string, depth int, count *int, listed *fileclient.Entry) (*Node, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if depth > 256 {
		return nil, errcode.New("messageDirectoryNestingIsTooDeepTransferStopped")
	}
	*count++
	if *count > maxTransferNodes {
		return nil, errcode.New("messageTheTotalTransferSizeExceedsTheSupportedRange")
	}
	var entry fileclient.Entry
	if listed != nil && listed.ListStatKnown {
		entry = *listed
	} else {
		var err error
		entry, err = client.Stat(ctx, source)
		if err != nil {
			return nil, err
		}
	}
	if entry.Symlink {
		return nil, errcode.Errorf("messageSymbolicLinksAreNotFollowedRecursively", source)
	}
	if entry.ModeKnown && !entry.Directory && !entry.Mode.IsRegular() {
		return nil, errcode.Errorf("messageTransferringSpecialFilesIsNotSupported", source)
	}
	if entry.Size < 0 {
		return nil, errcode.Errorf("messageInvalidFileSize", source)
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
			return nil, errcode.New("messageTheDirectoryResponseContainsInvalidOrDuplicateFilenames")
		}
		seen[child.Name] = true
		nested, err := buildTransferManifestAt(ctx, client, remote, Join(remote, source, child.Name), depth+1, count, &child)
		if err != nil {
			return nil, err
		}
		// The checked directory component determines the destination name; a
		// protocol Stat response must not replace it with another server path.
		nested.Entry.Name = child.Name
		if nested.Total > math.MaxInt64-node.Total {
			return nil, errcode.New("messageTheTotalTransferSizeExceedsTheSupportedRange")
		}
		node.Total += nested.Total
		node.Children = append(node.Children, nested)
	}
	return node, nil
}

func verifySourceUnchanged(ctx context.Context, source fileclient.Client, node *Node) error {
	fresh, err := source.Stat(ctx, node.Source)
	if err != nil {
		return err
	}
	if fresh.ModeKnown && !fresh.Directory && !fresh.Mode.IsRegular() && !fresh.Symlink {
		return errcode.Errorf("messageTransferringSpecialFilesIsNotSupported", node.Source)
	}
	if fresh.Symlink || fresh.Directory != node.Entry.Directory || (!fresh.Directory && !sameTransferEntry(fresh, node.Entry)) {
		return errcode.Errorf("messageTheSourceFileChangedDuringTransfer", node.Source)
	}
	return nil
}

func (job *Job) copyNode(ctx context.Context, run *Run,
	source, target fileclient.Client, committer *stageCommitter, node *Node, proposed string, reserve func(string, bool) (func(), error),
) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if phase := node.Phase(); phase == PhaseDone || phase == PhaseSkipped {
		return nil
	}
	if job.MCPFinish != nil {
		defer func() { result = errors.Join(result, job.MCPFinish(context.WithoutCancel(ctx), node, result)) }()
	}
	var checkedPath string
	if job.MCPCheck != nil {
		if ConflictAction(job.Batch.Policy.Load()) == ConflictOverwrite {
			// Fixed-path writes (including files_write) must be authorized before probing the target.
			if err := job.MCPCheck(ctx, source, target, node, proposed); err != nil {
				return err
			}
			checkedPath = proposed
		} else {
			// Skip and conflict errors finish before a destination is selected.
			node.MCPPath, node.MCPSide, node.MCPAction = proposed, "remote", "write"
			if job.SourceRemote {
				node.MCPSide = "local"
			}
		}
	}
	if err := verifySourceUnchanged(ctx, source, node); err != nil {
		return err
	}
	destRelease, err := job.prepareDestination(ctx, run, source, target, node, proposed, checkedPath, reserve)
	if err != nil || node.Phase() == PhaseSkipped {
		return err
	}
	if node.Entry.Directory {
		return job.copyDirectoryNode(ctx, run, source, target, committer, node, reserve)
	}

	var handle stageHandle
	stageVerified := false
	for {
		switch node.Phase() {
		case PhaseDone, PhaseSkipped:
			return nil
		case PhasePlanned, PhaseStaging:
			handle, err = job.stageFileNode(ctx, run, source, target, committer, node)
			if err != nil {
				return err
			}
			stageVerified = true
		case PhaseStaged:
			if !stageVerified {
				// On retry into PhaseStaged, revalidate the persisted stage and source
				// bytes before committing; if the artifact vanished, staging streams it fresh.
				handle, err = job.stageFileNode(ctx, run, source, target, committer, node)
				if err != nil {
					return err
				}
				stageVerified = true
				continue
			}
			var done bool
			done, destRelease, err = committer.CommitStaged(ctx, run, source, node, handle, destRelease, reserve)
			if err != nil || done {
				return err
			}
		default:
			return errcode.New("messageInvalidTransferCommitPhase")
		}
	}
}

func (job *Job) copyDirectoryNode(ctx context.Context, run *Run,
	source, target fileclient.Client, committer *stageCommitter, node *Node, reserve func(string, bool) (func(), error),
) error {
	if err := run.journalNode(node); err != nil {
		return err
	}
	for _, child := range node.Children {
		if err := job.copyNode(ctx, run, source, target, committer, child,
			Join(!job.SourceRemote, node.Destination, child.Entry.Name), reserve); err != nil {
			return err
		}
	}
	node.Done = true
	run.rememberLocalDestination(node.Destination)
	return run.journalNode(node)
}

func (job *Job) stageFileNode(ctx context.Context, run *Run,
	source, target fileclient.Client, committer *stageCommitter, node *Node,
) (stageHandle, error) {
	handle, err := committer.PrepareStage(ctx, node, run)
	if err != nil {
		return nil, err
	}
	node.initZeroCheckpoint()
	if err := run.journalNode(node); err != nil {
		return nil, err
	}
	resume, err := prepareTransferResume(ctx, target, node)
	if err != nil {
		return nil, err
	}
	offset := resume.offset
	run.Bytes.Store(job.DoneBytes + offset)
	input, err := source.OpenRead(ctx, node.Source, 0)
	if err != nil {
		return nil, err
	}
	if offset > 0 {
		prefix := sha256.New()
		if _, err := io.CopyN(prefix, input, offset); err != nil {
			return nil, errors.Join(err, input.Close())
		}
		if hex.EncodeToString(prefix.Sum(nil)) != node.Checkpoint.Digest {
			return nil, errors.Join(errcode.Errorf("messageTheSourceFileChangedDuringTransfer", node.Source), input.Close())
		}
	}
	var copied int64
	var copyErr, outputErr error
	if offset < node.Entry.Size || !resume.exists {
		node.Partial = nil
		var output io.WriteCloser
		output, err = handle.OpenWrite(ctx, node.Temporary, offset, offset == 0, !resume.exists)
		if err != nil && offset > 0 && errors.Is(err, fileclient.ErrResumeUnsupported) {
			if closeErr := input.Close(); closeErr != nil {
				return nil, errors.Join(err, closeErr)
			}
			offset = 0
			resume.offset = 0
			resume.hash = sha256.New()
			node.resetStaging()
			run.Bytes.Store(job.DoneBytes)
			input, err = source.OpenRead(ctx, node.Source, 0)
			if err != nil {
				return nil, err
			}
			output, err = handle.OpenWrite(ctx, node.Temporary, 0, true, false)
		}
		if err != nil {
			return nil, errors.Join(err, input.Close())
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
			copyErr = errcode.Errorf("messageTheSourceFileSizeChangedDuringTransfer", node.Source)
		} else if !errors.Is(err, io.EOF) {
			copyErr = err
		}
	} else if copyErr == nil {
		copyErr = errcode.Errorf("messageTheSourceFileSizeChangedDuringTransfer", node.Source)
	}
	if err := errors.Join(copyErr, outputErr, input.Close()); err != nil {
		return nil, err
	}
	digest := hex.EncodeToString(resume.hash.Sum(nil))
	fresh, err := source.Stat(ctx, node.Source)
	if err != nil {
		return nil, err
	}
	if !sameTransferEntry(fresh, node.Entry) || node.Digest != "" && node.Digest != digest {
		return nil, errcode.Errorf("messageTheSourceFileChangedDuringTransfer", node.Source)
	}
	written, err := target.Stat(ctx, node.Temporary)
	if err != nil {
		return nil, err
	}
	if written.Symlink || written.Directory || written.Size != node.Entry.Size ||
		written.ModeKnown && !written.Mode.IsRegular() {
		return nil, errcode.Errorf("messageTheDestinationTemporaryFileSizeDoesNotMatch", node.Temporary)
	}
	node.markStaged(written, digest)
	return handle, nil
}

func (job *Job) prepareDestination(ctx context.Context, run *Run,
	source, target fileclient.Client, node *Node, proposed, checkedPath string, reserve func(string, bool) (func(), error),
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
				node.markSkipped(job, run)
				return nil, run.journalNode(node)
			}
		} else {
			var err error
			release, err = reserve(destination, node.Entry.Directory)
			if err != nil {
				return nil, err
			}
		}
		if job.MCPCheck != nil && (destination != checkedPath || len(mkdirConflicts) != 0 && approved != nil) {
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
		return errcode.Errorf("messageTheDestinationIsNotARegularDirectory", name)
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
			if run.ResolveConflict == nil {
				release()
				return "", nil, nil, false, fs.ErrExist
			}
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
				return "", nil, nil, false, errcode.Errorf("messageTheDestinationHasADifferentTypeOrIsASymbolicLinkChooseKeep", candidate)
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
			return errcode.Errorf("messageTransferDestinationAlreadyUsed", name)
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
