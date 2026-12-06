package transfer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"

	"github.com/zeroy1024/Burrow/internal/fileclient"
	"github.com/zeroy1024/Burrow/internal/locales"
)

func prepareStaging(ctx context.Context, target fileclient.Client, job *Job, node *Node, run *Run) (fileclient.PrivateStageWriter, error) {
	maker, canMakeDirectory := target.(fileclient.PrivateDirectoryMaker)
	writer, _ := target.(fileclient.PrivateStageWriter)
	private := node.StageDirectory != ""
	if !job.SourceRemote && node.Approved != nil {
		if !node.Approved.ModeKnown {
			return nil, locales.Errorf(locales.MessageUnableToVerifyTheExistingDestinationSPermissionsOverwritingBlocked, node.Destination)
		}
		private = private || node.Approved.Mode.Perm()&0044 != 0044
	}
	if !private {
		writer = nil
	} else if !canMakeDirectory {
		return nil, locales.Errorf(locales.MessageThisConnectionCannotSafelyCreateAPrivateTemporaryFileBeforeUploadingOverwritingThe, node.Destination)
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
			return nil, locales.NewError(locales.MessageThePreviousTemporaryFileIsOutsideThePrivateDirectoryTheRestrictedDestinationCannot)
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
		return err
	}
	if !entry.Directory || entry.Symlink || !entry.ModeKnown || entry.Mode.Perm() != 0700 {
		return locales.NewError(locales.MessagePrivateStagingDirectoryPermissionsChangedUploadWillNotContinue)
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
		return locales.Errorf(locales.MessageTheRecordedPartialFileHasChanged, node.Temporary)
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
