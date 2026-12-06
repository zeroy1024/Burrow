package transfer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/fileclient"
	"github.com/zeroy1024/Burrow/internal/locales"
	"github.com/zeroy1024/Burrow/internal/localfs"
)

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
		return locales.Errorf(locales.MessageTheDestinationIsNotARegularDirectory, name)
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
				return "", nil, nil, false, locales.Errorf(
					locales.MessageTheDestinationHasADifferentTypeOrIsASymbolicLinkChooseKeep,
					candidate,
				)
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

func (run *Run) rememberLocalDestination(name string) {
	if run.localCompleted != nil {
		key := localPathKey(name)
		run.localCompleted[key] = append(run.localCompleted[key], name)
	}
}

func (run *Run) checkLocalDestination(ctx context.Context, target fileclient.Client, name string) error {
	if run.localCompleted == nil {
		return nil
	}
	identity, canCompare := target.(fileclient.FileIdentity)
	for _, finished := range run.localCompleted[localPathKey(name)] {
		same := finished == name
		if !same && canCompare {
			var err error
			same, err = identity.SameFile(ctx, name, finished)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		if same {
			return locales.Errorf(locales.MessageTransferDestinationAlreadyUsed, name)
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
			return home, nil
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
