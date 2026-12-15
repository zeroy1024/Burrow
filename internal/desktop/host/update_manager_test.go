package host

import (
	"context"
	"testing"
	"time"
)

type adapterFakeBackend struct {
	release *ReleaseUpdate
}

func (f adapterFakeBackend) Enabled() bool { return true }
func (f adapterFakeBackend) Check(context.Context) (*ReleaseUpdate, error) {
	return f.release, nil
}

func TestDesktopHostUpdateManagerReexports(t *testing.T) {
	// Default options should wire MyGoUpdaterBackend and IsDev cleanly.
	def := NewUpdateManager(UpdateManagerOptions{DataDir: t.TempDir()})
	t.Cleanup(def.Close)
	if snap := def.Snapshot(); snap.DevBuild != IsDev() {
		t.Fatalf("default DevBuild = %v, want %v", snap.DevBuild, IsDev())
	}

	// End-to-end check + install through desktop/host aliases.
	m := NewUpdateManager(UpdateManagerOptions{
		Backend: adapterFakeBackend{
			release: &ReleaseUpdate{
				Version: "0.9.0",
				Notes:   "- EN\n\n**\u7b80\u4f53\u4e2d\u6587**\n\n- ZH",
				Install: func(_ context.Context, progress func(downloaded, total int64)) error {
					progress(100, 100)
					return nil
				},
			},
		},
		DataDir: t.TempDir(),
		IsDev:   func() bool { return false },
	})
	t.Cleanup(m.Close)

	m.CheckForUpdates()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && m.Snapshot().Phase != UpdateAvailable {
		time.Sleep(5 * time.Millisecond)
	}
	if snap := m.Snapshot(); snap.Phase != UpdateAvailable || snap.Version != "0.9.0" {
		t.Fatalf("after CheckForUpdates: %+v", snap)
	}

	m.InstallUpdate()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && m.Snapshot().Phase != UpdateReadyToRelaunch {
		time.Sleep(5 * time.Millisecond)
	}
	if snap := m.Snapshot(); snap.Phase != UpdateReadyToRelaunch || snap.Version != "0.9.0" {
		t.Fatalf("after InstallUpdate: %+v", snap)
	}

	if got := ExtractLocalizedNotes("- EN\n\n**\u7b80\u4f53\u4e2d\u6587**\n\n- ZH", "zh-Hans"); got != "- ZH" {
		t.Fatalf("ExtractLocalizedNotes = %q, want - ZH", got)
	}
	if blocks := ParseReleaseNotes("### Title\n- Item"); len(blocks) != 2 || blocks[0].Kind != NoteHeading || blocks[1].Kind != NoteBullet {
		t.Fatalf("ParseReleaseNotes = %+v", blocks)
	}
	if got := FormatUpdateBytes(1536); got != "1.5 KB" {
		t.Fatalf("FormatUpdateBytes(1536) = %q, want 1.5 KB", got)
	}
}
