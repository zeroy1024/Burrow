package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/zeroy1024/Burrow/internal/fileclient"
	"github.com/zeroy1024/Burrow/internal/locales"
)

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
					err = locales.NewError(locales.MessageTheTemporaryFileWasReplacedDeletionBlocked)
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
			err = locales.NewError(locales.MessageTheTemporaryFileWasReplacedDeletionBlocked)
		case node.Checkpoint != nil && node.Checkpoint.Offset > 0:
			if entry.Size < node.Checkpoint.Offset {
				err = locales.NewError(locales.MessageTheTemporaryFileWasReplacedDeletionBlocked)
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
				err = locales.NewError(locales.MessageInvalidTransferPrefixCheckpoint)
			} else if entry.Symlink || entry.Directory || entry.Size < 0 || entry.Size > node.Entry.Size || entry.ModeKnown && !entry.Mode.IsRegular() {
				err = locales.NewError(locales.MessageTheTemporaryFileWasReplacedDeletionBlocked)
			}
		case entry.Size != 0:
			err = locales.NewError(locales.MessageTheStagedFileHasNoVerifiableCheckpoint)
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
			return locales.NewError(locales.MessageThePrivateStagingDirectoryWasReplacedCleanupBlocked)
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
