package transfer

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"

	"github.com/zeroy1024/Burrow/internal/infra/fileclient"
)

var emptySHA256Hex = func() string {
	sum := sha256.Sum256(nil)
	return hex.EncodeToString(sum[:])
}()

// NodePhase describes the explicit lifecycle phase of a transfer Node.
// It is derived deterministically from persisted Node fields so the
// serialized checkpoint JSON format remains unchanged.
type NodePhase uint8

const (
	PhasePlanned NodePhase = iota
	PhaseStaging
	PhaseStaged
	PhaseCommitting
	PhaseSkipped
	PhaseDone
)

func (p NodePhase) String() string {
	switch p {
	case PhasePlanned:
		return "planned"
	case PhaseStaging:
		return "staging"
	case PhaseStaged:
		return "staged"
	case PhaseCommitting:
		return "committing"
	case PhaseSkipped:
		return "skipped"
	case PhaseDone:
		return "done"
	default:
		return "unknown"
	}
}

// Phase derives the node's current FSM phase from its persisted checkpoint fields.
func (n *Node) Phase() NodePhase {
	if n == nil {
		return PhasePlanned
	}
	switch {
	case n.Done:
		return PhaseDone
	case n.Skipped:
		return PhaseSkipped
	case n.Committing:
		return PhaseCommitting
	case !n.Entry.Directory && n.Temporary != "" && n.Staged != nil && n.Digest != "":
		return PhaseStaged
	case n.StageDirectory != "" || n.Temporary != "":
		return PhaseStaging
	default:
		return PhasePlanned
	}
}

func (n *Node) initZeroCheckpoint() {
	if n.Checkpoint == nil {
		n.Checkpoint = &Checkpoint{Offset: 0, Digest: emptySHA256Hex}
	}
}

func (n *Node) resetStaging() {
	n.Staged, n.Partial, n.Digest = nil, nil, ""
	n.Checkpoint = &Checkpoint{Offset: 0, Digest: emptySHA256Hex}
}

func (n *Node) markStaged(entry fileclient.Entry, digest string) {
	staged := entry
	partial := entry
	n.Staged, n.Partial, n.Digest = &staged, &partial, digest
}

func (n *Node) beginCommit() {
	n.Committing = true
}

func (n *Node) abortCommit() {
	n.Committing = false
}

func (n *Node) markCommitted(job *Job, run *Run) {
	delete(job.Temporary, n.Temporary)
	n.Temporary, n.Done, n.Committing = "", true, false
	n.Partial, n.Checkpoint = nil, nil
	job.DoneBytes += n.Entry.Size
	run.Bytes.Store(job.DoneBytes)
}

func (n *Node) markSkipped(job *Job, run *Run) {
	n.Skipped = true
	job.Total -= n.Total
	run.Total.Store(job.Total)
	run.Bytes.Store(job.DoneBytes)
}

func sameTransferEntry(left, right fileclient.Entry) bool {
	modeMatches := !left.ModeKnown || !right.ModeKnown ||
		left.Mode.Perm() == right.Mode.Perm() && left.Mode.Type() == right.Mode.Type()
	return left.Size == right.Size && left.Directory == right.Directory && left.Symlink == right.Symlink &&
		left.Modified.Equal(right.Modified) && modeMatches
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

// stagedMatchesPreCommitChmod reports whether entry on disk matches a completed
// stage whose approved destination mode (such as 0200 or 0400) was applied by
// PreservePermissions before a crash could journal PhaseCommitting.
func stagedMatchesPreCommitChmod(node *Node, entry fileclient.Entry) bool {
	if node.Staged == nil || node.Approved == nil || node.Checkpoint == nil ||
		node.Checkpoint.Offset != node.Entry.Size || node.Digest == "" ||
		node.Checkpoint.Digest != node.Digest || !node.Approved.ModeKnown || !entry.ModeKnown ||
		!entry.Mode.IsRegular() {
		return false
	}
	mask := fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky
	if entry.Mode&mask != node.Approved.Mode&mask {
		return false
	}
	expected := *node.Staged
	expected.Mode, expected.ModeKnown = entry.Mode, true
	if !sameTransferEntry(entry, expected) {
		return false
	}
	return node.Staged.Owner == "" || entry.Owner == node.Staged.Owner ||
		(node.Approved.Owner != "" && entry.Owner == node.Approved.Owner)
}

func recordPrivateStageMode(node *Node) {
	for _, baseline := range []*fileclient.Entry{node.Staged, node.Partial} {
		if baseline != nil {
			baseline.Mode, baseline.ModeKnown = 0600, true
		}
	}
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
