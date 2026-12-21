package host

import "github.com/zeroy1024/Burrow/desktop/internal/updater"

// UpdatePhase identifies the current lifecycle state of UpdateManager.
type UpdatePhase = updater.Phase

const (
	UpdateIdle            = updater.PhaseIdle
	UpdateChecking        = updater.PhaseChecking
	UpdateUpToDate        = updater.PhaseUpToDate
	UpdateUnavailable     = updater.PhaseUnavailable
	UpdateAvailable       = updater.PhaseAvailable
	UpdateDownloading     = updater.PhaseDownloading
	UpdateInstalling      = updater.PhaseInstalling
	UpdateReadyToRelaunch = updater.PhaseReadyToRelaunch
	UpdateError           = updater.PhaseError
)

// UpdateErrorStage distinguishes check errors from download/install errors.
type UpdateErrorStage = updater.ErrorStage

const (
	UpdateErrorNone    = updater.ErrorNone
	UpdateErrorCheck   = updater.ErrorCheck
	UpdateErrorInstall = updater.ErrorInstall
)

// UpdateSnapshot is an immutable point-in-time view of the application updater.
type UpdateSnapshot = updater.Snapshot

// UpdateManagerOptions configures an UpdateManager.
type UpdateManagerOptions = updater.Options

// UpdateManager coordinates Burrow's in-app software update checks, downloads,
// installation progress, and persistence.
type UpdateManager = updater.Manager

// NewUpdateManager constructs an UpdateManager with MyGo desktop defaults.
func NewUpdateManager(opts UpdateManagerOptions) *UpdateManager {
	if opts.Backend == nil {
		opts.Backend = MyGoUpdaterBackend{}
	}
	if opts.IsDev == nil {
		opts.IsDev = IsDev
	}
	return updater.NewManager(opts)
}

// ExtractLocalizedNotes selects the Simplified Chinese or English section from
// Burrow's bilingual CHANGELOG release notes.
func ExtractLocalizedNotes(notes, locale string) string {
	return updater.ExtractLocalizedNotes(notes, locale)
}

// NoteBlockKind distinguishes headings, bullet items, and plain paragraphs in
// parsed release notes.
type NoteBlockKind = updater.NoteBlockKind

const (
	NoteParagraph = updater.NoteParagraph
	NoteHeading   = updater.NoteHeading
	NoteBullet    = updater.NoteBullet
)

// NoteBlock is one cleaned display block parsed from Markdown release notes.
type NoteBlock = updater.NoteBlock

// ParseReleaseNotes converts Markdown release notes into clean display blocks.
func ParseReleaseNotes(notes string) []NoteBlock {
	return updater.ParseReleaseNotes(notes)
}

// FormatUpdateBytes formats a download byte counter in compact human-readable units.
func FormatUpdateBytes(n int64) string {
	return updater.FormatBytes(n)
}
