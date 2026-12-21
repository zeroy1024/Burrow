package host

import (
	"context"
	"sync"

	"github.com/egoist/mygo"
)

// FileFilter limits the files selectable in native open and save dialogs.
type FileFilter struct {
	Name       string
	Extensions []string
	MIMETypes  []string
}

// OpenFileOptions configures native open-file and open-directory pickers.
type OpenFileOptions struct {
	Title             string
	DefaultPath       string
	ButtonLabel       string
	Message           string
	Filters           []FileFilter
	Multiple          bool
	ShowHiddenFiles   bool
	CreateDirectories bool
}

// SaveFileOptions configures a native save-file picker.
type SaveFileOptions struct {
	Title             string
	DefaultPath       string
	ButtonLabel       string
	Message           string
	NameFieldLabel    string
	Filters           []FileFilter
	ShowHiddenFiles   bool
	CreateDirectories bool
}

// Dialogs abstracts native OS open/save/directory file pickers for desktop
// views so views never touch mygo.Dialog or spawn untracked goroutines.
type Dialogs interface {
	OpenFile(opts OpenFileOptions) (string, error)
	OpenFiles(opts OpenFileOptions) ([]string, error)
	OpenDirectory(opts OpenFileOptions) (string, error)
	SaveFile(opts SaveFileOptions) (string, error)
	OpenFileAsync(ctx context.Context, opts OpenFileOptions, done func(path string, err error))
	OpenFilesAsync(ctx context.Context, opts OpenFileOptions, done func(paths []string, err error))
	OpenDirectoryAsync(ctx context.Context, opts OpenFileOptions, done func(dir string, err error))
	SaveFileAsync(ctx context.Context, opts SaveFileOptions, done func(path string, err error))
}

// DialogHost executes native OS file dialogs anchored to a parent window,
// tracking async picker goroutines on a WaitGroup and marshaling completions
// back onto the UI thread while honoring context cancellation.
type DialogHost struct {
	parent   func() *mygo.Window
	dispatch func(func())
	workers  *sync.WaitGroup
	ownedWG  sync.WaitGroup
	openFn   func(mygo.OpenDialogOptions) ([]string, error)
	saveFn   func(mygo.SaveDialogOptions) (string, error)
}

// NewDialogHost constructs a DialogHost backed by mygo.Dialog.
// When workers is nil, DialogHost tracks async picker goroutines internally;
// callers can join them with Wait.
func NewDialogHost(parent func() *mygo.Window, dispatch func(func()), workers *sync.WaitGroup) *DialogHost {
	return &DialogHost{
		parent:   parent,
		dispatch: dispatch,
		workers:  workers,
		openFn:   mygo.Dialog.Open,
		saveFn:   mygo.Dialog.Save,
	}
}

// Wait blocks until all async picker goroutines owned internally by DialogHost
// complete. When an external WaitGroup was passed to NewDialogHost, callers
// join that WaitGroup directly.
func (d *DialogHost) Wait() {
	if d == nil {
		return
	}
	d.ownedWG.Wait()
}

// OpenFile shows a single-file open dialog and returns the selected path, or
// "" when cancelled.
func (d *DialogHost) OpenFile(opts OpenFileOptions) (string, error) {
	opts.Multiple = false
	paths, err := d.open(opts, false)
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

// OpenFiles shows a file open dialog allowing one or more selections.
func (d *DialogHost) OpenFiles(opts OpenFileOptions) ([]string, error) {
	opts.Multiple = true
	return d.open(opts, false)
}

// OpenDirectory shows a directory picker and returns the selected folder path,
// or "" when cancelled.
func (d *DialogHost) OpenDirectory(opts OpenFileOptions) (string, error) {
	opts.Multiple = false
	paths, err := d.open(opts, true)
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

// SaveFile shows a save-file dialog and returns the selected path, or "" when
// cancelled.
func (d *DialogHost) SaveFile(opts SaveFileOptions) (string, error) {
	if d == nil {
		return "", nil
	}
	return d.save(opts)
}

// OpenFileAsync runs OpenFile on a tracked worker goroutine and delivers the
// result on the UI thread unless ctx is cancelled first.
func (d *DialogHost) OpenFileAsync(ctx context.Context, opts OpenFileOptions, done func(path string, err error)) {
	d.runAsync(ctx, func() {
		path, err := d.OpenFile(opts)
		d.deliver(ctx, func() {
			if done != nil {
				done(path, err)
			}
		})
	})
}

// OpenFilesAsync runs OpenFiles on a tracked worker goroutine and delivers the
// selected paths on the UI thread unless ctx is cancelled first.
func (d *DialogHost) OpenFilesAsync(ctx context.Context, opts OpenFileOptions, done func(paths []string, err error)) {
	d.runAsync(ctx, func() {
		paths, err := d.OpenFiles(opts)
		d.deliver(ctx, func() {
			if done != nil {
				done(paths, err)
			}
		})
	})
}

// OpenDirectoryAsync runs OpenDirectory on a tracked worker goroutine and
// delivers the selected directory on the UI thread unless ctx is cancelled first.
func (d *DialogHost) OpenDirectoryAsync(ctx context.Context, opts OpenFileOptions, done func(dir string, err error)) {
	d.runAsync(ctx, func() {
		dir, err := d.OpenDirectory(opts)
		d.deliver(ctx, func() {
			if done != nil {
				done(dir, err)
			}
		})
	})
}

// SaveFileAsync runs SaveFile on a tracked worker goroutine and delivers the
// destination path on the UI thread unless ctx is cancelled first.
func (d *DialogHost) SaveFileAsync(ctx context.Context, opts SaveFileOptions, done func(path string, err error)) {
	d.runAsync(ctx, func() {
		path, err := d.SaveFile(opts)
		d.deliver(ctx, func() {
			if done != nil {
				done(path, err)
			}
		})
	})
}

func (d *DialogHost) runAsync(ctx context.Context, fn func()) {
	if d == nil || (ctx != nil && ctx.Err() != nil) {
		return
	}
	wg := d.workers
	if wg == nil {
		wg = &d.ownedWG
	}
	wg.Go(fn)
}

func (d *DialogHost) deliver(ctx context.Context, fn func()) {
	if fn == nil || (ctx != nil && ctx.Err() != nil) {
		return
	}
	guarded := func() {
		if ctx != nil && ctx.Err() != nil {
			return
		}
		fn()
	}
	if d.dispatch != nil {
		d.dispatch(guarded)
		return
	}
	if w := d.parentWindow(); w != nil {
		w.Update(guarded)
		return
	}
	mygo.RunOnMain(guarded)
}

func (d *DialogHost) parentWindow() *mygo.Window {
	if d == nil || d.parent == nil {
		return nil
	}
	return d.parent()
}

func (d *DialogHost) open(opts OpenFileOptions, directory bool) ([]string, error) {
	if d == nil {
		return nil, nil
	}
	openFn := d.openFn
	if openFn == nil {
		openFn = mygo.Dialog.Open
	}
	return openFn(mygo.OpenDialogOptions{
		Parent:            d.parentWindow(),
		Title:             opts.Title,
		DefaultPath:       opts.DefaultPath,
		ButtonLabel:       opts.ButtonLabel,
		Message:           opts.Message,
		Filters:           toMyGoFilters(opts.Filters),
		Directory:         directory,
		Multiple:          opts.Multiple,
		ShowHiddenFiles:   opts.ShowHiddenFiles,
		CreateDirectories: opts.CreateDirectories,
	})
}

func (d *DialogHost) save(opts SaveFileOptions) (string, error) {
	saveFn := d.saveFn
	if saveFn == nil {
		saveFn = mygo.Dialog.Save
	}
	return saveFn(mygo.SaveDialogOptions{
		Parent:            d.parentWindow(),
		Title:             opts.Title,
		DefaultPath:       opts.DefaultPath,
		ButtonLabel:       opts.ButtonLabel,
		Message:           opts.Message,
		NameFieldLabel:    opts.NameFieldLabel,
		Filters:           toMyGoFilters(opts.Filters),
		ShowHiddenFiles:   opts.ShowHiddenFiles,
		CreateDirectories: opts.CreateDirectories,
	})
}

func toMyGoFilters(filters []FileFilter) []mygo.FileFilter {
	if len(filters) == 0 {
		return nil
	}
	out := make([]mygo.FileFilter, len(filters))
	for i, f := range filters {
		out[i] = mygo.FileFilter{
			Name:       f.Name,
			Extensions: f.Extensions,
			MIMETypes:  f.MIMETypes,
		}
	}
	return out
}

var _ Dialogs = (*DialogHost)(nil)
