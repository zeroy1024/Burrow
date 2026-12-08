package host

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

func TestTrayAndAppMenuNilSafety(t *testing.T) {
	var nilTray *Tray
	if nilTray.Active() || nilTray.Err() != nil || nilTray.Panel() != nil || nilTray.PanelOpen() {
		t.Fatal("nil Tray reported active state")
	}
	nilTray.UpdateMenu(TrayLabels{Open: "Open"})
	nilTray.ClearQuitAccelerator()
	nilTray.ClosePanel()
	nilTray.ResizePanel(300, 200)
	nilTray.InvalidatePanel()
	nilTray.Destroy()

	var zeroTray Tray
	if zeroTray.Active() || zeroTray.Err() != nil || zeroTray.PanelOpen() {
		t.Fatal("zero Tray reported active state")
	}
	zeroTray.UpdateMenu(TrayLabels{Open: "Open"})
	zeroTray.ClearQuitAccelerator()
	zeroTray.ClosePanel()
	zeroTray.ResizePanel(300, 200)
	zeroTray.InvalidatePanel()
	zeroTray.Destroy()

	var nilMenu *AppMenu
	nilMenu.SetLabels(AppMenuLabels{Settings: "Settings"})
	nilMenu.SyncQuitShortcut(true, nilTray)
	nilMenu.SyncQuitShortcut(false, &zeroTray)

	var zeroMenu AppMenu
	zeroMenu.SetLabels(AppMenuLabels{Settings: "Settings"})
	zeroMenu.SyncQuitShortcut(true, &zeroTray)
}

func TestDialogHostSyncAndAsyncTracking(t *testing.T) {
	var gotOpen mygo.OpenDialogOptions
	var gotSave mygo.SaveDialogOptions
	var dispatched atomic.Int32
	var wg sync.WaitGroup

	d := &DialogHost{
		dispatch: func(fn func()) {
			dispatched.Add(1)
			fn()
		},
		workers: &wg,
		openFn: func(opts mygo.OpenDialogOptions) ([]string, error) {
			gotOpen = opts
			if opts.Directory {
				return []string{"/tmp/dir"}, nil
			}
			if opts.Multiple {
				return []string{"/tmp/a", "/tmp/b"}, nil
			}
			return []string{"/tmp/single"}, nil
		},
		saveFn: func(opts mygo.SaveDialogOptions) (string, error) {
			gotSave = opts
			return "/tmp/out.bin", nil
		},
	}

	path, err := d.OpenFile(OpenFileOptions{
		Title:           "Import Key",
		ShowHiddenFiles: true,
		Filters:         []FileFilter{{Name: "Keys", Extensions: []string{"pem"}}},
	})
	if err != nil || path != "/tmp/single" || gotOpen.Directory || gotOpen.Multiple || !gotOpen.ShowHiddenFiles || len(gotOpen.Filters) != 1 {
		t.Fatalf("OpenFile = (%q, %v), opts=%+v", path, err, gotOpen)
	}

	paths, err := d.OpenFiles(OpenFileOptions{Title: "Upload"})
	if err != nil || !slices.Equal(paths, []string{"/tmp/a", "/tmp/b"}) || !gotOpen.Multiple {
		t.Fatalf("OpenFiles = (%v, %v), opts=%+v", paths, err, gotOpen)
	}

	dir, err := d.OpenDirectory(OpenFileOptions{Title: "Folder"})
	if err != nil || dir != "/tmp/dir" || !gotOpen.Directory || gotOpen.Multiple {
		t.Fatalf("OpenDirectory = (%q, %v), opts=%+v", dir, err, gotOpen)
	}

	saved, err := d.SaveFile(SaveFileOptions{Title: "Export", DefaultPath: "export.bin"})
	if err != nil || saved != "/tmp/out.bin" || gotSave.DefaultPath != "export.bin" {
		t.Fatalf("SaveFile = (%q, %v), opts=%+v", saved, err, gotSave)
	}

	// Async calls must be tracked on wg and marshaled through dispatch.
	var asyncDir string
	d.OpenDirectoryAsync(t.Context(), OpenFileOptions{Title: "Async Dir"}, func(selected string, err error) {
		if err != nil {
			t.Errorf("OpenDirectoryAsync err: %v", err)
		}
		asyncDir = selected
	})
	wg.Wait()
	if asyncDir != "/tmp/dir" || dispatched.Load() != 1 {
		t.Fatalf("OpenDirectoryAsync dir=%q dispatched=%d", asyncDir, dispatched.Load())
	}

	// Pre-cancelled context must not invoke picker or callback.
	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	called := false
	d.SaveFileAsync(cancelledCtx, SaveFileOptions{Title: "Cancelled"}, func(string, error) {
		called = true
	})
	wg.Wait()
	if called {
		t.Fatal("SaveFileAsync ran callback for pre-cancelled context")
	}

	// Context cancelled while picker is open must suppress completion dispatch.
	block := make(chan struct{})
	inFlightCtx, inFlightCancel := context.WithCancel(t.Context())
	d2 := &DialogHost{
		dispatch: func(fn func()) { fn() },
		openFn: func(mygo.OpenDialogOptions) ([]string, error) {
			<-block
			return []string{"/tmp/late"}, errors.New("late")
		},
	}
	lateCalled := false
	d2.OpenFileAsync(inFlightCtx, OpenFileOptions{Title: "Blocked"}, func(string, error) {
		lateCalled = true
	})
	inFlightCancel()
	close(block)
	d2.Wait()
	if lateCalled {
		t.Fatal("OpenFileAsync delivered result after context cancellation")
	}
}

func TestShellContractModalRegistryAndToastConversion(t *testing.T) {
	var reg ModalRegistry
	if reg.AnyOpen() || reg.ActiveModal() != "" {
		t.Fatalf("empty registry reported open modal %q", reg.ActiveModal())
	}

	var firstOpen, secondOpen bool
	reg.Register(nil)
	reg.Register(ModalSourceFunc(func() string {
		if firstOpen {
			return "host-dialog"
		}
		return ""
	}))
	reg.Register(ModalSourceFunc(func() string {
		if secondOpen {
			return "mcp-approval"
		}
		return ""
	}))

	secondOpen = true
	if !reg.AnyOpen() || reg.ActiveModal() != "mcp-approval" {
		t.Fatalf("ActiveModal() = %q, want mcp-approval", reg.ActiveModal())
	}
	firstOpen = true
	if reg.ActiveModal() != "host-dialog" {
		t.Fatalf("ActiveModal() = %q, want host-dialog", reg.ActiveModal())
	}
	firstOpen, secondOpen = false, false
	if reg.AnyOpen() {
		t.Fatal("registry remained open after sources cleared")
	}

	clicked := false
	toast := Toast{
		ID:          "t1",
		Title:       "Saved",
		Detail:      "All good",
		Tone:        uikit.ToneSuccess,
		ActionLabel: "Undo",
		Timeout:     3 * time.Second,
		OnAction:    func() { clicked = true },
	}
	props := toast.ToUIKitProps()
	if props.ID != "t1" || props.Title.String() != "Saved" || props.Detail.String() != "All good" || props.Action.String() != "Undo" || props.Tone != uikit.ToneSuccess || props.Timeout != 3*time.Second {
		t.Fatalf("unexpected ToUIKitProps: %+v", props)
	}
	props.OnAction()
	if !clicked {
		t.Fatal("OnAction callback was not preserved")
	}

	reactive := Toast{
		Title:     "fallback",
		TitleText: locales.Raw("override"),
	}.ToUIKitProps()
	if reactive.Title.String() != "override" {
		t.Fatalf("TitleText precedence failed: got %q", reactive.Title.String())
	}

	env := ThemeEnv{Translucency: true, ReduceTransparency: false}
	if !env.TranslucencyEnabled() {
		t.Fatal("ThemeEnv.TranslucencyEnabled() = false, want true")
	}
	env.ReduceTransparency = true
	if env.TranslucencyEnabled() {
		t.Fatal("ThemeEnv.TranslucencyEnabled() = true under ReduceTransparency")
	}
}
